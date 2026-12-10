package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// An insight's entries are a set: stored sorted, and the same kind with the
// same set is not stored twice, open or dismissed. A batch skips what it
// cannot store and keeps the rest.
func TestInsightDedupeAndBatch(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	a1 := saveOne(t, s, ada, "a1", true, finding("Spam at one provider", "DMARC missing."))
	b1 := saveOne(t, s, bo, "b1", true, finding("Mail lands in junk", "No DMARC record."))
	b2 := saveOne(t, s, bo, "b2", true, finding("Mail note to withdraw", "x"))
	th := mustThread(t, s, "Email deliverability")

	first, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightOverlap, Body: "Both chased spam [#1, #2].",
		EntryIDs: []int64{b1, a1, b1}, ThreadIDs: []int64{th.ID, th.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(first.EntryIDs, []int64{a1, b1}) || !slices.Equal(first.ThreadIDs, []int64{th.ID}) {
		t.Fatalf("ids not canonical: %+v", first)
	}
	if _, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightOverlap, Body: "Again, other words.", EntryIDs: []int64{a1, b1}}); !errors.Is(err, ErrExists) {
		t.Fatalf("same kind and entries: err = %v", err)
	}
	// Another kind over the same entries is another observation.
	conflict, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightConflict, Body: "They disagree.", EntryIDs: []int64{b1, a1}})
	if err != nil {
		t.Fatal(err)
	}
	// Dismissed is not forgotten.
	if err := s.DismissInsight(ctx, Actor{ada.ID, "web"}, conflict.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightConflict, Body: "They disagree.", EntryIDs: []int64{a1, b1}}); !errors.Is(err, ErrExists) {
		t.Fatalf("same as a dismissed insight: err = %v", err)
	}

	if _, err := s.WithdrawEntry(ctx, bo.ID, b2, "mcp"); err != nil {
		t.Fatal(err)
	}
	audits := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'insight.create'`)
	out, err := s.CreateInsights(ctx, job, []NewInsight{
		{Kind: InsightGap, Body: "Nobody tested Gmail.", EntryIDs: []int64{a1}},
		{Kind: InsightOverlap, Body: "Repeat.", EntryIDs: []int64{a1, b1}},
		{Kind: InsightGap, Body: "Cites a withdrawn entry.", EntryIDs: []int64{b2}},
		{Kind: InsightDiscuss, Body: "Talk about it.", EntryIDs: []int64{b1}, ThreadIDs: []int64{th.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 4 || out[0].Insight.ID == 0 || !errors.Is(out[1].Skipped, ErrExists) || !errors.Is(out[2].Skipped, ErrWithdrawn) ||
		out[3].Insight.ID == 0 || out[0].Skipped != nil || out[3].Skipped != nil {
		t.Fatalf("outcomes = %+v", out)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'insight.create'`); n != audits+2 {
		t.Fatalf("audit rows %d, want %d", n, audits+2)
	}
	// A failure other than a skip stores none of the batch.
	before := countRows(t, s, `SELECT COUNT(*) FROM insights`)
	if _, err := s.CreateInsights(ctx, job, []NewInsight{
		{Kind: InsightGap, Body: "Fine on its own.", EntryIDs: []int64{b1}},
		{Kind: "idea", Body: "Unknown kind.", EntryIDs: []int64{a1}},
	}); err == nil {
		t.Fatal("a bad kind was accepted")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM insights`); n != before {
		t.Fatalf("a failed batch stored %d insights", n-before)
	}
}

// OnlyShared hides an insight once an entry it cites is withdrawn, and ID
// picks one insight.
func TestInsightQueryOnlySharedAndID(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	a1 := saveOne(t, s, ps[0], "a1", true, finding("One", "x"))
	b1 := saveOne(t, s, ps[1], "b1", true, finding("Two", "x"))
	keep, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightGap, Body: "Keep.", EntryIDs: []int64{a1}})
	if err != nil {
		t.Fatal(err)
	}
	hide, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightOverlap, Body: "Hide.", EntryIDs: []int64{a1, b1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WithdrawEntry(ctx, ps[1].ID, b1, "mcp"); err != nil {
		t.Fatal(err)
	}
	// The withdrawal dismissed it and replaced its body (PRD 10.5 step 2).
	// Open it again, as a database not cleaned yet could hold it, to check
	// that OnlyShared hides it all the same.
	var body string
	var dismissed bool
	if err := s.DB.QueryRowContext(ctx, `SELECT body, dismissed FROM insights WHERE id = ?`, hide.ID).Scan(&body, &dismissed); err != nil ||
		!dismissed || body != InsightWithdrawnBody {
		t.Fatalf("insight citing the withdrawn entry: %q %v %v", body, dismissed, err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE insights SET dismissed = 0 WHERE id = ?`, hide.ID); err != nil {
		t.Fatal(err)
	}
	ids := func(q InsightQuery) []int64 {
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
	if got := ids(InsightQuery{}); !slices.Equal(got, []int64{hide.ID, keep.ID}) {
		t.Fatalf("all open = %v", got)
	}
	if got := ids(InsightQuery{OnlyShared: true}); !slices.Equal(got, []int64{keep.ID}) {
		t.Fatalf("only shared = %v", got)
	}
	if got := ids(InsightQuery{ID: hide.ID}); !slices.Equal(got, []int64{hide.ID}) {
		t.Fatalf("by id = %v", got)
	}
	if got := ids(InsightQuery{ID: hide.ID, OnlyShared: true}); len(got) != 0 {
		t.Fatalf("hidden by id = %v", got)
	}
}

// ReviewEntries reads shared entries in threads only: those of the window,
// and older ones of the same threads up to the per-thread limit. Drafts,
// withdrawn entries and entries in no thread never appear.
func TestReviewEntries(t *testing.T) {
	clock := time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC)
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), WithClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	mail, quiet := mustThread(t, s, "Mail"), mustThread(t, s, "Quiet")
	put := func(id, thread int64) {
		t.Helper()
		if err := s.SetEntryThread(ctx, job, id, thread); err != nil {
			t.Fatal(err)
		}
	}
	day := func(d int) { clock = time.Date(2026, 11, 20+d, 4, 0, 0, 0, time.UTC) }

	old1 := saveOne(t, s, bo, "o1", true, finding("Oldest mail finding", strings.Repeat("long body ", 40)))
	put(old1, mail.ID)
	day(1)
	old2 := saveOne(t, s, bo, "o2", true, finding("Older mail finding", "x"))
	put(old2, mail.ID)
	day(2)
	old3 := saveOne(t, s, ada, "o3", true, NewEntry{Kind: "decision", Evidence: "observation", Title: "Use DMARC", Body: "Proposed."})
	put(old3, mail.ID)
	if _, err := s.ConfirmDecision(ctx, Actor{bo.ID, "web"}, old3); err != nil {
		t.Fatal(err)
	}
	quietOld := saveOne(t, s, ada, "q1", true, finding("Quiet thread note", "x"))
	put(quietOld, quiet.ID)
	day(10) // the window starts at day 9
	recent := saveOne(t, s, ada, "r1", true, finding("Recent mail finding", "x"))
	put(recent, mail.ID)
	draft := saveOne(t, s, ada, "r2", false, finding("Ada's mail draft", "x"))
	put(draft, mail.ID)
	gone := saveOne(t, s, bo, "r3", true, finding("Withdrawn mail note", "x"))
	put(gone, mail.ID)
	if _, err := s.WithdrawEntry(ctx, bo.ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	loose := saveOne(t, s, bo, "r4", true, finding("Dentist question", "personal"))

	since := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	got, err := s.ReviewEntries(ctx, ReviewQuery{Since: since, RecentLimit: 10, PerThread: 2, BodyRunes: 20})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, e := range got {
		ids = append(ids, e.ID)
	}
	// The two newest older entries of the mail thread; none of the quiet
	// thread, which has nothing recent.
	if !slices.Equal(ids, []int64{old2, old3, recent}) {
		t.Fatalf("ids = %v, want %v (old1 %d, quiet %d, draft %d, gone %d, loose %d)", ids, []int64{old2, old3, recent},
			old1, quietOld, draft, gone, loose)
	}
	if got[0].Recent || got[1].Recent || !got[2].Recent || !got[1].Confirmed || got[0].Confirmed ||
		got[2].Author != "ada" || got[2].ThreadID != mail.ID || got[0].SharedAt == "" {
		t.Fatalf("entries = %+v", got)
	}
	all, err := s.ReviewEntries(ctx, ReviewQuery{Since: since, RecentLimit: 10, PerThread: 5, BodyRunes: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 || all[0].ID != old1 || len([]rune(all[0].Body)) != 20 {
		t.Fatalf("with more per thread: %+v", all)
	}
	// Nothing recent: nothing at all.
	none, err := s.ReviewEntries(ctx, ReviewQuery{Since: clock.Add(time.Hour), RecentLimit: 10, PerThread: 5, BodyRunes: 20})
	if err != nil || len(none) != 0 || none == nil {
		t.Fatalf("nothing recent: %v, %v", none, err)
	}
	if _, err := s.ReviewEntries(ctx, ReviewQuery{Since: since}); err == nil {
		t.Fatal("zero limits accepted")
	}

	threads, err := s.ReviewThreads(ctx, 5, quiet.ID, mail.ID, 999)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 || threads[0].ID != mail.ID || threads[1].ID != quiet.ID {
		t.Fatalf("threads = %+v", threads)
	}

	heads, err := s.SharedEntryHeads(ctx, []int64{recent, draft, gone, loose, old3, 999})
	if err != nil {
		t.Fatal(err)
	}
	if len(heads) != 3 || heads[recent].ThreadTitle != "Mail" || heads[loose].ThreadID != 0 || !heads[old3].Confirmed ||
		heads[recent].Author != "ada" {
		t.Fatalf("heads = %+v", heads)
	}
}

func TestPendingJobs(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := testNow
	if _, err := s.EnqueueJob(ctx, "review", "{}", now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PendingJobs(ctx, "review", now); err != nil || n != 0 {
		t.Fatalf("a job for tomorrow counts: %d, %v", n, err)
	}
	if _, err := s.EnqueueJob(ctx, "review", `{"a":1}`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueJob(ctx, "place", "{}", now); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PendingJobs(ctx, "review", now); err != nil || n != 1 {
		t.Fatalf("due now: %d, %v", n, err)
	}
	j, err := s.ClaimJob(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := s.PendingJobs(ctx, j.Kind, now); n != 1 {
		t.Fatalf("running %s job not counted: %d", j.Kind, n)
	}
	if err := s.CompleteJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.PendingJobs(ctx, j.Kind, now); n != 0 {
		t.Fatalf("a done job counts: %d", n)
	}
}
