package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestCreateDigest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	end := testNow
	renders := 0
	nd := func(end time.Time) NewDigest {
		return NewDigest{Kind: DigestDaily, End: end, FirstPeriod: 24 * time.Hour, Synthesis: "template",
			Render: func(in DigestInput) (string, error) { renders++; return "body " + fmtTime(in.Start), nil }}
	}

	if _, err := s.DigestByEnd(ctx, DigestDaily, end); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DigestByEnd before = %v", err)
	}
	if _, _, err := s.CreateDigest(ctx, NewDigest{Kind: DigestDaily, End: end, FirstPeriod: time.Hour}); err == nil {
		t.Fatal("no Render accepted")
	}

	d, created, err := s.CreateDigest(ctx, nd(end))
	if err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}
	first := fmtTime(end.Add(-24 * time.Hour))
	if d.PeriodStart != first || d.PeriodEnd != fmtTime(end) || d.BodyMD != "body "+first || len(d.EntryIDs) != 0 ||
		d.EntryIDs == nil || d.DeliveredAt != "" || d.Synthesis != "template" {
		t.Fatalf("digest = %+v", d)
	}
	var raw string
	if err := s.DB.QueryRow(`SELECT entry_ids FROM digests WHERE id = ?`, d.ID).Scan(&raw); err != nil || raw != "[]" {
		t.Fatalf("entry_ids = %q, %v", raw, err)
	}

	// Again for the same end: the stored row, not rendered again.
	again, created, err := s.CreateDigest(ctx, nd(end))
	if err != nil || created || again.ID != d.ID || renders != 1 {
		t.Fatalf("second create = %+v, %v, %v (renders %d)", again, created, err, renders)
	}

	// The next one starts where this one ended.
	next, _, err := s.CreateDigest(ctx, nd(end.Add(24*time.Hour)))
	if err != nil || next.PeriodStart != d.PeriodEnd {
		t.Fatalf("next = %+v, %v", next, err)
	}

	// A period that ends before an existing digest is covered by it.
	if _, _, err := s.CreateDigest(ctx, nd(end.Add(12*time.Hour))); !errors.Is(err, ErrDigestCovered) {
		t.Fatalf("covered create = %v", err)
	}
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM digests`).Scan(&n)
	if n != 2 {
		t.Fatalf("digests = %d, want 2", n)
	}

	if ok, err := s.MarkDigestDelivered(ctx, d.ID, end.Add(time.Minute), 3); err != nil || !ok {
		t.Fatalf("mark = %v, %v", ok, err)
	}
	if ok, err := s.MarkDigestDelivered(ctx, d.ID, end.Add(time.Hour), 3); err != nil || ok {
		t.Fatalf("second mark = %v, %v", ok, err)
	}
	got, err := s.DigestByEnd(ctx, DigestDaily, end)
	if err != nil || got.DeliveredAt != fmtTime(end.Add(time.Minute)) {
		t.Fatalf("delivered digest = %+v, %v", got, err)
	}
	if rows := auditRows(t, s, "digest.deliver"); len(rows) != 1 || rows[0] != "digest 1: 3 recipients" {
		t.Fatalf("deliver audit = %q", rows)
	}
	if rows := auditRows(t, s, "digest.create"); len(rows) != 2 {
		t.Fatalf("create audit = %q", rows)
	}
}

// PeekDigest reads what CreateDigest would render, and writes nothing.
func TestPeekDigest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	nd := NewDigest{Kind: DigestDaily, End: testNow, FirstPeriod: 24 * time.Hour, Synthesis: "template"}
	peeked, err := s.PeekDigest(ctx, nd)
	if err != nil {
		t.Fatal(err)
	}
	if !peeked.Start.Equal(testNow.Add(-24*time.Hour)) || !peeked.End.Equal(testNow) || len(peeked.Captures) != 1 {
		t.Fatalf("peeked = %+v", peeked)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM digests`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("peek wrote %d digests (%v)", n, err)
	}
	var rendered DigestInput
	nd.Render = func(in DigestInput) (string, error) { rendered = in; return "body", nil }
	if _, _, err := s.CreateDigest(ctx, nd); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(peeked, rendered) {
		t.Fatalf("peeked %+v, rendered from %+v", peeked, rendered)
	}
	// An earlier period is covered by the digest just made.
	nd.End = testNow.Add(-time.Hour)
	if _, err := s.PeekDigest(ctx, nd); !errors.Is(err, ErrDigestCovered) {
		t.Fatalf("covered peek = %v", err)
	}
	if _, err := s.PeekDigest(ctx, NewDigest{Kind: DigestDaily, End: testNow}); err == nil {
		t.Fatal("no FirstPeriod accepted")
	}
}

// What a digest covers besides the period's entries (PRD 14: "the day's
// entries, updated thread understandings and new insights"): the threads of
// the period's entries (and, for a meeting brief, the blocked ones), the
// contradictions, duplicates and supersessions that touch the period, the
// open insights made in it, and the shared entries from before the period
// these cite. Nothing in it is a draft or withdrawn.
func TestDigestInputContext(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	t1, t2, t3, quiet := mustThread(t, s, "SQLite enough"), mustThread(t, s, "Offline mode"),
		mustThread(t, s, "Waiting on legal"), mustThread(t, s, "Quiet thread")
	old1 := saveOne(t, s, ada, "o1", true, finding("WAL serves 1,200 reads", "Staging."))
	old2 := saveOne(t, s, bo, "o2", true, finding("Safari stores 1 GB", "Offline."))
	old3 := saveOne(t, s, bo, "o3", true, finding("Old unrelated finding", "Nothing new."))
	gone := saveOne(t, s, ada, "o4", true, finding("Withdrawn writer test", "Gone soon."))
	new1 := saveOne(t, s, ada, "n1", true, finding("Lock errors at 50 writers", "Sync service."))
	new2 := saveOne(t, s, bo, "n2", true, finding("Unfiled finding", "No thread."))
	draft := saveOne(t, s, bo, "d1", false, finding("Draft about writers", "Only bo sees this."))
	before := fmtTime(testNow.Add(-48 * time.Hour))
	for _, id := range []int64{old1, old2, old3, gone} {
		if _, err := s.DB.Exec(`UPDATE entries SET shared_at = ?, created = ? WHERE id = ?`, before, before, id); err != nil {
			t.Fatal(err)
		}
	}
	for id, th := range map[int64]int64{old1: t1.ID, new1: t1.ID, gone: t1.ID, old2: t2.ID, old3: quiet.ID} {
		if err := s.SetEntryThread(ctx, job, id, th); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetEntryThread(ctx, Actor{PersonID: bo.ID, Via: "web"}, draft, t1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE threads SET state = 'blocked' WHERE id = ?`, t3.ID); err != nil {
		t.Fatal(err)
	}
	understanding := "## Now\n- WAL is fine. [#" + itoa(old1) + "]\n- A withdrawn claim. [#" + itoa(gone) + ", #" + itoa(old1) + "]\n"
	if _, err := s.SetUnderstanding(ctx, job, t1.ID, understanding); err != nil {
		t.Fatal(err)
	}
	link := func(from, to int64, rel string) {
		t.Helper()
		if _, err := s.CreateLink(ctx, job, NewLink{From: from, To: to, Relation: rel, Origin: OriginAI, Note: rel + " note"}); err != nil {
			t.Fatal(err)
		}
	}
	link(new1, old1, RelContradicts) // touches the period
	link(old2, old1, RelDuplicates)  // made in the period
	link(new1, old2, RelSupports)    // not a relation a digest lists
	link(old3, old2, RelSupersedes)  // made before the period, between older entries
	if _, err := s.DB.Exec(`UPDATE links SET created = ? WHERE from_entry = ? AND relation = 'supersedes'`, before, old3); err != nil {
		t.Fatal(err)
	}
	insight := func(kind, body string, ids ...int64) int64 {
		t.Helper()
		in, err := s.CreateInsight(ctx, job, NewInsight{Kind: kind, Body: body, EntryIDs: ids, ThreadIDs: []int64{t2.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	open := insight(InsightOverlap, "Bo and ada both measured storage.", old2, new2)
	insight(InsightOverlap, "Cites a withdrawn entry.", gone)
	dismissed := insight(InsightOverlap, "Dismissed.", old2)
	notUseful := insight(InsightGap, "Not useful.", old2)
	useful := insight(InsightOverlap, "Useful one.", new1)
	if err := s.DismissInsight(ctx, job, dismissed); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInsightFeedback(ctx, job, notUseful, FeedbackNotUseful); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInsightFeedback(ctx, job, useful, FeedbackUseful); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WithdrawEntry(ctx, ada.ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}

	end := testNow.Add(time.Hour)
	daily, err := s.PeekDigest(ctx, NewDigest{Kind: DigestDaily, End: end, FirstPeriod: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, e := range daily.Entries {
		ids = append(ids, e.ID)
	}
	if !slices.Equal(ids, []int64{new1, new2}) {
		t.Fatalf("entries = %v, want %v", ids, []int64{new1, new2})
	}
	if daily.Entries[0].ThreadID != t1.ID || daily.Entries[1].ThreadID != 0 {
		t.Fatalf("entry threads = %+v", daily.Entries)
	}
	// The withdrawal took the sentence citing it, and the heading over it,
	// out of the understanding (PRD 10.5).
	if len(daily.Threads) != 1 || daily.Threads[0].ID != t1.ID || !slices.Equal(daily.Threads[0].EntryIDs, []int64{new1}) ||
		daily.Threads[0].Understanding != "## "+WithdrawnHeading+"\n- WAL is fine. [#"+itoa(old1)+"]\n" {
		t.Fatalf("daily threads = %+v", daily.Threads)
	}
	wantLinks := []DigestLink{
		{From: new1, To: old1, Relation: RelContradicts, State: LinkProposed, Origin: OriginAI, Note: "contradicts note"},
		{From: old2, To: old1, Relation: RelDuplicates, State: LinkProposed, Origin: OriginAI, Note: "duplicates note"},
	}
	if !reflect.DeepEqual(daily.Links, wantLinks) {
		t.Fatalf("links = %+v", daily.Links)
	}
	var insights []int64
	for _, in := range daily.Insights {
		insights = append(insights, in.ID)
	}
	if !slices.Equal(insights, []int64{open, useful}) {
		t.Fatalf("insights = %v, want %v", insights, []int64{open, useful})
	}
	var cited []int64
	for _, e := range daily.Context {
		cited = append(cited, e.ID)
	}
	if !slices.Equal(cited, []int64{old1, old2}) {
		t.Fatalf("context = %v, want %v (no withdrawn entry, no draft, nothing uncited)", cited, []int64{old1, old2})
	}
	for id, want := range map[int64]bool{new1: true, old1: true, old2: true, old3: false, gone: false, draft: false, 999: false} {
		if daily.Cites(id) != want {
			t.Errorf("Cites(%d) = %v", id, !want)
		}
	}

	// A meeting brief also covers every blocked thread, with entries in the
	// period or not. The first brief reaches back 7 days.
	brief, err := s.PeekDigest(ctx, NewDigest{Kind: DigestMeeting, End: end, FirstPeriod: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if !brief.Start.Equal(end.Add(-7*24*time.Hour)) || len(brief.Entries) != 5 {
		t.Fatalf("first brief: from %v, %d entries", brief.Start, len(brief.Entries))
	}
	var threads []int64
	for _, th := range brief.Threads {
		threads = append(threads, th.ID)
	}
	if !slices.Equal(threads, []int64{t1.ID, t2.ID, t3.ID, quiet.ID}) || brief.Threads[2].EntryIDs == nil ||
		len(brief.Threads[2].EntryIDs) != 0 || brief.Threads[2].State != "blocked" {
		t.Fatalf("brief threads = %+v", brief.Threads)
	}
	shortBrief, err := s.PeekDigest(ctx, NewDigest{Kind: DigestMeeting, End: end, FirstPeriod: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(shortBrief.Threads) != 2 || shortBrief.Threads[1].ID != t3.ID {
		t.Fatalf("a day's brief threads = %+v", shortBrief.Threads)
	}

	// entry_ids: the period's entries, and the earlier ones the body cites
	// that the input carried; never anything else a body happens to name.
	nd := NewDigest{Kind: DigestDaily, End: end, FirstPeriod: 24 * time.Hour, Synthesis: "llm",
		Render: func(DigestInput) (string, error) {
			return "- Text. [#" + itoa(old1) + ", #" + itoa(gone) + "]\n- More. [#" + itoa(draft) + "] [#" + itoa(old3) + "]\n", nil
		}}
	d, _, err := s.CreateDigest(ctx, nd)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{old1, new1, new2}; !slices.Equal(d.EntryIDs, want) {
		t.Fatalf("entry_ids = %v, want %v", d.EntryIDs, want)
	}

	if latest, err := s.LatestDigest(ctx, DigestDaily); err != nil || latest.ID != d.ID {
		t.Fatalf("latest = %+v, %v", latest, err)
	}
	if _, err := s.LatestDigest(ctx, DigestMeeting); !errors.Is(err, ErrNotFound) {
		t.Fatalf("latest meeting = %v", err)
	}
	for _, c := range []struct {
		ids  []int64
		want bool
	}{{nil, true}, {[]int64{new1, old1, new1}, true}, {[]int64{new1, gone}, false}, {[]int64{draft}, false}, {[]int64{999}, false}} {
		if got, err := s.AllShared(ctx, c.ids); err != nil || got != c.want {
			t.Errorf("AllShared(%v) = %v, %v", c.ids, got, err)
		}
	}
}

func TestCitedIDs(t *testing.T) {
	for in, want := range map[string][]int64{
		"":                                  nil,
		"- A claim. [#3, #1]\n- B. [#3]":    {1, 3},
		"- [#12] Finding (tested): title":   {12},
		"#4 and [#a] and [# 5] and [#6,#7]": nil,
	} {
		if got := CitedIDs(in); !slices.Equal(got, want) {
			t.Errorf("CitedIDs(%q) = %v, want %v", in, got, want)
		}
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }
