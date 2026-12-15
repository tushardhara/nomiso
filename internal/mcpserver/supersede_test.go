package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// mode supersede saves the changed finding as a new shared entry that
// replaces the old one, and keeps the old one as history: unchanged but for
// superseded_by, still in its thread and in search, with a confirmed
// supersedes link from the new entry. Repeating the call changes nothing.
func TestCorrectEntrySupersede(t *testing.T) {
	e := newEnv(t, ModeAsk)
	ctx := context.Background()
	ada := e.session(e.connect("ada", "read write"), "")
	old := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "iOS cache cap is fifty megabytes",
		"Seen on an old phone.")), "conversation_key", "chat-s")).Entries[0].ID
	th := e.thread("Offline mode")
	if _, err := e.st.ApplyPlacement(ctx, placer, store.Placement{EntryID: old, ThreadID: th.ID}); err != nil {
		t.Fatal(err)
	}
	e.fresh(th.ID)
	e.advance(time.Minute)
	jobsBefore := len(e.placeJobs())

	args := map[string]any{"entry_id": old, "mode": "supersede", "title": "iOS cache cap is one gigabyte",
		"body": "Tested on iOS 18 with a 2 GB file.", "evidence": "tested"}
	out := ok[CorrectOutput](t, ada, "correct_entry", args)
	newID := out.SupersededBy
	if newID == 0 || newID == old || out.ID != old || !slices.Equal(out.Changed, []string{"evidence", "title", "body"}) ||
		out.Thread == nil || out.Thread.ID != th.ID || !strings.Contains(out.Note, "kept as history") {
		t.Fatalf("supersede = %+v", out)
	}
	// The old entry reads as it did.
	if r := e.row(old); r.Status != store.StatusShared || r.Title != "iOS cache cap is fifty megabytes" || r.Evidence != "observation" {
		t.Fatalf("old entry changed: %+v", r)
	}
	now := e.st.Now()
	if n := e.count(`SELECT COUNT(*) FROM entries o JOIN entries n ON n.id = o.superseded_by
		WHERE o.id = ? AND n.id = ? AND n.author_id = o.author_id AND n.capture_id = o.capture_id AND n.status = 'shared'
		AND n.shared_at = ? AND n.thread_id = ? AND n.placed_at = o.placed_at AND n.evidence = 'tested'
		AND n.dedupe_salt IS NOT NULL AND n.dedupe_salt != o.dedupe_salt`, old, newID, now, th.ID); n != 1 {
		t.Fatal("new entry not as expected")
	}
	if n := e.count(`SELECT COUNT(*) FROM links WHERE from_entry = ? AND to_entry = ? AND relation = 'supersedes'
		AND origin = 'human' AND state = 'confirmed'`, newID, old); n != 1 {
		t.Fatal("no confirmed supersedes link")
	}
	if got, _ := e.st.Thread(ctx, th.ID); !got.Stale || got.LastActivity != now {
		t.Fatalf("thread after supersede: stale=%v last_activity=%s", got.Stale, got.LastActivity)
	}
	if len(e.placeJobs()) != jobsBefore {
		t.Fatal("a superseding entry already in a thread was queued for job place")
	}
	var target string
	if err := e.st.DB.QueryRow(`SELECT target FROM audit WHERE action = 'entry.supersede' AND via = 'mcp'`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if target != fmt.Sprintf("entry %d by entry %d: evidence, title, body", old, newID) {
		t.Fatalf("audit target = %q", target)
	}

	// get_thread and search_brain show both, the old one marked.
	view := ok[ThreadOutput](t, ada, "get_thread", map[string]any{"thread_id": th.ID})
	if !slices.Equal(entryIDs(view), []int64{old, newID}) || view.Entries[0].SupersededBy != newID ||
		len(view.Links) != 1 || view.Links[0].Relation != "supersedes" || view.Links[0].Proposed {
		t.Fatalf("get_thread = %+v", view)
	}
	if got := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "fifty megabytes"}); len(got.Results) != 1 ||
		got.Results[0].ID != old || got.Results[0].SupersededBy != newID {
		t.Fatalf("search old = %+v", got.Results)
	}
	if got := ok[SearchOutput](t, ada, "search_brain", map[string]any{"query": "gigabyte"}); len(got.Results) != 1 || got.Results[0].ID != newID {
		t.Fatalf("search new = %+v", got.Results)
	}

	// The same call again: no second entry, nothing audited.
	again := ok[CorrectOutput](t, ada, "correct_entry", args)
	if again.SupersededBy != newID || len(again.Changed) != 0 || !strings.Contains(again.Note, "already replaced") {
		t.Fatalf("repeat = %+v", again)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 2 {
		t.Fatalf("entries = %d, want 2", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action = 'entry.supersede'`); n != 1 {
		t.Fatalf("supersede audited %d times", n)
	}
	// A different correction of the old entry, by either mode, points to
	// the new one.
	for _, a := range []map[string]any{with(args, "body", "Something else."), {"entry_id": old, "title": "Typo fix"}} {
		if msg := refused(t, ada, "correct_entry", a); !strings.Contains(msg, fmt.Sprintf("correct entry %d instead", newID)) {
			t.Fatalf("correcting the superseded entry: %q", msg)
		}
	}
	// The new entry is corrected like any other.
	if o := ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": newID, "detail": "Method: filled the cache."}); len(o.Changed) != 1 {
		t.Fatalf("correct the new entry = %+v", o)
	}
	// Its chat finds it under its own wording.
	resent := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "tested", "iOS cache cap is one gigabyte", "Again.")),
		"conversation_key", "chat-s"))
	if resent.Entries[0].ID != newID || !resent.Entries[0].AlreadySaved {
		t.Fatalf("resend = %+v", resent.Entries[0])
	}
}

// A superseded decision keeps its confirmation as history; the new one is a
// proposal. An entry in no thread gets job place for its successor. A draft
// is corrected in place, since nobody else has seen it.
func TestSupersedeDecisionDraftAndUnplaced(t *testing.T) {
	e := newEnv(t, ModeAsked)
	ada := e.session(e.connect("ada", "read write"), "")
	dec := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("decision", "tested", "Ship offline in March", "Ship it.")), "share", "now")).Entries[0].ID
	if _, err := e.st.ConfirmDecision(context.Background(), store.Actor{PersonID: e.people["bo"].ID, Via: "web"}, dec); err != nil {
		t.Fatal(err)
	}
	jobs := len(e.placeJobs())
	out := ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": dec, "mode": "supersede", "title": "Ship offline in April"})
	if out.SupersededBy == 0 || !out.ProposedDecision || !strings.Contains(out.Note, "proposed decision until a teammate confirms") || out.Thread != nil {
		t.Fatalf("supersede decision = %+v", out)
	}
	if r := e.row(dec); r.ConfirmedBy == nil {
		t.Fatal("the old decision lost its confirmation")
	}
	if r := e.row(out.SupersededBy); r.ConfirmedBy != nil || r.Kind != "decision" {
		t.Fatalf("new decision = %+v", r)
	}
	if got := e.placeJobs(); len(got) != jobs+1 || got[len(got)-1] != fmt.Sprintf(`{"entry_id":%d}`, out.SupersededBy) {
		t.Fatalf("place jobs = %v", got)
	}

	draft := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "Draft cap note", "Mine.")), "share", "draft")).Entries[0].ID
	d := ok[CorrectOutput](t, ada, "correct_entry", map[string]any{"entry_id": draft, "mode": "supersede", "body": "Mine, fixed."})
	if d.SupersededBy != 0 || d.Status != store.StatusDraft || !strings.Contains(d.Note, "corrected in place") {
		t.Fatalf("supersede a draft = %+v", d)
	}
	if r := e.row(draft); r.Body != "Mine, fixed." {
		t.Fatalf("draft = %+v", r)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 3 {
		t.Fatalf("entries = %d, want 3", n)
	}
	if msg := refused(t, ada, "correct_entry", map[string]any{"entry_id": draft, "mode": "replace", "body": "x"}); !strings.Contains(msg, "mode") {
		t.Fatalf("bad mode: %q", msg)
	}
	// bo cannot supersede ada's entry: the same answer as a missing one.
	bo := e.session(e.connect("bo", "read write"), "")
	msg := refused(t, bo, "correct_entry", map[string]any{"entry_id": dec, "mode": "supersede", "title": "Bo's version"})
	if !strings.Contains(msg, "is not one of bo's entries") {
		t.Fatalf("bo superseding ada's = %q", msg)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 3 {
		t.Fatalf("entries after bo's attempt = %d, want 3", n)
	}
}
