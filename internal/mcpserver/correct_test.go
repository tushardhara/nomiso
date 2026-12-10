package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

func (e *env) stale(threadID int64) bool {
	e.t.Helper()
	th, err := e.st.Thread(context.Background(), threadID)
	if err != nil {
		e.t.Fatal(err)
	}
	return th.Stale
}

// fresh clears a thread's stale flag the way job refresh does.
func (e *env) fresh(threadID int64) {
	e.t.Helper()
	if _, err := e.st.SetUnderstanding(context.Background(), placer, threadID, "Understood [#1]."); err != nil {
		e.t.Fatal(err)
	}
}

// The author corrects their own entry in place: the id stays, the search
// index follows the new words, the thread is marked stale, and the audit
// row names the fields without their text. The same correction again
// changes nothing and is not audited.
func TestCorrectEntryInPlace(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	saved := ok[SyncOutput](t, ada, "sync_research", syncArgs(with(entry("finding", "observation",
		"Cache quota is fifty megabytes", "Measured with Safari on an old phone."), "detail", "Method: filled the cache.")))
	id := saved.Entries[0].ID
	th := e.thread("Offline mode")
	e.inThread(id, th.ID)
	e.fresh(th.ID)

	args := map[string]any{"entry_id": id, "title": "Cache quota is one gigabyte", "body": "Measured with Chrome on a new phone.", "author": "bo"}
	out := ok[CorrectOutput](t, ada, "correct_entry", args)
	if out.ID != id || out.Status != store.StatusShared || !slices.Equal(out.Changed, []string{"title", "body"}) ||
		out.Thread == nil || out.Thread.ID != th.ID || !strings.Contains(out.Note, "references to it still work") {
		t.Fatalf("correct = %+v", out)
	}
	r := e.row(id)
	if r.Title != "Cache quota is one gigabyte" || r.Body != "Measured with Chrome on a new phone." || r.Detail == nil ||
		*r.Detail != "Method: filled the cache." || r.Kind != "finding" || r.AuthorID != e.people["ada"].ID {
		t.Fatalf("row = %+v", r)
	}
	// FTS follows: the old words are gone, the new ones are found.
	for q, want := range map[string]int{"safari": 0, "fifty megabytes": 0, "chrome": 1, "gigabyte": 1} {
		if got := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": q}); len(got.Results) != want {
			t.Errorf("search %q: %d results, want %d", q, len(got.Results), want)
		}
	}
	if !e.stale(th.ID) {
		t.Fatal("thread not marked stale")
	}
	var target string
	if err := e.st.DB.QueryRow(`SELECT target FROM audit WHERE action = 'entry.correct' AND via = 'mcp' AND person_id = ?`,
		e.people["ada"].ID).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if target != fmt.Sprintf("entry %d: title, body", id) {
		t.Fatalf("audit target = %q", target)
	}

	// The same correction again: nothing changes, nothing is audited, the
	// thread stays fresh.
	e.fresh(th.ID)
	again := ok[CorrectOutput](t, ada, "correct_entry", args)
	if len(again.Changed) != 0 || again.Changed == nil || !strings.Contains(again.Note, "already reads like that") {
		t.Fatalf("repeat = %+v", again)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'entry.correct'`); n != 1 {
		t.Fatalf("audit rows = %d, want 1", n)
	}
	if e.stale(th.ID) {
		t.Fatal("a correction that changed nothing marked the thread stale")
	}

	// An empty detail removes it; kind and evidence are correctable.
	out = ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": id, "detail": "", "kind": "decision", "evidence": "tested"})
	if !slices.Equal(out.Changed, []string{"kind", "evidence", "detail"}) || !out.ProposedDecision {
		t.Fatalf("detail, kind, evidence = %+v", out)
	}
	if r := e.row(id); r.Detail != nil || r.Kind != "decision" || r.Evidence != "tested" || r.ConfirmedBy != nil {
		t.Fatalf("row = %+v", r)
	}
	if got := ok[ThreadOutput](t, ada, "get_thread", map[string]any{"thread_id": th.ID}); got.Entries[0].Title != "Cache quota is one gigabyte" ||
		!got.Entries[0].ProposedDecision {
		t.Fatalf("get_thread after the correction = %+v", got.Entries)
	}
}

// A correction passes the rules a new entry passes, and a refused one
// changes nothing.
func TestCorrectEntryRefusals(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	saved := ok[SyncOutput](t, ada, "sync_research", syncArgs(entry("finding", "observation", "Quota note", "Plain body.")))
	id := saved.Entries[0].ID
	before := e.row(id)
	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"secret in body":   {map[string]any{"body": "use " + fakeGitHubToken + " for the demo"}, "credential"},
		"secret in title":  {map[string]any{"title": "Token " + fakeGitHubToken}, "credential"},
		"password detail":  {map[string]any{"detail": "password=hunter22"}, "credential"},
		"escaped password": {map[string]any{"detail": `{\"password\": \"hunter22!x9\"}`}, "credential"},
		"empty title":      {map[string]any{"title": "  "}, "title is empty"},
		"empty body":       {map[string]any{"body": ""}, "body is empty"},
		"long title":       {map[string]any{"title": strings.Repeat("x", 141)}, ""},
		"long body":        {map[string]any{"body": strings.Repeat("x", 1501)}, ""},
		"bad kind":         {map[string]any{"kind": "rumour"}, ""},
		"bad evidence":     {map[string]any{"evidence": "approved_decision"}, ""},
		"no field":         {map[string]any{}, "send the fields to correct"},
		"only unknown":     {map[string]any{"status": "withdrawn", "author": "bo"}, "send the fields to correct"},
		"null fields only": {map[string]any{"title": nil, "kind": nil}, "send the fields to correct"},
	} {
		msg := refused(t, ada, "correct_entry", with(c.args, "entry_id", id))
		if !strings.Contains(msg, c.want) || strings.Contains(msg, fakeGitHubToken) || strings.Contains(msg, "hunter22") {
			t.Errorf("%s: refusal = %q", name, msg)
		}
		if after := e.row(id); !after.same(before) {
			t.Fatalf("%s changed the entry: %+v", name, after)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'entry.correct'`); n != 0 {
		t.Fatalf("refusals audited: %d", n)
	}

	// Withdrawn stays withdrawn: it cannot be corrected back to life.
	ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": id})
	msg := refused(t, ada, "correct_entry", map[string]any{"entry_id": id, "title": "Back again"})
	if !strings.Contains(msg, "withdrawn") {
		t.Fatalf("withdrawn refusal = %q", msg)
	}
	if r := e.row(id); r.Status != store.StatusWithdrawn || r.Title != "" {
		t.Fatalf("withdrawn entry changed: %+v", r)
	}
}

// Correcting a confirmed decision makes it a proposed decision again; a
// draft's correction leaves its thread alone.
func TestCorrectDecisionAndDraft(t *testing.T) {
	e := newEnv(t, ModeAsked)
	ada := e.session(e.connect("ada", "read write"), "")
	dec := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("decision", "tested", "Ship offline mode", "Ship it.")), "share", "now")).Entries[0].ID
	if _, err := e.st.ConfirmDecision(context.Background(), store.Actor{PersonID: e.people["bo"].ID, Via: "web"}, dec); err != nil {
		t.Fatal(err)
	}
	out := ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": dec, "body": "Ship it in January."})
	if !out.ProposedDecision || !strings.Contains(out.Note, "proposed decision again") {
		t.Fatalf("confirmed decision corrected = %+v", out)
	}
	if r := e.row(dec); r.ConfirmedBy != nil {
		t.Fatal("still confirmed")
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'entry.correct' AND target LIKE '%decision back to proposed'`); n != 1 {
		t.Fatalf("audit rows naming the unconfirmation = %d", n)
	}

	draft := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "Draft quota note", "Mine.")), "share", "draft")).Entries[0].ID
	th := e.thread("Offline mode")
	e.inThread(draft, th.ID)
	e.fresh(th.ID)
	out = ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": draft, "title": "Draft quota note, fixed"})
	if out.Status != store.StatusDraft || len(out.Changed) != 1 {
		t.Fatalf("draft corrected = %+v", out)
	}
	if e.stale(th.ID) {
		t.Fatal("a draft's correction marked its thread stale")
	}
}

// The dedupe tombstone keeps the first wording and records the corrected
// one, so a chat that sends either again gets the corrected entry, and,
// once it is withdrawn, "withdrawn" for both: withdrawn stays withdrawn.
func TestCorrectionKeepsTombstone(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ada := e.session(e.connect("ada", "read write"), "")
	n := 0
	send := func(title string) SyncedEntry {
		t.Helper()
		n++ // a new body each time, so no call repeats an earlier request
		out := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", title, fmt.Sprint("Body ", n))),
			"conversation_key", "chat-1"))
		if out.Repeated {
			t.Fatalf("send %q was a repeated request", title)
		}
		return out.Entries[0]
	}
	first := send("Cache quota is 50 MB")
	ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": first.ID, "title": "Cache quota is 1 GB"})
	for _, title := range []string{"Cache quota is 50 MB", "cache quota is 1 gb!"} {
		if got := send(title); got.ID != first.ID || !got.AlreadySaved || got.Withdrawn {
			t.Fatalf("resend %q before withdrawal = %+v", title, got)
		}
	}
	ok[DeleteOutput](t, ada, "delete_entry", map[string]any{"entry_id": first.ID})
	for _, title := range []string{"Cache quota is 50 MB", "Cache quota is 1 GB"} {
		if got := send(title); got.ID != first.ID || !got.Withdrawn || got.Title != "" {
			t.Fatalf("resend %q after withdrawal = %+v", title, got)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 1 {
		t.Fatalf("entries = %d, want only the first", n)
	}
	// Neither hash holds the text.
	var salt, h1, h2 []byte
	if err := e.st.DB.QueryRow(`SELECT dedupe_salt, dedupe_hash, dedupe_hash_corrected FROM entries WHERE id = ?`, first.ID).Scan(&salt, &h1, &h2); err != nil {
		t.Fatal(err)
	}
	if len(salt) != 16 || len(h1) != 32 || len(h2) != 32 || slices.Equal(h1, h2) {
		t.Fatalf("tombstone = %x %x %x", salt, h1, h2)
	}
}
