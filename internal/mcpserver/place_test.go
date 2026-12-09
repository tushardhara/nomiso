package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

// fakePlacer records what sync_research queues for job place.
type fakePlacer struct {
	mu    sync.Mutex
	calls []string // "id:hint"
	err   error
}

func (f *fakePlacer) Shared(_ context.Context, id int64, hint string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("%d:%s", id, hint))
	return f.err
}

func (f *fakePlacer) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// Each newly shared entry is queued for job place with its thread hint;
// a repeated request, an entry already saved from the chat and a draft are
// not.
func TestSyncQueuesPlacement(t *testing.T) {
	e := newEnv(t, ModeAsked)
	cs := e.session(e.connect("ada", "read write"), "")
	args := with(syncArgs(with(entry("finding", "observation", "Plan cards beat the table", "b"), "thread_hint", "Pricing page"),
		entry("question", "observation", "Should the free plan keep unlimited notes?", "b")),
		"share", "now", "conversation_key", "chat-1")
	out := ok[SyncOutput](t, cs, "sync_research", args)
	want := []string{fmt.Sprintf("%d:Pricing page", out.Entries[0].ID), fmt.Sprintf("%d:", out.Entries[1].ID)}
	if got := e.placer.got(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("queued %v, want %v", got, want)
	}
	ok[SyncOutput](t, cs, "sync_research", args) // repeated request
	again := with(syncArgs(entry("finding", "observation", "Plan cards beat the table", "b2")), "share", "now", "conversation_key", "chat-1")
	if o := ok[SyncOutput](t, cs, "sync_research", again); !o.Entries[0].AlreadySaved {
		t.Fatalf("not a duplicate: %+v", o)
	}
	ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Draft", "b")), "share", "draft"))
	if got := e.placer.got(); len(got) != 2 {
		t.Fatalf("queued %v, want only the first two", got)
	}

	// A queueing failure does not cost the save.
	e.placer.err = errors.New("place: queue entry: disk full")
	o := ok[SyncOutput](t, cs, "sync_research", with(syncArgs(entry("finding", "observation", "Still saved", "b")), "share", "now"))
	if o.Entries[0].Status != store.StatusShared || !strings.Contains(e.logText(), "disk full") {
		t.Fatalf("out = %+v, logs = %s", o, e.logText())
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
