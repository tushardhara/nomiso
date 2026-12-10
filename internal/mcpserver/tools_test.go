package mcpserver

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/store"
)

// Fake keys are assembled at run time so no key shape sits in the source.
var fakeGitHubToken = "gh" + "p_" + strings.Repeat("aB3dE6", 6)

func TestEntryLimits(t *testing.T) {
	e := newEnv(t, ModeAsk)
	cs := e.session(e.connect("ada", "read write"), "")
	var eleven []map[string]any
	for i := range 11 {
		eleven = append(eleven, entry("finding", "observation", "Entry "+string(rune('a'+i)), "b"))
	}
	for name, args := range map[string]map[string]any{
		"11 entries":    syncArgs(eleven...),
		"no entries":    syncArgs(),
		"bad kind":      syncArgs(entry("rumour", "observation", "t", "b")),
		"bad evidence":  syncArgs(entry("finding", "approved_decision", "t", "b")),
		"empty body":    syncArgs(entry("finding", "observation", "t", "   ")),
		"empty title":   syncArgs(entry("finding", "observation", "", "b")),
		"long title":    syncArgs(entry("finding", "observation", strings.Repeat("x", 141), "b")),
		"long body":     syncArgs(entry("finding", "observation", "t", strings.Repeat("x", 1501))),
		"long detail":   syncArgs(with(entry("finding", "observation", "t", "b"), "detail", strings.Repeat("x", 8001))),
		"long chat key": with(syncArgs(entry("finding", "observation", "t", "b")), "conversation_key", strings.Repeat("k", 129)),
	} {
		if msg := refused(t, cs, "sync_research", args); msg == "" {
			t.Errorf("%s: empty error", name)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("entries stored: %d", n)
	}
	// Ten is fine; thread_hint (a hint for job place) and relates_to
	// (unused) are accepted and unchecked but for secrets.
	ten := syncArgs(eleven[:10]...)
	ten["entries"].([]any)[0] = with(eleven[0], "thread_hint", "pricing", "relates_to", []any{map[string]any{"entry_id": 1, "relation": "hates"}})
	if out := ok[SyncOutput](t, cs, "sync_research", ten); len(out.Entries) != 10 {
		t.Fatalf("10 entries: %+v", out)
	}
}

func TestRepeatedCallReturnsOriginalResult(t *testing.T) {
	e := newEnv(t, ModeAsk)
	cs := e.session(e.connect("ada", "read write"), "")
	args := syncArgs(entry("finding", "observation", "Repeat me", "b"), entry("decision", "observation", "Keep the free tier", "Proposed."))
	first := ok[SyncOutput](t, cs, "sync_research", args)
	again := ok[SyncOutput](t, cs, "sync_research", args)
	if first.Repeated || !again.Repeated || len(again.Entries) != 2 ||
		again.Entries[0].ID != first.Entries[0].ID || again.Entries[1].ID != first.Entries[1].ID {
		t.Fatalf("first %+v\nagain %+v", first, again)
	}
	if !first.Entries[1].ProposedDecision || !again.Entries[1].ProposedDecision {
		t.Fatalf("decision not marked proposed: %+v", again.Entries[1])
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries = %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures`); n != 1 {
		t.Fatalf("captures = %d", n)
	}
	// Changed content is a new request.
	args["entries"].([]any)[0] = entry("finding", "observation", "Repeat me", "a different body")
	if out := ok[SyncOutput](t, cs, "sync_research", args); out.Repeated {
		t.Fatalf("changed request treated as a repeat: %+v", out)
	}
}

// Ask mode: every save is shared at once (consent explicit, shared_at set
// by the server) and another member finds it straight away. A draft is
// refused, not shared.
func TestAskModeSavesShared(t *testing.T) {
	e := newEnv(t, "")
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	out := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "Onboarding drop-off at pricing", "Made-up funnel.")),
		"conversation_key", "chat-1"))
	if out.Entries[0].Status != store.StatusShared || !strings.Contains(out.Note, "shared with the team") {
		t.Fatalf("ask-mode save = %+v", out)
	}
	var sharedAt *string
	var consent, source string
	if err := e.st.DB.QueryRow(`SELECT e.shared_at, c.consent, c.source FROM entries e JOIN captures c ON c.id = e.capture_id WHERE e.id = ?`,
		out.Entries[0].ID).Scan(&sharedAt, &consent, &source); err != nil {
		t.Fatal(err)
	}
	if sharedAt == nil || *sharedAt != e.st.Now() || consent != store.ConsentExplicit || source != "claude-chat" {
		t.Fatalf("shared_at %v, consent %s, source %s", sharedAt, consent, source)
	}
	found := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "onboarding pricing"})
	if len(found.Results) != 1 || found.Results[0].Author != "ada" || found.Results[0].Date != *sharedAt {
		t.Fatalf("bo's search right after = %+v", found)
	}

	msg := refused(t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "Unasked save", "b")), "share", "draft"))
	if !strings.Contains(msg, "Share this chat with Nōmiso?") {
		t.Fatalf("draft refusal = %q", msg)
	}
	for _, v := range []string{"Draft", "private", "later"} {
		refused(t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "Unasked save", "b")), "share", v))
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE status = 'draft' OR title = 'Unasked save'`); n != 0 {
		t.Fatalf("draft stored in ask mode")
	}
	// share "now" is harmless in ask mode.
	if out := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "Explicit now", "b")), "share", "now")); out.Entries[0].Status != store.StatusShared {
		t.Fatalf("share now in ask mode: %+v", out)
	}
}

// Asked mode (Appendix A): share "now" is shared with shared_at and consent
// explicit; "draft" is a draft with no shared_at and consent none.
func TestAskedModeShareAndDraft(t *testing.T) {
	e := newEnv(t, ModeAsked)
	cs := e.session(e.connect("ada", "read write"), "")
	now := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Shared now", "b")), "share", "now"))
	draft := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Saved unasked", "b")), "share", "draft"))
	if now.Entries[0].Status != store.StatusShared || draft.Entries[0].Status != store.StatusDraft || !strings.Contains(draft.Note, "drafts") {
		t.Fatalf("now %+v, draft %+v", now, draft)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries e JOIN captures c ON c.id = e.capture_id
		WHERE e.id = ? AND e.shared_at IS NOT NULL AND c.consent = 'explicit'`, now.Entries[0].ID); n != 1 {
		t.Fatal("shared entry without shared_at or explicit consent")
	}
	if n := e.count(`SELECT COUNT(*) FROM entries e JOIN captures c ON c.id = e.capture_id
		WHERE e.id = ? AND e.shared_at IS NULL AND c.consent = 'none'`, draft.Entries[0].ID); n != 1 {
		t.Fatal("draft with shared_at or consent other than none")
	}
	if msg := refused(t, cs, "sync_research", syncArgs(entry("finding", "observation", "No share", "b"))); msg == "" {
		t.Fatal("missing share accepted in asked mode")
	}
	// "nomiso sync" later in the same chat, after the assistant saved a draft
	// from it unasked: the user has now asked, so that draft is shared, with
	// shared_at set then, and the result says so. No second entry is made.
	d := with(syncArgs(entry("finding", "observation", "Chat finding", "b")), "share", "draft", "conversation_key", "c1")
	drafted := ok[SyncOutput](t, cs, "sync_research", d)
	e.advance(time.Minute)
	n := ok[SyncOutput](t, cs, "sync_research", with(d, "share", "now"))
	if got := n.Entries[0]; got.ID != drafted.Entries[0].ID || !got.AlreadySaved || !got.SharedNow || got.Status != store.StatusShared {
		t.Fatalf("now after draft = %+v", n)
	}
	if !strings.Contains(n.Note, "1 were saved earlier from this chat as drafts and are now shared with the team") {
		t.Fatalf("note = %q", n.Note)
	}
	if c := e.count(`SELECT COUNT(*) FROM entries WHERE id = ? AND status = 'shared' AND shared_at = ?`, drafted.Entries[0].ID, e.st.Now()); c != 1 {
		t.Fatal("draft not shared, or shared_at not the time it was shared")
	}
	if c := e.count(`SELECT COUNT(*) FROM entries WHERE title = 'Chat finding'`); c != 1 {
		t.Fatalf("entries titled Chat finding = %d", c)
	}
	bo := e.session(e.connect("bo", "read write"), "")
	if got := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "chat finding"}); len(got.Results) != 1 {
		t.Fatalf("bo's search for the shared draft = %+v", got)
	}
	// A draft call after that changes nothing back.
	again := ok[SyncOutput](t, cs, "sync_research", with(d, "source_ref", "Same chat, renamed"))
	if got := again.Entries[0]; !got.AlreadySaved || got.SharedNow || got.Status != store.StatusShared {
		t.Fatalf("draft after the share = %+v", again)
	}
}

func TestConversationKeyDuplicates(t *testing.T) {
	e := newEnv(t, ModeAsk)
	cs := e.session(e.connect("ada", "read write"), "")
	first := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Cache cuts p95 latency", "First.")), "conversation_key", "chat-7"))
	second := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(
		entry("finding", "tested", "cache cuts p95 latency!", "Second, reworded body."),
		entry("question", "observation", "Is SQLite enough?", "New.")), "conversation_key", "chat-7"))
	if !second.Entries[0].AlreadySaved || second.Entries[0].ID != first.Entries[0].ID || second.Entries[1].AlreadySaved {
		t.Fatalf("second = %+v", second)
	}
	if !strings.Contains(second.Note, "1 were already saved") {
		t.Fatalf("note = %q", second.Note)
	}
	// Same title, other kind: not the same entry. Other chat: not either.
	other := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("hypothesis", "ai_suggestion", "Cache cuts p95 latency", "b")), "conversation_key", "chat-7"))
	elsewhere := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Cache cuts p95 latency", "b")), "conversation_key", "chat-8"))
	none := ok[SyncOutput](t, cs, "sync_research", syncArgs(entry("finding", "observation", "Cache cuts p95 latency", "no key")))
	if other.Entries[0].AlreadySaved || elsewhere.Entries[0].AlreadySaved || none.Entries[0].AlreadySaved {
		t.Fatalf("false duplicates: %+v %+v %+v", other, elsewhere, none)
	}
	if n := e.count(`SELECT COUNT(*) FROM captures WHERE conversation_key = 'chat-7'`); n != 3 {
		t.Fatalf("captures with chat-7 = %d", n)
	}
}

func TestSecretsRejected(t *testing.T) {
	e := newEnv(t, ModeAsk)
	cs := e.session(e.connect("ada", "read write"), "")
	for name, args := range map[string]map[string]any{
		"body":       syncArgs(entry("finding", "tested", "Key", "use "+fakeGitHubToken+" for the demo")),
		"title":      syncArgs(entry("finding", "tested", "Token "+fakeGitHubToken, "b")),
		"detail":     syncArgs(with(entry("finding", "tested", "t", "b"), "detail", "password=hunter22")),
		"source_ref": with(syncArgs(entry("finding", "tested", "t", "b")), "source_ref", "chat with "+fakeGitHubToken),
		"chat key":   with(syncArgs(entry("finding", "tested", "t", "b")), "conversation_key", fakeGitHubToken),
	} {
		msg := refused(t, cs, "sync_research", args)
		if !strings.Contains(msg, "credential") || strings.Contains(msg, fakeGitHubToken) || strings.Contains(msg, "hunter22") {
			t.Errorf("%s: refusal = %q", name, msg)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 0 {
		t.Fatalf("entries with secrets stored: %d", n)
	}
	// "risk-free" is a word, not an sk- key.
	out := ok[SyncOutput](t, cs, "sync_research", syncArgs(entry("hypothesis", "ai_suggestion", "Risk-free trial", "A risk-free trial may lift sign-ups.")))
	if out.Entries[0].Status != store.StatusShared {
		t.Fatalf("risk-free = %+v", out)
	}
}

func TestWithdrawal(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	out := ok[SyncOutput](t, ada, "sync_research", syncArgs(with(entry("finding", "tested", "Vendor cold starts", "Claimed under 50 ms."), "detail", "Method: vendor blog")))
	id := out.Entries[0].ID
	if got := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "vendor cold starts"}); len(got.Results) != 1 {
		t.Fatalf("before: %+v", got)
	}
	del := ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": id})
	if del.ID != id || del.Status != store.StatusWithdrawn {
		t.Fatalf("delete = %+v", del)
	}
	if r := e.row(id); r.Status != store.StatusWithdrawn || r.Title != "" || r.Body != "" || r.Detail != nil {
		t.Fatalf("after: %+v", r)
	}
	for _, q := range []string{"vendor", "cold starts", "blog", ""} {
		for _, cs := range []*mcp.ClientSession{ada, bo} {
			got := ok[SearchOutput](t, cs, "search_brain", map[string]any{"query": q})
			for _, r := range got.Results {
				if r.ID == id {
					t.Fatalf("withdrawn entry found by %q: %+v", q, r)
				}
			}
		}
	}
	again := ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": id})
	if !strings.Contains(again.Note, "already withdrawn") {
		t.Fatalf("second delete = %+v", again)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'entry.withdraw' AND via = 'mcp' AND target LIKE ?`, "entry "+strconv.FormatInt(id, 10)+": %"); n != 1 {
		t.Fatalf("withdraw audit rows = %d", n)
	}
}

// Withdrawn stays withdrawn (ask mode, the default): the next cumulative
// sync from the same chat sends the withdrawn entry again beside a new one.
// It is reported as withdrawn, without its text, and is not saved or shared.
func TestWithdrawnStaysWithdrawn(t *testing.T) {
	e := newEnv(t, "")
	ada := e.session(e.connect("ada", "read write"), "")
	bo := e.session(e.connect("bo", "read write"), "")
	plan := entry("finding", "observation", "Churn secret plan", "Made-up plan.")
	first := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(plan), "conversation_key", "c1"))
	id := first.Entries[0].ID
	ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": id})

	again := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(plan, entry("question", "observation", "Who owns retention?", "New.")),
		"conversation_key", "c1"))
	if w := again.Entries[0]; w.ID != id || !w.Withdrawn || !w.AlreadySaved || w.Status != store.StatusWithdrawn || w.Title != "" {
		t.Fatalf("withdrawn entry sent again = %+v", w)
	}
	if n := again.Entries[1]; n.Withdrawn || n.AlreadySaved || n.Status != store.StatusShared {
		t.Fatalf("new entry = %+v", n)
	}
	if !strings.Contains(again.Note, "Saved 1 entries") || !strings.Contains(again.Note, "1 were withdrawn earlier and were not saved again") {
		t.Fatalf("note = %q", again.Note)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE title = 'Churn secret plan'`); n != 0 {
		t.Fatalf("withdrawn entry stored again: %d rows", n)
	}
	if got := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "secret plan"}); len(got.Results) != 0 {
		t.Fatalf("bo finds the withdrawn entry: %+v", got)
	}
}

// The same rule for an identical replay, which is answered from the first
// call's result before anything else: after a withdrawal it reports the
// entry as withdrawn, plainly, not as saved.
func TestReplayAfterWithdrawal(t *testing.T) {
	e := newEnv(t, "")
	ada := e.session(e.connect("ada", "read write"), "")
	args := syncArgs(entry("finding", "observation", "Churn secret plan", "Made-up plan."), entry("question", "observation", "Who owns retention?", "New."))
	first := ok[SyncOutput](t, ada, "sync_research", args)
	ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": first.Entries[0].ID})

	again := ok[SyncOutput](t, ada, "sync_research", args)
	if w := again.Entries[0]; !again.Repeated || w.ID != first.Entries[0].ID || !w.Withdrawn || w.Status != store.StatusWithdrawn || w.Title != "" {
		t.Fatalf("replay after withdrawal = %+v", again)
	}
	if again.Entries[1].Withdrawn || again.Entries[1].Status != store.StatusShared {
		t.Fatalf("other entry = %+v", again.Entries[1])
	}
	if !strings.Contains(again.Note, "nothing new was saved") || !strings.Contains(again.Note, "1 were withdrawn earlier and were not saved again") {
		t.Fatalf("note = %q", again.Note)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries = %d", n)
	}
}

// "What is bo working on?": person, since and an empty query.
func TestSearchPersonSinceAndRecent(t *testing.T) {
	e := newEnv(t, ModeAsk)
	// The test spans days; these tokens outlive the hour an access token has.
	ada := e.session(e.credentialFor("ada", store.KindOAuthAccess, "read write", mcpURL, 30*24*time.Hour), "")
	bo := e.session(e.credentialFor("bo", store.KindOAuthAccess, "read write", mcpURL, 30*24*time.Hour), "")
	save := func(cs *mcp.ClientSession, title string) {
		ok[SyncOutput](t, cs, "sync_research", syncArgs(entry("finding", "observation", title, "Made-up body.")))
		e.advance(24 * time.Hour)
	}
	save(bo, "Bo old pricing work")       // 9 Dec
	save(ada, "Ada caching work")         // 10 Dec
	save(bo, "Bo interview notes")        // 11 Dec
	save(bo, "Bo newest load test notes") // 12 Dec

	recent := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "", "person": "Bo"})
	if got := resultTitles(recent); strings.Join(got, "|") != "Bo newest load test notes|Bo interview notes|Bo old pricing work" {
		t.Fatalf("bo's recent = %v", got)
	}
	for _, r := range recent.Results {
		if r.Author != "bo" || r.Date == "" {
			t.Fatalf("result without author or date: %+v", r)
		}
	}
	since := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "", "person": "bo", "since": "2026-12-11"})
	if got := resultTitles(since); len(got) != 2 {
		t.Fatalf("since 11 Dec = %v", got)
	}
	team := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "", "limit": 2})
	if got := resultTitles(team); strings.Join(got, "|") != "Bo newest load test notes|Bo interview notes" {
		t.Fatalf("team recent, limit 2 = %v", got)
	}
	// "work" is in one title by each; the PRD's author filter narrows it.
	if all := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "work"}); len(all.Results) != 2 {
		t.Fatalf("work, anyone = %v", resultTitles(all))
	}
	words := ok[SearchOutput](t, bo, "search_brain", map[string]any{"query": "work", "author": "ada"})
	if got := resultTitles(words); len(got) != 1 || got[0] != "Ada caching work" || words.Results[0].Match == "" {
		t.Fatalf("author alias with words = %+v", words)
	}
	if msg := refused(t, ada, "search_brain", map[string]any{"query": "", "person": "zed"}); !strings.Contains(msg, "ada, bo, cy") {
		t.Fatalf("unknown person = %q", msg)
	}
	for _, args := range []map[string]any{
		{"query": "", "since": "last tuesday"},
		{"query": "", "kind": "rumour"},
		{"query": "", "only": "conflicts"},
	} {
		refused(t, ada, "search_brain", args)
	}
	if many := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "", "limit": 500}); len(many.Results) != 4 {
		t.Fatalf("limit 500 = %d results", len(many.Results))
	}
	// Searches are audited privately, without the words searched for.
	var target string
	if err := e.st.DB.QueryRow(`SELECT target FROM audit WHERE action = 'entry.search' ORDER BY id DESC LIMIT 1`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(target, "notes") || !strings.HasSuffix(target, "results") {
		t.Fatalf("search audit target = %q", target)
	}
}

func TestSourceFor(t *testing.T) {
	for _, c := range []struct {
		id, name, ua string
		redirects    []string
		want         string
	}{
		{claudeCodeClientID, "Claude Code", "", []string{"http://localhost/callback"}, "claude-code"},
		{"https://chatgpt.com/oauth/client.json", "ChatGPT", "", []string{"https://chatgpt.com/connector_platform_oauth_redirect"}, "chatgpt"},
		{"dcr-123", "ChatGPT", "", []string{"https://chatgpt.com/connector/oauth/abc"}, "chatgpt"},
		{"https://claude.ai/oauth/mcp-client", "Claude", "", []string{claudeCB}, "claude-chat"},
		{"dcr-456", "Claude", "", []string{claudeCB}, "claude-chat"},
		{"dcr-789", "Codex", "", []string{"http://127.0.0.1/cb"}, "codex"},
		{"dcr-790", "local tool", "codex_cli_rs/0.171.0", []string{"http://127.0.0.1/cb"}, "codex"},
		{"dcr-791", "MCP Inspector", "", []string{"http://localhost:6274/cb"}, "cli"},
		// What the server checked (hosts) wins over what the client says.
		{"dcr-792", "Claude Code", "claude-code/2.1", []string{claudeCB}, "claude-chat"},
		{"dcr-793", "Codex", "", []string{"https://chatgpt.com/connector_platform_oauth_redirect"}, "chatgpt"},
		{"dcr-794", "Claude Code", "", []string{"http://localhost/callback"}, "claude-code"},
		{"", "", "", nil, "cli"},
	} {
		got := sourceFor(c.id, store.OAuthClient{ID: c.id, Name: c.name, RedirectURIs: c.redirects}, c.ua)
		if got != c.want {
			t.Errorf("sourceFor(%q, %q, %q) = %s, want %s", c.id, c.name, c.ua, got, c.want)
		}
	}
}

func TestDedupeKey(t *testing.T) {
	if dedupeKey("finding", "Cache cuts p95 latency!") != dedupeKey("finding", "  cache CUTS p95   latency ") {
		t.Fatal("same title, different case and punctuation, not equal")
	}
	if dedupeKey("finding", "Cache") == dedupeKey("question", "Cache") || dedupeKey("finding", "Cache a") == dedupeKey("finding", "Cache b") {
		t.Fatal("different entries share a key")
	}
}

func resultTitles(o SearchOutput) []string {
	var out []string
	for _, r := range o.Results {
		out = append(out, r.Title)
	}
	return out
}
