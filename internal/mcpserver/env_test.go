package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/server"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
)

const (
	publicURL = "https://nomiso.example.com"
	mcpURL    = publicURL + "/mcp"
	claudeCB  = "https://claude.ai/api/mcp/auth_callback"
	verifier  = "test-verifier-0123456789-abcdefghijklmnopqrstuvwxyz"
)

// env is the whole server (sign-in, OAuth and /mcp behind server.New) on a
// real HTTP listener, with one clock for everything.
type env struct {
	t       *testing.T
	st      *store.Store
	mailer  *mail.Fake
	signins *signin.Handler
	auth    *oauth.Server
	router  http.Handler
	srv     *httptest.Server
	people  map[string]store.Person
	client  string // a DCR client with Claude's callback

	mu   sync.Mutex
	now  time.Time
	logs bytes.Buffer
}

func newEnv(t *testing.T, mode string) *env {
	t.Helper()
	return newEnvWith(t, mode, nil)
}

// newEnvWith is newEnv with the handler's Config changed by set first.
func newEnvWith(t *testing.T, mode string, set func(*Config)) *env {
	t.Helper()
	e := &env{t: t, mailer: &mail.Fake{}, now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), people: map[string]store.Person{}}
	clock := func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
	logf := func(f string, a ...any) { e.mu.Lock(); fmt.Fprintf(&e.logs, f+"\n", a...); e.mu.Unlock() }
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), store.WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	for _, n := range []string{"ada", "bo", "cy"} {
		if e.people[n], err = st.AddPerson(context.Background(), n, n+"@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	e.signins = &signin.Handler{Store: st, Mailer: e.mailer, PublicURL: publicURL, Now: clock, Logf: logf, FormAction: oauth.RedirectSources}
	if e.auth, err = oauth.New(oauth.Config{Store: st, PublicURL: publicURL, SignIn: e.signins, Now: clock, Logf: logf}); err != nil {
		t.Fatal(err)
	}
	e.signins.Describe = e.auth.Describe
	e.signins.Complete = e.auth.Complete
	cfg := Config{Store: st, Auth: e.auth, PublicURL: publicURL, Mode: mode, Now: clock, Logf: logf}
	if set != nil {
		set(&cfg)
	}
	h, err := NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.router = server.New(server.Config{Signin: e.signins, OAuth: e.auth, MCP: h})
	e.srv = httptest.NewServer(e.router)
	t.Cleanup(e.srv.Close)
	e.client = e.register(claudeCB)
	return e
}

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }

func (e *env) logText() string { e.mu.Lock(); defer e.mu.Unlock(); return e.logs.String() }

// do serves one request in process, as the browser or client would send it
// to the public URL, carrying and keeping cookies by hand (they are Secure).
func (e *env) do(method, target string, form url.Values, cookies map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, publicURL+target, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", publicURL)
	}
	for k, v := range cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if cookies != nil {
			cookies[c.Name] = c.Value
		}
	}
	e.signins.Wait()
	return w
}

// register registers a DCR client and returns its id.
func (e *env) register(redirects ...string) string {
	e.t.Helper()
	b, _ := json.Marshal(map[string]any{"client_name": "Claude", "redirect_uris": redirects, "token_endpoint_auth_method": "none"})
	r := httptest.NewRequest("POST", publicURL+"/register", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		e.t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	var reg map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reg); err != nil {
		e.t.Fatal(err)
	}
	return reg["client_id"].(string)
}

var (
	hiddenRE = regexp.MustCompile(`name="oauth_request" value="([^"]*)"`)
	codeRE   = regexp.MustCompile(`\b(\d{6})\b`)
)

// connect runs the real OAuth flow for a person, the way Claude does:
// /authorize, email sign-in with the code from the mail, /token. It returns
// the access token. scope is what the client asks for.
func (e *env) connect(name, scope string) string {
	e.t.Helper()
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type": {"code"}, "client_id": {e.client}, "redirect_uri": {claudeCB}, "state": {"st"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"scope": {scope}, "resource": {mcpURL},
	}
	cookies := map[string]string{}
	page := e.do("GET", "/authorize?"+q.Encode(), nil, cookies)
	m := hiddenRE.FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || m == nil {
		e.t.Fatalf("authorize: %d %s", page.Code, page.Body)
	}
	if w := e.do("POST", "/signin", url.Values{"email": {name + "@example.com"}, "oauth_request": {html.UnescapeString(m[1])}}, cookies); w.Code != http.StatusOK {
		e.t.Fatalf("sign-in: %d %s", w.Code, w.Body)
	}
	msg, ok := e.mailer.Last()
	code := codeRE.FindStringSubmatch(msg.Text)
	if !ok || msg.To != name+"@example.com" || code == nil {
		e.t.Fatalf("no sign-in code mailed to %s", name)
	}
	final := e.do("POST", "/signin/code", url.Values{"code": {code[1]}}, cookies)
	cb, err := url.Parse(final.Header().Get("Location"))
	if err != nil || cb.Query().Get("code") == "" {
		e.t.Fatalf("sign-in did not redirect with a code: %d %q", final.Code, final.Header().Get("Location"))
	}
	tok := e.do("POST", "/token", url.Values{"grant_type": {"authorization_code"}, "code": {cb.Query().Get("code")},
		"redirect_uri": {claudeCB}, "client_id": {e.client}, "code_verifier": {verifier}, "resource": {mcpURL}}, nil)
	var out map[string]any
	if err := json.Unmarshal(tok.Body.Bytes(), &out); err != nil || tok.Code != http.StatusOK {
		e.t.Fatalf("token: %d %s", tok.Code, tok.Body)
	}
	return out["access_token"].(string)
}

// credential stores a bearer token directly, for cases the OAuth flow
// refuses to issue (another audience) or a test that runs over days. It
// lives an hour.
func (e *env) credential(name, kind, scope, resource string) string {
	e.t.Helper()
	return e.credentialFor(name, kind, scope, resource, time.Hour)
}

func (e *env) credentialFor(name, kind, scope, resource string, ttl time.Duration) string {
	e.t.Helper()
	tok := "test-token-" + name + "-" + kind + "-" + strings.ReplaceAll(scope, " ", "-") + "-" + resource + "-" + ttl.String()
	sum := sha256.Sum256([]byte(tok))
	if _, err := e.st.CreateCredential(context.Background(), store.NewCredential{PersonID: e.people[name].ID, Kind: kind,
		TokenHash: hex.EncodeToString(sum[:]), Scope: scope, Resource: resource, TTL: ttl}); err != nil {
		e.t.Fatal(err)
	}
	return tok
}

type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

// session connects the SDK client over HTTP with a token. version "" is the
// SDK's latest (server/discover); an older one uses initialize.
func (e *env) session(token, version string) *mcp.ClientSession {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "nomiso-test", Version: "1"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   e.srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{token, http.DefaultTransport}},
	}, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		e.t.Fatalf("connect: %v", err)
	}
	e.t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	return res
}

// ok calls a tool, fails the test on a tool error, and decodes the result.
func ok[T any](t *testing.T, cs *mcp.ClientSession, name string, args any) T {
	t.Helper()
	res := call(t, cs, name, args)
	if res.IsError {
		t.Fatalf("%s: tool error: %s", name, text(res))
	}
	var out T
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s result %s: %v", name, b, err)
	}
	return out
}

// refused calls a tool and returns its error text, failing unless it is a
// tool error.
func refused(t *testing.T, cs *mcp.ClientSession, name string, args any) string {
	t.Helper()
	res := call(t, cs, name, args)
	if !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		t.Fatalf("%s succeeded, want a tool error: %s", name, b)
	}
	return text(res)
}

func text(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// rawPost sends one JSON-RPC message to /mcp over HTTP, with no session.
func (e *env) rawPost(token, protocol, body string) (*http.Response, map[string]any) {
	e.t.Helper()
	req, err := http.NewRequest("POST", e.srv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if protocol != "" {
		req.Header.Set("MCP-Protocol-Version", protocol)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return resp, out
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func entry(kind, evidence, title, body string) map[string]any {
	return map[string]any{"kind": kind, "evidence": evidence, "title": title, "body": body}
}

func syncArgs(entries ...map[string]any) map[string]any {
	es := make([]any, len(entries))
	for i, e := range entries {
		es[i] = e
	}
	return map[string]any{"source_ref": "Test chat about pricing", "entries": es}
}

func with(m map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}
