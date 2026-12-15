package cli

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultLoginTimeout is how long `nomiso login` waits for the browser. The
// emailed code and link last 10 minutes (PRD 9.1); this leaves time to start.
const DefaultLoginTimeout = 15 * time.Minute

// loginFlow is `nomiso login`: the authorization code flow with PKCE, the
// browser doing the email sign-in, and a loopback redirect back to the CLI.
type loginFlow struct {
	hc      *http.Client
	open    func(url string) error
	now     func() time.Time
	timeout time.Duration
	stderr  io.Writer
}

// run signs in to server and returns the new credentials, not yet saved.
func (f loginFlow) run(ctx context.Context, server string) (Credentials, error) {
	server, err := checkServerURL(server)
	if err != nil {
		return Credentials{}, err
	}
	meta, err := discover(ctx, f.hc, server)
	if err != nil {
		return Credentials{}, err
	}

	// RFC 8252 7.3 and 8.3: the loopback IP literal, a port picked now, the
	// loopback interface only.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Credentials{}, fmt.Errorf("opening a local port for the sign-in: %w", err)
	}
	defer ln.Close()
	redirect := "http://" + ln.Addr().String() + "/callback"

	// Each login registers a fresh public client (PRD 9 records why).
	clientID, err := register(ctx, f.hc, meta.RegistrationEndpoint, redirect)
	if err != nil {
		return Credentials{}, err
	}

	verifier, state := randomString(), randomString()
	resource := server + "/mcp" // the one audience nomisod issues tokens for (PRD 9.2)
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"state":                 {state},
		"code_challenge":        {challenge(verifier)},
		"code_challenge_method": {"S256"},
		"scope":                 {loginScope},
		"resource":              {resource},
	}
	sep := "?"
	if strings.Contains(meta.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	authURL := meta.AuthorizationEndpoint + sep + q.Encode()

	cb := &callback{state: state, issuer: meta.Issuer, requireIss: meta.IssParameter, results: make(chan callbackResult, 1)}
	srv := &http.Server{Handler: cb, ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = srv.Serve(ln) }()
	// Closed as soon as the response is in (RFC 8252 8.3), or on the way out.
	stop := sync.OnceFunc(func() {
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	})
	defer stop()

	// The URL carries state and the PKCE challenge, never the verifier.
	fmt.Fprintf(f.stderr, "Opening a browser to sign in to %s.\nIf it does not open, go to:\n\n    %s\n\n", server, authURL)
	if err := f.open(authURL); err != nil {
		fmt.Fprintln(f.stderr, "Could not open a browser; open the address above yourself.")
	}
	fmt.Fprintln(f.stderr, "Waiting for you to finish signing in (Ctrl-C to stop)...")

	timer := time.NewTimer(f.timeout)
	defer timer.Stop()
	var code string
	select {
	case <-ctx.Done():
		return Credentials{}, ctx.Err()
	case <-timer.C:
		return Credentials{}, errors.New("timed out waiting for the sign-in to finish; run nomiso login again")
	case res := <-cb.results:
		if res.err != nil {
			return Credentials{}, res.err
		}
		code = res.code
	}
	stop()

	t, err := postToken(ctx, f.hc, meta.TokenEndpoint, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirect},
		"client_id":     {clientID},
		"code_verifier": {verifier},
		"resource":      {resource},
	})
	if err != nil {
		return Credentials{}, fmt.Errorf("exchanging the sign-in code: %w", err)
	}
	if t.RefreshToken == "" {
		return Credentials{}, errors.New("the server issued no refresh token")
	}
	c := Credentials{Server: server, Resource: resource, TokenEndpoint: meta.TokenEndpoint, ClientID: clientID}
	return t.apply(c, f.now()), nil
}

type callbackResult struct {
	code string
	err  error
}

// callback receives the authorization response on the loopback listener.
//
// A response whose state is not this login's is refused and ignored: it was
// not sent for this request (RFC 8252 8.9), and ignoring it means a stray
// request cannot end the login. A response with this login's state is the
// answer, whatever it says: iss must then be the issuer (RFC 9207), and an
// error ends the login.
type callback struct {
	state, issuer string
	requireIss    bool
	results       chan callbackResult // buffered: one send, never blocks

	mu   sync.Mutex
	done bool
}

func (c *callback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/callback" || r.Method != http.MethodGet {
		http.NotFound(w, r) // the browser also asks for /favicon.ico
		return
	}
	q := r.URL.Query()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		callbackPage(w, http.StatusBadRequest, "This sign-in has already finished. Go back to the terminal.")
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(c.state)) != 1 {
		callbackPage(w, http.StatusBadRequest, "This response does not belong to the nomiso login that is waiting. Nothing was changed.")
		return
	}
	c.done = true
	var res callbackResult
	switch iss := q.Get("iss"); {
	case (c.requireIss || q.Has("iss")) && iss != c.issuer:
		res.err = fmt.Errorf("the sign-in response names issuer %q, not %s; refused", clean(iss), c.issuer)
	case q.Get("error") != "":
		res.err = fmt.Errorf("the server refused the sign-in: %s", (&oauthError{Code: clean(q.Get("error")), Desc: clean(q.Get("error_description"))}).Error())
	case q.Get("code") == "":
		res.err = errors.New("the sign-in response has no code")
	default:
		res.code = q.Get("code")
	}
	if res.err != nil {
		callbackPage(w, http.StatusBadRequest, "The sign-in did not complete. The terminal says why.")
	} else {
		callbackPage(w, http.StatusOK, "Signed in. You can close this tab and go back to the terminal.")
	}
	c.results <- res
}

var callbackTmpl = template.Must(template.New("cb").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Nōmiso CLI</title>
<style>
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f3ecdf;color:#13253d;font:16px/1.6 ui-sans-serif,system-ui,-apple-system,sans-serif}
main{max-width:26rem;margin:1rem;padding:1.5rem 2rem;background:#fffaf0;border:2px solid #13253d;border-radius:22px;box-shadow:5px 6px 0 #13253d}
h1{margin:0 0 .5rem;font-size:1.8rem;font-weight:800;letter-spacing:-.02em}p{margin:0}
@media screen and (prefers-color-scheme:dark){:root{color-scheme:dark}body{background:#08121f;color:#fffaf0}main{background:#162840;border-color:#6a84ad;box-shadow:5px 6px 0 #050b15}}
</style></head>
<body><main><h1>Nōmiso</h1><p>{{.}}</p></main></body></html>`))

// callbackPage answers the browser. The page loads nothing, and the URL it
// was reached by holds the code, so no referrer and no caching.
func callbackPage(w http.ResponseWriter, status int, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = callbackTmpl.Execute(w, msg)
}
