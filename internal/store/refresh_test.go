package store

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
)

// refreshFixture is a thread with two shared entries by ada, bo's draft put
// in it by bo, ada's withdrawn entry, and a shared entry in another thread.
type refreshFixture struct {
	s                        *Store
	ada, bo                  Person
	th, other                Thread
	a1, a2, draft, gone, off int64
}

func newRefreshFixture(t *testing.T) refreshFixture {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	ps := addPeople(t, s, "ada", "bo")
	f := refreshFixture{s: s, ada: ps[0], bo: ps[1]}
	f.th, f.other = mustThread(t, s, "SQLite enough"), mustThread(t, s, "Offline mode")
	f.a1 = saveOne(t, s, f.ada, "r1", true, finding("WAL serves 1,200 reads a second", "Staging box."))
	f.a2 = saveOne(t, s, f.ada, "r2", true, finding("Lock errors at 50 writers", "Sync service."))
	f.draft = saveOne(t, s, f.bo, "r3", false, finding("Draft about writers", "Only bo sees this."))
	f.gone = saveOne(t, s, f.ada, "r4", true, finding("Withdrawn writer test", "Gone soon."))
	f.off = saveOne(t, s, f.bo, "r5", true, finding("Safari stores 1 GB", "Offline."))
	for _, id := range []int64{f.a1, f.a2, f.gone} {
		if err := s.SetEntryThread(ctx, job, id, f.th.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetEntryThread(ctx, Actor{PersonID: f.bo.ID, Via: "web"}, f.draft, f.th.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEntryThread(ctx, job, f.off, f.other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WithdrawEntry(ctx, f.ada.ID, f.gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f refreshFixture) subject(t *testing.T) RefreshSubject {
	t.Helper()
	sub, err := f.s.RefreshSubject(context.Background(), f.th.ID)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

// A refresh reads the thread's shared entries only: never a draft (even one
// its author put in the thread), never a withdrawn entry, never another
// thread's entry; and links only between those entries.
func TestRefreshSubjectSharedOnly(t *testing.T) {
	f := newRefreshFixture(t)
	ctx := context.Background()
	for _, nl := range []NewLink{
		{From: f.a2, To: f.a1, Relation: RelContradicts, Origin: OriginAI},
		{From: f.a1, To: f.off, Relation: RelRelated, Origin: OriginAI},
		{From: f.draft, To: f.a1, Relation: RelSupports, Origin: OriginHuman},
	} {
		by := job
		if nl.Origin == OriginHuman {
			by = Actor{PersonID: f.bo.ID, Via: "web"}
		}
		if _, err := f.s.CreateLink(ctx, by, nl); err != nil {
			t.Fatal(err)
		}
	}
	sub := f.subject(t)
	var ids []int64
	for _, e := range sub.Entries {
		ids = append(ids, e.ID)
	}
	if !slices.Equal(ids, []int64{f.a1, f.a2}) {
		t.Fatalf("entries = %v, want %v", ids, []int64{f.a1, f.a2})
	}
	if !sub.Stale || len(sub.Seen) != 0 || sub.Understanding != "" {
		t.Fatalf("subject = %+v", sub)
	}
	if len(sub.Links) != 1 || sub.Links[0].From != f.a2 || sub.Links[0].Relation != RelContradicts {
		t.Fatalf("links = %+v", sub.Links)
	}
	if e := sub.Entries[0]; e.Author != "ada" || e.Title != "WAL serves 1,200 reads a second" || e.SharedAt == "" {
		t.Fatalf("entry = %+v", e)
	}
	if _, err := f.s.RefreshSubject(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown thread: %v", err)
	}
}

// A digest changes with what an entry says and with its decision and
// supersede state, and not otherwise.
func TestRefreshEntryDigest(t *testing.T) {
	e := RefreshEntry{ID: 1, Author: "ada", Kind: "decision", Evidence: "observation", Title: "t", Body: "b", SharedAt: "x"}
	d := e.Digest()
	if len(d) != 32 || d != e.Digest() {
		t.Fatalf("digest %q", d)
	}
	for _, change := range []func(*RefreshEntry){
		func(e *RefreshEntry) { e.Title = "u" },
		func(e *RefreshEntry) { e.Detail = "more" },
		func(e *RefreshEntry) { e.Confirmed = true },
		func(e *RefreshEntry) { e.SupersededBy = 7 },
		func(e *RefreshEntry) { e.Kind = "finding" },
	} {
		c := e
		change(&c)
		if c.Digest() == d {
			t.Fatalf("digest unchanged by %+v", c)
		}
	}
}

func (f refreshFixture) apply(t *testing.T, r Refresh) RefreshResult {
	t.Helper()
	res, err := f.s.ApplyRefresh(context.Background(), job, r)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f refreshFixture) thread(t *testing.T) (Thread, map[int64]string) {
	t.Helper()
	sub := f.subject(t)
	return sub.Thread, sub.Seen
}

// ApplyRefresh writes the understanding, its revision and refresh_seen, and
// clears stale only when what the understanding covers is every entry.
func TestApplyRefresh(t *testing.T) {
	f := newRefreshFixture(t)
	sub := f.subject(t)
	basis := Digests(sub.Entries)
	first := "## Load\n- WAL serves reads [#1]\n"
	res := f.apply(t, Refresh{ThreadID: f.th.ID, Was: "", Basis: basis, Understanding: first, Seen: basis})
	if !res.Applied || res.Rev != 0 || res.Stale {
		t.Fatalf("first = %+v", res)
	}
	th, seen := f.thread(t)
	if th.Understanding != first || th.Stale || !maps.Equal(seen, basis) {
		t.Fatalf("thread = %+v, seen %v", th, seen)
	}
	// The same text again saves no revision.
	if res := f.apply(t, Refresh{ThreadID: f.th.ID, Was: first, Basis: basis, Understanding: first, Seen: basis}); !res.Applied || res.Rev != 0 {
		t.Fatalf("same text = %+v", res)
	}
	// A new text saves the old one as rev 1. Seen covering only part of the
	// entries leaves the thread stale.
	part := map[int64]string{f.a1: basis[f.a1]}
	second := "## Load\n- Lock errors at 50 writers [#2]\n"
	res = f.apply(t, Refresh{ThreadID: f.th.ID, Was: first, Basis: basis, Understanding: second, Seen: part})
	if !res.Applied || res.Rev != 1 || !res.Stale {
		t.Fatalf("second = %+v", res)
	}
	th, seen = f.thread(t)
	if th.Understanding != second || !th.Stale || !maps.Equal(seen, part) {
		t.Fatalf("thread = %+v, seen %v", th, seen)
	}
	revs, err := f.s.ThreadRevisions(context.Background(), f.th.ID, 5)
	if err != nil || len(revs) != 1 || revs[0].Understanding != first {
		t.Fatalf("revisions = %+v, %v", revs, err)
	}
	if n := countRows(t, f.s, `SELECT COUNT(*) FROM audit WHERE action = 'thread.refresh'`); n != 3 {
		t.Fatalf("%d refresh audit rows", n)
	}
	if _, err := f.s.ApplyRefresh(context.Background(), job, Refresh{ThreadID: 999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown thread: %v", err)
	}
}

// The race guard: a thread that changed while the model worked (an entry
// joined, was corrected or withdrawn, or another refresh wrote) is left as
// it is, stale.
func TestApplyRefreshThreadChanged(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(t *testing.T, f refreshFixture){
		"entry joined": func(t *testing.T, f refreshFixture) {
			id := saveOne(t, f.s, f.bo, "late", true, finding("A late writer test", "New."))
			if err := f.s.SetEntryThread(ctx, job, id, f.th.ID); err != nil {
				t.Fatal(err)
			}
		},
		"entry corrected": func(t *testing.T, f refreshFixture) {
			c := correction(f.ada, f.a1)
			c.Body = ptr("Staging box, 2 vCPU.")
			if _, err := f.s.CorrectEntry(ctx, c); err != nil {
				t.Fatal(err)
			}
		},
		"entry withdrawn": func(t *testing.T, f refreshFixture) {
			if _, err := f.s.WithdrawEntry(ctx, f.ada.ID, f.a2, "mcp"); err != nil {
				t.Fatal(err)
			}
		},
		"entry moved out": func(t *testing.T, f refreshFixture) {
			if err := f.s.SetEntryThread(ctx, job, f.a2, f.other.ID); err != nil {
				t.Fatal(err)
			}
		},
		"another refresh wrote": func(t *testing.T, f refreshFixture) {
			if _, err := f.s.SetUnderstanding(ctx, job, f.th.ID, "## Other\n- text [#1]\n"); err != nil {
				t.Fatal(err)
			}
			if err := f.s.MarkThreadStale(ctx, f.th.ID); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRefreshFixture(t)
			sub := f.subject(t)
			basis := Digests(sub.Entries)
			change(t, f)
			res := f.apply(t, Refresh{ThreadID: f.th.ID, Was: sub.Understanding, Basis: basis,
				Understanding: "## New\n- text [#1]\n", Seen: basis,
				Links: []NewLink{{From: f.a2, To: f.a1, Relation: RelContradicts, Note: "may conflict"}}})
			if res.Applied {
				t.Fatalf("applied over a change: %+v", res)
			}
			th, _ := f.thread(t)
			if !th.Stale || th.Understanding == "## New\n- text [#1]\n" {
				t.Fatalf("thread = %+v", th)
			}
			if n := countRows(t, f.s, `SELECT COUNT(*) FROM links`); n != 0 {
				t.Fatalf("%d links written", n)
			}
		})
	}
}

// Proposed links are AI proposals; one that exists between the same two
// entries with the same relation, either way round and in any state, is not
// proposed again, and neither is one to an entry no longer shared.
func TestApplyRefreshLinks(t *testing.T) {
	f := newRefreshFixture(t)
	ctx := context.Background()
	third := saveOne(t, f.s, f.bo, "r6", true, finding("Busy timeout fixes lock errors", "5 s."))
	if err := f.s.SetEntryThread(ctx, job, third, f.th.ID); err != nil {
		t.Fatal(err)
	}
	dismissed, err := f.s.CreateLink(ctx, job, NewLink{From: third, To: f.a2, Relation: RelSupersedes, Origin: OriginAI})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideProposal(ctx, Actor{PersonID: f.ada.ID, Via: "web"}, dismissed.ID, LinkDismissed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateLink(ctx, job, NewLink{From: f.a1, To: f.a2, Relation: RelContradicts, Origin: OriginAI}); err != nil {
		t.Fatal(err)
	}
	sub := f.subject(t)
	basis := Digests(sub.Entries)
	res := f.apply(t, Refresh{ThreadID: f.th.ID, Basis: basis, Understanding: "## L\n- x [#1]\n", Seen: basis, Links: []NewLink{
		{From: f.a2, To: f.a1, Relation: RelContradicts, Note: "reversed: exists"},
		{From: f.a2, To: third, Relation: RelSupersedes, Note: "reversed: dismissed"},
		{From: third, To: f.a1, Relation: RelDuplicates, Note: "new"},
		{From: third, To: f.gone, Relation: RelDuplicates, Note: "withdrawn end"},
	}})
	if !res.Applied || len(res.Links) != 1 || res.Skipped != 3 {
		t.Fatalf("result = %+v", res)
	}
	l := res.Links[0]
	if l.From != third || l.To != f.a1 || l.Origin != OriginAI || l.State != LinkProposed || l.Note != "new" {
		t.Fatalf("link = %+v", l)
	}
}

// Withdrawing a shared entry marks its thread stale, so the next refresh
// drops it; withdrawing a draft, which never reached the understanding, does
// not.
func TestWithdrawMarksThreadStale(t *testing.T) {
	f := newRefreshFixture(t)
	ctx := context.Background()
	stale := func() bool {
		th, err := f.s.Thread(ctx, f.th.ID)
		if err != nil {
			t.Fatal(err)
		}
		return th.Stale
	}
	sub := f.subject(t)
	basis := Digests(sub.Entries)
	f.apply(t, Refresh{ThreadID: f.th.ID, Basis: basis, Understanding: "## L\n- x [#1]\n", Seen: basis})
	if stale() {
		t.Fatal("stale after a full refresh")
	}
	if _, err := f.s.WithdrawEntry(ctx, f.bo.ID, f.draft, "mcp"); err != nil || stale() {
		t.Fatalf("draft withdrawal: stale %v, %v", stale(), err)
	}
	if _, err := f.s.WithdrawEntry(ctx, f.ada.ID, f.a1, "mcp"); err != nil || !stale() {
		t.Fatalf("shared withdrawal: stale %v, %v", stale(), err)
	}
}

// The sweep lists stale threads with no refresh queued or running.
func TestStaleThreadsWaiting(t *testing.T) {
	f := newRefreshFixture(t)
	ctx := context.Background()
	// The fixture's withdrawal queued a refresh (PRD 10.5 step 3); start
	// with none.
	if _, err := f.s.DB.ExecContext(ctx, `DELETE FROM jobs WHERE kind = ?`, RefreshJobKind); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.StaleThreadsWaiting(ctx, RefreshJobKind)
	if err != nil || !slices.Equal(got, []int64{f.th.ID, f.other.ID}) {
		t.Fatalf("waiting = %v, %v", got, err)
	}
	if _, err := f.s.EnqueueJob(ctx, RefreshJobKind, `{"thread_id":1}`, testNow); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EnqueueJob(ctx, "place", `{"thread_id":2}`, testNow); err != nil {
		t.Fatal(err)
	}
	got, err = f.s.StaleThreadsWaiting(ctx, RefreshJobKind)
	if err != nil || !slices.Equal(got, []int64{f.other.ID}) {
		t.Fatalf("waiting = %v, %v", got, err)
	}
	for id, want := range map[int64]bool{f.th.ID: true, f.other.ID: false} {
		if p, err := f.s.ThreadJobPending(ctx, RefreshJobKind, id); err != nil || p != want {
			t.Fatalf("thread %d pending = %v, %v", id, p, err)
		}
	}
	if _, err := f.s.DB.ExecContext(ctx, `UPDATE threads SET refresh_seen = '[1]'`); err == nil {
		t.Fatal("refresh_seen took a JSON array")
	}
}
