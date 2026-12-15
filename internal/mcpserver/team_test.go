package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/store"
)

type teamFix struct {
	tokens                     map[string]string
	sessions                   map[string]*mcp.ClientSession
	finding, decision, quest   int64
	gone, adaDraft, boDraft    int64
	draftWords, withdrawnWords []string
}

// teamSeed shares and drafts entries through sync_research in asked mode:
// ada shares a pricing finding, a proposed decision and a finding she then
// withdraws, and saves a draft; bo shares a question and saves a draft; cy
// only saves a draft, then searches.
func teamSeed(t *testing.T, e *env) teamFix {
	t.Helper()
	f := teamFix{tokens: map[string]string{}, sessions: map[string]*mcp.ClientSession{}}
	for _, n := range []string{"ada", "bo", "cy"} {
		f.tokens[n] = e.credential(n, "oauth_access", "read write", mcpURL)
		f.sessions[n] = e.session(f.tokens[n], "")
	}
	sync := func(name, share, key string, entries ...map[string]any) SyncOutput {
		t.Helper()
		return ok[SyncOutput](t, f.sessions[name], "sync_research", with(syncArgs(entries...), "share", share, "conversation_key", key))
	}
	a := sync("ada", "now", "a1", entry("finding", "tested", "Annual pricing lifts conversion 12%", "Measured on the paywall."),
		entry("decision", "observation", "Make annual the default plan", "Proposed."),
		entry("finding", "observation", "Zebra plan nobody should see", "Withdrawn soon."))
	f.finding, f.decision, f.gone = a.Entries[0].ID, a.Entries[1].ID, a.Entries[2].ID
	f.adaDraft = sync("ada", "draft", "a2", entry("finding", "ai_suggestion", "Quokka pricing idea ada kept to herself", "Draft.")).Entries[0].ID
	f.quest = sync("bo", "now", "b1", entry("question", "observation", "Does annual pricing hurt refunds", "Open.")).Entries[0].ID
	f.boDraft = sync("bo", "draft", "b2", entry("finding", "observation", "Walrus pricing draft by bo", "Draft.")).Entries[0].ID
	sync("cy", "draft", "c1", entry("finding", "observation", "Narwhal pricing draft by cy", "Draft."))
	if out := ok[DeleteOutput](t, f.sessions["ada"], "delete_entry", map[string]any{"entry_id": f.gone}); out.Status != store.StatusWithdrawn {
		t.Fatalf("withdraw: %+v", out)
	}
	ok[SearchOutput](t, f.sessions["cy"], "search_brain", map[string]any{"query": "pricing"})
	f.draftWords = []string{"Quokka", "Walrus", "Narwhal"}
	f.withdrawnWords = []string{"Zebra"}
	return f
}

// Every reader gets the same answer, byte for byte, holding shared work
// only: no draft (the reader's own included), no withdrawn entry, and
// nothing about cy's search; cy, who only saved a draft, has received no
// captures.
func TestTeamContextIsTheSameSharedPictureForEveryone(t *testing.T) {
	e := newEnv(t, ModeAsked)
	f := teamSeed(t, e)
	var first string
	for _, n := range []string{"ada", "bo", "cy"} {
		_, raw := e.rawPost(f.tokens[n], "2025-06-18", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_team_context","arguments":{}}}`)
		b, _ := json.Marshal(raw["result"])
		got := string(b)
		if first == "" {
			first = got
		} else if got != first {
			t.Fatalf("%s sees a different team context:\n%s\n%s", n, got, first)
		}
		for _, w := range append(f.draftWords, f.withdrawnWords...) {
			if strings.Contains(got, w) {
				t.Fatalf("%s's team context shows %q: %s", n, w, got)
			}
		}
	}
	out := ok[TeamOutput](t, f.sessions["cy"], "get_team_context", nil)
	if out.Days != 14 || len(out.People) != 3 {
		t.Fatalf("out = %+v", out)
	}
	ada, bo, cy := out.People[0], out.People[1], out.People[2]
	if cy.CaptureStatus != "no captures received yet" || cy.LastCapture != "" || cy.SharedInPeriod != 0 {
		t.Fatalf("cy = %+v: a draft's capture must not count", cy)
	}
	if !strings.HasPrefix(ada.CaptureStatus, "captures received; last per source: ") || ada.SharedInPeriod != 2 ||
		len(ada.RecentEntries) != 2 || len(ada.LastCaptureBySource) != 1 {
		t.Fatalf("ada = %+v", ada)
	}
	if bo.SharedInPeriod != 1 || bo.RecentEntries[0].ID != f.quest || bo.RecentEntries[0].Author != "" {
		t.Fatalf("bo = %+v", bo)
	}
	if len(out.OpenQuestions) != 1 || out.OpenQuestions[0].ID != f.quest || out.OpenQuestions[0].Author != "bo" {
		t.Fatalf("questions = %+v", out.OpenQuestions)
	}
	// A proposed decision says so, and is never shown as confirmed.
	if len(out.Decisions) != 1 || out.Decisions[0].Status != "proposed" || out.Decisions[0].ConfirmedBy != "" {
		t.Fatalf("decisions = %+v", out.Decisions)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), `"confirmed"`) || !strings.Contains(out.Note, `status "proposed" is not decided yet`) {
		t.Fatalf("a proposed decision reads as confirmed: %s", b)
	}
	if _, err := e.st.ConfirmDecision(context.Background(), store.Actor{PersonID: e.people["bo"].ID, Via: "web"}, f.decision); err != nil {
		t.Fatal(err)
	}
	out = ok[TeamOutput](t, f.sessions["ada"], "get_team_context", nil)
	if len(out.Decisions) != 1 || out.Decisions[0].Status != "confirmed" || out.Decisions[0].ConfirmedBy != "bo" {
		t.Fatalf("confirmed decision = %+v", out.Decisions)
	}
	// get_team_context writes nothing, not even an audit row.
	audits := e.count(`SELECT COUNT(*) FROM audit`)
	ok[TeamOutput](t, f.sessions["bo"], "get_team_context", map[string]any{"person": "ada", "topic": "pricing"})
	if e.count(`SELECT COUNT(*) FROM audit`) != audits {
		t.Fatal("get_team_context wrote an audit row")
	}
	if strings.Contains(e.logText(), "pricing") {
		t.Fatal("a topic was logged")
	}
}

// person (or author) narrows everything to one teammate; days has a
// default, a ceiling and a window; topic matches shared entries only.
func TestTeamContextArguments(t *testing.T) {
	e := newEnv(t, ModeAsked)
	f := teamSeed(t, e)
	cs := f.sessions["cy"]
	for _, args := range []map[string]any{{"person": "Bo"}, {"author": "bo"}} {
		out := ok[TeamOutput](t, cs, "get_team_context", args)
		if out.Person != "bo" || len(out.People) != 1 || out.People[0].Name != "bo" || len(out.Decisions) != 0 || len(out.OpenQuestions) != 1 {
			t.Fatalf("%v: %+v", args, out)
		}
	}
	if msg := refused(t, cs, "get_team_context", map[string]any{"person": "zed"}); !strings.Contains(msg, "the team is: ada, bo, cy") {
		t.Fatalf("unknown person: %s", msg)
	}

	// Days: the default, a ceiling, and the window itself. Ada's finding is
	// moved 20 days back.
	old := e.now.Add(-20 * 24 * time.Hour).UTC().Format(store.TimeLayout)
	if _, err := e.st.DB.Exec(`UPDATE entries SET shared_at = ? WHERE id = ?`, old, f.finding); err != nil {
		t.Fatal(err)
	}
	out := ok[TeamOutput](t, cs, "get_team_context", map[string]any{"days": 0})
	if out.Days != 14 || out.People[0].SharedInPeriod != 1 || out.Since != "2026-11-25T12:00:00Z" || out.Until != "2026-12-09T12:00:00Z" {
		t.Fatalf("default days: %d, ada %d, since %s", out.Days, out.People[0].SharedInPeriod, out.Since)
	}
	out = ok[TeamOutput](t, cs, "get_team_context", map[string]any{"days": 30})
	if out.Days != 30 || out.People[0].SharedInPeriod != 2 {
		t.Fatalf("30 days: %d, ada %d", out.Days, out.People[0].SharedInPeriod)
	}
	out = ok[TeamOutput](t, cs, "get_team_context", map[string]any{"days": 365})
	if out.Days != 60 || !strings.Contains(out.Note, "days is at most 60") {
		t.Fatalf("365 days: %d %q", out.Days, out.Note)
	}

	// Topic: "annual" is in ada's finding and decision and bo's question,
	// "conversion" only in ada's finding; "quokka" only in ada's own draft,
	// so even ada finds nothing with it.
	out = ok[TeamOutput](t, f.sessions["ada"], "get_team_context", map[string]any{"topic": "annual", "days": 30})
	if out.Topic != "annual" || out.People[0].SharedInPeriod != 2 || len(out.Decisions) != 1 || len(out.OpenQuestions) != 1 {
		t.Fatalf("annual = %+v", out)
	}
	out = ok[TeamOutput](t, f.sessions["ada"], "get_team_context", map[string]any{"topic": "conversion", "days": 30})
	if out.People[0].SharedInPeriod != 1 || out.People[1].SharedInPeriod != 0 || len(out.Decisions)+len(out.OpenQuestions) != 0 {
		t.Fatalf("annual = %+v", out)
	}
	out = ok[TeamOutput](t, f.sessions["ada"], "get_team_context", map[string]any{"topic": "quokka", "days": 60})
	if out.People[0].SharedInPeriod != 0 || len(out.Decisions)+len(out.OpenQuestions)+len(out.Threads) != 0 {
		t.Fatalf("a draft's word found work: %+v", out)
	}
	if msg := refused(t, cs, "get_team_context", map[string]any{"topic": "? !"}); !strings.Contains(msg, "topic has no word") {
		t.Fatalf("topic without words: %s", msg)
	}
	// A read-only connection may call it.
	ro := e.session(e.credential("ada", "oauth_access", "read", mcpURL), "")
	ok[TeamOutput](t, ro, "get_team_context", nil)

	// A disabled person is not on the team any more.
	if _, err := e.st.DisablePerson(context.Background(), "bo"); err != nil {
		t.Fatal(err)
	}
	if msg := refused(t, cs, "get_team_context", map[string]any{"person": "bo"}); !strings.Contains(msg, "no longer on the team") {
		t.Fatalf("disabled person: %s", msg)
	}
	if out := ok[TeamOutput](t, cs, "get_team_context", nil); len(out.People) != 2 {
		t.Fatalf("a disabled person is still listed: %+v", out.People)
	}
}

// A busy team at the longest window still gets a bounded answer: lists are
// cut, newest kept, each cut counted, and the note says so.
func TestTeamContextSizeCap(t *testing.T) {
	e := newEnv(t, "")
	ctx := context.Background()
	words := func(i int, n int) string {
		s := fmt.Sprintf("%03d ", i) + strings.Repeat("lorem ipsum dolor ", n/18+1)
		return strings.TrimSpace(s[:n])
	}
	n := 0
	var shared []int64
	for _, name := range []string{"ada", "bo", "cy"} {
		for c := 0; c < 4; c++ {
			var es []store.NewEntry
			for k := 0; k < 10; k++ {
				n++
				kind := []string{"finding", "decision", "question"}[n%3]
				es = append(es, store.NewEntry{Kind: kind, Evidence: "observation", Title: words(n, 140), Body: words(n, 300)})
			}
			res, err := e.st.SaveCapture(ctx, store.NewCapture{PersonID: e.people[name].ID, Via: "mcp", Source: "claude-chat",
				Consent: store.ConsentExplicit, Share: true, IdempotencyKey: fmt.Sprintf("%s-%d", name, c), Entries: es})
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res.Entries {
				shared = append(shared, r.ID)
			}
		}
	}
	job := store.Actor{Via: "job"}
	for i := 0; i < 12; i++ {
		th, err := e.st.CreateThread(ctx, job, store.NewThread{Title: words(i, 140), Objective: "Find out."})
		if err != nil {
			t.Fatal(err)
		}
		var u strings.Builder
		u.WriteString("## Where it stands\n")
		for k := 0; k < 8; k++ {
			id := shared[i*8+k]
			if err := e.st.SetEntryThread(ctx, job, id, th.ID); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&u, "- %s. [#%d]\n", words(k, 250), id)
		}
		if _, err := e.st.SetUnderstanding(ctx, job, th.ID, u.String()); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 10; i++ {
		ids := []int64{shared[i], shared[40+i]}
		if _, err := e.st.CreateInsight(ctx, job, store.NewInsight{Kind: "overlap",
			Body: fmt.Sprintf("%s [#%d, #%d].", words(i, 1400), ids[0], ids[1]), EntryIDs: ids}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.CreateLink(ctx, job, store.NewLink{From: shared[i], To: shared[60+i], Relation: store.RelContradicts,
			Origin: store.OriginAI, Note: words(i, 290)}); err != nil {
			t.Fatal(err)
		}
	}
	cs := e.session(e.credential("ada", "oauth_access", "read", mcpURL), "")
	res := call(t, cs, "get_team_context", map[string]any{"days": 60})
	if res.IsError {
		t.Fatal(text(res))
	}
	b, _ := json.Marshal(res.StructuredContent)
	if len(b) > maxTeamBytes || len(b) < maxTeamBytes/2 {
		t.Fatalf("result is %d bytes, want at most %d (and not trimmed to nothing)", len(b), maxTeamBytes)
	}
	var out TeamOutput
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !out.omitted() || !strings.Contains(out.Note, "Lists were cut to fit") || len(out.People) != 3 {
		t.Fatalf("cut not reported: %s", out.Note)
	}
	// The per-list caps alone leave about 37 KB here, so the byte cap cut
	// the longest lists, the questions and decisions first.
	if len(out.OpenQuestions) >= teamLimits.Questions || len(out.Decisions) >= teamLimits.Decisions {
		t.Fatalf("the byte cap cut nothing: %d questions, %d decisions", len(out.OpenQuestions), len(out.Decisions))
	}
	if out.OmittedThreads == 0 || out.OmittedDecisions == 0 || out.OmittedQuestions == 0 || out.People[0].OmittedEntries == 0 {
		t.Fatalf("omitted counts: threads %d, decisions %d, questions %d, ada's entries %d", out.OmittedThreads,
			out.OmittedDecisions, out.OmittedQuestions, out.People[0].OmittedEntries)
	}
	for _, th := range out.Threads {
		if !th.UnderstandingTruncated || len([]rune(th.Understanding)) > teamLimits.Understanding || !strings.HasSuffix(th.Understanding, "]\n") {
			t.Fatalf("understanding not cut in whole lines: %q", th.Understanding)
		}
	}
	if len(text(res)) > 2*maxTeamBytes {
		t.Fatalf("text content is %d bytes", len(text(res)))
	}
}

// Both modes' instructions send "what is the team working on?" to
// get_team_context, and search_brain's description points to it.
func TestInstructionsNameTeamContext(t *testing.T) {
	for _, name := range []string{ModeAsk, ModeAsked} {
		m, _ := ModeFor(name, org.Org{})
		if !strings.Contains(m.Instructions, `"what is the team working on?" or "what is a teammate doing?", call `) ||
			!strings.Contains(m.Instructions, "get_team_context") || !strings.Contains(m.Search, "get_team_context") ||
			!strings.Contains(m.Team, `"what is <teammate> doing?"`) {
			t.Errorf("mode %s does not point assistants to get_team_context", name)
		}
		e := newEnv(t, name)
		cs := e.session(e.connect("ada", "read"), "")
		if cs.InitializeResult().Instructions != m.Instructions {
			t.Fatalf("mode %s: served instructions differ", name)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := cs.ListTools(ctx, nil)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tool := range res.Tools {
			if tool.Name == "get_team_context" {
				found = tool.Description == m.Team
				b, _ := json.Marshal(tool.InputSchema)
				if strings.Contains(string(b), "author") || !strings.Contains(string(b), `"topic"`) {
					t.Errorf("schema = %s", b)
				}
			}
		}
		if !found {
			t.Errorf("mode %s: get_team_context missing or described differently", name)
		}
	}
}
