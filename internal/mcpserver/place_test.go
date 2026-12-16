package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// placeJobs lists the payloads of the queued place jobs, oldest first.
func (e *env) placeJobs() []string {
	e.t.Helper()
	rows, err := e.st.DB.Query(`SELECT payload FROM jobs WHERE kind = ? ORDER BY id`, store.PlaceJobKind)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// Each newly shared entry gets its job place with its thread hint, queued
// by the store in the save's transaction; a repeated request, an entry
// already saved from the chat and a draft get none, and "nomiso sync"
// sharing that draft later queues it with the new call's hint.
func TestSyncQueuesPlacement(t *testing.T) {
	e := newEnv(t, ModeAsked)
	cs := e.session(e.connect("ada", "read write"), "")
	args := with(syncArgs(with(entry("finding", "observation", "Plan cards beat the table", "b"), "thread_hint", " Pricing\n page "),
		entry("question", "observation", "Should the free plan keep unlimited notes?", "b")),
		"share", "now", "conversation_key", "chat-1")
	out := ok[SyncOutput](t, cs, "sync_research", args)
	want := []string{fmt.Sprintf(`{"entry_id":%d,"thread_hint":"Pricing page"}`, out.Entries[0].ID), fmt.Sprintf(`{"entry_id":%d}`, out.Entries[1].ID)}
	if got := e.placeJobs(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("queued %v, want %v", got, want)
	}
	ok[SyncOutput](t, cs, "sync_research", args) // repeated request
	again := with(syncArgs(entry("finding", "observation", "Plan cards beat the table", "b2")), "share", "now", "conversation_key", "chat-1")
	if o := ok[SyncOutput](t, cs, "sync_research", again); !o.Entries[0].AlreadySaved {
		t.Fatalf("not a duplicate: %+v", o)
	}
	draft := with(syncArgs(entry("finding", "observation", "Unasked draft", "b")), "share", "draft", "conversation_key", "chat-2")
	d := ok[SyncOutput](t, cs, "sync_research", draft)
	if got := e.placeJobs(); len(got) != 2 {
		t.Fatalf("queued %v, want only the first two", got)
	}
	sync := with(syncArgs(with(entry("finding", "observation", "Unasked draft", "b"), "thread_hint", "Offline mode")),
		"share", "now", "conversation_key", "chat-2")
	if o := ok[SyncOutput](t, cs, "sync_research", sync); o.Entries[0].ID != d.Entries[0].ID || o.Entries[0].Status != store.StatusShared {
		t.Fatalf("nomiso sync after the draft: %+v", o)
	}
	want = append(want, fmt.Sprintf(`{"entry_id":%d,"thread_hint":"Offline mode"}`, d.Entries[0].ID))
	if got := e.placeJobs(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("queued %v, want %v", got, want)
	}
}

// The result names the thread each shared entry is in or provisionally
// matched to, and up to 3 related entries by teammates (PRD 8), never the
// caller's own and never a draft.
func TestSyncSuggestsThreadAndRelated(t *testing.T) {
	e := newEnv(t, ModeAsked)
	ctx := context.Background()
	bo := e.session(e.connect("bo", "read write"), "")
	ada := e.session(e.connect("ada", "read write"), "")
	th, err := e.st.CreateThread(ctx, store.Actor{Via: "job"}, store.NewThread{Title: "Is SQLite enough", Objective: "Decide."})
	if err != nil {
		t.Fatal(err)
	}
	b := ok[SyncOutput](t, bo, "sync_research", with(syncArgs(entry("experiment", "tested", "200 SQLite writers, no lock errors", "WAL on.")), "share", "now"))
	if err := e.st.SetEntryThread(ctx, store.Actor{Via: "job"}, b.Entries[0].ID, th.ID); err != nil {
		t.Fatal(err)
	}
	ok[SyncOutput](t, bo, "sync_research", with(syncArgs(entry("finding", "observation", "SQLite lock errors draft", "Bo only.")), "share", "draft"))
	ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "SQLite restore drill", "No lock errors.")), "share", "now"))

	out := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "tested", "SQLite lock errors at 50 writers", "database is locked"),
		entry("question", "observation", "A family dentist near home", "Saturdays?")), "share", "now"))
	got := out.Entries[0]
	if got.Thread == nil || got.Thread.ID != th.ID || got.Thread.Title != "Is SQLite enough" || !got.Thread.Provisional {
		t.Fatalf("thread = %+v", got.Thread)
	}
	if len(got.Related) != 1 || got.Related[0].ID != b.Entries[0].ID || got.Related[0].Author != "bo" {
		t.Fatalf("related = %+v (ada's own entry and bo's draft are never related)", got.Related)
	}
	if out.Entries[1].Thread != nil || len(out.Entries[1].Related) != 0 {
		t.Fatalf("unrelated entry = %+v", out.Entries[1])
	}
	if !strings.Contains(out.Note, "provisional") {
		t.Fatalf("note = %q", out.Note)
	}

	// Once placed, the repeated request reports the entry's own thread.
	if _, err := e.st.ApplyPlacement(ctx, store.Actor{Via: "job"}, store.Placement{EntryID: got.ID, ThreadID: th.ID}); err != nil {
		t.Fatal(err)
	}
	again := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "tested", "SQLite lock errors at 50 writers", "database is locked"),
		entry("question", "observation", "A family dentist near home", "Saturdays?")), "share", "now"))
	if !again.Repeated || again.Entries[0].Thread == nil || again.Entries[0].Thread.Provisional {
		t.Fatalf("repeated = %+v", again.Entries[0])
	}

	// A draft gets neither.
	d := ok[SyncOutput](t, ada, "sync_research", with(syncArgs(entry("finding", "observation", "SQLite lock errors, my draft", "x")), "share", "draft"))
	if d.Entries[0].Thread != nil || d.Entries[0].Related != nil {
		t.Fatalf("draft = %+v", d.Entries[0])
	}
}

// While job place keeps up, the reply says nothing about filing; once a
// shared entry has waited longer than store.PlacementBehind (a token cap,
// no model), the reply says filing is behind instead of "within a minute".
func TestSyncSaysWhenFilingIsBehind(t *testing.T) {
	e := newEnv(t, ModeAsked)
	cs := e.session(e.connect("ada", "read write"), "")
	first := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Plan cards beat the table", "b")),
		"share", "now", "conversation_key", "chat-1"))
	if strings.Contains(first.Note, "behind") {
		t.Fatalf("note = %q", first.Note)
	}
	e.advance(store.PlacementBehind + time.Minute)
	out := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Annual toggle misread", "b")),
		"share", "now", "conversation_key", "chat-2"))
	if !strings.Contains(out.Note, "Filing is behind: 2 shared entries are waiting for a thread") ||
		strings.Contains(out.Note, "within a minute") || strings.Contains(out.Note, "Plan cards") {
		t.Fatalf("note = %q", out.Note)
	}
	// A draft reply says nothing about filing.
	d := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Unasked draft", "b")),
		"share", "draft", "conversation_key", "chat-3"))
	if strings.Contains(d.Note, "behind") {
		t.Fatalf("draft note = %q", d.Note)
	}
	// A place job that failed for good (no model) promises nothing: no job
	// will file the entry, so the reply does not say it will.
	if _, err := e.st.DB.Exec(`UPDATE jobs SET state = 'failed' WHERE kind = 'place'`); err != nil {
		t.Fatal(err)
	}
	again := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Third finding", "b")),
		"share", "now", "conversation_key", "chat-4"))
	if strings.Contains(again.Note, "behind") {
		t.Fatalf("note after failures = %q", again.Note)
	}
}
