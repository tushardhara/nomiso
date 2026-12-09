package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stubEnv is a full stub (OAuth + MCP) behind a real HTTP server.
type stubEnv struct {
	srv      *httptest.Server
	mux      *http.ServeMux
	auth     *AuthServer
	store    *Store
	clock    *fakeClock
	callsLog string
}

func newStubEnv(t *testing.T) *stubEnv {
	t.Helper()
	return newStubEnvVariant(t, "asked")
}

// newStubEnvVariant is newStubEnv with the named instruction text.
func newStubEnvVariant(t *testing.T, variant string) *stubEnv {
	t.Helper()
	v, err := lookupVariant(variant)
	if err != nil {
		t.Fatal(err)
	}
	a, mux, clock := newTestAuth(t)
	dir := t.TempDir()
	callsPath := filepath.Join(dir, "calls.jsonl")
	calls, err := OpenJSONL(callsPath, clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { calls.Close() })
	store := NewStore(clock.Now)
	store.Seed()
	ms, err := NewMCPServer(&Tools{store: store, calls: calls, now: clock.Now, variant: v})
	if err != nil {
		t.Fatal(err)
	}
	mux.Handle("/mcp", MCPHandler(ms, a, calls))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &stubEnv{srv: srv, mux: mux, auth: a, store: store, clock: clock, callsLog: callsPath}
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

func (e *stubEnv) connect(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "m0-test", Version: "1"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   e.srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{token, http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	return res
}

func structured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	var out T
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("structured content %s: %v", b, err)
	}
	return out
}

func syncArgs(extra map[string]any) map[string]any {
	args := map[string]any{
		"share":      "now",
		"source_ref": "Test chat about pricing",
		"entries": []map[string]any{{
			"kind": "finding", "evidence": "observation",
			"title": "Pricing page confuses dummy users", "body": "Two made-up users could not find the annual plan.",
		}},
	}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

func TestSyncRecordsAuthenticatedUserAndIgnoresAuthorArg(t *testing.T) {
	e := newStubEnv(t)
	tok := oauthFlow(t, e.mux, "tushar", "tushar-test-passphrase")
	cs := e.connect(t, tok.AccessToken)

	res := callTool(t, cs, "sync_research", syncArgs(map[string]any{"author": "akhil"}))
	if res.IsError {
		t.Fatalf("sync_research returned tool error: %+v", res.Content)
	}
	out := structured[SyncOutput](t, res)
	if len(out.Entries) != 1 || out.Entries[0].Author != "tushar" || out.Entries[0].Status != "shared" {
		t.Fatalf("synced entries = %+v, want one shared entry by tushar", out.Entries)
	}
	// The seeded "pricing" entries by fictional authors come back as related.
	if len(out.Related) == 0 {
		t.Fatalf("no related entries from others")
	}
	// The stored entry is attributed to tushar, not to the author argument.
	got := e.store.Search("akhil", SearchQuery{Query: "annual plan", Author: "tushar"})
	if len(got) != 1 || got[0].Author != "tushar" {
		t.Fatalf("stored entries by tushar = %+v", got)
	}
	if hits := e.store.Search("akhil", SearchQuery{Query: "confuses", Author: "akhil"}); len(hits) != 0 {
		t.Fatalf("entry was attributed to akhil: %+v", hits)
	}

	// Calls are logged with user, tool, size and outcome, and no token.
	raw, err := os.ReadFile(e.callsLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), tok.AccessToken) {
		t.Fatal("calls.jsonl contains the access token")
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lastLine(t, e.callsLog)), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["user"] != "tushar" || rec["tool"] != "sync_research" || rec["outcome"] != "ok" || rec["arg_bytes"].(float64) <= 0 || rec["time"] == "" || rec["client_name"] != "test" {
		t.Fatalf("call log record = %v", rec)
	}
}

func TestSearchSeesSharedNotOthersDrafts(t *testing.T) {
	e := newStubEnv(t)
	akshay := e.connect(t, oauthFlow(t, e.mux, "akshay", "akshay-test-passphrase").AccessToken)
	akhil := e.connect(t, oauthFlow(t, e.mux, "akhil", "akhil-test-passphrase").AccessToken)

	draft := syncArgs(nil)
	draft["share"] = "draft"
	draft["entries"] = []map[string]any{{"kind": "question", "evidence": "observation", "title": "Secretive draft question", "body": "Only akshay should see this draft."}}
	if res := callTool(t, akshay, "sync_research", draft); res.IsError {
		t.Fatalf("draft sync failed: %+v", res.Content)
	}
	own := structured[SearchOutput](t, callTool(t, akshay, "search_brain", map[string]any{"query": "secretive"}))
	if len(own.Results) != 1 || own.Results[0].Status != "draft" {
		t.Fatalf("author does not see own draft: %+v", own)
	}
	other := structured[SearchOutput](t, callTool(t, akhil, "search_brain", map[string]any{"query": "secretive"}))
	if len(other.Results) != 0 {
		t.Fatalf("another user sees the draft: %+v", other)
	}
	seed := structured[SearchOutput](t, callTool(t, akhil, "search_brain", map[string]any{"query": "pricing"}))
	if len(seed.Results) == 0 {
		t.Fatal("search found no seeded pricing entries")
	}
}

func TestSyncRejectsSecretsAndTooMany(t *testing.T) {
	e := newStubEnv(t)
	cs := e.connect(t, oauthFlow(t, e.mux, "tushar", "tushar-test-passphrase").AccessToken)

	secret := syncArgs(nil)
	secret["entries"] = []map[string]any{{"kind": "finding", "evidence": "tested", "title": "Key", "body": "use AKIAABCDEFGHIJKLMNOP for the demo"}}
	if res := callTool(t, cs, "sync_research", secret); !res.IsError {
		t.Fatal("entry with an AWS-style key was accepted")
	}
	many := syncArgs(nil)
	var entries []map[string]any
	for range 11 {
		entries = append(entries, map[string]any{"kind": "finding", "evidence": "observation", "title": "t", "body": "b"})
	}
	many["entries"] = entries
	if res := callTool(t, cs, "sync_research", many); !res.IsError {
		t.Fatal("11 entries were accepted")
	}
	// Schema validation happens in the SDK before the handler; it is still logged.
	var rec map[string]any
	if err := json.Unmarshal([]byte(lastLine(t, e.callsLog)), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["outcome"] != "tool_error" || rec["user"] != "tushar" || rec["reason"] == nil {
		t.Fatalf("rejected call log = %v", rec)
	}
	// "risk-free" must not trip the sk- pattern.
	ok := syncArgs(nil)
	ok["entries"] = []map[string]any{{"kind": "hypothesis", "evidence": "ai_suggestion", "title": "Risk-free trial", "body": "A risk-free trial may lift sign-ups."}}
	if res := callTool(t, cs, "sync_research", ok); res.IsError {
		t.Fatalf("ordinary text rejected as a secret: %+v", res.Content)
	}
}

func TestToolsListAnnotations(t *testing.T) {
	e := newStubEnv(t)
	cs := e.connect(t, oauthFlow(t, e.mux, "tushar", "tushar-test-passphrase").AccessToken)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*mcp.ToolAnnotations{}
	for _, tool := range res.Tools {
		got[tool.Name] = tool.Annotations
		if _, ok := tool.Meta["securitySchemes"]; !ok {
			t.Errorf("%s has no _meta.securitySchemes", tool.Name)
		}
	}
	if a := got["search_brain"]; a == nil || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
		t.Fatalf("search_brain annotations = %+v, want readOnly and not destructive", a)
	}
	if a := got["sync_research"]; a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
		t.Fatalf("sync_research annotations = %+v, want write and not destructive", a)
	}
}

// postMCP sends a raw tools/call with the given Authorization header value.
func postMCP(t *testing.T, e *stubEnv, authz string) *http.Response {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_brain","arguments":{"query":"pricing"}}}`
	req, err := http.NewRequest("POST", e.srv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestToolCallWithoutValidTokenRejected(t *testing.T) {
	e := newStubEnv(t)
	for _, tc := range []struct{ name, authz string }{
		{"no header", ""},
		{"garbage token", "Bearer not-a-real-token"},
		{"basic auth", "Basic dXNlcjpwYXNz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := postMCP(t, e, tc.authz)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", resp.StatusCode)
			}
			wa := resp.Header.Get("WWW-Authenticate")
			if !strings.Contains(wa, `resource_metadata="`+testPublicURL+`/.well-known/oauth-protected-resource/mcp"`) {
				t.Fatalf("WWW-Authenticate = %q, want resource_metadata pointer", wa)
			}
		})
	}
	// The rejection is logged with the tool name and no user.
	var rec map[string]any
	if err := json.Unmarshal([]byte(lastLine(t, e.callsLog)), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["outcome"] != "rejected_auth" || rec["tool"] != "search_brain" || rec["user"] != "" {
		t.Fatalf("rejection log = %v", rec)
	}
}

func TestGetStreamRefused(t *testing.T) {
	// Quick tunnels cannot carry SSE, so the stateless server must refuse the
	// standalone GET stream rather than hold it open.
	e := newStubEnv(t)
	tok := oauthFlow(t, e.mux, "tushar", "tushar-test-passphrase")
	req, _ := http.NewRequest("GET", e.srv.URL+"/mcp", nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp status = %d, want 405", resp.StatusCode)
	}
}

func TestExpiredTokenRejectedByMCP(t *testing.T) {
	e := newStubEnv(t)
	tok := oauthFlow(t, e.mux, "akhil", "akhil-test-passphrase")
	if resp := postMCP(t, e, "Bearer "+tok.AccessToken); resp.StatusCode == http.StatusUnauthorized {
		t.Fatalf("fresh token rejected")
	}
	e.clock.Advance(accessTTL + time.Second)
	resp := postMCP(t, e, "Bearer "+tok.AccessToken)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired token: status = %d, want 401", resp.StatusCode)
	}
	if wa := resp.Header.Get("WWW-Authenticate"); !strings.Contains(wa, `error="invalid_token"`) {
		t.Fatalf("WWW-Authenticate = %q, want error=invalid_token", wa)
	}
}

func lastLine(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var last string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		last = sc.Text()
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if last == "" {
		t.Fatalf("%s is empty", path)
	}
	return last
}
