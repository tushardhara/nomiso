package mcpserver

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/org"
)

// The instructions each mode serves are PRD Appendix A, word for word.
func TestInstructionsMatchPRD(t *testing.T) {
	prd, err := os.ReadFile("../../docs/PRD.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ModeAsk, ModeAsked} {
		m, _ := ModeFor(name, org.Playable)
		if !strings.Contains(string(prd), "> "+m.Instructions+"\n") {
			t.Errorf("mode %s: instructions are not in PRD Appendix A as written", name)
		}
	}
}

// A full round trip over HTTP with a token from the real OAuth flow:
// initialize, tools/list and tools/call, each a separate POST with no
// session, each answered with application/json.
func TestRoundTripStatelessJSON(t *testing.T) {
	e := newEnv(t, "")
	tok := e.connect("ada", "read write offline_access")

	const proto = "2025-06-18"
	resp, init := e.rawPost(tok, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+proto+`","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("initialize: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		t.Fatalf("stateless server issued a session id %q", sid)
	}
	result, _ := init["result"].(map[string]any)
	ask, _ := ModeFor(ModeAsk, org.Org{})
	if result["instructions"] != ask.Instructions {
		t.Fatalf("initialize instructions = %v, want the ask-mode text", result["instructions"])
	}

	resp, _ = e.rawPost(tok, proto, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("initialized notification: %d", resp.StatusCode)
	}

	resp, list := e.rawPost(tok, proto, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tools, _ := list["result"].(map[string]any)["tools"].([]any)
	if resp.StatusCode != http.StatusOK || len(tools) != 7 || resp.Header.Get("Mcp-Session-Id") != "" {
		t.Fatalf("tools/list: %d, %d tools", resp.StatusCode, len(tools))
	}

	resp, called := e.rawPost(tok, proto, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"sync_research","arguments":`+
		`{"conversation_key":"raw-1","entries":[{"kind":"finding","evidence":"observation","title":"Raw round trip works","body":"Made-up."}]}}}`)
	res, _ := called["result"].(map[string]any)
	sc, _ := res["structuredContent"].(map[string]any)
	if resp.StatusCode != http.StatusOK || res["isError"] == true || sc["author"] != "ada" {
		t.Fatalf("tools/call: %d %v", resp.StatusCode, called)
	}

	// A tools/call on its own, with no initialize before it, also works:
	// nothing is remembered between requests.
	resp, found := e.rawPost(tok, proto, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_brain","arguments":{"query":"round trip"}}}`)
	sc, _ = found["result"].(map[string]any)["structuredContent"].(map[string]any)
	if rs, _ := sc["results"].([]any); resp.StatusCode != http.StatusOK || len(rs) != 1 {
		t.Fatalf("search without initialize: %d %v", resp.StatusCode, found)
	}
}

func TestSDKClientBothEras(t *testing.T) {
	e := newEnv(t, "")
	tok := e.connect("ada", "read write")
	ask, _ := ModeFor(ModeAsk, org.Org{})
	// The SDK's latest version (2026-07-28) uses server/discover; an older
	// one uses initialize. Both get the ask-mode instructions by default.
	for _, v := range []string{"", "2025-11-25"} {
		cs := e.session(tok, v)
		if got := cs.InitializeResult().Instructions; got != ask.Instructions {
			t.Fatalf("version %q: instructions = %q", v, got)
		}
		out := ok[SyncOutput](t, cs, "sync_research", syncArgs(entry("finding", "observation", "SDK era "+v, "b")))
		if len(out.Entries) != 1 || out.Entries[0].Status != "shared" {
			t.Fatalf("version %q: %+v", v, out)
		}
	}
}

func TestGetAndNoTokenRefused(t *testing.T) {
	e := newEnv(t, "")
	tok := e.connect("ada", "read write")
	for _, c := range []struct {
		name, method, auth string
		status             int
	}{
		{"GET with token", "GET", "Bearer " + tok, http.StatusMethodNotAllowed},
		{"DELETE with token", "DELETE", "Bearer " + tok, http.StatusMethodNotAllowed},
		{"POST without token", "POST", "", http.StatusUnauthorized},
		{"POST with garbage", "POST", "Bearer not-a-token", http.StatusUnauthorized},
		{"POST with basic", "POST", "Basic dXNlcjpwYXNz", http.StatusUnauthorized},
	} {
		t.Run(c.name, func(t *testing.T) {
			req, _ := http.NewRequest(c.method, e.srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if c.auth != "" {
				req.Header.Set("Authorization", c.auth)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != c.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, c.status)
			}
			if c.status == http.StatusUnauthorized &&
				!strings.Contains(resp.Header.Get("WWW-Authenticate"), `resource_metadata="`+publicURL+`/.well-known/oauth-protected-resource/mcp"`) {
				t.Fatalf("WWW-Authenticate = %q", resp.Header.Get("WWW-Authenticate"))
			}
		})
	}
}

// Every tool declares a title and all four annotations explicitly, and,
// for ChatGPT, securitySchemes in _meta. Unknown arguments are allowed by
// the schemas.
func TestToolsListAnnotations(t *testing.T) {
	e := newEnv(t, "")
	tok := e.connect("ada", "read write")
	_, list := e.rawPost(tok, "2025-06-18", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := list["result"].(map[string]any)["tools"].([]any)
	want := map[string]map[string]bool{
		"sync_research":    {"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		"search_brain":     {"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		"delete_entry":     {"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true, "openWorldHint": false},
		"get_thread":       {"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		"correct_entry":    {"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true, "openWorldHint": false},
		"prepare_meeting":  {"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		"get_team_context": {"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
	}
	scopes := map[string][]any{"sync_research": {"read", "write"}, "search_brain": {"read"}, "delete_entry": {"read", "write"},
		"get_thread": {"read"}, "correct_entry": {"read", "write"}, "prepare_meeting": {"read"}, "get_team_context": {"read"}}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		if scopes[name] == nil {
			t.Errorf("tool %s is not checked here: add its annotations and scopes", name)
		}
		ann, _ := tool["annotations"].(map[string]any)
		if tool["title"] == nil || ann["title"] == nil {
			t.Errorf("%s has no title", name)
		}
		for hint, v := range want[name] {
			got, present := ann[hint]
			if !present || got != v {
				t.Errorf("%s %s = %v (present %v), want %v", name, hint, got, present, v)
			}
		}
		meta, _ := tool["_meta"].(map[string]any)
		schemes, _ := meta["securitySchemes"].([]any)
		if len(schemes) != 1 || schemes[0].(map[string]any)["type"] != "oauth2" ||
			!slices.Equal(schemes[0].(map[string]any)["scopes"].([]any), scopes[name]) {
			t.Errorf("%s _meta.securitySchemes = %v", name, meta["securitySchemes"])
		}
		in := tool["inputSchema"].(map[string]any)
		if ap, ok := in["additionalProperties"]; ok {
			t.Errorf("%s inputSchema.additionalProperties = %v, want unset", name, ap)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Fatalf("tools missing from tools/list: %v", want)
	}
}

// The sync_research schema follows the capture mode: ask mode offers no
// share argument and its description says everything is shared.
func TestSchemaFollowsMode(t *testing.T) {
	for _, c := range []struct {
		mode      string
		withShare bool
	}{{"", false}, {ModeAsk, false}, {ModeAsked, true}} {
		e := newEnv(t, c.mode)
		cs := e.session(e.connect("ada", "read write"), "")
		m, _ := ModeFor(c.mode, org.Org{})
		if cs.InitializeResult().Instructions != m.Instructions {
			t.Fatalf("mode %q: wrong instructions", c.mode)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := cs.ListTools(ctx, nil)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range res.Tools {
			if tool.Name != "sync_research" {
				continue
			}
			b, _ := json.Marshal(tool.InputSchema)
			var s struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			}
			_ = json.Unmarshal(b, &s)
			_, has := s.Properties["share"]
			if has != c.withShare || tool.Description != m.Sync {
				t.Fatalf("mode %q: share offered %v, description %q", c.mode, has, tool.Description)
			}
			if c.withShare && !strings.Contains(string(b), `"required":["entries","share"]`) {
				t.Fatalf("mode %q: share not required: %s", c.mode, b)
			}
			if _, ok := s.Properties["conversation_key"]; !ok {
				t.Fatalf("mode %q: no conversation_key", c.mode)
			}
		}
	}
	if _, err := ModeFor("bogus", org.Org{}); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

// DNS rebinding: Host must be the public host or loopback, and an Origin,
// when sent, must be allowed. A proxy on the same machine that forwards the
// public Host to a loopback listener passes (the SDK's own check would 403
// it).
func TestGuard(t *testing.T) {
	e := newEnv(t, "")
	tok := e.connect("ada", "read write")
	h := e.router
	viaProxy := func(host, origin, auth string) int {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Host = host
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("MCP-Protocol-Version", "2025-06-18")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for _, c := range []struct {
		name, host, origin, auth string
		want                     int
	}{
		{"public host through a proxy", "nomiso.example.com", "", tok, 200},
		{"public host with port", "nomiso.example.com:443", "", tok, 200},
		{"loopback host", "127.0.0.1:8080", "", tok, 200},
		{"public host, no token", "nomiso.example.com", "", "", 401},
		{"rebound host", "evil.example", "", tok, 403},
		{"rebound host, no token", "evil.example", "", "", 403},
		{"own origin", "nomiso.example.com", publicURL, tok, 200},
		{"claude origin", "nomiso.example.com", "https://claude.ai", tok, 200},
		{"foreign origin", "nomiso.example.com", "https://evil.example", tok, 403},
		{"loopback origin on a public server", "nomiso.example.com", "http://localhost:6274", tok, 403},
	} {
		if got := viaProxy(c.host, c.origin, c.auth); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	if !strings.Contains(e.logText(), `refused Host "evil.example"`) {
		t.Fatalf("refused Host not logged: %s", e.logText())
	}
	// A refused Origin is logged too, the origin only, so a real client whose
	// calls carry an unexpected Origin can be spotted and allowed.
	for _, o := range []string{`refused Origin "https://evil.example"`, `refused Origin "http://localhost:6274"`} {
		if !strings.Contains(e.logText(), o) {
			t.Fatalf("%s not logged: %s", o, e.logText())
		}
	}
	if strings.Contains(e.logText(), tok) {
		t.Fatal("a token was logged")
	}
}

func TestEmptyResultsOverTheWire(t *testing.T) {
	e := newEnv(t, "")
	cs := e.session(e.connect("ada", "read write"), "")
	out := ok[SearchOutput](t, cs, "search_brain", map[string]any{"query": "nothing matches this"})
	if out.Results == nil || len(out.Results) != 0 || out.Note == "" {
		t.Fatalf("empty search = %+v", out)
	}
	res := call(t, cs, "search_brain", map[string]any{"query": ""})
	b, _ := json.Marshal(res.StructuredContent)
	if res.IsError || !strings.Contains(string(b), `"results":[]`) {
		t.Fatalf("empty listing = %s %s", b, text(res))
	}
}
