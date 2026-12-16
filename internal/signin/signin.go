// Package signin implements sign-in by email (PRD 9.1): one email carries a
// link and a 6-digit code, and either completes the sign-in.
//
// The tab that asks for the email gets a random browser token in a cookie.
// Typing the code there completes the sign-in, and so does opening the link
// in the same browser. The link refuses to work in any other browser (Tushar,
// 9 Dec 2026): otherwise someone who knows a founder's address could start a
// sign-in and have the founder confirm it from the email. On another device,
// the person types the code instead. So an OAuth redirect always happens in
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
	"strconv"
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
	// Complete finishes an OAuth sign-in in the first tab: it validates raw
	// again, issues the code and redirects. It is never called for a web
	// sign-in (raw == ""), which always ends in WebSession. Nil means OAuth
	// sign-ins cannot complete.
	Complete func(w http.ResponseWriter, r *http.Request, p store.Person, raw string)
	// FormAction lists extra CSP form-action sources: the OAuth callbacks a
	// typed code may redirect to (oauth.RedirectSources).
	FormAction string
	// AllowIP counts one sign-in form post (an email or a typed code) from
	// the request's client address and says whether it is within the per-IP
	// limit, and if not, how long until it is (oauth.Server.AllowSignin).
	// Nil: no per-IP limit.
	AllowIP func(*http.Request) (bool, time.Duration)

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

// ServeHTTP routes /signin, /signin/code and /signin/link.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.setSecurityHeaders(w)
	if r.Method == http.MethodPost && !h.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost && h.AllowIP != nil {
		if ok, retry := h.AllowIP(r); !ok {
			h.logf("signin: per-address limit reached")
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
			render(w, http.StatusTooManyRequests, "message", struct{ Title, Msg string }{"Try again later",
				"Too many sign-in attempts from your network. Try again later."})
			return
		}
	}
	switch r.URL.Path {
	case "/signin":
		switch r.Method {
		case http.MethodGet:
			h.emailPage(w, r)
		case http.MethodPost:
			h.start(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case "/signin/code":
		h.only(w, r, http.MethodPost, h.code)
	case "/signin/link":
		h.only(w, r, http.MethodGet, h.link)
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

// sameOrigin refuses form posts from other sites (SameOrigin).
func (h *Handler) sameOrigin(r *http.Request) bool {
	return SameOrigin(r, h.PublicURL)
}

// SameOrigin reports whether a POST may proceed: it came from a page on
// publicURL, or from a client that is not a browser.
//
// The pages send Referrer-Policy: no-referrer, and with that policy browsers
// send "Origin: null" on a form POST, even to the same origin (Fetch,
// "serializing a request origin"; found on the first deploy, 10 Dec 2026).
// So the browser's own Sec-Fetch-Site header decides first: a page cannot
// set it. Only without it does Origin decide, and a missing Origin (a client
// that is not a browser) is allowed; SameSite=Lax cookies and the CSRF token
// still guard those.
func SameOrigin(r *http.Request, publicURL string) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
		return true
	case "same-site", "cross-site", "none":
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(publicURL)
	return err == nil && o == u.Scheme+"://"+u.Host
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
	h.setSecurityHeaders(w)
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

// maybeSend always records a sign-in for this browser, so that wrong codes,
// expiry and the daily cap look the same whoever the address belongs to. It emails only an enabled, registered address under its hourly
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
	if send {
		wrong, err := h.Store.WrongCodesSince(ctx, p.Email, h.now().Add(-24*time.Hour))
		if err != nil {
			return err
		}
		if wrong >= store.MaxWrongCodesPerDay {
			h.logf("signin: daily wrong-code limit reached for person %d", p.ID)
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
		"Type it into the Nōmiso tab that is waiting for it, or open this link\n" +
		"in the same browser:\n\n    " + link + "\n\n" +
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

// link handles the emailed link. In the browser that asked it completes
// the sign-in; anywhere else it changes nothing and says to type the code.
// Mail scanners that fetch links have no browser cookie, so they cannot use
// it either.
func (h *Handler) link(w http.ResponseWriter, r *http.Request) {
	si, out, err := h.Store.UseLink(r.Context(), hash(r.URL.Query().Get("t")), h.browserHash(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	switch out {
	case store.SigninComplete:
		h.finish(w, r, si)
	case store.SigninOtherBrowser:
		h.renderMessage(w, "Use the code on this device",
			"This link only works in the browser where you asked to sign in. Here, go back to the Nōmiso tab and type the 6-digit code from the email.")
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
	// The first sign-in uses up an invitation; after it expires, none
	// works. Said only now that the code or link has shown they own the
	// address, so the form never tells who is invited.
	if err := h.Store.AcceptInvite(r.Context(), p.ID); errors.Is(err, store.ErrInviteExpired) {
		render(w, http.StatusForbidden, "message", struct{ Title, Msg string }{"Invitation expired",
			"Your invitation to Nōmiso has expired, so you cannot sign in yet. Ask an admin of your team to invite you again."})
		return
	} else if err != nil {
		h.fail(w, err)
		return
	}
	if si.OAuthRequest == "" {
		h.WebSession(w, r, p)
		return
	}
	if h.Complete == nil {
		http.Error(w, "sign-in request not accepted", http.StatusBadRequest)
		return
	}
	h.Complete(w, r, p, si.OAuthRequest)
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

// SessionToken returns this browser's web session token from its cookie, or
// "". The web pages derive their CSRF token from it (internal/web); it is
// never shown or logged.
func SessionToken(r *http.Request) string {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// SignOut revokes this browser's web session, if it has one, and expires its
// cookie. Callers check that the request is a same-origin POST first.
func (h *Handler) SignOut(w http.ResponseWriter, r *http.Request) error {
	if t := SessionToken(r); t != "" {
		if err := h.Store.RevokeCredential(r.Context(), hash(t)); err != nil {
			return err
		}
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	return nil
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
