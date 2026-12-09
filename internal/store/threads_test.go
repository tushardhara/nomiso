package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var job = Actor{Via: "job"}

// saveOne stores one entry for p, shared or as a draft, and returns its id.
func saveOne(t *testing.T, s *Store, p Person, key string, share bool, e NewEntry) int64 {
	t.Helper()
	r, err := s.SaveCapture(context.Background(), capture(p, key, share, e))
	if err != nil {
		t.Fatal(err)
	}
	return r.Entries[0].ID
}

func mustThread(t *testing.T, s *Store, title string) Thread {
	t.Helper()
	th, err := s.CreateThread(context.Background(), job, NewThread{Title: title, Objective: "Find out about " + title})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func integrityOK(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Fatalf("FTS integrity check: %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Fatalf("foreign key check: %d violations", n)
	}
}

// An M1 database with entries gains the M2 tables and entries.thread_id
// (NULL for every existing entry) and loses nothing.
func TestMigrationM2OnM1Database(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nomiso.db")
	clock := func() time.Time { return testNow }
	m1, err := Open(ctx, path, WithClock(clock), func(s *Store) { s.upTo = 6 })
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := m1.SchemaVersion(ctx); v != 6 {
		t.Fatalf("M1 database at version %d, want 6", v)
	}
	if n := countRows(t, m1, `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('threads', 'links')`); n != 0 {
		t.Fatal("M2 tables exist before migration 0007")
	}
	ps := addPeople(t, m1, "ada", "bo")
	// Today's SaveCapture queues job place for a shared entry, which needs
	// entries.thread_id; an M1 binary shared without it, so these are saved
	// as drafts and shared the way that binary would have.
	m1Share := func(id int64) {
		t.Helper()
		if _, err := m1.DB.ExecContext(ctx, `UPDATE entries SET status = 'shared', shared_at = ? WHERE id = ?`, m1.Now(), id); err != nil {
			t.Fatal(err)
		}
	}
	m1Share(saveOne(t, m1, ps[0], "m1", false, finding("SQLite enough for three users", "Write rate is tiny.")))
	saveOne(t, m1, ps[1], "m2", false, finding("Offline mode draft", "Only bo sees this."))
	// Saved under a conversation key, so withdrawal leaves a tombstone
	// (migration 0006) that 0007 must keep. Today's SaveCapture reads the
	// column 0009 adds for such a save, so the tombstone is written the way
	// an M1 binary wrote it.
	gone := saveOne(t, m1, ps[1], "m3", false, finding("Withdrawn note", "Gone soon."))
	salt, hash, err := newTombstone(lowerTitle("finding", "Withdrawn note"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m1.DB.ExecContext(ctx, `UPDATE entries SET dedupe_salt = ?, dedupe_hash = ? WHERE id = ?`, salt, hash, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := m1.DB.ExecContext(ctx, `UPDATE captures SET conversation_key = 'chat-m1'
		WHERE id = (SELECT capture_id FROM entries WHERE id = ?)`, gone); err != nil {
		t.Fatal(err)
	}
	m1Share(gone)
	// Today's WithdrawEntry marks the entry's thread stale, which needs
	// entries.thread_id, so it is withdrawn the way an M1 binary did it.
	if _, err := m1.DB.ExecContext(ctx, `UPDATE entries SET status = 'withdrawn', title = '', body = '', detail = NULL
		WHERE id = ?`, gone); err != nil {
		t.Fatal(err)
	}
	dump := func(s *Store) []string {
		rows, err := s.DB.QueryContext(ctx, `SELECT id, author_id, status, title, body, COALESCE(shared_at, ''),
			COALESCE(hex(dedupe_salt), ''), COALESCE(hex(dedupe_hash), '') FROM entries ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, author int64
			var status, title, body, shared, salt, hash string
			if err := rows.Scan(&id, &author, &status, &title, &body, &shared, &salt, &hash); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprint(id, author, status, title, body, shared, salt, hash))
		}
		return out
	}
	if n := countRows(t, m1, `SELECT COUNT(*) FROM entries WHERE status = 'withdrawn' AND dedupe_hash IS NOT NULL`); n != 1 {
		t.Fatalf("%d withdrawn entries with a tombstone, want 1", n)
	}
	before := dump(m1)
	m1.Close()

	s, err := Open(ctx, path, WithClock(clock))
	if err != nil {
		t.Fatalf("migrating to M2: %v", err)
	}
	defer s.Close()
	if v, _ := s.SchemaVersion(ctx); v < 7 {
		t.Fatalf("schema version = %d, want 7 or later", v)
	}
	if after := dump(s); !slices.Equal(before, after) {
		t.Fatalf("entries changed:\nbefore %q\nafter  %q", before, after)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE thread_id IS NOT NULL`); n != 0 {
		t.Fatalf("%d entries have a thread after migration", n)
	}
	integrityOK(t, s)
	if got := ftsMatch(t, s, "sqlite"); len(got) != 1 {
		t.Fatalf("search index lost an entry: %v", got)
	}

	// Placing an entry leaves the search index alone.
	th := mustThread(t, s, "SQLite enough")
	if err := s.SetEntryThread(ctx, job, 1, th.ID); err != nil {
		t.Fatal(err)
	}
	integrityOK(t, s)
	if got := ftsMatch(t, s, "sqlite"); len(got) != 1 {
		t.Fatalf("after placing: %v", got)
	}
	// The M1 tombstone still answers a resend from its chat.
	c := capture(ps[1], "m4", true, finding("Withdrawn note", "Sent again."))
	c.ConversationKey = "chat-m1"
	r, err := s.SaveCapture(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if e := r.Entries[0]; e.ID != gone || !e.Duplicate || e.Status != StatusWithdrawn {
		t.Fatalf("resend after migration = %+v", e)
	}
}

func TestM2Constraints(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada")
	a := saveOne(t, s, ps[0], "k1", true, finding("One", "b"))
	b := saveOne(t, s, ps[0], "k2", true, finding("Two", "b"))
	th := mustThread(t, s, "Pricing page")
	now := s.Now()
	for name, q := range map[string]string{
		"thread state":       `INSERT INTO threads (title, objective, state, last_activity, created) VALUES ('x', 'o', 'open', 'n', 'n')`,
		"thread empty title": `INSERT INTO threads (title, objective, last_activity, created) VALUES ('', 'o', 'n', 'n')`,
		"thread long title":  `INSERT INTO threads (title, objective, last_activity, created) VALUES ('` + strings.Repeat("x", 141) + `', 'o', 'n', 'n')`,
		"thread stale":       `INSERT INTO threads (title, objective, stale, last_activity, created) VALUES ('y', 'o', 2, 'n', 'n')`,
		"thread title case":  `INSERT INTO threads (title, objective, last_activity, created) VALUES ('PRICING PAGE', 'o', 'n', 'n')`,
		"revision rev 0":     fmt.Sprintf(`INSERT INTO thread_revisions VALUES (%d, 0, 'x', 'n')`, th.ID),
		"revision no thread": `INSERT INTO thread_revisions VALUES (999, 1, 'x', 'n')`,
		"entry no thread":    fmt.Sprintf(`UPDATE entries SET thread_id = 999 WHERE id = %d`, a),
		"link relation":      fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (%d, %d, 'refutes', 'ai', 'n')`, a, b),
		"link origin":        fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (%d, %d, 'related', 'bot', 'n')`, a, b),
		"link state":         fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, state, created) VALUES (%d, %d, 'related', 'ai', 'open', 'n')`, a, b),
		"link to itself":     fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (%d, %d, 'related', 'ai', 'n')`, a, a),
		"link no entry":      fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (%d, 999, 'related', 'ai', 'n')`, a),
		"link long note":     fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, note, created) VALUES (%d, %d, 'related', 'ai', '%s', 'n')`, a, b, strings.Repeat("x", 301)),
		"insight kind":       `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES ('idea', 'b', '[1]', '[]', 'n')`,
		"insight empty body": `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES ('gap', '', '[1]', '[]', 'n')`,
		"insight bad json":   `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES ('gap', 'b', '[1,', '[]', 'n')`,
		"insight not array":  `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES ('gap', 'b', '{"a":1}', '[]', 'n')`,
		"insight threads":    `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES ('gap', 'b', '[1]', '3', 'n')`,
		"insight feedback":   `INSERT INTO insights (kind, body, entry_ids, thread_ids, feedback, created) VALUES ('gap', 'b', '[1]', '[]', 'meh', 'n')`,
		"insight dismissed":  `INSERT INTO insights (kind, body, entry_ids, thread_ids, dismissed, created) VALUES ('gap', 'b', '[1]', '[]', 2, 'n')`,
	} {
		if _, err := s.DB.ExecContext(ctx, q); err == nil {
			t.Errorf("%s: bad value accepted", name)
		}
	}
	// The same link twice, even in another state, is refused by the table.
	ins := fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (%d, %d, 'supports', 'human', '%s')`, a, b, now)
	if _, err := s.DB.ExecContext(ctx, ins); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, strings.Replace(ins, "'human'", "'ai'", 1)); err == nil {
		t.Error("duplicate (from, to, relation) accepted")
	}
	// The reverse direction and another relation are different links.
	for _, q := range []string{
		fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (%d, %d, 'supports', 'ai', 'n')`, b, a),
		fmt.Sprintf(`INSERT INTO links (from_entry, to_entry, relation, origin, created) VALUES (%d, %d, 'related', 'ai', 'n')`, a, b),
	} {
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Errorf("valid link refused: %v", err)
		}
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES ('overlap', 'b', '[1, 2]', '[]', 'n')`); err != nil {
		t.Errorf("valid insight refused: %v", err)
	}
}

func TestCreateThread(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	th, err := s.CreateThread(ctx, job, NewThread{Title: "  Pricing   page clarity ", Objective: " Why trials stall. "})
	if err != nil {
		t.Fatal(err)
	}
	if th.Title != "Pricing page clarity" || th.Objective != "Why trials stall." || th.State != ThreadActive ||
		th.Stale || th.Understanding != "" || th.LastActivity != s.Now() {
		t.Fatalf("created %+v", th)
	}
	got, err := s.Thread(ctx, th.ID)
	if err != nil || got != th {
		t.Fatalf("Thread = %+v, %v; want %+v", got, err, th)
	}
	if _, err := s.CreateThread(ctx, job, NewThread{Title: "PRICING PAGE CLARITY", Objective: "o"}); !errors.Is(err, ErrExists) {
		t.Fatalf("same title in other case: err = %v", err)
	}
	for _, nt := range []NewThread{{Title: " ", Objective: "o"}, {Title: "t", Objective: ""}, {Title: strings.Repeat("x", 141), Objective: "o"}} {
		if _, err := s.CreateThread(ctx, job, nt); err == nil {
			t.Errorf("CreateThread(%+v) accepted", nt)
		}
	}
	if _, err := s.Thread(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown thread: err = %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'thread.create' AND via = 'job' AND person_id IS NULL`); n != 1 {
		t.Fatalf("thread.create audit rows = %d, want 1", n)
	}
}

// Drafts show only to their author and withdrawn entries to nobody, in a
// thread's entries, its counts and its contributors (PRD 7.1, 10.1).
func TestThreadVisibility(t *testing.T) {
	clock := testNow
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo", "cy")
	ada, bo, cy := ps[0], ps[1], ps[2]
	th := mustThread(t, s, "Offline mode")
	created := s.Now()

	shared := saveOne(t, s, ada, "s1", true, finding("Quota is 1 GB", "Tested on a phone."))
	draft := saveOne(t, s, bo, "d1", false, finding("Bo's offline draft", "Only bo sees this."))
	gone := saveOne(t, s, cy, "w1", true, finding("Cy's wrong number", "Withdrawn later."))

	// A draft joins without touching the thread's activity or staleness.
	clock = clock.Add(time.Hour)
	if err := s.SetEntryThread(ctx, job, draft, th.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Thread(ctx, th.ID); got.Stale || got.LastActivity != created {
		t.Fatalf("after a draft joined: stale=%v last_activity=%s, want false %s", got.Stale, got.LastActivity, created)
	}
	// A shared entry makes it stale and moves its activity on.
	clock = clock.Add(time.Hour)
	for _, id := range []int64{shared, gone} {
		if err := s.SetEntryThread(ctx, job, id, th.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Thread(ctx, th.ID); !got.Stale || got.LastActivity != s.Now() {
		t.Fatalf("after a shared entry joined: stale=%v last_activity=%s, want true %s", got.Stale, got.LastActivity, s.Now())
	}
	if _, err := s.WithdrawEntry(ctx, cy.ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}

	ids := func(es []ThreadEntry) []int64 {
		var out []int64
		for _, e := range es {
			out = append(out, e.ID)
		}
		return out
	}
	for _, c := range []struct {
		reader       Person
		entries      []int64
		contributors []string
	}{
		{ada, []int64{shared}, []string{"ada"}},
		{cy, []int64{shared}, []string{"ada"}},
		{bo, []int64{shared, draft}, []string{"ada", "bo"}}, // same time: id order
	} {
		es, err := s.ThreadEntries(ctx, c.reader.ID, th.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(es); !slices.Equal(got, c.entries) {
			t.Errorf("%s sees entries %v, want %v", c.reader.Name, got, c.entries)
		}
		ts, err := s.Threads(ctx, ThreadQuery{ReaderID: c.reader.ID})
		if err != nil || len(ts) != 1 {
			t.Fatalf("Threads = %v, %v", ts, err)
		}
		if ts[0].Entries != len(c.entries) || !slices.Equal(ts[0].Contributors, c.contributors) {
			t.Errorf("%s sees count %d by %v, want %d by %v", c.reader.Name, ts[0].Entries, ts[0].Contributors,
				len(c.entries), c.contributors)
		}
	}
	if es, _ := s.ThreadEntries(ctx, bo.ID, th.ID); es[1].Status != StatusDraft || es[0].Author != "ada" {
		t.Errorf("bo's view: %+v", es)
	}

	// A withdrawn entry cannot be placed; unknown ids are not found.
	if err := s.SetEntryThread(ctx, job, gone, th.ID); !errors.Is(err, ErrWithdrawn) {
		t.Errorf("placing a withdrawn entry: err = %v", err)
	}
	if err := s.SetEntryThread(ctx, job, 999, th.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown entry: err = %v", err)
	}
	if err := s.SetEntryThread(ctx, job, shared, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown thread: err = %v", err)
	}
	if _, err := s.ThreadEntries(ctx, ada.ID, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("entries of an unknown thread: err = %v", err)
	}

	// Moving a shared entry makes both threads stale.
	other := mustThread(t, s, "Android cold start")
	if _, err := s.SetUnderstanding(ctx, job, th.ID, "Quota is fine [#1]."); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEntryThread(ctx, job, shared, other.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{th.ID, other.ID} {
		if got, _ := s.Thread(ctx, id); !got.Stale {
			t.Errorf("thread %d not stale after the move", id)
		}
	}
	// Filters.
	if ts, _ := s.Threads(ctx, ThreadQuery{ReaderID: ada.ID, State: ThreadResolved}); len(ts) != 0 {
		t.Errorf("resolved threads = %v", ts)
	}
	if _, err := s.SetUnderstanding(ctx, job, other.ID, "Moved here [#1]."); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.Threads(ctx, ThreadQuery{ReaderID: ada.ID, StaleOnly: true}); len(ts) != 1 || ts[0].ID != th.ID {
		t.Errorf("stale threads = %v, want only %d", ts, th.ID)
	}
	if err := s.MarkThreadStale(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.Threads(ctx, ThreadQuery{ReaderID: ada.ID, StaleOnly: true}); len(ts) != 2 {
		t.Errorf("stale threads after marking = %d, want 2", len(ts))
	}
	if err := s.MarkThreadStale(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("mark unknown thread: err = %v", err)
	}
	integrityOK(t, s)
}

func TestSetUnderstandingKeepsHistory(t *testing.T) {
	clock := testNow
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	th := mustThread(t, s, "SQLite enough")
	if err := s.MarkThreadStale(ctx, th.ID); err != nil {
		t.Fatal(err)
	}

	// The first understanding replaces nothing worth keeping.
	if rev, err := s.SetUnderstanding(ctx, job, th.ID, "v1 [#1]"); err != nil || rev != 0 {
		t.Fatalf("first = %d, %v; want 0", rev, err)
	}
	if got, _ := s.Thread(ctx, th.ID); got.Understanding != "v1 [#1]" || got.Stale {
		t.Fatalf("after first: %q stale=%v", got.Understanding, got.Stale)
	}
	clock = clock.Add(time.Hour)
	replaced := s.Now()
	if rev, err := s.SetUnderstanding(ctx, job, th.ID, "v2 [#1] [#2]"); err != nil || rev != 1 {
		t.Fatalf("second = %d, %v; want 1", rev, err)
	}
	// The same text again saves no revision.
	if rev, err := s.SetUnderstanding(ctx, job, th.ID, "v2 [#1] [#2]"); err != nil || rev != 0 {
		t.Fatalf("unchanged = %d, %v; want 0", rev, err)
	}
	clock = clock.Add(time.Hour)
	if rev, err := s.SetUnderstanding(ctx, job, th.ID, "v3 [#3]"); err != nil || rev != 2 {
		t.Fatalf("third = %d, %v; want 2", rev, err)
	}
	revs, err := s.ThreadRevisions(ctx, th.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []Revision{{2, "v2 [#1] [#2]", s.Now()}, {1, "v1 [#1]", replaced}}
	if !slices.Equal(revs, want) {
		t.Fatalf("revisions = %+v, want %+v", revs, want)
	}
	if got, _ := s.ThreadRevisions(ctx, th.ID, 1); len(got) != 1 || got[0].Rev != 2 {
		t.Fatalf("limit 1 = %+v", got)
	}
	if _, err := s.SetUnderstanding(ctx, job, 999, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown thread: err = %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'thread.understanding'`); n != 4 {
		t.Fatalf("audit rows = %d, want 4", n)
	}
	// get_thread's view carries the dates of the last 3, newest first, and
	// no revision text.
	for i := range 3 {
		clock = clock.Add(time.Hour)
		if _, err := s.SetUnderstanding(ctx, job, th.ID, fmt.Sprintf("v%d [#3]", i+4)); err != nil {
			t.Fatal(err)
		}
	}
	v, err := s.ViewThread(ctx, 0, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Revisions) != RevisionsShown || v.Revisions[0] != s.Now() || v.Revisions[0] <= v.Revisions[2] {
		t.Fatalf("revision dates = %v", v.Revisions)
	}
	if v.Understanding != "v6 [#3]" {
		t.Fatalf("understanding = %q", v.Understanding)
	}
}

// ThreadByTitle finds a title in any case with runs of space ignored, and
// ViewThread knows no thread it was not given.
func TestThreadByTitle(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	th := mustThread(t, s, "Offline  mode")
	for _, q := range []string{"Offline mode", "OFFLINE MODE", "  offline \n mode "} {
		if got, err := s.ThreadByTitle(ctx, q); err != nil || got.ID != th.ID {
			t.Errorf("ThreadByTitle(%q) = %+v, %v", q, got, err)
		}
	}
	for _, q := range []string{"", "Offline", fmt.Sprint(th.ID)} {
		if _, err := s.ThreadByTitle(ctx, q); !errors.Is(err, ErrNotFound) {
			t.Errorf("ThreadByTitle(%q): err = %v", q, err)
		}
	}
	if _, err := s.ViewThread(ctx, 0, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ViewThread(999): err = %v", err)
	}
}

// DecideProposal moves only a proposal; SetLinkState may still dismiss a
// confirmed link (withdrawal).
func TestDecideProposal(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	a := saveOne(t, s, ps[0], "k1", true, finding("One", "b"))
	b := saveOne(t, s, ps[1], "k2", true, finding("Two", "b"))
	l, err := s.CreateLink(ctx, job, NewLink{From: a, To: b, Relation: RelSupports, Origin: OriginAI})
	if err != nil {
		t.Fatal(err)
	}
	bo := Actor{PersonID: ps[1].ID, Via: "web"}
	if changed, err := s.DecideProposal(ctx, bo, l.ID, LinkConfirmed); err != nil || !changed {
		t.Fatalf("confirm: %v %v", changed, err)
	}
	if changed, err := s.DecideProposal(ctx, bo, l.ID, LinkConfirmed); err != nil || changed {
		t.Fatalf("confirm again: %v %v", changed, err)
	}
	if _, err := s.DecideProposal(ctx, bo, l.ID, LinkDismissed); !errors.Is(err, ErrTransition) {
		t.Fatalf("dismiss a confirmed link as a proposal: err = %v", err)
	}
	if changed, err := s.SetLinkState(ctx, job, l.ID, LinkDismissed); err != nil || !changed {
		t.Fatalf("server dismisses a confirmed link: %v %v", changed, err)
	}
}

// Concurrent refreshes of one thread each save the text they replaced under
// a rev of its own: revs run 1..n with no gap and no text lost.
func TestSetUnderstandingConcurrent(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	th := mustThread(t, s, "Search quality")
	if _, err := s.SetUnderstanding(ctx, job, th.ID, "start"); err != nil {
		t.Fatal(err)
	}
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Go(func() {
			if _, err := s.SetUnderstanding(ctx, job, th.ID, fmt.Sprintf("text %d", i)); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	revs, err := s.ThreadRevisions(ctx, th.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != n {
		t.Fatalf("%d revisions, want %d", len(revs), n)
	}
	texts := map[string]bool{}
	for i, r := range revs {
		if r.Rev != n-i {
			t.Fatalf("revs = %+v: not 1..%d", revs, n)
		}
		texts[r.Understanding] = true
	}
	cur, _ := s.Thread(ctx, th.ID)
	texts[cur.Understanding] = true
	if len(texts) != n+1 || !texts["start"] {
		t.Fatalf("texts kept = %v, want start and all %d writes", texts, n)
	}
}

func TestLinks(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	asAda, asBo := Actor{ada.ID, "web"}, Actor{bo.ID, "web"}
	th := mustThread(t, s, "SQLite enough")
	a1 := saveOne(t, s, ada, "a1", true, NewEntry{Kind: "finding", Evidence: "tested", Title: "200 writers, no busy errors", Body: "WAL on."})
	b1 := saveOne(t, s, bo, "b1", true, NewEntry{Kind: "finding", Evidence: "tested", Title: "Locked at 50 writers", Body: "3% failed."})
	bDraft := saveOne(t, s, bo, "b2", false, finding("Bo's busy_timeout draft", "Only bo sees this."))
	gone := saveOne(t, s, ada, "a2", true, finding("Soon withdrawn", "x"))
	for _, id := range []int64{a1, b1} {
		if err := s.SetEntryThread(ctx, job, id, th.ID); err != nil {
			t.Fatal(err)
		}
	}

	ai, err := s.CreateLink(ctx, job, NewLink{From: b1, To: a1, Relation: RelContradicts, Origin: OriginAI, Note: " may conflict \n with #1 "})
	if err != nil {
		t.Fatal(err)
	}
	if ai.State != LinkProposed || ai.Note != "may conflict with #1" || ai.Created != s.Now() {
		t.Fatalf("AI link = %+v", ai)
	}
	human, err := s.CreateLink(ctx, asBo, NewLink{From: bDraft, To: b1, Relation: RelSupports, Origin: OriginHuman, State: LinkConfirmed})
	if err != nil {
		t.Fatalf("human link from own draft: %v", err)
	}
	toGone, err := s.CreateLink(ctx, asAda, NewLink{From: gone, To: a1, Relation: RelRelated, Origin: OriginHuman})
	if err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct {
		by   Actor
		link NewLink
		want error
	}{
		"same link again":       {job, NewLink{From: b1, To: a1, Relation: RelContradicts, Origin: OriginAI}, ErrExists},
		"same link by a person": {asAda, NewLink{From: b1, To: a1, Relation: RelContradicts, Origin: OriginHuman}, ErrExists},
		"AI link to a draft":    {job, NewLink{From: a1, To: bDraft, Relation: RelRelated, Origin: OriginAI}, ErrNotShared},
		"other person's draft":  {asAda, NewLink{From: a1, To: bDraft, Relation: RelRelated, Origin: OriginHuman}, ErrNotFound},
		"unknown entry":         {job, NewLink{From: a1, To: 999, Relation: RelRelated, Origin: OriginAI}, ErrNotFound},
	} {
		if _, err := s.CreateLink(ctx, c.by, c.link); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	for name, nl := range map[string]NewLink{
		"to itself":          {From: a1, To: a1, Relation: RelRelated, Origin: OriginHuman},
		"AI link confirmed":  {From: a1, To: b1, Relation: RelSupports, Origin: OriginAI, State: LinkConfirmed},
		"created dismissed":  {From: a1, To: b1, Relation: RelSupports, Origin: OriginHuman, State: LinkDismissed},
		"unknown relation":   {From: a1, To: b1, Relation: "refutes", Origin: OriginHuman},
		"unknown origin":     {From: a1, To: b1, Relation: RelSupports, Origin: "bot"},
		"note over 300":      {From: a1, To: b1, Relation: RelSupports, Origin: OriginHuman, Note: strings.Repeat("x", 301)},
		"unknown state name": {From: a1, To: b1, Relation: RelSupports, Origin: OriginHuman, State: "open"},
	} {
		if _, err := s.CreateLink(ctx, asAda, nl); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// Withdrawing an entry hides its links; a withdrawn entry takes no new ones.
	if _, err := s.WithdrawEntry(ctx, ada.ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateLink(ctx, asAda, NewLink{From: a1, To: gone, Relation: RelSupports, Origin: OriginHuman}); !errors.Is(err, ErrWithdrawn) {
		t.Errorf("link to a withdrawn entry: err = %v", err)
	}

	linkIDs := func(q LinkQuery) []int64 {
		t.Helper()
		ls, err := s.Links(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, l := range ls {
			out = append(out, l.ID)
		}
		return out
	}
	for name, c := range map[string]struct {
		q    LinkQuery
		want []int64
	}{
		"ada sees":            {LinkQuery{ReaderID: ada.ID}, []int64{ai.ID}},
		"bo sees his draft's": {LinkQuery{ReaderID: bo.ID}, []int64{ai.ID, human.ID}},
		"by entry":            {LinkQuery{ReaderID: bo.ID, EntryID: bDraft}, []int64{human.ID}},
		"by thread":           {LinkQuery{ReaderID: bo.ID, ThreadID: th.ID}, []int64{ai.ID, human.ID}},
		"by state":            {LinkQuery{ReaderID: bo.ID, State: LinkConfirmed}, []int64{human.ID}},
		"other thread":        {LinkQuery{ReaderID: bo.ID, ThreadID: 999}, nil},
	} {
		if got := linkIDs(c.q); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if got := linkIDs(LinkQuery{ReaderID: ada.ID, EntryID: gone}); len(got) != 0 {
		t.Errorf("link %d to a withdrawn entry listed: %v", toGone.ID, got)
	}

	// State changes.
	for _, c := range []struct {
		by      Actor
		link    int64
		state   string
		changed bool
		err     error
	}{
		{asAda, human.ID, LinkDismissed, false, ErrNotFound}, // ada cannot see bo's draft
		{asAda, ai.ID, LinkProposed, false, nil},             // already proposed
		{asAda, ai.ID, LinkConfirmed, true, nil},
		{asAda, ai.ID, LinkConfirmed, false, nil},
		{asBo, ai.ID, LinkProposed, false, ErrTransition},
		{asBo, ai.ID, LinkDismissed, true, nil},
		{asBo, ai.ID, LinkConfirmed, false, ErrTransition},
		{asBo, ai.ID, LinkProposed, false, ErrTransition},
		{job, toGone.ID, LinkDismissed, true, nil}, // the server dismisses a withdrawn entry's links (PR 23)
		{job, 999, LinkDismissed, false, ErrNotFound},
		{asBo, human.ID, "open", false, ErrTransition},
	} {
		changed, err := s.SetLinkState(ctx, c.by, c.link, c.state)
		if changed != c.changed || !errors.Is(err, c.err) {
			t.Errorf("person %d sets link %d to %s: %v, %v; want %v, %v", c.by.PersonID, c.link, c.state, changed, err, c.changed, c.err)
		}
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action IN ('link.confirmed', 'link.dismissed')`); n != 3 {
		t.Errorf("state-change audit rows = %d, want 3", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'link.create'`); n != 3 {
		t.Errorf("link.create audit rows = %d, want 3", n)
	}
}

func TestInsights(t *testing.T) {
	clock := testNow
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	a1 := saveOne(t, s, ada, "a1", true, finding("Spam at one provider", "DMARC missing."))
	b1 := saveOne(t, s, bo, "b1", true, finding("Mail lands in junk", "No DMARC record."))
	draft := saveOne(t, s, bo, "b2", false, finding("Bo's DMARC draft", "x"))
	gone := saveOne(t, s, bo, "b3", true, finding("Withdrawn mail note", "x"))
	if _, err := s.WithdrawEntry(ctx, bo.ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	th := mustThread(t, s, "Email deliverability")

	first, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightOverlap, Body: " Ada and Bo both chased the same spam problem. ",
		EntryIDs: []int64{a1, b1}, ThreadIDs: []int64{th.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if first.Body != "Ada and Bo both chased the same spam problem." {
		t.Fatalf("body = %q", first.Body)
	}
	clock = clock.Add(time.Minute)
	second, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightGap, Body: "Nobody tested Gmail.", EntryIDs: []int64{a1}})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		in   NewInsight
		want error
	}{
		"cites a draft":     {NewInsight{Kind: InsightGap, Body: "b", EntryIDs: []int64{draft}}, ErrNotShared},
		"cites a withdrawn": {NewInsight{Kind: InsightGap, Body: "b", EntryIDs: []int64{a1, gone}}, ErrWithdrawn},
		"unknown entry":     {NewInsight{Kind: InsightGap, Body: "b", EntryIDs: []int64{999}}, ErrNotFound},
		"unknown thread":    {NewInsight{Kind: InsightGap, Body: "b", EntryIDs: []int64{a1}, ThreadIDs: []int64{999}}, ErrNotFound},
	} {
		if _, err := s.CreateInsight(ctx, job, c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	for name, in := range map[string]NewInsight{
		"no entries":   {Kind: InsightGap, Body: "b"},
		"unknown kind": {Kind: "idea", Body: "b", EntryIDs: []int64{a1}},
		"empty body":   {Kind: InsightGap, Body: " ", EntryIDs: []int64{a1}},
	} {
		if _, err := s.CreateInsight(ctx, job, in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	list := func(q InsightQuery) []int64 {
		t.Helper()
		q.Limit = 10
		got, err := s.Insights(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, in := range got {
			out = append(out, in.ID)
		}
		return out
	}
	if got, _ := s.Insights(ctx, InsightQuery{Limit: 10}); len(got) != 2 || got[1].ID != first.ID ||
		!slices.Equal(got[1].EntryIDs, []int64{a1, b1}) || !slices.Equal(got[1].ThreadIDs, []int64{th.ID}) ||
		got[0].ThreadIDs == nil || got[0].Feedback != "" || got[0].Dismissed {
		t.Fatalf("insights = %+v", got)
	}

	asAda, asBo := Actor{ada.ID, "web"}, Actor{bo.ID, "web"}
	if err := s.SetInsightFeedback(ctx, asAda, first.ID, FeedbackUseful); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInsightFeedback(ctx, asBo, second.ID, FeedbackNotUseful); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInsightFeedback(ctx, asBo, first.ID, "meh"); err == nil {
		t.Error("unknown feedback accepted")
	}
	if err := s.SetInsightFeedback(ctx, asBo, 999, FeedbackUseful); !errors.Is(err, ErrNotFound) {
		t.Errorf("feedback on unknown insight: err = %v", err)
	}
	if got := list(InsightQuery{Feedback: FeedbackNotUseful}); !slices.Equal(got, []int64{second.ID}) {
		t.Errorf("not useful = %v", got)
	}
	if err := s.DismissInsight(ctx, asAda, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissInsight(ctx, asAda, second.ID); err != nil {
		t.Errorf("second dismiss: %v", err)
	}
	if err := s.DismissInsight(ctx, asAda, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("dismiss unknown: err = %v", err)
	}
	if got := list(InsightQuery{}); !slices.Equal(got, []int64{first.ID}) {
		t.Errorf("open insights = %v", got)
	}
	// Dismissed insights with not_useful feedback stay available as negative
	// examples for review.
	if got := list(InsightQuery{IncludeDismissed: true, Feedback: FeedbackNotUseful}); !slices.Equal(got, []int64{second.ID}) {
		t.Errorf("negative examples = %v", got)
	}
	if _, err := s.Insights(ctx, InsightQuery{}); err == nil {
		t.Error("zero limit accepted")
	}
}

func TestConfirmDecision(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	dec := saveOne(t, s, ada, "d1", true, NewEntry{Kind: "decision", Evidence: "observation", Title: "Keep a free tier", Body: "Proposed."})
	draftDec := saveOne(t, s, ada, "d2", false, NewEntry{Kind: "decision", Evidence: "ai_suggestion", Title: "Usage pricing", Body: "AI idea."})
	notDec := saveOne(t, s, ada, "f1", true, finding("A finding", "x"))

	if _, err := s.ConfirmDecision(ctx, Actor{Via: "job"}, dec); err == nil {
		t.Fatal("the server confirmed a decision")
	}
	if changed, err := s.ConfirmDecision(ctx, Actor{bo.ID, "web"}, dec); err != nil || !changed {
		t.Fatalf("confirm = %v, %v", changed, err)
	}
	if changed, err := s.ConfirmDecision(ctx, Actor{ada.ID, "web"}, dec); err != nil || changed {
		t.Fatalf("confirm again = %v, %v", changed, err)
	}
	var by int64
	if err := s.DB.QueryRow(`SELECT confirmed_by FROM entries WHERE id = ?`, dec).Scan(&by); err != nil || by != bo.ID {
		t.Fatalf("confirmed_by = %d, %v; want %d", by, err, bo.ID)
	}
	for _, id := range []int64{draftDec, notDec, 999} {
		if _, err := s.ConfirmDecision(ctx, Actor{bo.ID, "web"}, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("confirm %d: err = %v", id, err)
		}
	}
	if err := s.AuditAction(ctx, Actor{Via: "admin"}, "seed.loaded", "m2"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Audited(ctx, "seed.loaded", "m2"); err != nil || !ok {
		t.Errorf("Audited(seed.loaded, m2) = %v, %v", ok, err)
	}
	if ok, err := s.Audited(ctx, "seed.loaded", "m3"); err != nil || ok {
		t.Errorf("Audited(seed.loaded, m3) = %v, %v", ok, err)
	}
}
