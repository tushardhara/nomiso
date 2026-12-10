package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// stubRender stands in for the template (jobs.CorrectedDigestRender) in the
// store's tests: it lists the period's entries and the context entries by
// title, so a test can see who is in a re-rendered copy.
func stubRender(in DigestInput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "corrected %s digest\n", in.Kind)
	for _, e := range slices.Concat(in.Entries, in.Context) {
		fmt.Fprintf(&b, "- [#%d] %s\n", e.ID, e.Title)
	}
	return b.String()
}

// listRender is a digest Render that lists the period's entries by title.
func listRender(in DigestInput) (string, error) {
	var b strings.Builder
	for _, e := range in.Entries {
		fmt.Fprintf(&b, "- [#%d] %s: %s\n", e.ID, e.Title, e.Body)
	}
	return b.String(), nil
}

// PRD 10.5 steps 2 to 4, in one transaction: an entry cited in links, an
// insight, an understanding, a revision, refresh_seen, a delivered digest and
// an undelivered brief, and the successor in a superseded chain, is taken
// out of all of them; a second withdrawal changes nothing.
func TestWithdrawPropagates(t *testing.T) {
	s := openTest(t)
	s.digestRender = stubRender
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	th, err := s.CreateThread(ctx, job, NewThread{Title: "Load", Objective: "Decide."})
	if err != nil {
		t.Fatal(err)
	}
	// old is ada's finding; x supersedes it, saying zanthoquill.
	old := saveOne(t, s, ada, "k-old", true, finding("Writers block at 50", "Lock errors."))
	y := saveOne(t, s, bo, "k-y", true, finding("Writers fine at 200", "No lock errors."))
	for _, id := range []int64{old, y} {
		if err := s.SetEntryThread(ctx, job, id, th.ID); err != nil {
			t.Fatal(err)
		}
	}
	title, body := "Zanthoquill writers block at 60", "Zanthoquill retest."
	res, err := s.CorrectEntry(ctx, Correction{PersonID: ada.ID, EntryID: old, Via: "mcp", Title: &title, Body: &body, Supersede: true})
	if err != nil || res.NewID == 0 {
		t.Fatalf("supersede = %+v, %v", res, err)
	}
	x := res.NewID

	if _, err := s.CreateLink(ctx, job, NewLink{From: x, To: y, Relation: RelContradicts, Origin: OriginAI,
		Note: "zanthoquill disagrees"}); err != nil {
		t.Fatal(err)
	}
	cited, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightConflict, Body: "Zanthoquill and bo disagree [#1, #2].",
		EntryIDs: []int64{x, y}, ThreadIDs: []int64{th.ID}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateInsight(ctx, job, NewInsight{Kind: InsightGap, Body: "Nobody retested bo's run.", EntryIDs: []int64{y}})
	if err != nil {
		t.Fatal(err)
	}
	first := fmt.Sprintf("## Load\n- Zanthoquill blocks at 60. [#%d]\n- Bo saw no errors. [#%d]\n", x, y)
	now := fmt.Sprintf("## Load\n- Zanthoquill and bo disagree. [#%d, #%d]\n- Bo saw no errors. [#%d]\n\n## Next\n- Zanthoquill again. [#%d]\n", x, y, y, x)
	for _, md := range []string{first, now} {
		if _, err := s.SetUnderstanding(ctx, job, th.ID, md); err != nil {
			t.Fatal(err)
		}
	}
	seen := fmt.Sprintf(`{"%d":"aaaa","%d":"bbbb"}`, x, y)
	if _, err := s.DB.ExecContext(ctx, `UPDATE threads SET refresh_seen = ?, stale = 0 WHERE id = ?`, seen, th.ID); err != nil {
		t.Fatal(err)
	}
	daily, _, err := s.CreateDigest(ctx, NewDigest{Kind: DigestDaily, End: testNow.Add(time.Hour), FirstPeriod: 24 * time.Hour,
		Synthesis: "llm", Render: listRender})
	if err != nil || !strings.Contains(daily.BodyMD, "Zanthoquill") {
		t.Fatalf("daily = %+v, %v", daily, err)
	}
	if _, err := s.MarkDigestDelivered(ctx, daily.ID, testNow, 2); err != nil {
		t.Fatal(err)
	}
	brief, _, err := s.CreateDigest(ctx, NewDigest{Kind: DigestMeeting, End: testNow.Add(time.Hour), FirstPeriod: 24 * time.Hour,
		Synthesis: "template", Render: listRender})
	if err != nil || !strings.Contains(brief.BodyMD, "Zanthoquill") {
		t.Fatalf("brief = %+v, %v", brief, err)
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}

	w, err := s.Withdraw(ctx, ada.ID, x, "mcp")
	if err != nil {
		t.Fatal(err)
	}
	want := Withdrawal{EntryID: x, Changed: true, Links: 2, Insights: 1, Understandings: 1, Revisions: 1, Digests: 2,
		StaleThreads: []int64{th.ID}, Unsuperseded: []int64{old},
		EmailedDigests: []DigestRef{{ID: daily.ID, Kind: DigestDaily, PeriodEnd: daily.PeriodEnd}}}
	if fmt.Sprint(w) != fmt.Sprint(want) {
		t.Fatalf("withdrawal = %+v\nwant %+v", w, want)
	}

	// Step 2: links dismissed, notes gone; the insight citing it dismissed,
	// its body replaced; the other insight untouched.
	if n := countRows(t, s, `SELECT COUNT(*) FROM links WHERE (from_entry = ?1 OR to_entry = ?1) AND (state != 'dismissed' OR note IS NOT NULL)`, x); n != 0 {
		t.Fatalf("%d links of the withdrawn entry still live or noted", n)
	}
	ins, err := s.Insights(ctx, InsightQuery{IncludeDismissed: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range ins {
		switch in.ID {
		case cited.ID:
			if !in.Dismissed || in.Body != InsightWithdrawnBody || !slices.Equal(in.EntryIDs, []int64{y, x}) {
				t.Errorf("insight citing it = %+v", in)
			}
		case other.ID:
			if in.Dismissed || in.Body != "Nobody retested bo's run." {
				t.Errorf("other insight = %+v", in)
			}
		}
	}

	// Step 3: the sentences citing it are out of the understanding and the
	// revision; refresh_seen holds no digest of it; the thread is stale
	// with one refresh queued.
	got, err := s.Thread(ctx, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The "Load" heading summed up a section that cited it, so it goes;
	// "Next" cited it alone, so the whole section goes.
	wantMD := fmt.Sprintf("## %s\n- Bo saw no errors. [#%d]\n", WithdrawnHeading, y)
	if got.Understanding != wantMD || !got.Stale {
		t.Fatalf("thread = %+v", got)
	}
	revs, err := s.ThreadRevisions(ctx, th.ID, 5)
	if err != nil || len(revs) != 1 || revs[0].Understanding != wantMD {
		t.Fatalf("revisions = %+v, %v", revs, err)
	}
	var seenNow string
	if err := s.DB.QueryRowContext(ctx, `SELECT refresh_seen FROM threads WHERE id = ?`, th.ID).Scan(&seenNow); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(`{"%d":"%s","%d":"bbbb"}`, x, SeenWithdrawn, y); seenNow != want {
		t.Fatalf("refresh_seen = %s, want %s", seenNow, want)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM jobs WHERE kind = 'refresh' AND state = 'queued' AND json_extract(payload, '$.thread_id') = ?`, th.ID); n != 1 {
		t.Fatalf("%d refresh jobs queued", n)
	}

	// The entry it superseded reads as current again.
	if n := countRows(t, s, `SELECT COUNT(*) FROM entries WHERE id = ? AND superseded_by IS NULL AND status = 'shared'`, old); n != 1 {
		t.Fatal("the superseded entry is still marked superseded by a withdrawn one")
	}

	// Step 4: both stored copies corrected, rendered again without it, as
	// templates; entry_ids still say what they covered.
	for _, d := range []Digest{daily, brief} {
		got, err := s.DigestByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Corrected || got.Synthesis != DigestTemplate || strings.Contains(got.BodyMD, "anthoquill") ||
			!strings.Contains(got.BodyMD, "corrected "+d.Kind) || !slices.Contains(got.EntryIDs, x) {
			t.Errorf("digest %d after the withdrawal = %+v", d.ID, got)
		}
	}

	// One audit row, ids and counts only.
	var target string
	if err := s.DB.QueryRowContext(ctx, `SELECT target FROM audit WHERE action = 'entry.withdraw'`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(target), "zanthoquill") || !strings.HasPrefix(target, fmt.Sprintf("entry %d: 2 links", x)) {
		t.Fatalf("audit target = %q", target)
	}

	// Again: nothing changes, nothing is audited, the emailed digest is
	// still reported for the correction notice.
	again, err := s.Withdraw(ctx, ada.ID, x, "mcp")
	if err != nil || again.Changed || again.Links != 0 || len(again.EmailedDigests) != 1 {
		t.Fatalf("second withdrawal = %+v, %v", again, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'entry.withdraw'`); n != 1 {
		t.Fatalf("%d withdraw audit rows", n)
	}
	// Another person cannot withdraw it, nor learn it exists.
	if _, err := s.Withdraw(ctx, bo.ID, x, "mcp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bo withdraws ada's entry: %v", err)
	}
}

// A written digest that cited fewer entries than the template shows: once a
// withdrawal renders it again, entry_ids lists what the new copy shows, so
// withdrawing one of those later finds and corrects it too.
func TestCorrectedDigestTracksWhatItShows(t *testing.T) {
	s := openTest(t)
	s.digestRender = stubRender
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	earlier := s.Clocked(func() time.Time { return testNow.Add(-48 * time.Hour) })
	old := saveOne(t, earlier, bo, "k-old", true, finding("Snorkelbane old result", "Before the period."))
	p := saveOne(t, s, ada, "k-p", true, finding("Period finding", "In the period."))
	q := saveOne(t, s, ada, "k-q", true, finding("Another period finding", "Also in it."))
	if _, err := s.CreateLink(ctx, job, NewLink{From: q, To: old, Relation: RelContradicts, Origin: OriginAI, Note: "Snorkelbane disagrees"}); err != nil {
		t.Fatal(err)
	}
	d, _, err := s.CreateDigest(ctx, NewDigest{Kind: DigestMeeting, End: testNow.Add(time.Hour), FirstPeriod: 24 * time.Hour,
		Synthesis: "llm", Render: func(DigestInput) (string, error) { return fmt.Sprintf("- A point. [#%d]\n", p), nil }})
	if err != nil || slices.Contains(d.EntryIDs, old) {
		t.Fatalf("digest = %+v, %v", d, err)
	}
	if _, err := s.Withdraw(ctx, ada.ID, p, "mcp"); err != nil {
		t.Fatal(err)
	}
	got, err := s.DigestByID(ctx, d.ID)
	if err != nil || !strings.Contains(got.BodyMD, "Snorkelbane old result") || !slices.Contains(got.EntryIDs, old) || !slices.Contains(got.EntryIDs, p) {
		t.Fatalf("after the first withdrawal = %+v, %v", got, err)
	}
	if _, err := s.Withdraw(ctx, bo.ID, old, "mcp"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.DigestByID(ctx, d.ID); err != nil || strings.Contains(strings.ToLower(got.BodyMD), "snorkelbane") {
		t.Fatalf("after the second withdrawal = %+v, %v", got, err)
	}
}

// Withdrawal clears the free text kept beside an entry: its job place's
// thread hint, its capture's chat title once nothing live is left in it,
// and the title and objective of a thread left with no live entry, which
// job place may have written from it. A draft is cleaned the same way.
func TestWithdrawClearsTextBeside(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	c := capture(ada, "k-z", true, NewEntry{Kind: "finding", Evidence: "observation", Title: "Quorbelline result",
		Body: "Quorbelline holds.", ThreadHint: "quorbelline thread"})
	c.SourceRef = "quorbelline chat"
	r, err := s.SaveCapture(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	z := r.Entries[0].ID
	if n := countRows(t, s, `SELECT COUNT(*) FROM jobs WHERE kind = 'place' AND payload LIKE '%quorbelline%'`); n != 1 {
		t.Fatal("no place job with the hint to clean")
	}
	pr, err := s.ApplyPlacement(ctx, job, Placement{EntryID: z, NewThread: &NewThread{Title: "Quorbelline", Objective: "Quorbelline, said z."}})
	if err != nil || !pr.Created {
		t.Fatalf("placement = %+v, %v", pr, err)
	}
	// A draft of ada's own, linked by her to z.
	d := saveOne(t, s, ada, "k-d", false, finding("Draft vellicatrix", "Vellicatrix."))
	if _, err := s.CreateLink(ctx, Actor{PersonID: ada.ID, Via: "web"}, NewLink{From: d, To: z, Relation: RelRelated,
		Origin: OriginHuman, State: LinkConfirmed, Note: "vellicatrix note"}); err != nil {
		t.Fatal(err)
	}

	if w, err := s.Withdraw(ctx, ada.ID, d, "web"); err != nil || w.Links != 1 || len(w.StaleThreads) != 0 {
		t.Fatalf("draft withdrawal = %+v, %v", w, err)
	}
	if _, err := s.Withdraw(ctx, ada.ID, z, "mcp"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM jobs WHERE payload LIKE '%quorbelline%'`); n != 0 {
		t.Fatal("the place job keeps the hint")
	}
	var ref sql.NullString
	if err := s.DB.QueryRowContext(ctx, `SELECT source_ref FROM captures WHERE id = ?`, r.CaptureID).Scan(&ref); err != nil || ref.Valid {
		t.Fatalf("source_ref = %v, %v", ref, err)
	}
	th, err := s.Thread(ctx, pr.ThreadID)
	if err != nil || th.Title != WithdrawnThreadTitle(th.ID) || th.Objective != WithdrawnObjective || th.State != "dormant" {
		t.Fatalf("thread = %+v, %v", th, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM links WHERE note IS NOT NULL`); n != 0 {
		t.Fatal("a link note survived")
	}
}

// A capture's chat title stays while one of its entries is still live.
func TestWithdrawKeepsTitleOfLiveCapture(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ada := addPeople(t, s, "ada")[0]
	r, err := s.SaveCapture(ctx, capture(ada, "k", true, finding("One", "x"), finding("Two", "y")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Withdraw(ctx, ada.ID, r.Entries[0].ID, "mcp"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE source_ref = 'test chat'`); n != 1 {
		t.Fatal("the chat title of a capture with a live entry was cleared")
	}
	if _, err := s.Withdraw(ctx, ada.ID, r.Entries[1].ID, "mcp"); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM captures WHERE source_ref IS NOT NULL`); n != 0 {
		t.Fatal("the chat title stayed after its last entry went")
	}
}

// PRD 10.5 step 5: the author may ask for the one-line correction notice of
// a withdrawn entry that was in an emailed digest, once.
func TestRequestCorrectionNotice(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	mailed := saveOne(t, s, ada, "k1", true, finding("Mailed one", "x"))
	d, _, err := s.CreateDigest(ctx, NewDigest{Kind: DigestDaily, End: testNow.Add(time.Hour), FirstPeriod: 24 * time.Hour,
		Synthesis: "template", Render: listRender})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkDigestDelivered(ctx, d.ID, testNow, 2); err != nil {
		t.Fatal(err)
	}
	unmailed := saveOne(t, s, ada, "k2", true, finding("Never mailed", "y"))

	if _, err := s.RequestCorrectionNotice(ctx, ada.ID, mailed, "web"); !errors.Is(err, ErrNotWithdrawn) {
		t.Fatalf("before withdrawal: %v", err)
	}
	for _, id := range []int64{mailed, unmailed} {
		if _, err := s.Withdraw(ctx, ada.ID, id, "web"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RequestCorrectionNotice(ctx, bo.ID, mailed, "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another person: %v", err)
	}
	if _, err := s.RequestCorrectionNotice(ctx, ada.ID, unmailed, "web"); !errors.Is(err, ErrNotEmailed) {
		t.Fatalf("never mailed: %v", err)
	}
	cn, err := s.RequestCorrectionNotice(ctx, ada.ID, mailed, "web")
	if err != nil || !cn.Queued || len(cn.Digests) != 1 || cn.Digests[0].ID != d.ID {
		t.Fatalf("notice = %+v, %v", cn, err)
	}
	if cn, err := s.RequestCorrectionNotice(ctx, ada.ID, mailed, "mcp"); err != nil || cn.Queued {
		t.Fatalf("second request = %+v, %v", cn, err)
	}
	var payload string
	if err := s.DB.QueryRowContext(ctx, `SELECT payload FROM jobs WHERE kind = ?`, CorrectionJobKind).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var p struct {
		EntryID int64 `json:"entry_id"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil || p.EntryID != mailed {
		t.Fatalf("payload %s: %v", payload, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit WHERE action = 'entry.correction_notice'`); n != 1 {
		t.Fatalf("%d notice audit rows", n)
	}
	if ds, err := s.CorrectionDigests(ctx, mailed); err != nil || len(ds) != 1 {
		t.Fatalf("correction digests = %v, %v", ds, err)
	}
}

// ftsHolds reports whether any row of the FTS5 shadow tables holds b: the
// index's segments (entries_fts_data) and its term index (entries_fts_idx).
func ftsHolds(t *testing.T, s *Store, b string) bool {
	t.Helper()
	for _, q := range []string{`SELECT block FROM entries_fts_data`, `SELECT term FROM entries_fts_idx`} {
		rows, err := s.DB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var v []byte
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(v, []byte(b)) {
				rows.Close()
				return true
			}
		}
		rows.Close()
	}
	return false
}

// Migration 0013 on a database whose entries were withdrawn the M1 way (the
// text blanked, nothing else): the FTS5 index held the words until a merge,
// which the control shows; 0013 sets secure-delete and rebuilds the index,
// and catches up the propagation of every earlier withdrawal. A withdrawal
// after it leaves no word in the index either.
func TestMigration0013(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nomiso.db")
	clock := func() time.Time { return testNow }
	old, err := Open(ctx, path, WithClock(clock), func(s *Store) { s.upTo = 10 })
	if err != nil {
		t.Fatal(err)
	}
	ps := addPeople(t, old, "ada", "bo")
	th, err := old.CreateThread(ctx, job, NewThread{Title: "T", Objective: "O"})
	if err != nil {
		t.Fatal(err)
	}
	x := saveOne(t, old, ps[0], "k-x", true, finding("Zanthoquill vellicatrix", "Quorbelline."))
	y := saveOne(t, old, ps[1], "k-y", true, finding("Other result", "Fine."))
	for _, id := range []int64{x, y} {
		if err := old.SetEntryThread(ctx, job, id, th.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.CreateLink(ctx, job, NewLink{From: y, To: x, Relation: RelRelated, Origin: OriginAI, Note: "quorbelline"}); err != nil {
		t.Fatal(err)
	}
	if _, err := old.CreateInsight(ctx, job, NewInsight{Kind: InsightOverlap, Body: "Quorbelline overlap.", EntryIDs: []int64{x, y}}); err != nil {
		t.Fatal(err)
	}
	if _, err := old.SetUnderstanding(ctx, job, th.ID, fmt.Sprintf("## T\n- Quorbelline. [#%d]\n- Fine. [#%d]\n", x, y)); err != nil {
		t.Fatal(err)
	}
	// Withdrawn as the M1 code did it.
	if _, err := old.DB.ExecContext(ctx, `UPDATE entries SET status = 'withdrawn', title = '', body = '', detail = NULL WHERE id = ?`, x); err != nil {
		t.Fatal(err)
	}
	if !ftsHolds(t, old, "thoquill") {
		t.Fatal("control: without secure-delete the index was expected to keep the word")
	}
	old.Close()

	s, err := Open(ctx, path, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.SchemaVersion(ctx); v != 13 {
		t.Fatalf("schema version %d", v)
	}
	if ftsHolds(t, s, "thoquill") || ftsHolds(t, s, "orbelline") {
		t.Fatal("the rebuilt index keeps a withdrawn entry's words")
	}
	if !ftsHolds(t, s, "other") {
		t.Fatal("the rebuilt index lost a live entry")
	}
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM links WHERE state = 'dismissed' AND note IS NULL`:                              1,
		`SELECT COUNT(*) FROM insights WHERE dismissed = 1 AND body = '` + InsightWithdrawnBody + `'`:        1,
		`SELECT COUNT(*) FROM threads WHERE understanding_md LIKE '%uorbelline%'`:                            0,
		`SELECT COUNT(*) FROM audit WHERE action = 'entry.withdraw.backfill' AND target LIKE '1 withdrawn%'`: 1,
	} {
		if n := countRows(t, s, q); n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}

	// A withdrawal now: the words leave the index at once.
	z := saveOne(t, s, ps[0], "k-z", true, finding("Plimsquart", "Plimsquart again."))
	if !ftsHolds(t, s, "msquart") {
		t.Fatal("the new entry is not indexed")
	}
	if _, err := s.Withdraw(ctx, ps[0].ID, z, "mcp"); err != nil {
		t.Fatal(err)
	}
	if ftsHolds(t, s, "msquart") {
		t.Fatal("a withdrawn entry's word stayed in the index")
	}
	if _, err := s.DB.Exec(`INSERT INTO entries_fts (entries_fts, rank) VALUES ('integrity-check', 1)`); err != nil {
		t.Fatalf("FTS integrity check: %v", err)
	}
}
