package server_test

// Cross-workspace isolation (open-source PRD sections 6 and 7, "Cloud
// isolation/e2e"): two complete nomisod handlers in one process, each wired
// as cmd/nomisod wires it, with its own SQLite file and public URL, as two
// cloud workspaces on one host are. Each has the same first admin, so people
// and entry ids collide on purpose. deploy/cloud/isolation-test.sh checks the
// same through Docker and Caddy.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/api"
	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/mcpserver"
	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/server"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/web"
)

const (
	claudeCB = "https://claude.ai/api/mcp/auth_callback"
	verifier = "isolation-verifier-0123456789-abcdefghijklmnopqrstuvwxyz"
)

type workspace struct {
	t      *testing.T
	url    string // public URL
	path   string // database file
	st     *store.Store
	mail   *mail.Fake
	signin *signin.Handler
	h      http.Handler
	admin  store.Person
	client string // a DCR client with Claude's callback
}

func newWorkspace(t *testing.T, publicURL string) *workspace {
	t.Helper()
	ctx := context.Background()
	w := &workspace{t: t, url: publicURL, path: filepath.Join(t.TempDir(), "nomiso.db"), mail: &mail.Fake{}}
	st, err := store.Open(ctx, w.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w.st = st
	if w.admin, err = st.Bootstrap(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	logf := func(string, ...any) {}
	signins := &signin.Handler{Store: st, Mailer: w.mail, PublicURL: publicURL, FormAction: oauth.RedirectSources, Logf: logf}
	auth, err := oauth.New(oauth.Config{Store: st, PublicURL: publicURL, SignIn: signins, Logf: logf})
	if err != nil {
		t.Fatal(err)
	}
	signins.Describe, signins.Complete = auth.Describe, auth.Complete
	w.signin = signins
	mcpHandler, err := mcpserver.NewHandler(mcpserver.Config{Store: st, Auth: auth, PublicURL: publicURL, Logf: logf})
	if err != nil {
		t.Fatal(err)
	}
	pages := web.New(web.Config{Store: st, Sessions: signins, PublicURL: publicURL, Mailer: w.mail, Logf: logf})
	w.h = server.New(server.Config{Signin: signins, OAuth: auth,
		API: auth.RequireBearer(api.New(api.Config{Store: st, Logf: logf})), MCP: mcpHandler, Web: pages})
	w.client = w.register()
	return w
}

// serve sends one request to this workspace's handler with host as the Host
// header ("" for its own), keeping cookies in jar.
func (w *workspace) serve(method, target, host string, body io.Reader, header http.Header, jar map[string]string) *httptest.ResponseRecorder {
	w.t.Helper()
	r := httptest.NewRequest(method, w.url+target, body)
	if host != "" {
		r.Host = host
	}
	for k, v := range header {
		r.Header[k] = v
	}
	for k, v := range jar {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	for _, c := range rec.Result().Cookies() {
		if jar != nil {
			jar[c.Name] = c.Value
		}
	}
	return rec
}

func (w *workspace) form(target string, f url.Values, jar map[string]string) *httptest.ResponseRecorder {
	return w.serve("POST", target, "", strings.NewReader(f.Encode()),
		http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, jar)
}

func (w *workspace) register() string {
	w.t.Helper()
	b, _ := json.Marshal(map[string]any{"client_name": "Claude", "redirect_uris": []string{claudeCB}, "token_endpoint_auth_method": "none"})
	rec := w.serve("POST", "/register", "", bytes.NewReader(b), http.Header{"Content-Type": {"application/json"}}, nil)
	var reg map[string]any
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &reg) != nil {
		w.t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	return reg["client_id"].(string)
}

var (
	hiddenRE = regexp.MustCompile(`name="oauth_request" value="([^"]*)"`)
	codeRE   = regexp.MustCompile(`\b(\d{6})\b`)
)

// signIn completes the emailed-code sign-in for the admin in jar, for the
// web (oauthRequest "") or an OAuth request, and returns the last response.
func (w *workspace) signIn(oauthRequest string, jar map[string]string) *httptest.ResponseRecorder {
	w.t.Helper()
	if rec := w.form("/signin", url.Values{"email": {w.admin.Email}, "oauth_request": {oauthRequest}}, jar); rec.Code != http.StatusOK {
		w.t.Fatalf("sign-in: %d %s", rec.Code, rec.Body)
	}
	w.signin.Wait() // the code is mailed in the background
	msg, ok := w.mail.Last()
	code := codeRE.FindStringSubmatch(msg.Text)
	if !ok || code == nil {
		w.t.Fatal("no sign-in code mailed")
	}
	return w.form("/signin/code", url.Values{"code": {code[1]}}, jar)
}

// connect runs the OAuth flow as Claude does and returns the access token,
// bound to this workspace's MCP URL.
func (w *workspace) connect() string {
	w.t.Helper()
	sum := sha256.Sum256([]byte(verifier))
	mcpURL := w.url + "/mcp"
	q := url.Values{"response_type": {"code"}, "client_id": {w.client}, "redirect_uri": {claudeCB}, "state": {"st"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"scope": {"read write"}, "resource": {mcpURL}}
	jar := map[string]string{}
	page := w.serve("GET", "/authorize?"+q.Encode(), "", nil, nil, jar)
	m := hiddenRE.FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || m == nil {
		w.t.Fatalf("authorize: %d %s", page.Code, page.Body)
	}
	cb, err := url.Parse(w.signIn(html.UnescapeString(m[1]), jar).Header().Get("Location"))
	if err != nil || cb.Query().Get("code") == "" {
		w.t.Fatal("sign-in did not redirect with a code")
	}
	rec := w.form("/token", url.Values{"grant_type": {"authorization_code"}, "code": {cb.Query().Get("code")},
		"redirect_uri": {claudeCB}, "client_id": {w.client}, "code_verifier": {verifier}, "resource": {mcpURL}}, nil)
	var out map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		w.t.Fatalf("token: %d %s", rec.Code, rec.Body)
	}
	return out["access_token"].(string)
}

// credential stores a bearer token for the admin directly, as oauth stores
// one (a SHA-256 hash), with the given kind and audience.
func (w *workspace) credential(token, kind, resource string) string {
	w.t.Helper()
	sum := sha256.Sum256([]byte(token))
	if _, err := w.st.CreateCredential(context.Background(), store.NewCredential{PersonID: w.admin.ID, Kind: kind,
		TokenHash: hex.EncodeToString(sum[:]), Scope: "read write", Resource: resource, TTL: time.Hour}); err != nil {
		w.t.Fatal(err)
	}
	return token
}

// call sends one MCP tools/call with token (no session, as the stateless
// transport allows) and returns the status and structured result.
func (w *workspace) call(token, host, tool string, args any) (int, map[string]any) {
	w.t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	rec := w.serve("POST", "/mcp", host, bytes.NewReader(b), http.Header{"Content-Type": {"application/json"},
		"Accept": {"application/json, text/event-stream"}, "Mcp-Protocol-Version": {"2025-06-18"},
		"Authorization": {"Bearer " + token}}, nil)
	var out struct {
		Result struct {
			IsError           bool           `json:"isError"`
			StructuredContent map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Result.IsError {
			w.t.Fatalf("%s: %s", tool, rec.Body)
		}
	}
	return rec.Code, out.Result.StructuredContent
}

// apiMe calls the CLI's GET /api/me.
func (w *workspace) apiMe(token, host string) int {
	return w.serve("GET", "/api/me", host, nil, http.Header{"Authorization": {"Bearer " + token}}, nil).Code
}

func (w *workspace) share(token, title, body string) {
	w.t.Helper()
	code, out := w.call(token, "", "sync_research", map[string]any{"entries": []map[string]any{
		{"kind": "finding", "evidence": "observation", "title": title, "body": body}}})
	if code != http.StatusOK || out == nil {
		w.t.Fatalf("sync_research: %d %v", code, out)
	}
}

// search returns the titles search_brain finds for query, by entry id.
func (w *workspace) search(token, query string) map[float64]string {
	w.t.Helper()
	code, out := w.call(token, "", "search_brain", map[string]any{"query": query})
	if code != http.StatusOK {
		w.t.Fatalf("search_brain: %d", code)
	}
	found := map[float64]string{}
	results, _ := out["results"].([]any)
	for _, r := range results {
		m := r.(map[string]any)
		found[m["id"].(float64)] = m["title"].(string) + " | " + m["body"].(string)
	}
	return found
}

func (w *workspace) count(q string) int {
	w.t.Helper()
	var n int
	if err := w.st.DB.QueryRow(q).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

const (
	urlA, hostA = "https://wsa.example.test", "wsa.example.test"
	urlB        = "https://wsb.example.test"
)

// Tokens and sessions from workspace A are refused by B, whatever Host the
// request names; each is accepted by A first, so the refusal is B's.
func TestWorkspaceCredentialsDoNotCross(t *testing.T) {
	a, b := newWorkspace(t, urlA), newWorkspace(t, urlB)
	if a.admin.ID != b.admin.ID || a.admin.Email != b.admin.Email {
		t.Fatal("the two workspaces should have the same first admin, id and address")
	}
	access := a.connect()
	cli := a.credential("cli-token-of-a", store.KindCLI, urlA+"/mcp")
	bAccess := b.connect()

	for name, tok := range map[string]string{"OAuth access token": access, "CLI token": cli} {
		if code, _ := a.call(tok, "", "search_brain", map[string]any{"query": ""}); code != http.StatusOK {
			t.Fatalf("%s on A's /mcp: %d, want 200", name, code)
		}
		if code := a.apiMe(tok, ""); code != http.StatusOK {
			t.Fatalf("%s on A's /api/me: %d, want 200", name, code)
		}
		for _, host := range []string{"", hostA} {
			// /mcp refuses a Host that is not its own with 403 before it
			// reads the token (DNS rebinding, internal/mcpserver/http.go).
			want := http.StatusUnauthorized
			if host != "" {
				want = http.StatusForbidden
			}
			if code, _ := b.call(tok, host, "search_brain", map[string]any{"query": ""}); code != want {
				t.Errorf("%s on B's /mcp (Host %q): %d, want %d", name, host, code, want)
			}
			if code := b.apiMe(tok, host); code != http.StatusUnauthorized {
				t.Errorf("%s on B's /api/me (Host %q): %d, want 401", name, host, code)
			}
		}
	}
	// And the other way round.
	if code := b.apiMe(bAccess, ""); code != http.StatusOK {
		t.Fatalf("B's own token on B: %d", code)
	}
	if code := a.apiMe(bAccess, ""); code != http.StatusUnauthorized {
		t.Errorf("B's token on A: %d, want 401", code)
	}

	// A credential whose hash B knows, but issued for A's resource (a
	// database copied from A, or a token minted for the wrong audience), is
	// refused: the audience must be B's own MCP URL.
	for _, kind := range []string{store.KindOAuthAccess, store.KindCLI} {
		tok := b.credential("for-a-in-b-"+kind, kind, urlA+"/mcp")
		if code := b.apiMe(tok, ""); code != http.StatusUnauthorized {
			t.Errorf("%s with A's resource on B: %d, want 401", kind, code)
		}
		if code, _ := b.call(tok, "", "search_brain", map[string]any{"query": ""}); code != http.StatusUnauthorized {
			t.Errorf("%s with A's resource on B's /mcp: %d, want 401", kind, code)
		}
	}
	if code := b.apiMe(b.credential("b-own-cli", store.KindCLI, urlB+"/mcp"), ""); code != http.StatusOK {
		t.Fatalf("control: B's own CLI token: %d", code)
	}

	// A web session from A: My page on A, the sign-in page on B.
	jar := map[string]string{}
	if rec := a.signIn("", jar); rec.Code != http.StatusSeeOther || jar[signin.SessionCookie] == "" {
		t.Fatalf("web sign-in on A: %d, cookie %v", rec.Code, jar[signin.SessionCookie] != "")
	}
	for _, c := range a.signIn("", map[string]string{}).Result().Cookies() {
		// Host-only: a browser never sends it to a sibling workspace's host.
		if c.Name == signin.SessionCookie && c.Domain != "" {
			t.Errorf("session cookie has Domain %q; it must be host-only", c.Domain)
		}
	}
	session := map[string]string{signin.SessionCookie: jar[signin.SessionCookie]}
	if rec := a.serve("GET", "/", "", nil, nil, session); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ada") {
		t.Fatalf("A's session on A: %d", rec.Code)
	}
	for _, host := range []string{"", hostA} {
		if rec := b.serve("GET", "/", host, nil, nil, session); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin" {
			t.Errorf("A's session on B (Host %q): %d %q, want 303 to /signin", host, rec.Code, rec.Header().Get("Location"))
		}
		if rec := b.serve("GET", "/admin", host, nil, nil, session); rec.Code != http.StatusSeeOther {
			t.Errorf("A's session on B's /admin (Host %q): %d, want 303", host, rec.Code)
		}
	}
}

// Search, entry ids, jobs and files stay in their workspace.
func TestWorkspaceDataDoesNotCross(t *testing.T) {
	a, b := newWorkspace(t, urlA), newWorkspace(t, urlB)
	tokA, tokB := a.connect(), b.connect()
	a.share(tokA, "Zircon glaze cracks at 900C", "Only workspace A knows this zircon result.")
	a.share(tokA, "Second A finding", "Kiln logs from workspace A.")
	b.share(tokB, "Basalt glaze holds at 900C", "Only workspace B knows this basalt result.")

	if got := a.search(tokA, "zircon"); len(got) != 1 {
		t.Fatalf("control: A's search for its own word = %v", got)
	}
	if got := b.search(tokB, "zircon"); len(got) != 0 {
		t.Errorf("B's search for A's word found %v", got)
	}
	if got := b.search(tokB, "workspace"); len(got) != 1 || !strings.Contains(got[1], "basalt") {
		t.Errorf("B's search for a shared word = %v, want only B's entry 1", got)
	}
	// Entry 1 exists in both; each reads its own.
	if got := a.search(tokA, "glaze"); len(got) != 1 || !strings.Contains(got[1], "zircon") {
		t.Errorf("A's entry 1 = %v", got)
	}
	if got := b.search(tokB, ""); len(got) != 1 || !strings.Contains(got[1], "Basalt") {
		t.Errorf("B lists %v, want only its own entry 1", got)
	}

	// Each queue holds only its own job place rows (queued on sharing).
	if n := a.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'place'`); n != 2 {
		t.Errorf("A's place jobs = %d, want 2", n)
	}
	if n := b.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'place'`); n != 1 {
		t.Errorf("B's place jobs = %d, want 1", n)
	}
	if n := b.count(`SELECT COUNT(*) FROM entries`); n != 1 {
		t.Errorf("B's entries = %d, want 1", n)
	}

	// Separate files.
	fa, err := os.Stat(a.path)
	if err != nil {
		t.Fatal(err)
	}
	fb, err := os.Stat(b.path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(fa, fb) {
		t.Fatal("A and B share a database file")
	}
}
