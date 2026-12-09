// Package signin implements sign-in by email (PRD 9.1): one email carries a
// link and a 6-digit code, and either completes the sign-in.
//
// The tab that asks for the email (the "first tab") gets a random browser
// token in a cookie. Typing the code there completes the sign-in. Opening the
// link in the same browser completes it too. Opening the link in another
// browser (say, the phone's mail app) only confirms it: the first tab notices
// by polling and continues by itself, so an OAuth redirect always happens in
// the browser that started it.
//
// Link, code and browser token are stored only as sha256 hashes and are
// never logged.
package signin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/store"
)

const (
	// TTL is how long a link and code stay valid (PRD 9.1).
	TTL = 10 * time.Minute
	// MaxEmailsPerHour is the per-address limit (PRD 9.1).
	MaxEmailsPerHour = 5
	// SessionTTL is how long a web session lasts (PRD 9.1 records the choice).
	SessionTTL = 30 * 24 * time.Hour
	// MaxSigninsPerHour caps all sign-ins, decoys included, server-wide, so
	// the unauthenticated form cannot grow the database without bound. Over
	// it, every address gets the same "try later" answer.
	MaxSigninsPerHour = 500

	browserCookie = "nomiso_signin"
	// SessionCookie holds the web session token.
	SessionCookie = "nomiso_session"
)

// Request is what the OAuth layer hands over when a connector or the CLI
// needs a person signed in. Web sign-ins have none.
type Request struct {
	// Raw is stored with the sign-in and passed back to Complete. It is
	// untrusted: Complete validates it again.
	Raw string
	// ClientName is shown on the pages ("Claude wants to connect").
	ClientName string
}

// Handler serves the sign-in pages under /signin.
type Handler struct {
	Store     *store.Store
	Mailer    mail.Mailer
	PublicURL string // e.g. https://nomiso.example.com, no trailing slash

	// Describe validates a stored OAuth request and returns the client name
	// to show. Nil means only web sign-in is possible.
	Describe func(raw string) (clientName string, err error)
	// Complete finishes a sign-in in the first tab: for an OAuth request it
	// issues the code and redirects; with raw == "" it is a web sign-in.
	// Nil means WebSession.
	Complete func(w http.ResponseWriter, r *http.Request, p store.Person, raw string)

	Now    func() time.Time
	Logf   func(format string, args ...any)
	mailWG sync.WaitGroup
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handler) logf(format string, args ...any) {
	if h.Logf != nil {
		h.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// Wait blocks until every queued sign-in email has been handed to the
// mailer. For tests and graceful shutdown.
func (h *Handler) Wait() { h.mailWG.Wait() }

// ServeHTTP routes /signin, /signin/code, /signin/status, /signin/continue
// and /signin/link.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	if r.Method == http.MethodPost && !h.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/signin":
		switch r.Method {
		case http.MethodGet:
			h.renderEmailForm(w, Request{}, "")
		case http.MethodPost:
			h.start(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case "/signin/code":
		h.only(w, r, http.MethodPost, h.code)
	case "/signin/status":
		h.only(w, r, http.MethodGet, h.status)
	case "/signin/continue":
		h.only(w, r, http.MethodPost, h.cont)
	case "/signin/link":
		switch r.Method {
		case http.MethodGet:
			h.linkPage(w, r)
		case http.MethodPost:
			h.linkConfirm(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) only(w http.ResponseWriter, r *http.Request, method string, fn http.HandlerFunc) {
	if r.Method != method {
		methodNotAllowed(w, method)
		return
	}
	fn(w, r)
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

// sameOrigin refuses form posts from other sites. Browsers send Origin on
// POST; a missing Origin (non-browser client) is allowed, and SameSite=Lax
// keeps cookies off cross-site posts anyway.
func (h *Handler) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	return o == h.origin()
}

func (h *Handler) origin() string {
	u, err := url.Parse(h.PublicURL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Begin shows the email form for an OAuth request. The OAuth authorize
// endpoint calls it once it has validated the request.
func (h *Handler) Begin(w http.ResponseWriter, req Request) {
	setSecurityHeaders(w)
	h.renderEmailForm(w, req, "")
}

// start handles the email form: it always answers with the same "check your
// email" page, and sends mail only to an enabled, registered address under
// the hourly limit.
func (h *Handler) start(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	raw := r.PostForm.Get("oauth_request")
	req := Request{Raw: raw}
	if raw != "" {
		if h.Describe == nil {
			http.Error(w, "sign-in request not accepted", http.StatusBadRequest)
			return
		}
		name, err := h.Describe(raw)
		if err != nil {
			http.Error(w, "sign-in request not accepted", http.StatusBadRequest)
			return
		}
		req.ClientName = name
	}
	email, err := store.NormalizeEmail(r.PostForm.Get("email"))
	if err != nil {
		h.renderEmailForm(w, req, "That doesn't look like an email address.")
		return
	}
	total, err := h.Store.CountAllSigninsSince(r.Context(), h.now().Add(-time.Hour))
	if err != nil {
		h.fail(w, err)
		return
	}
	if total >= MaxSigninsPerHour {
		h.logf("signin: server-wide limit of %d sign-ins an hour reached", MaxSigninsPerHour)
		w.Header().Set("Retry-After", "600")
		render(w, http.StatusTooManyRequests, "message", struct{ Title, Msg string }{"Try again later", "Too many sign-in requests right now. Try again in a few minutes."})
		return
	}

	// Keep this browser's token if it has one, so its newest sign-in is the
	// one a typed code is checked against.
	browserToken := randomToken()
	if c, err := r.Cookie(browserCookie); err == nil && len(c.Value) == len(browserToken) {
		browserToken = c.Value
	}
	http.SetCookie(w, &http.Cookie{
		Name: browserCookie, Value: browserToken, Path: "/signin",
		MaxAge: int((TTL + 5*time.Minute).Seconds()), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})

	if err := h.maybeSend(r.Context(), email, hash(browserToken), raw); err != nil {
		h.logf("signin: %v", err)
	}
	h.renderWait(w, req, "")
}

// maybeSend always records a sign-in for this browser, so that the status
// poll, wrong codes and expiry look the same whoever the address belongs
// to. It emails only an enabled, registered address under its hourly
// limit; otherwise the row is a decoy whose code and link can never match.
func (h *Handler) maybeSend(ctx context.Context, email, browserHash, raw string) error {
	p, err := h.Store.PersonByEmail(ctx, email)
	send := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if send {
		n, err := h.Store.CountSigninsSince(ctx, p.Email, h.now().Add(-time.Hour))
		if err != nil {
			return err
		}
		if n >= MaxEmailsPerHour {
			h.logf("signin: hourly email limit reached for person %d", p.ID)
			send = false
		}
	}
	linkToken, code := randomToken(), randomCode()
	codeHash := hash(code)
	if !send {
		codeHash = hash(randomToken()) // no 6-digit code can match it
	}
	id, err := h.Store.CreateSignin(ctx, store.NewSignin{
		Email: email, LinkHash: hash(linkToken), CodeHash: codeHash, BrowserHash: browserHash,
		OAuthRequest: raw, Decoy: !send, TTL: TTL,
	})
	if err != nil || !send {
		return err
	}
	msg := mail.Message{
		To:      p.Email,
		Subject: "Your Nōmiso sign-in",
		Text:    emailText(code, h.PublicURL+"/signin/link?t="+linkToken),
		// Unique per sign-in even across a fresh or restored database.
		IdempotencyKey: "signin-" + hash(linkToken)[:32],
	}
	// Send after answering, so a known address takes no longer to answer
	// than an unknown one.
	h.mailWG.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := h.Mailer.Send(ctx, msg); err != nil {
			h.logf("signin: sending sign-in %d failed: %v", id, err)
		}
	})
	return nil
}

func emailText(code, link string) string {
	return "Your Nōmiso sign-in code is:\n\n    " + code + "\n\n" +
		"Type it into the Nōmiso tab that is waiting for it, or open this link:\n\n    " + link + "\n\n" +
		"The code and the link work once and expire in 10 minutes.\n" +
		"If you did not just ask to sign in, ignore this email.\n"
}

// code handles a typed code in the first tab.
func (h *Handler) code(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	code := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, r.PostForm.Get("code"))
	bh := h.browserHash(r)
	si, out, err := h.Store.TryCode(r.Context(), bh, hash(code))
	if err != nil {
		h.fail(w, err)
		return
	}
	switch out {
	case store.SigninComplete:
		h.finish(w, r, si)
	case store.SigninWrongCode:
		left := store.MaxCodeAttempts - si.Attempts
		h.renderWait(w, h.requestFor(si), fmt.Sprintf("That code is not right. %d tries left.", left))
	default:
		h.renderEnded(w, out)
	}
}

// status answers the first tab's poll.
func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	state, err := h.Store.SigninState(r.Context(), h.browserHash(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `{"state":%q}`, state)
}

// cont finishes in the first tab after the link was confirmed elsewhere.
func (h *Handler) cont(w http.ResponseWriter, r *http.Request) {
	si, out, err := h.Store.ContinueConfirmed(r.Context(), h.browserHash(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	switch out {
	case store.SigninComplete:
		h.finish(w, r, si)
	case store.SigninNone:
		h.renderWait(w, Request{}, "Not confirmed yet. Type the code, or open the link from the email.")
	default:
		h.renderEnded(w, out)
	}
}

// linkPage shows a confirmation button for the emailed link. A GET never
// changes anything, so mail scanners that fetch links cannot confirm a
// sign-in.
func (h *Handler) linkPage(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("t")
	si, err := h.Store.PeekLink(r.Context(), hash(t))
	if errors.Is(err, store.ErrNotFound) || t == "" {
		h.renderEnded(w, store.SigninNone)
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	if si.State != "pending" && si.State != "confirmed" {
		h.renderEnded(w, map[string]store.SigninOutcome{"used": store.SigninUsed, "dead": store.SigninDead}[si.State])
		return
	}
	h.renderConfirm(w, h.requestFor(si), t, si.Created)
}

// linkConfirm acts on the confirmation button.
func (h *Handler) linkConfirm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	si, out, err := h.Store.UseLink(r.Context(), hash(r.PostForm.Get("t")), h.browserHash(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	switch out {
	case store.SigninComplete:
		h.finish(w, r, si)
	case store.SigninConfirmed:
		h.renderMessage(w, "Confirmed", "Go back to the tab where you started signing in. It continues by itself.")
	default:
		h.renderEnded(w, out)
	}
}

// finish completes a sign-in in the first tab.
func (h *Handler) finish(w http.ResponseWriter, r *http.Request, si store.Signin) {
	http.SetCookie(w, &http.Cookie{Name: browserCookie, Value: "", Path: "/signin", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	p, err := h.Store.PersonByEmail(r.Context(), si.Email)
	if err != nil {
		// Disabled since the email was sent.
		h.renderEnded(w, store.SigninDead)
		return
	}
	if h.Complete != nil {
		h.Complete(w, r, p, si.OAuthRequest)
		return
	}
	if si.OAuthRequest != "" {
		http.Error(w, "sign-in request not accepted", http.StatusBadRequest)
		return
	}
	h.WebSession(w, r, p)
}

// WebSession creates a web session for p, sets its cookie and goes to "/".
func (h *Handler) WebSession(w http.ResponseWriter, r *http.Request, p store.Person) {
	token := randomToken()
	if _, err := h.Store.CreateCredential(r.Context(), store.NewCredential{
		PersonID: p.ID, Kind: "web_session", TokenHash: hash(token), Scope: "read write", TTL: SessionTTL,
	}); err != nil {
		h.fail(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/", MaxAge: int(SessionTTL.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// SessionPerson returns the person signed in to this browser's web session.
func (h *Handler) SessionPerson(r *http.Request) (store.Person, bool) {
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return store.Person{}, false
	}
	cred, err := h.Store.LookupCredential(r.Context(), "web_session", hash(c.Value))
	if err != nil {
		return store.Person{}, false
	}
	return cred.Person, true
}

func (h *Handler) requestFor(si store.Signin) Request {
	if si.OAuthRequest == "" || h.Describe == nil {
		return Request{Raw: si.OAuthRequest}
	}
	name, err := h.Describe(si.OAuthRequest)
	if err != nil {
		return Request{Raw: si.OAuthRequest}
	}
	return Request{Raw: si.OAuthRequest, ClientName: name}
}

func (h *Handler) browserHash(r *http.Request) string {
	c, err := r.Cookie(browserCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	return hash(c.Value)
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	h.logf("signin: %v", err)
	http.Error(w, "something went wrong; try again", http.StatusInternalServerError)
}

// hash is the stored form of a link, code or browser token.
func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// randomToken returns 256 random bits, URL-safe.
func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// randomCode returns a uniform 6-digit code.
func randomCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return fmt.Sprintf("%06d", n.Int64())
}
