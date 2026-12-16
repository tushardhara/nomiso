package oauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
)

const (
	testPublicURL = "https://nomiso.example.com"
	testMCPURL    = testPublicURL + "/mcp"

	claudeCB        = "https://claude.ai/api/mcp/auth_callback"
	chatgptCB       = "https://chatgpt.com/connector_platform_oauth_redirect"
	chatgptClientID = "https://chatgpt.com/oauth/client.json"
	claudeCodeID    = "https://claude.ai/oauth/claude-code-client-metadata"
)

// Real documents as fetched on 9 Dec 2026 (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 2),
// plus made-up ones for the refusals.
var testDocs = map[string]string{
	chatgptClientID: `{"client_id":"https://chatgpt.com/oauth/client.json","client_uri":"https://chatgpt.com/","redirect_uris":["https://chatgpt.com/connector_platform_oauth_redirect"],"client_name":"ChatGPT","logo_uri":"https://persistent.oaistatic.com/sonic/misc/openai-logo.png","token_endpoint_auth_method":"private_key_jwt","token_endpoint_auth_methods_supported":["none","private_key_jwt"],"grant_types":["authorization_code","refresh_token","urn:ietf:params:oauth:grant-type:jwt-bearer"],"response_types":["code"],"token_endpoint_auth_signing_alg":"RS256","jwks_uri":"https://chatgpt.com/oauth/jwks.json"}`,
	claudeCodeID:    `{"client_id":"https://claude.ai/oauth/claude-code-client-metadata","client_name":"Claude Code","client_uri":"https://claude.ai","redirect_uris":["http://localhost/callback","http://127.0.0.1/callback"],"grant_types":["authorization_code","refresh_token"],"response_types":["code"],"token_endpoint_auth_method":"none"}`,
	// Claims to be Claude, lists only its own callback.
	"https://evil.example/client.json": `{"client_id":"https://evil.example/client.json","client_name":"Claude","redirect_uris":["https://evil.example/callback"]}`,
	// Lists one allowlisted and one other callback.
	"https://mixed.example/client.json": `{"client_id":"https://mixed.example/client.json","client_name":"Mixed","redirect_uris":["https://evil.example/callback","https://claude.ai/api/mcp/auth_callback"]}`,
	// Claims to be Claude, with Claude's callback, from another host.
	"https://other.example/client.json": `{"client_id":"https://other.example/client.json","client_name":"Claude","redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`,
}

// fakeFetcher serves testDocs through the real document validation, with no
// network.
type fakeFetcher struct {
	mu    sync.Mutex
	docs  map[string]string
	calls int
	err   error
}

func (f *fakeFetcher) Fetch(ctx context.Context, id string) (ClientMetadata, time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return ClientMetadata{}, 0, f.err
	}
	if err := ctx.Err(); err != nil {
		return ClientMetadata{}, 0, fmt.Errorf("fetch metadata: %w", err)
	}
	if _, err := ParseCIMDURL(id); err != nil {
		return ClientMetadata{}, 0, err
	}
	body, ok := f.docs[id]
	if !ok {
		return ClientMetadata{}, 0, errors.New("metadata document: HTTP 404, only 200 is accepted")
	}
	m, err := ValidateDocument(id, []byte(body))
	return m, cimdDefaultTTL, err
}

type env struct {
	t       *testing.T
	st      *store.Store
	mailer  *mail.Fake
	signins *signin.Handler
	srv     *Server
	mux     *http.ServeMux
	fetcher *fakeFetcher
	person  store.Person

	mu   sync.Mutex
	now  time.Time
	logs bytes.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, mailer: &mail.Fake{}, now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		fetcher: &fakeFetcher{docs: testDocs}}
	clock := func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
	logf := func(f string, a ...any) { e.mu.Lock(); fmt.Fprintf(&e.logs, f+"\n", a...); e.mu.Unlock() }
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), store.WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	if e.person, err = st.AddPerson(context.Background(), "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	e.signins = &signin.Handler{Store: st, Mailer: e.mailer, PublicURL: testPublicURL, Now: clock, Logf: logf, FormAction: RedirectSources}
	e.srv, err = New(Config{Store: st, PublicURL: testPublicURL, SignIn: e.signins, Fetcher: e.fetcher, Now: clock, Logf: logf})
	if err != nil {
		t.Fatal(err)
	}
	e.signins.Describe = e.srv.Describe
	e.signins.Complete = e.srv.Complete
	e.signins.AllowIP = e.srv.AllowSignin
	e.mux = http.NewServeMux()
	e.mux.Handle("/signin", e.signins)
	e.mux.Handle("/signin/", e.signins)
	for _, p := range Paths {
		e.mux.Handle(p, e.srv)
	}
	return e
}

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }

func (e *env) logText() string { e.mu.Lock(); defer e.mu.Unlock(); return e.logs.String() }

// browser keeps cookies by hand: the requests are plain HTTP and the
// cookies are Secure.
type browser struct {
	e       *env
	cookies map[string]string
}

func (e *env) browser() *browser { return &browser{e: e, cookies: map[string]string{}} }

func (b *browser) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	b.e.t.Helper()
	body := ""
	if form != nil {
		body = form.Encode()
	}
	r := httptest.NewRequest(method, testPublicURL+target, strings.NewReader(body))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", testPublicURL)
	}
	for k, v := range b.cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	b.e.mux.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	b.e.signins.Wait()
	return w
}

var (
	hiddenRE = regexp.MustCompile(`name="oauth_request" value="([^"]*)"`)
	codeRE   = regexp.MustCompile(`\b(\d{6})\b`)
)

func challengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// authorizeQuery is a valid authorization request; over overrides fields.
func authorizeQuery(clientID, redirect, verifier string, over url.Values) url.Values {
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"state": {"st-123"}, "code_challenge": {challengeFor(verifier)}, "code_challenge_method": {"S256"},
		"scope": {"read write offline_access"}, "resource": {testMCPURL},
	}
	for k, v := range over {
		q[k] = v
	}
	return q
}

// signInPage runs /authorize and returns the sign-in page and the request
// it carries.
func (b *browser) signInPage(q url.Values) (*httptest.ResponseRecorder, string) {
	b.e.t.Helper()
	w := b.do("GET", "/authorize?"+q.Encode(), nil)
	if w.Code != http.StatusOK {
		b.e.t.Fatalf("authorize: status %d location %q body %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	m := hiddenRE.FindStringSubmatch(w.Body.String())
	if m == nil {
		b.e.t.Fatalf("no oauth_request on the sign-in page: %s", w.Body)
	}
	return w, html.UnescapeString(m[1])
}

// signIn completes the email sign-in for raw and returns the final
// response (the redirect to the client) and the wait page.
func (b *browser) signIn(raw string) (final, wait *httptest.ResponseRecorder) {
	b.e.t.Helper()
	return b.signInAs("ada@example.com", raw)
}

// signInAs is signIn for any registered address.
func (b *browser) signInAs(email, raw string) (final, wait *httptest.ResponseRecorder) {
	b.e.t.Helper()
	wait = b.do("POST", "/signin", url.Values{"email": {email}, "oauth_request": {raw}})
	if wait.Code != http.StatusOK {
		b.e.t.Fatalf("start sign-in: %d %s", wait.Code, wait.Body)
	}
	m, ok := b.e.mailer.Last()
	if !ok {
		b.e.t.Fatal("no sign-in mail")
	}
	code := codeRE.FindStringSubmatch(m.Text)
	if code == nil {
		b.e.t.Fatalf("no code in mail")
	}
	return b.do("POST", "/signin/code", url.Values{"code": {code[1]}}), wait
}

// connect runs authorize, sign-in and returns the callback URL.
func (e *env) connect(clientID, redirect, verifier string) *url.URL {
	e.t.Helper()
	b := e.browser()
	_, raw := b.signInPage(authorizeQuery(clientID, redirect, verifier, nil))
	final, _ := b.signIn(raw)
	return mustRedirect(e.t, final)
}

func mustRedirect(t *testing.T, w *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	if w.Code != http.StatusFound && w.Code != http.StatusSeeOther {
		t.Fatalf("status %d, want a redirect; body %s", w.Code, w.Body)
	}
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (e *env) postToken(form url.Values) (int, map[string]any) {
	e.t.Helper()
	r := httptest.NewRequest("POST", testPublicURL+"/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

type tokens struct {
	clientID, access, refresh, scope string
}

// exchange trades a callback's code for tokens, and fails the test unless
// it works.
func (e *env) exchange(clientID, redirect, verifier string, cb *url.URL) tokens {
	e.t.Helper()
	status, body := e.postToken(url.Values{
		"grant_type": {"authorization_code"}, "code": {cb.Query().Get("code")}, "redirect_uri": {redirect},
		"client_id": {clientID}, "code_verifier": {verifier}, "resource": {testMCPURL},
	})
	if status != http.StatusOK {
		e.t.Fatalf("token: %d %v", status, body)
	}
	return tokens{clientID: clientID, access: body["access_token"].(string), refresh: body["refresh_token"].(string), scope: body["scope"].(string)}
}

func (e *env) refresh(clientID, token string) (int, map[string]any) {
	e.t.Helper()
	return e.postToken(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {clientID}, "resource": {testMCPURL}})
}

// register registers a DCR client and returns its id.
func (e *env) register(redirects ...string) string {
	e.t.Helper()
	w := e.post("/register", fmt.Sprintf(`{"client_name":"Claude","redirect_uris":%s,"token_endpoint_auth_method":"client_secret_post"}`, mustJSON(redirects)))
	if w.Code != http.StatusCreated {
		e.t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	var reg map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reg); err != nil {
		e.t.Fatal(err)
	}
	if _, ok := reg["client_secret"]; ok || reg["token_endpoint_auth_method"] != "none" {
		e.t.Fatalf("client not registered as public: %v", reg)
	}
	return reg["client_id"].(string)
}

func (e *env) post(path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest("POST", testPublicURL+path, strings.NewReader(body)))
	return w
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (e *env) auditCount(action string) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action = ?`, action).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) codesStored() int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM oauth_codes`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}
