package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/api"
	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/server"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
)

// The tests run the real nomisod pieces (store, email sign-in with the fake
// mailer, OAuth server, /api/me behind RequireBearer) on httptest, and drive
// the CLI against them with a fake browser that does what a person would.

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }

func (s *syncBuf) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type testServer struct {
	t       *testing.T
	URL     string
	st      *store.Store
	mailer  *mail.Fake
	signins *signin.Handler
	auth    *oauth.Server
	clock   *clock
	logs    syncBuf

	mu          sync.Mutex
	tokenForms  []url.Values // every /token request
	tokenBodies []string     // every /token response
	registers   int
	api401      int
	browserErrs []error
	cbStatus    []int // what the loopback callback answered the browser
	browsers    sync.WaitGroup
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	s := &testServer{t: t, mailer: &mail.Fake{}, clock: &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}}
	// oauth.New needs the URL, which exists only once the server listens.
	var root atomic.Pointer[http.Handler]
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*root.Load()).ServeHTTP(w, r) }))
	t.Cleanup(ts.Close)
	s.URL = ts.URL

	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), store.WithClock(s.clock.now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s.st = st
	if _, err := st.AddPerson(context.Background(), "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	logf := func(f string, a ...any) { fmt.Fprintf(&s.logs, f+"\n", a...) }
	s.signins = &signin.Handler{Store: st, Mailer: s.mailer, PublicURL: ts.URL, Now: s.clock.now, Logf: logf, FormAction: oauth.RedirectSources}
	s.auth, err = oauth.New(oauth.Config{Store: st, PublicURL: ts.URL, SignIn: s.signins, Now: s.clock.now, Logf: logf})
	if err != nil {
		t.Fatal(err)
	}
	s.signins.Describe, s.signins.Complete = s.auth.Describe, s.auth.Complete
	h := s.record(server.New(server.Config{Signin: s.signins, OAuth: s.auth, API: s.auth.RequireBearer(api.New(api.Config{Store: st, Logf: logf}))}))
	root.Store(&h)
	return s
}

// record notes /token traffic and /api 401s, for the assertions.
func (s *testServer) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			body, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(body))
			r.Body = io.NopCloser(bytes.NewReader(body))
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			s.mu.Lock()
			s.tokenForms = append(s.tokenForms, form)
			s.tokenBodies = append(s.tokenBodies, rec.Body.String())
			s.mu.Unlock()
			for k, v := range rec.Header() {
				w.Header()[k] = v
			}
			w.WriteHeader(rec.Code)
			w.Write(rec.Body.Bytes())
		case r.URL.Path == "/register":
			s.mu.Lock()
			s.registers++
			s.mu.Unlock()
			next.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/api/"):
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			if rec.Code == http.StatusUnauthorized {
				s.mu.Lock()
				s.api401++
				s.mu.Unlock()
			}
			for k, v := range rec.Header() {
				w.Header()[k] = v
			}
			w.WriteHeader(rec.Code)
			w.Write(rec.Body.Bytes())
		default:
			next.ServeHTTP(w, r)
		}
	})
}

// n reads one of the counters above.
func (s *testServer) n(p *int) int { s.mu.Lock(); defer s.mu.Unlock(); return *p }

// tokenForm returns the i-th /token request.
func (s *testServer) tokenForm(i int) url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokenForms[i]
}

// grants counts /token requests by grant type.
func (s *testServer) grants(grant string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, f := range s.tokenForms {
		if f.Get("grant_type") == grant {
			n++
		}
	}
	return n
}

var (
	hiddenRE = regexp.MustCompile(`name="oauth_request" value="([^"]*)"`)
	codeRE   = regexp.MustCompile(`\b(\d{6})\b`)
)

// signInInBrowser is the person at the browser: it opens the authorize URL,
// checks the page names the CLI, enters their email, reads the code from
// the email and types it in. It returns the callback URL the server
// redirects to, without visiting it.
func (s *testServer) signInInBrowser(authURL string) (*url.URL, error) {
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// The sign-in cookie is Secure and this is plain HTTP, so cookies are
	// kept by hand, as a browser on localhost would.
	cookies := map[string]string{}
	do := func(method, target string, form url.Values) (*http.Response, string, error) {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequest(method, target, body)
		if err != nil {
			return nil, "", err
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", s.URL)
		}
		for k, v := range cookies {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		for _, c := range resp.Cookies() {
			cookies[c.Name] = c.Value
		}
		return resp, string(b), nil
	}

	if !strings.HasPrefix(authURL, s.URL+"/authorize?") {
		return nil, fmt.Errorf("authorize URL %q is not on the server", authURL)
	}
	resp, page, err := do("GET", authURL, nil)
	if err != nil {
		return nil, err
	}
	m := hiddenRE.FindStringSubmatch(page)
	if resp.StatusCode != http.StatusOK || m == nil {
		return nil, fmt.Errorf("authorize: %d %s", resp.StatusCode, page)
	}
	if !strings.Contains(page, "Nōmiso CLI (returning to an app on this computer)") {
		return nil, fmt.Errorf("sign-in page does not name the CLI: %s", page)
	}
	if resp, page, err = do("POST", s.URL+"/signin", url.Values{"email": {"ada@example.com"}, "oauth_request": {html.UnescapeString(m[1])}}); err != nil {
		return nil, err
	} else if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("email form: %d %s", resp.StatusCode, page)
	}
	s.signins.Wait()
	msg, ok := s.mailer.Last()
	code := codeRE.FindStringSubmatch(msg.Text)
	if !ok || code == nil {
		return nil, errors.New("no sign-in email with a code")
	}
	if resp, page, err = do("POST", s.URL+"/signin/code", url.Values{"code": {code[1]}}); err != nil {
		return nil, err
	} else if resp.StatusCode != http.StatusSeeOther {
		return nil, fmt.Errorf("code form: %d %s", resp.StatusCode, page)
	}
	return url.Parse(resp.Header.Get("Location"))
}

// visit has the browser go to a callback URL and records the answer.
func (s *testServer) visit(u *url.URL) {
	resp, err := http.Get(u.String())
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.browserErrs = append(s.browserErrs, err)
		return
	}
	resp.Body.Close()
	s.cbStatus = append(s.cbStatus, resp.StatusCode)
}

// opener is Env.OpenBrowser: like open(1) it returns at once, and the
// browser carries on in the background. then decides which callback URLs
// it visits.
func (s *testServer) opener(then func(cb *url.URL)) func(string) error {
	return func(authURL string) error {
		s.browsers.Go(func() {
			cb, err := s.signInInBrowser(authURL)
			if err != nil {
				s.mu.Lock()
				s.browserErrs = append(s.browserErrs, err)
				s.mu.Unlock()
				return
			}
			then(cb)
		})
		return nil
	}
}

// browserDone waits for the browser and fails the test on its errors.
func (s *testServer) browserDone() []int {
	s.t.Helper()
	s.browsers.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, err := range s.browserErrs {
		s.t.Error("browser:", err)
	}
	return append([]int(nil), s.cbStatus...)
}

// cli is one person's nomiso on their laptop.
type cliEnv struct {
	s      *testServer
	store  *FileStore
	clock  *clock
	stdout syncBuf
	stderr syncBuf
	getenv map[string]string
}

func (s *testServer) newCLI() *cliEnv {
	return &cliEnv{s: s, store: &FileStore{Path: filepath.Join(s.t.TempDir(), "nomiso", "credentials.json")},
		clock: &clock{t: s.clock.now()}, getenv: map[string]string{}}
}

func (c *cliEnv) env(open func(string) error) Env {
	if open == nil {
		open = c.s.opener(c.s.visit)
	}
	return Env{
		Stdout: &c.stdout, Stderr: &c.stderr, HTTP: &http.Client{Timeout: 10 * time.Second},
		Creds: c.store, OpenBrowser: open, Now: c.clock.now, LoginTimeout: 30 * time.Second,
		Getenv: func(k string) string { return c.getenv[k] },
	}
}

// run runs one nomiso command and returns its exit code.
func (c *cliEnv) run(open func(string) error, args ...string) int {
	return Run(context.Background(), args, c.env(open))
}

// login signs in and fails the test unless it works.
func (c *cliEnv) login() Credentials {
	c.s.t.Helper()
	if code := c.run(nil, "login", "--server", c.s.URL); code != 0 {
		c.s.t.Fatalf("login exit %d\nstdout: %s\nstderr: %s", code, c.stdout.String(), c.stderr.String())
	}
	c.s.browserDone()
	cr, err := c.store.Load(context.Background())
	if err != nil {
		c.s.t.Fatal(err)
	}
	return cr
}

// issuedTokens is every token, code and verifier that crossed /token.
func (s *testServer) issuedSecrets() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for i, f := range s.tokenForms {
		for _, k := range []string{"code", "code_verifier", "refresh_token"} {
			if v := f.Get(k); v != "" {
				out[fmt.Sprintf("request %d %s", i, k)] = v
			}
		}
		var body map[string]any
		_ = json.Unmarshal([]byte(s.tokenBodies[i]), &body)
		for _, k := range []string{"access_token", "refresh_token"} {
			if v, _ := body[k].(string); v != "" {
				out[fmt.Sprintf("response %d %s", i, k)] = v
			}
		}
	}
	return out
}
