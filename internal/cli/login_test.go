package cli

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoginEndToEnd(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	cr := c.login()

	if got := c.stdout.String(); got != "Signed in to "+s.URL+" as ada <ada@example.com> (scope: offline_access read write).\n"+
		"The tokens are kept in "+c.store.Path+" (mode 0600).\n" {
		t.Fatalf("stdout %q", got)
	}
	if !strings.Contains(c.stderr.String(), s.URL+"/authorize?") {
		t.Fatalf("the authorize URL is not printed: %s", c.stderr.String())
	}
	if got := s.browserDone(); !slices.Equal(got, []int{http.StatusOK}) {
		t.Fatalf("callback answered %v", got)
	}
	if cr.Server != s.URL || cr.Resource != s.URL+"/mcp" || cr.TokenEndpoint != s.URL+"/token" ||
		!strings.HasPrefix(cr.ClientID, "nmc_") || cr.Scope != "offline_access read write" {
		t.Fatalf("stored %v", cr)
	}
	if !cr.Expiry.Equal(c.clock.now().Add(time.Hour)) {
		t.Fatalf("expiry %v", cr.Expiry)
	}
	// Ordinary OAuth tokens, for the MCP URL, which RequireBearer takes.
	g, err := s.auth.Verify(context.Background(), cr.AccessToken)
	if err != nil || g.Person.Name != "ada" || g.Kind != "oauth_access" || g.ClientID != cr.ClientID {
		t.Fatalf("grant %+v, %v", g, err)
	}
	fi, err := os.Stat(c.store.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file mode %v, %v", fi.Mode(), err)
	}
	// The registered redirect is the loopback listener on 127.0.0.1.
	reg := s.tokenForm(0).Get("redirect_uri")
	if u, err := url.Parse(reg); err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "/callback" {
		t.Fatalf("redirect_uri %q", reg)
	}

	c.stdout = syncBuf{}
	if code := c.run(nil, "whoami"); code != 0 || !strings.Contains(c.stdout.String(), "as ada <ada@example.com>") {
		t.Fatalf("whoami exit %d: %s %s", code, c.stdout.String(), c.stderr.String())
	}
	if s.grants("refresh_token") != 0 {
		t.Fatal("a fresh token was refreshed")
	}
}

// Without --server, login uses NOMISO_SERVER, then the last login's server.
func TestLoginServerDefaults(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	if code := c.run(nil, "login"); code != 1 || !strings.Contains(c.stderr.String(), "which server?") {
		t.Fatalf("login with no server: exit %d, %s", code, c.stderr.String())
	}
	c.getenv[EnvServer] = s.URL
	if code := c.run(nil, "login"); code != 0 {
		t.Fatalf("login from %s: exit %d, %s", EnvServer, code, c.stderr.String())
	}
	s.browserDone()
	first, _ := c.store.Load(context.Background())
	delete(c.getenv, EnvServer)
	if code := c.run(nil, "login"); code != 0 {
		t.Fatalf("login again: exit %d, %s", code, c.stderr.String())
	}
	s.browserDone()
	second, _ := c.store.Load(context.Background())
	if second.Server != s.URL || second.RefreshToken == first.RefreshToken {
		t.Fatalf("second login did not replace the first: %v", second)
	}
}

func TestRefreshWhenExpired(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	old := c.login()
	s.clock.advance(2 * time.Hour)
	c.clock.advance(2 * time.Hour)

	if code := c.run(nil, "whoami"); code != 0 {
		t.Fatalf("whoami exit %d: %s", code, c.stderr.String())
	}
	cr, _ := c.store.Load(context.Background())
	if s.grants("refresh_token") != 1 || s.n(&s.api401) != 0 {
		t.Fatalf("refreshes %d, 401s %d; want 1 refresh before the call", s.grants("refresh_token"), s.n(&s.api401))
	}
	if cr.RefreshToken == old.RefreshToken || cr.AccessToken == old.AccessToken || cr.ClientID != old.ClientID {
		t.Fatal("the rotated tokens were not stored")
	}
	if !cr.Expiry.Equal(c.clock.now().Add(time.Hour)) {
		t.Fatalf("expiry %v", cr.Expiry)
	}
}

// The server can refuse a token the CLI thinks is fresh (clock skew,
// revocation): a 401 refreshes once and retries once.
func TestRefreshOn401(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	c.login()
	s.clock.advance(2 * time.Hour) // expired on the server only

	if code := c.run(nil, "whoami"); code != 0 {
		t.Fatalf("whoami exit %d: %s", code, c.stderr.String())
	}
	if s.n(&s.api401) != 1 || s.grants("refresh_token") != 1 {
		t.Fatalf("401s %d, refreshes %d; want 1 and 1", s.n(&s.api401), s.grants("refresh_token"))
	}
}

// Disabling a person revokes their tokens (nomisod admin person disable):
// the refresh gets invalid_grant and the CLI says to log in again.
func TestInvalidGrant(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	c.login()
	if _, err := s.st.DisablePerson(context.Background(), "ada"); err != nil {
		t.Fatal(err)
	}
	s.clock.advance(2 * time.Hour)
	c.clock.advance(2 * time.Hour)

	if code := c.run(nil, "whoami"); code != 1 {
		t.Fatalf("whoami exit %d", code)
	}
	if got := c.stderr.String(); !strings.Contains(got, "run `nomiso login` again") || !strings.Contains(got, "invalid_grant") {
		t.Fatalf("stderr %q", got)
	}
	if _, err := c.store.Load(context.Background()); err != nil {
		t.Fatalf("credentials removed on invalid_grant: %v", err)
	}

	sess := &Session{Store: c.store, HTTP: http.DefaultClient, Now: c.clock.now}
	if _, err := sess.Token(context.Background()); !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("Token error %v, want ErrLoginRequired", err)
	}
}

// Two nomiso processes (the launchd flush and a command typed by hand)
// refresh at once: the lock and the re-read spend the refresh token once.
func TestParallelRefresh(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	c.login()
	a := &Session{Store: &FileStore{Path: c.store.Path}, HTTP: http.DefaultClient, Now: c.clock.now}
	b := &Session{Store: &FileStore{Path: c.store.Path}, HTTP: http.DefaultClient, Now: c.clock.now}
	for _, sess := range []*Session{a, b} {
		if _, err := sess.Credentials(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	s.clock.advance(2 * time.Hour)
	c.clock.advance(2 * time.Hour)

	var wg sync.WaitGroup
	toks := make([]string, 2)
	errs := make([]error, 2)
	for i, sess := range []*Session{a, b} {
		wg.Go(func() { toks[i], errs[i] = sess.Token(context.Background()) })
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("errors %v", errs)
	}
	if toks[0] != toks[1] || s.grants("refresh_token") != 1 {
		t.Fatalf("refreshes %d, same token %v; want one refresh shared", s.grants("refresh_token"), toks[0] == toks[1])
	}
	if _, err := s.auth.Verify(context.Background(), toks[0]); err != nil {
		t.Fatal(err)
	}
}

// A callback with another state is not this login's answer: it is refused
// and the login keeps waiting for the real one (RFC 8252 8.9).
func TestCallbackStateMismatch(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	open := s.opener(func(cb *url.URL) {
		bad := *cb
		q := bad.Query()
		q.Set("state", "not-the-state")
		bad.RawQuery = q.Encode()
		s.visit(&bad)
		if s.grants("authorization_code") != 0 {
			s.mu.Lock()
			s.browserErrs = append(s.browserErrs, errors.New("a code was exchanged after a wrong state"))
			s.mu.Unlock()
		}
		s.visit(cb)
	})
	if code := c.run(open, "login", "--server", s.URL); code != 0 {
		t.Fatalf("login exit %d: %s", code, c.stderr.String())
	}
	if got := s.browserDone(); !slices.Equal(got, []int{http.StatusBadRequest, http.StatusOK}) {
		t.Fatalf("callback answered %v, want 400 then 200", got)
	}
	if s.grants("authorization_code") != 1 {
		t.Fatalf("code exchanges %d", s.grants("authorization_code"))
	}
}

// A response with this login's state but another issuer, or none, is a
// mix-up (RFC 9207): refused, the code is not exchanged, nothing stored.
func TestCallbackIssuerMismatch(t *testing.T) {
	for name, set := range map[string]func(url.Values){
		"other issuer": func(q url.Values) { q.Set("iss", "https://evil.example") },
		"no issuer":    func(q url.Values) { q.Del("iss") },
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestServer(t)
			c := s.newCLI()
			open := s.opener(func(cb *url.URL) {
				q := cb.Query()
				set(q)
				cb.RawQuery = q.Encode()
				s.visit(cb)
			})
			if code := c.run(open, "login", "--server", s.URL); code != 1 {
				t.Fatalf("login exit %d", code)
			}
			if got := s.browserDone(); !slices.Equal(got, []int{http.StatusBadRequest}) {
				t.Fatalf("callback answered %v", got)
			}
			if !strings.Contains(c.stderr.String(), "names issuer") {
				t.Fatalf("stderr %q", c.stderr.String())
			}
			if s.grants("authorization_code") != 0 {
				t.Fatal("the code was exchanged")
			}
			if _, err := c.store.Load(context.Background()); !errors.Is(err, ErrNotSignedIn) {
				t.Fatalf("credentials stored: %v", err)
			}
		})
	}
}

// An error response with this login's state ends the login.
func TestCallbackError(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	open := s.opener(func(cb *url.URL) {
		cb.RawQuery = url.Values{"error": {"access_denied"}, "error_description": {"no\x1b[31m"},
			"state": {cb.Query().Get("state")}, "iss": {s.URL}}.Encode()
		s.visit(cb)
	})
	if code := c.run(open, "login", "--server", s.URL); code != 1 {
		t.Fatalf("login exit %d", code)
	}
	s.browserDone()
	got := c.stderr.String()
	if !strings.Contains(got, "access_denied: no[31m") || strings.Contains(got, "\x1b") {
		t.Fatalf("stderr %q", got)
	}
}

func TestLoginTimeout(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	env := c.env(func(string) error { return errors.New("no browser here") })
	env.LoginTimeout = 100 * time.Millisecond
	if code := Run(context.Background(), []string{"login", "--server", s.URL}, env); code != 1 {
		t.Fatalf("exit %d", code)
	}
	got := c.stderr.String()
	if !strings.Contains(got, "Could not open a browser") || !strings.Contains(got, "timed out") {
		t.Fatalf("stderr %q", got)
	}
	if _, err := c.store.Load(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("credentials stored: %v", err)
	}
}

// The metadata's issuer must be the URL asked for (RFC 8414 3.3).
func TestLoginIssuerMetadataMismatch(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	other := strings.Replace(s.URL, "127.0.0.1", "localhost", 1)
	if code := c.run(nil, "login", "--server", other); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(c.stderr.String(), "says its issuer is") || s.n(&s.registers) != 0 {
		t.Fatalf("stderr %q, registrations %d", c.stderr.String(), s.n(&s.registers))
	}
}

func TestCheckServerURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://nomiso.example.com":    "https://nomiso.example.com",
		"https://nomiso.example.com/":   "https://nomiso.example.com",
		" https://nomiso.example.com ":  "https://nomiso.example.com",
		"http://127.0.0.1:8080":         "http://127.0.0.1:8080",
		"http://localhost:8080":         "http://localhost:8080",
		"http://nomiso.example.com":     "",
		"https://nomiso.example.com/x":  "",
		"https://u@nomiso.example.com":  "",
		"https://nomiso.example.com?a":  "",
		"https://nomiso.example.com#f":  "",
		"nomiso.example.com":            "",
		"ftp://nomiso.example.com":      "",
		"https://nomiso.example.com:x":  "",
		"http://127.0.0.1.example.com/": "",
	} {
		got, err := checkServerURL(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("checkServerURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestLogout(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	c.login()
	c.stdout = syncBuf{}
	if code := c.run(nil, "logout"); code != 0 || !strings.Contains(c.stdout.String(), "removed the tokens for "+s.URL) ||
		!strings.Contains(c.stdout.String(), "no way to revoke") {
		t.Fatalf("logout exit %d: %s", code, c.stdout.String())
	}
	if _, err := c.store.Load(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("still stored: %v", err)
	}
	c.stdout = syncBuf{}
	if code := c.run(nil, "logout"); code != 0 || !strings.Contains(c.stdout.String(), "Not signed in") {
		t.Fatalf("second logout exit %d: %s", code, c.stdout.String())
	}
	if code := c.run(nil, "whoami"); code != 1 || !strings.Contains(c.stderr.String(), "not signed in") {
		t.Fatalf("whoami after logout exit %d: %s", code, c.stderr.String())
	}
}

// No token, code or PKCE verifier reaches the CLI's output or the server's
// log, across login, a refresh, a 401 retry, whoami and logout.
func TestNoSecretsInOutputOrLogs(t *testing.T) {
	s := newTestServer(t)
	c := s.newCLI()
	c.login()
	s.clock.advance(2 * time.Hour)
	c.clock.advance(2 * time.Hour)
	c.run(nil, "whoami")
	s.clock.advance(2 * time.Hour) // 401, then refresh
	c.run(nil, "whoami")
	c.run(nil, "logout")

	secrets := s.issuedSecrets()
	if len(secrets) < 8 {
		t.Fatalf("only %d secrets seen: %v", len(secrets), secrets)
	}
	out := c.stdout.String() + c.stderr.String() + s.logs.String()
	for name, v := range secrets {
		if strings.Contains(out, v) {
			t.Errorf("output or log contains the %s", name)
		}
	}
}

func TestUsage(t *testing.T) {
	var out, errOut syncBuf
	env := Env{Stdout: &out, Stderr: &errOut, Creds: &FileStore{Path: t.TempDir() + "/c.json"}}
	if code := Run(context.Background(), nil, env); code != 2 {
		t.Fatalf("no args: %d", code)
	}
	if code := Run(context.Background(), []string{"nope"}, env); code != 2 {
		t.Fatalf("unknown: %d", code)
	}
	if code := Run(context.Background(), []string{"whoami", "--server", "x"}, env); code != 2 {
		t.Fatalf("whoami --server: %d", code)
	}
	if code := Run(context.Background(), []string{"version"}, env); code != 0 || !strings.HasPrefix(out.String(), "nomiso ") {
		t.Fatalf("version: %d %q", code, out.String())
	}
}
