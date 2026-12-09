package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

func entry(title string) NewEntry {
	return NewEntry{Kind: "finding", Evidence: "observation", Title: title, Body: "Body of " + title + "."}
}

// titles returns the sorted titles of author's entries visible to author.
func titles(s *Store, author, query string) []string {
	var out []string
	for _, e := range s.Search(author, SearchQuery{Query: query, Author: author, Limit: 25}) {
		out = append(out, e.Title+"/"+e.Status)
	}
	sort.Strings(out)
	return out
}

func mustSync(t *testing.T, s *Store, author, share, key string, es ...NewEntry) []Entry {
	t.Helper()
	out, err := s.Sync(author, share, "chat", key, es)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDraftsReplacedByConversationKey(t *testing.T) {
	s := NewStore(time.Now)
	mustSync(t, s, "tushar", "draft", "k1", entry("zeta alpha"), entry("zeta beta"))
	mustSync(t, s, "tushar", "draft", "k1", entry("zeta alpha two"), entry("zeta gamma"))
	if got, want := titles(s, "tushar", "zeta"), []string{"zeta alpha two/draft", "zeta gamma/draft"}; !equal(got, want) {
		t.Fatalf("after replace: %v, want %v", got, want)
	}

	// The same content resent after a replace comes back, without a copy.
	before := len(s.entries)
	again := mustSync(t, s, "tushar", "draft", "k1", entry("zeta alpha"))
	if len(s.entries) != before || again[0].ID != 1 || again[0].Status != statusDraft {
		t.Fatalf("resend after replace: %d entries (was %d), returned %+v", len(s.entries), before, again)
	}
	if got, want := titles(s, "tushar", "zeta"), []string{"zeta alpha/draft"}; !equal(got, want) {
		t.Fatalf("after resend: %v, want %v", got, want)
	}

	// Another key, another author and a keyless draft are left alone.
	mustSync(t, s, "tushar", "draft", "k2", entry("zeta other chat"))
	mustSync(t, s, "akshay", "draft", "k1", entry("zeta akshay"))
	mustSync(t, s, "tushar", "draft", "", entry("zeta no key"))
	mustSync(t, s, "tushar", "draft", "", entry("zeta no key two"))
	mustSync(t, s, "tushar", "draft", "k1", entry("zeta delta"))
	want := []string{"zeta delta/draft", "zeta no key two/draft", "zeta no key/draft", "zeta other chat/draft"}
	if got := titles(s, "tushar", "zeta"); !equal(got, want) {
		t.Fatalf("tushar's drafts: %v, want %v", got, want)
	}
	if got := titles(s, "akshay", "zeta"); !equal(got, []string{"zeta akshay/draft"}) {
		t.Fatalf("akshay's drafts: %v", got)
	}
}

func TestNowSharesTheConversation(t *testing.T) {
	s := NewStore(time.Now)
	mustSync(t, s, "tushar", "draft", "k1", entry("omega one"))
	mustSync(t, s, "tushar", "draft", "k2", entry("omega elsewhere"))
	mustSync(t, s, "tushar", "now", "k1", entry("omega two"))
	var got []string
	for _, e := range s.Search("akhil", SearchQuery{Query: "omega"}) {
		got = append(got, e.Title)
	}
	sort.Strings(got)
	if want := []string{"omega one", "omega two"}; !equal(got, want) {
		t.Fatalf("akhil sees %v, want %v (k2's draft stays private)", got, want)
	}
	// A "now" resend of a keyless draft shares it too.
	mustSync(t, s, "tushar", "draft", "", entry("omega keyless"))
	mustSync(t, s, "tushar", "now", "", entry("omega keyless"))
	if hits := s.Search("akhil", SearchQuery{Query: "keyless"}); len(hits) != 1 || hits[0].Status != statusShared {
		t.Fatalf("keyless resend with now: %+v", hits)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// readLog returns every record in a JSONL file.
func readLog(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad log line %q: %v", sc.Text(), err)
		}
		out = append(out, m)
	}
	return out
}

func TestCallLogHasNoTypingFields(t *testing.T) {
	e := newStubEnvVariant(t, "auto")
	cs := e.connect(t, oauthFlow(t, e.mux, "tushar", "tushar-test-passphrase").AccessToken)

	callTool(t, cs, "search_brain", map[string]any{"query": "pricing drop-off", "conversation_key": "pricing-chat"})
	draft := syncArgs(map[string]any{"share": "draft", "conversation_key": "pricing-chat"})
	if res := callTool(t, cs, "sync_research", draft); res.IsError {
		t.Fatalf("draft sync failed: %+v", res.Content)
	}
	// Rejected by the schema (bad kind): share and key are still logged.
	bad := syncArgs(map[string]any{"share": "now", "conversation_key": "pricing-chat"})
	bad["entries"] = []map[string]any{{"kind": "rumour", "evidence": "observation", "title": "t", "body": "b"}}
	if res := callTool(t, cs, "sync_research", bad); !res.IsError {
		t.Fatal("bad kind accepted")
	}

	var calls []map[string]any
	for _, r := range readLog(t, e.callsLog) {
		if r["tool"] != nil {
			calls = append(calls, r)
		}
	}
	if len(calls) != 3 {
		t.Fatalf("got %d tool call records, want 3: %v", len(calls), calls)
	}
	search, sync, rejected := calls[0], calls[1], calls[2]
	if search["query"] != "pricing drop-off" || search["conversation_key"] != "pricing-chat" || search["variant"] != "auto" || search["user"] != "tushar" {
		t.Fatalf("search record = %v", search)
	}
	if _, ok := search["share"]; ok {
		t.Fatalf("search record has share: %v", search)
	}
	if sync["share"] != "draft" || sync["conversation_key"] != "pricing-chat" || sync["entries"] != float64(1) || sync["outcome"] != "ok" {
		t.Fatalf("sync record = %v", sync)
	}
	if _, ok := sync["query"]; ok {
		t.Fatalf("sync record has query: %v", sync)
	}
	if rejected["outcome"] != "tool_error" || rejected["share"] != "now" || rejected["conversation_key"] != "pricing-chat" || rejected["entries"] != float64(1) {
		t.Fatalf("rejected record = %v", rejected)
	}
	// Entry text never reaches the log.
	raw, _ := os.ReadFile(e.callsLog)
	if strings.Contains(string(raw), "could not find the annual plan") {
		t.Fatal("calls.jsonl holds entry text")
	}
}

func TestVariantServedAndLogged(t *testing.T) {
	for _, name := range variantNames() {
		t.Run(name, func(t *testing.T) {
			e := newStubEnvVariant(t, name)
			cs := e.connect(t, oauthFlow(t, e.mux, "akhil", "akhil-test-passphrase").AccessToken)
			v := variants[name]
			if got := cs.InitializeResult().Instructions; got != v.Instructions {
				t.Fatalf("instructions = %q, want variant %s", got, name)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			res, err := cs.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, tool := range res.Tools {
				want := map[string]string{"sync_research": v.SyncDesc, "search_brain": v.SearchDesc}[tool.Name]
				if tool.Description != want {
					t.Errorf("%s description is not variant %s's", tool.Name, name)
				}
			}
			callTool(t, cs, "search_brain", map[string]any{"query": "pricing"})

			methods := map[string]int{}
			for _, r := range readLog(t, e.callsLog) {
				if r["variant"] != name {
					t.Errorf("record without variant %s: %v", name, r)
				}
				if m, ok := r["rpc_method"].(string); ok {
					methods[m]++
					if r["user"] != "akhil" {
						t.Errorf("%s record user = %v", m, r["user"])
					}
				}
			}
			// One handshake from connect (the SDK's own client sends
			// server/discover, older clients initialize): a stateless
			// tools/call must not add a synthetic one.
			if methods["initialize"]+methods["server/discover"] != 1 || methods["tools/list"] != 1 {
				t.Fatalf("logged methods = %v, want one handshake and one tools/list", methods)
			}
		})
	}
}

func TestVariantsSayTheRules(t *testing.T) {
	if _, err := lookupVariant("nagging"); err == nil {
		t.Fatal("unknown variant accepted")
	}
	type rules struct{ instr, sync, search []string }
	for name, want := range map[string]rules{
		"asked": {instr: []string{"Do not sync without being asked"}},
		"auto": {
			instr:  []string{`share set to "draft" in the same turn, without being asked`, "conversation_key", "personal topics"},
			sync:   []string{"without being asked", `share "draft"`, "replaces", "conversation_key", "personal topics"},
			search: []string{"at the start of every conversation", "conversation_key", "personal topics"},
		},
		"ask-once": {
			instr:  []string{"Share this chat with Nōmiso? (yes / no)", "not even search_brain", `share set to "now"`, "never call any Nōmiso tool", "conversation_key", "personal topics"},
			sync:   []string{"Share this chat with Nōmiso? (yes / no)", "Ask it once", "only after the user answered yes", `share "now"`, "Never call it after the user answered no", "conversation_key", "personal topics"},
			search: []string{"only after the user answered yes", "conversation_key", "personal topics"},
		},
		"click": {
			instr:  []string{"Do not ask the user whether to share", "declines", "Do not call search_brain before", "conversation_key", "personal topics"},
			sync:   []string{"without asking first", "approval prompt", "declined", "conversation_key", "personal topics"},
			search: []string{"only after the user approved", "conversation_key", "personal topics"},
		},
	} {
		v := variants[name]
		for _, c := range []struct {
			what, text string
			want       []string
		}{{"instructions", v.Instructions, want.instr}, {"sync_research description", v.SyncDesc, want.sync}, {"search_brain description", v.SearchDesc, want.search}} {
			for _, w := range c.want {
				if !strings.Contains(c.text, w) {
					t.Errorf("%s %s lacks %q", name, c.what, w)
				}
			}
		}
	}
}

// An older client's initialize (no server/discover) is logged with its
// protocol version and client name.
func TestInitializeLogged(t *testing.T) {
	e := newStubEnvVariant(t, "ask-once")
	tok := oauthFlow(t, e.mux, "tushar", "tushar-test-passphrase")
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-ai","version":"0.1.0"}}}`
	req, err := http.NewRequest("POST", e.srv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || out.Result.Instructions != variants["ask-once"].Instructions {
		t.Fatalf("initialize: status %d, err %v, instructions %.40q", resp.StatusCode, err, out.Result.Instructions)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lastLine(t, e.callsLog)), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["rpc_method"] != "initialize" || rec["variant"] != "ask-once" || rec["protocol_version"] != "2025-06-18" || rec["client_info"] != "claude-ai 0.1.0" || rec["user"] != "tushar" {
		t.Fatalf("initialize record = %v", rec)
	}
}
