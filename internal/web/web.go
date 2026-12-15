// Package web serves the signed-in web pages (PRD section 13): My page at /,
// the team page at /team with Confirm for proposed decisions, the paste box
// (route B, PRD section 5), the research threads at /threads with Confirm
// and Dismiss for proposed links, the open insights at /insights, the
// public About page, sign-out, and /admin for admins (invitations, people,
// settings status).
//
// Pages are rendered on the server with html/template and run no script.
// Every POST passes three checks before it does anything: a browser's Origin,
// when sent, must be this server's (the sign-in pages' rule); the person must
// be signed in; and the form must carry the session's CSRF token, an HMAC
// keyed by the session token, so a page on another site cannot forge one.
package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/ui"
)

// Paths are the patterns the root router mounts this handler at.
var Paths = []string{"/{$}", "/about", "/paste", "/paste/", "/entries/", "/threads", "/threads/", "/links/", "/signout",
	"/insights", "/insights/", "/team", "/admin", "/admin/", "/me/"}

// DefaultExtractTimeout bounds one extraction, which runs while the person
// waits for the preview. Cloudflare, in front of the server, answers 524 when
// the origin has not responded within 125 seconds ("the origin did not
// provide an HTTP response before the default 125 seconds",
// https://developers.cloudflare.com/support/troubleshooting/http-status-codes/cloudflare-5xx-errors/error-524/,
// checked 10 Dec 2026); the Caddy block sets no timeout of its own.
const DefaultExtractTimeout = 100 * time.Second

// Body limits for each kind of POST.
const (
	// MaxPasteBytes is the longest chat the paste box takes, after line
	// endings are normalised: about 50,000 tokens, which bounds the cost and
	// the time of one extraction (PRD 15 assumes about 15,000).
	MaxPasteBytes = 200_000
	// A form-encoded body can be three times the text (%XX per byte).
	pasteBodyLimit = 3*MaxPasteBytes + 16<<10
	// The preview form: ten items at their longest, encoded, fit well.
	shareBodyLimit = 2 << 20
	smallBodyLimit = 16 << 10
)

// Sessions is the part of the sign-in handler the pages use.
type Sessions interface {
	SessionPerson(r *http.Request) (store.Person, bool)
	SignOut(w http.ResponseWriter, r *http.Request) error
}

// Config is what the pages need.
type Config struct {
	Store     *store.Store
	Sessions  Sessions // *signin.Handler
	PublicURL string   // e.g. https://nomiso.example.com, no trailing slash
	// LLM runs extractions. Nil or llm.Disabled, alone or behind
	// llm.Capped: the paste box says extraction is not available, and
	// nothing is stored.
	LLM            llm.LLM
	ExtractTimeout time.Duration    // default DefaultExtractTimeout
	CaptureMode    string           // the MCP capture mode's name, shown on About; "" is "ask"
	Org            org.Org          // names the team in the pages' words; zero: "your team"
	Zone           *time.Location   // times are shown in it; default UTC
	Mailer         mail.Mailer      // sends invitations; nil: mail.Disabled
	Now            func() time.Time // the team page's window ends now; default time.Now
	Logf           func(format string, args ...any)
}

// Handler serves the pages.
type Handler struct {
	cfg Config
	mux *http.ServeMux
}

// New returns the pages' handler.
func New(cfg Config) *Handler {
	if cfg.ExtractTimeout <= 0 {
		cfg.ExtractTimeout = DefaultExtractTimeout
	}
	if cfg.Zone == nil {
		cfg.Zone = time.UTC
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	if cfg.Mailer == nil {
		cfg.Mailer = mail.Disabled{}
	}
	h := &Handler{cfg: cfg, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /about", h.about)
	h.mux.Handle("GET /{$}", h.page(h.me))
	h.mux.Handle("GET /paste", h.page(h.pasteForm))
	h.mux.Handle("POST /paste", h.post(pasteBodyLimit, h.paste))
	h.mux.Handle("POST /paste/share", h.post(shareBodyLimit, h.share))
	h.mux.Handle("POST /entries/{id}/withdraw", h.post(smallBodyLimit, h.withdraw))
	h.mux.Handle("POST /entries/{id}/correction", h.post(smallBodyLimit, h.correction))
	h.mux.Handle("POST /entries/{id}/share", h.post(smallBodyLimit, h.shareDraft))
	h.mux.Handle("POST /entries/share-all", h.post(smallBodyLimit, h.shareAll))
	h.mux.Handle("GET /threads", h.page(h.threads))
	h.mux.Handle("GET /threads/{id}", h.page(h.thread))
	h.mux.Handle("POST /links/{id}/confirm", h.post(smallBodyLimit, h.setLink(store.LinkConfirmed)))
	h.mux.Handle("POST /links/{id}/dismiss", h.post(smallBodyLimit, h.setLink(store.LinkDismissed)))
	h.mux.Handle("POST /signout", h.post(smallBodyLimit, h.signOut))
	h.mux.Handle("GET /insights", h.page(h.insights))
	h.mux.Handle("GET /team", h.page(h.team))
	h.mux.Handle("GET /me/export.json", h.page(h.exportJSON))
	h.mux.Handle("GET /me/export.md", h.page(h.exportMarkdown))
	h.mux.Handle("POST /entries/{id}/confirm", h.post(smallBodyLimit, h.confirmDecision))
	for _, action := range []string{"useful", "not-useful", "dismiss"} {
		h.mux.Handle("POST /insights/{id}/"+action, h.post(smallBodyLimit, h.insightAction(action)))
	}
	h.mux.Handle("GET /admin", h.page(adminOnly(h.admin)))
	h.mux.Handle("POST /admin/invite", h.post(smallBodyLimit, adminOnly(h.invite)))
	h.mux.Handle("POST /admin/people/{name}/{action}", h.post(smallBodyLimit, adminOnly(h.personAction)))
	return h
}

// ServeHTTP sets the security headers on every response and routes.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	h.mux.ServeHTTP(w, r)
}

// setSecurityHeaders matches the sign-in pages: no script, no framing, forms
// only to this server, nothing cached.
func setSecurityHeaders(w http.ResponseWriter) {
	hd := w.Header()
	hd.Set("Content-Security-Policy", "default-src 'none'; "+ui.CSP+"; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
}

// request is what a signed-in handler gets.
type request struct {
	*http.Request
	person store.Person
	csrf   string
	org    org.Org
	zone   *time.Location
}

type handlerFunc func(w http.ResponseWriter, r request)

// page serves a signed-in GET page; without a session it sends the browser
// to sign in.
func (h *Handler) page(fn handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := h.cfg.Sessions.SessionPerson(r)
		if !ok {
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		}
		fn(w, request{Request: r, person: p, csrf: csrfToken(r), org: h.cfg.Org, zone: h.cfg.Zone})
	})
}

// post serves a signed-in form POST after its three checks: same origin,
// signed in, and the session's CSRF token in the form. The body is cut at
// limit bytes.
func (h *Handler) post(limit int64, fn handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.sameOrigin(r) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		p, ok := h.cfg.Sessions.SessionPerson(r)
		if !ok {
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		if err := r.ParseForm(); err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				h.message(w, http.StatusRequestEntityTooLarge, "Too long", "That was more than this form takes. Nothing was stored.")
				return
			}
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		want := csrfToken(r)
		if want == "" || !hmac.Equal([]byte(r.PostForm.Get("csrf")), []byte(want)) {
			http.Error(w, "form expired or not from this site; reload the page and try again", http.StatusForbidden)
			return
		}
		fn(w, request{Request: r, person: p, csrf: want, org: h.cfg.Org, zone: h.cfg.Zone})
	})
}

// sameOrigin is the sign-in pages' rule (signin.SameOrigin). A request it
// lets through without Origin still needs the session cookie and the CSRF
// token.
func (h *Handler) sameOrigin(r *http.Request) bool {
	return signin.SameOrigin(r, h.cfg.PublicURL)
}

// csrfToken is HMAC-SHA256 of a fixed label, keyed by the web session token:
// it is the same for the whole session, needs no storage, cannot be made
// without the HttpOnly cookie, and is not the token's stored hash.
func csrfToken(r *http.Request) string {
	tok := signin.SessionToken(r)
	if tok == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(tok))
	mac.Write([]byte("nomiso web csrf v1"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// detached is for clean-up writes that must happen even when the request
// has ended or timed out.
func detached(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
}

// fail logs an unexpected error and shows a plain message.
func (h *Handler) fail(w http.ResponseWriter, what string, err error) {
	h.cfg.Logf("web: %s: %v", what, err)
	h.message(w, http.StatusInternalServerError, "Something went wrong", "Nōmiso could not "+what+" just now. Try again in a minute.")
}

// backTo is where a form returns after its POST: the team page when the
// form says back=team, otherwise def. Nothing else from the form becomes a
// URL.
func backTo(r request, def string) string {
	if r.PostForm.Get("back") == "team" {
		return "/team"
	}
	return def
}

// when shows a stored time in the team's zone.
func (h *Handler) when(stored string) string {
	t, err := time.Parse(store.TimeLayout, stored)
	if err != nil {
		return stored
	}
	return t.In(h.cfg.Zone).Format("2 Jan 2006 15:04")
}
