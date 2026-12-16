package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// placeJobs lists the payloads of the place jobs queued, oldest first.
func placeJobs(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.DB.Query(`SELECT payload FROM jobs WHERE kind = ? AND state = 'queued' ORDER BY id`, PlaceJobKind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func payload(id int64, hint string) string {
	if hint == "" {
		return fmt.Sprintf(`{"entry_id":%d}`, id)
	}
	return fmt.Sprintf(`{"entry_id":%d,"thread_hint":%q}`, id, hint)
}

// Every way an entry becomes shared queues its job place, in the same
// transaction (entryShared), and only those: a draft, a repeated request and
// an entry already shared queue nothing.
func TestEveryShareQueuesPlace(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	want := []string{}
	check := func(path string) {
		t.Helper()
		if got := placeJobs(t, s); !slices.Equal(got, want) {
			t.Fatalf("after %s: place jobs %v, want %v", path, got, want)
		}
	}

	// sync_research, shared at once, with and without a hint; the hint
	// is folded to one line and cut to PlaceHintRunes.
	e := finding("Plan cards beat the table", "b")
	e.ThreadHint = "  Pricing \n page "
	long := finding("Annual toggle misread", "b")
	long.ThreadHint = strings.Repeat("ab ", 100)
	c := capture(ada, "k1", true, e, long, finding("No hint", "b"))
	r, err := s.SaveCapture(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.TrimSpace(strings.Repeat("ab ", 100)[:PlaceHintRunes])
	want = append(want, payload(r.Entries[0].ID, "Pricing page"), payload(r.Entries[1].ID, cut), payload(r.Entries[2].ID, ""))
	check("a shared save")
	if _, err := s.SaveCapture(ctx, c); err != nil {
		t.Fatal(err)
	}
	check("a repeated request")

	// A draft queues nothing; "nomiso sync" in the same chat shares it,
	// and queues it with that call's hint.
	d := capture(bo, "k2", false, finding("Offline merge per paragraph", "b"))
	d.ConversationKey = "chat"
	dr, err := s.SaveCapture(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	check("a draft")
	again := finding("Offline merge per paragraph", "b")
	again.ThreadHint = "Offline mode"
	sy := capture(bo, "k3", true, again)
	sy.ConversationKey = "chat"
	if res, err := s.SaveCapture(ctx, sy); err != nil || !res.Entries[0].SharedNow {
		t.Fatalf("nomiso sync after a draft: %+v, %v", res, err)
	}
	want = append(want, payload(dr.Entries[0].ID, "Offline mode"))
	check(`"nomiso sync" sharing a draft`)

	// The paste box: share on tick.
	pid, err := s.CreatePaste(ctx, ada.ID, "User: made-up chat", "web-paste:1")
	if err != nil {
		t.Fatal(err)
	}
	pr, err := s.SharePaste(ctx, ada.ID, pid, []NewEntry{finding("Pasted one", "b"), finding("Pasted two", "b")})
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, payload(pr.Entries[0].ID, ""), payload(pr.Entries[1].ID, ""))
	check("a paste shared on the tick")
	if _, err := s.SharePaste(ctx, ada.ID, pid, []NewEntry{finding("Pasted one", "b")}); err != nil {
		t.Fatal(err)
	}
	check("a paste shared twice")

	// My page: Share, then share all.
	one := saveOne(t, s, bo, "k4", false, finding("Draft one", "b"))
	two := saveOne(t, s, bo, "k5", false, finding("Draft two", "b"))
	three := saveOne(t, s, bo, "k6", false, finding("Draft three", "b"))
	check("three drafts")
	if ok, err := s.ShareDraft(ctx, bo.ID, one, "web"); err != nil || !ok {
		t.Fatalf("share draft: %v, %v", ok, err)
	}
	want = append(want, payload(one, ""))
	check("Share")
	if ok, _ := s.ShareDraft(ctx, bo.ID, one, "web"); ok {
		t.Fatal("shared twice")
	}
	if n, err := s.ShareAllDrafts(ctx, bo.ID, "web"); err != nil || n != 2 {
		t.Fatalf("share all: %d, %v", n, err)
	}
	want = append(want, payload(two, ""), payload(three, ""))
	check("share all")
}

// A draft a person already put in a thread joins it when shared: the thread
// goes stale and its last_activity moves, and no job place is queued.
func TestSharingADraftInAThread(t *testing.T) {
	ctx := context.Background()
	now := testNow
	s, err := Open(ctx, t.TempDir()+"/n.db", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ps := addPeople(t, s, "ada")
	th := mustThread(t, s, "Offline mode")
	if _, err := s.SetUnderstanding(ctx, job, th.ID, "Clean."); err != nil {
		t.Fatal(err)
	}
	d := saveOne(t, s, ps[0], "k", false, finding("Draft in a thread", "b"))
	if err := s.SetEntryThread(ctx, Actor{ps[0].ID, "web"}, d, th.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Thread(ctx, th.ID); got.Stale || got.LastActivity != fmtTime(testNow) {
		t.Fatalf("a draft moved the thread: %+v", got)
	}
	now = testNow.Add(time.Hour)
	if _, err := s.ShareDraft(ctx, ps[0].ID, d, "web"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Thread(ctx, th.ID); !got.Stale || got.LastActivity != fmtTime(now) {
		t.Fatalf("thread after sharing = %+v", got)
	}
	if jobs := placeJobs(t, s); len(jobs) != 0 {
		t.Fatalf("place jobs = %v", jobs)
	}
}

func TestPlaceSubjectWaiting(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada")
	shared := saveOne(t, s, ps[0], "k1", true, NewEntry{Kind: "finding", Evidence: "tested", Title: "Shared", Body: "b", Detail: "d"})
	draft := saveOne(t, s, ps[0], "k2", false, finding("Draft", "b"))
	gone := saveOne(t, s, ps[0], "k3", true, finding("Gone", "b"))
	moved := saveOne(t, s, ps[0], "k4", true, finding("Moved by a person", "b"))
	if _, err := s.WithdrawEntry(ctx, ps[0].ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	th := mustThread(t, s, "Somewhere")
	if err := s.SetEntryThread(ctx, Actor{ps[0].ID, "web"}, moved, th.ID); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]bool{shared: true, draft: false, gone: false, moved: false} {
		e, err := s.PlaceSubject(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if e.Waiting() != want {
			t.Errorf("entry %d (%s, thread %d): waiting = %v, want %v", id, e.Status, e.ThreadID, e.Waiting(), want)
		}
	}
	e, _ := s.PlaceSubject(ctx, shared)
	if e.Author != "ada" || e.Kind != "finding" || e.Evidence != "tested" || e.Title != "Shared" || e.Detail != "d" {
		t.Fatalf("subject = %+v", e)
	}
	if _, err := s.PlaceSubject(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entry: %v", err)
	}
}

func TestMatchQuery(t *testing.T) {
	for in, want := range map[string]string{
		"The busiest second had 14 note saves":   `"busiest"* OR "second"* OR "14"* OR "note"* OR "saves"*`,
		"Note, note, NOTE: notes":                `"note"* OR "notes"*`,
		"is it the one? a b":                     ``,
		"SQLite: 200 writers\nno lock errors in": `"sqlite"* OR "200"* OR "writers"* OR "lock"* OR "errors"*`,
	} {
		if got := MatchQuery(in); got != want {
			t.Errorf("MatchQuery(%q) = %s, want %s", in, got, want)
		}
	}
	long := strings.Repeat("alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma ", 2)
	if n := strings.Count(MatchQuery(long), " OR "); n != 15 {
		t.Fatalf("%d terms, want 16", n+1)
	}
	// ContentWords has no limit unless asked for one.
	if n := len(ContentWords(long, 0)); n != 18 {
		t.Fatalf("ContentWords kept %d words, want all 18", n)
	}
	if got := ContentWords("What did we learn about Pricing, pricing?", 0); !slices.Equal(got, []string{"learn", "pricing"}) {
		t.Fatalf("ContentWords = %q", got)
	}
}

// EntryMatches never returns a draft (not even to place its author's own
// entry), a withdrawn entry or the entry itself.
func TestEntryMatchesSharedOnly(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	subject := saveOne(t, s, ada, "s", true, finding("SQLite lock errors at 50 writers", "The sync service saw database is locked."))
	other := saveOne(t, s, bo, "o", true, finding("200 SQLite writers ran with no lock errors", "WAL on."))
	own := saveOne(t, s, ada, "w", true, finding("SQLite backup drill", "Restore took 4 minutes."))
	draft := saveOne(t, s, ada, "d", false, finding("SQLite lock errors draft", "Only ada sees this."))
	gone := saveOne(t, s, bo, "g", true, finding("SQLite lock errors withdrawn", "Soon gone."))
	saveOne(t, s, bo, "u", true, finding("Pricing page cards", "Unrelated."))
	if _, err := s.WithdrawEntry(ctx, bo.ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	th := mustThread(t, s, "Is SQLite enough")
	if err := s.SetEntryThread(ctx, job, other, th.ID); err != nil {
		t.Fatal(err)
	}
	ms, err := s.EntryMatches(ctx, subject, 8)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []int64{other, own}) {
		t.Fatalf("matches = %v, want [%d %d] (draft %d, withdrawn %d, self %d never)", ids, other, own, draft, gone, subject)
	}
	if m := ms[0]; m.Author != "bo" || m.AuthorID != bo.ID || m.ThreadID != th.ID || m.Title != "200 SQLite writers ran with no lock errors" {
		t.Fatalf("first match = %+v", m)
	}
	if ms[1].ThreadID != 0 {
		t.Fatalf("unplaced match has thread %d", ms[1].ThreadID)
	}
	if ms, _ := s.EntryMatches(ctx, subject, 1); len(ms) != 1 {
		t.Fatalf("limit 1: %d matches", len(ms))
	}
	if _, err := s.EntryMatches(ctx, 999, 8); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entry: %v", err)
	}
}

func TestPlaceThreads(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	var ids []int64
	for _, title := range []string{"One", "Two", "Three", "Four"} {
		ids = append(ids, mustThread(t, s, title).ID)
	}
	// Two is the most recently active; Four is dormant.
	if _, err := s.DB.Exec(`UPDATE threads SET last_activity = '2026-12-10T00:00:00.000Z' WHERE id = ?`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE threads SET state = 'dormant', last_activity = '2026-12-11T00:00:00.000Z' WHERE id = ?`, ids[3]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetUnderstanding(ctx, job, ids[0], strings.Repeat("é", 400)); err != nil {
		t.Fatal(err)
	}
	got := func(ts []PlaceThread, err error) []int64 {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, th := range ts {
			out = append(out, th.ID)
		}
		return out
	}
	if g := got(s.PlaceThreads(ctx, 10)); !slices.Equal(g, ids[:3]) {
		t.Fatalf("open threads = %v, want %v", g, ids[:3])
	}
	if g := got(s.PlaceThreads(ctx, 1)); !slices.Equal(g, []int64{ids[1]}) {
		t.Fatalf("limit 1 = %v, want the most recently active", g)
	}
	if g := got(s.PlaceThreads(ctx, 1, ids[3], ids[1], 0, 999)); !slices.Equal(g, []int64{ids[1], ids[3]}) {
		t.Fatalf("with include = %v", g)
	}
	ts, _ := s.PlaceThreads(ctx, 10)
	if u := []rune(ts[0].Understanding); len(u) != PlaceUnderstandingRunes || ts[0].Objective != "Find out about One" {
		t.Fatalf("understanding of %d runes, thread %+v", len(u), ts[0])
	}
}

func TestThreadByHint(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	th := mustThread(t, s, "Pricing page clarity")
	num := mustThread(t, s, "2026")
	for hint, want := range map[string]int64{
		"1": th.ID, "#1": th.ID, " pricing  PAGE clarity ": th.ID, "2026": num.ID, "#2": num.ID,
	} {
		got, err := s.ThreadByHint(ctx, hint)
		if err != nil || got.ID != want {
			t.Errorf("ThreadByHint(%q) = %d, %v; want %d", hint, got.ID, err, want)
		}
	}
	for _, hint := range []string{"", "  ", "#99", "Pricing"} {
		if _, err := s.ThreadByHint(ctx, hint); !errors.Is(err, ErrNotFound) {
			t.Errorf("ThreadByHint(%q): %v, want ErrNotFound", hint, err)
		}
	}
}

func TestApplyPlacement(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	th := mustThread(t, s, "Is SQLite enough")
	if _, err := s.SetUnderstanding(ctx, job, th.ID, "Reads are fine [#1]."); err != nil {
		t.Fatal(err)
	}
	e1 := saveOne(t, s, ada, "e1", true, finding("SQLite lock errors at 50 writers", "b"))
	e2 := saveOne(t, s, bo, "e2", true, finding("200 writers, no lock errors", "b"))
	e3 := saveOne(t, s, bo, "e3", true, finding("Restore took 4 minutes", "b"))
	draft := saveOne(t, s, bo, "d", false, finding("A draft", "b"))
	gone := saveOne(t, s, bo, "g", true, finding("Withdrawn", "b"))
	if _, err := s.WithdrawEntry(ctx, bo.ID, gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateLink(ctx, Actor{bo.ID, "web"}, NewLink{From: e1, To: e3, Relation: RelRelated, Origin: OriginHuman}); err != nil {
		t.Fatal(err)
	}

	res, err := s.ApplyPlacement(ctx, job, Placement{EntryID: e1, ThreadID: th.ID, Links: []NewLink{
		{To: e2, Relation: RelContradicts, Note: " may conflict\nwith this "},
		{To: draft, Relation: RelRelated}, {To: gone, Relation: RelRelated}, {To: e3, Relation: RelRelated},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied || res.ThreadID != th.ID || res.Created || res.Reused || len(res.Links) != 1 || res.Skipped != 3 {
		t.Fatalf("result = %+v", res)
	}
	if l := res.Links[0]; l.From != e1 || l.To != e2 || l.Origin != OriginAI || l.State != LinkProposed || l.Note != "may conflict with this" {
		t.Fatalf("link = %+v", l)
	}
	got, _ := s.PlaceSubject(ctx, e1)
	if got.ThreadID != th.ID || got.PlacedAt != s.Now() || got.Waiting() {
		t.Fatalf("entry after placing = %+v", got)
	}
	if t2, _ := s.Thread(ctx, th.ID); !t2.Stale || t2.LastActivity != s.Now() {
		t.Fatalf("thread = %+v", t2)
	}

	// Done once: a second run, or one for an entry placed meanwhile,
	// changes nothing.
	before := countRows(t, s, `SELECT COUNT(*) FROM audit`)
	again, err := s.ApplyPlacement(ctx, job, Placement{EntryID: e1, NewThread: &NewThread{Title: "Other", Objective: "o"},
		Links: []NewLink{{To: e3, Relation: RelSupports}}})
	if err != nil || again.Applied {
		t.Fatalf("second apply = %+v, %v", again, err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM audit`); n != before {
		t.Fatalf("second apply wrote %d audit rows", n-before)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM threads`); n != 1 {
		t.Fatalf("%d threads", n)
	}
	for _, id := range []int64{draft, gone} {
		if r, err := s.ApplyPlacement(ctx, job, Placement{EntryID: id, ThreadID: th.ID}); err != nil || r.Applied {
			t.Fatalf("entry %d (draft or withdrawn): %+v, %v", id, r, err)
		}
	}

	// A new thread; then a proposed title that is taken, in another case,
	// joins that thread.
	created, err := s.ApplyPlacement(ctx, job, Placement{EntryID: e2, NewThread: &NewThread{Title: " Write  load ", Objective: "Find the peak."}})
	if err != nil || !created.Created || created.ThreadID == th.ID {
		t.Fatalf("new thread: %+v, %v", created, err)
	}
	nt, _ := s.Thread(ctx, created.ThreadID)
	if nt.Title != "Write load" || nt.Objective != "Find the peak." || !nt.Stale {
		t.Fatalf("new thread = %+v", nt)
	}
	reused, err := s.ApplyPlacement(ctx, job, Placement{EntryID: e3, NewThread: &NewThread{Title: "is sqlite ENOUGH", Objective: "x"}})
	if err != nil || !reused.Reused || reused.Created || reused.ThreadID != th.ID {
		t.Fatalf("taken title: %+v, %v", reused, err)
	}

	// No thread: decided all the same, so it is not sent again.
	e4 := saveOne(t, s, ada, "e4", true, finding("A family dentist near home", "Saturdays?"))
	none, err := s.ApplyPlacement(ctx, job, Placement{EntryID: e4})
	if err != nil || !none.Applied || none.ThreadID != 0 {
		t.Fatalf("no thread: %+v, %v", none, err)
	}
	if got, _ := s.PlaceSubject(ctx, e4); got.ThreadID != 0 || got.PlacedAt == "" || got.Waiting() {
		t.Fatalf("entry with no thread = %+v", got)
	}
	if ok, _ := s.Audited(ctx, "entry.place", fmt.Sprintf("entry %d: no thread", e4)); !ok {
		t.Fatal("no audit row for the decision")
	}

	if _, err := s.ApplyPlacement(ctx, job, Placement{EntryID: 999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entry: %v", err)
	}
	e5 := saveOne(t, s, ada, "e5", true, finding("Five", "b"))
	if _, err := s.ApplyPlacement(ctx, job, Placement{EntryID: e5, ThreadID: 999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown thread: %v", err)
	}
	if got, _ := s.PlaceSubject(ctx, e5); !got.Waiting() {
		t.Fatalf("a failed placement left %+v", got)
	}
	integrityOK(t, s)
}

func TestUnplacedEntries(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada")
	a := saveOne(t, s, ps[0], "a", true, finding("A", "b"))
	b := saveOne(t, s, ps[0], "b", true, finding("B", "b"))
	c := saveOne(t, s, ps[0], "c", true, finding("C", "b"))
	d := saveOne(t, s, ps[0], "d", true, finding("D", "b"))
	saveOne(t, s, ps[0], "e", false, finding("Draft", "b"))
	if _, err := s.ApplyPlacement(ctx, job, Placement{EntryID: a}); err != nil {
		t.Fatal(err)
	}
	// Sharing queued a place job for each (entryShared); say they ran and
	// failed, so only the jobs below count. b has a queued job; c a failed
	// one, which does not hold it back; d a job of another kind.
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'failed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueJob(ctx, "place", `{"entry_id":2,"try":1}`, testNow); err != nil {
		t.Fatal(err)
	}
	failed, err := s.EnqueueJob(ctx, "place", `{"entry_id":3}`, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'failed' WHERE id = ?`, failed); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{`{"entry_id":4}`, `not json`} {
		if _, err := s.EnqueueJob(ctx, "other", p, testNow); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.EnqueueJob(ctx, "place", `not json`, testNow); err != nil {
		t.Fatal(err)
	}
	got, err := s.UnplacedEntries(ctx, "place", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int64{c, d}) {
		t.Fatalf("unplaced = %v, want [%d %d] (b %d has a queued job)", got, c, d, b)
	}
	// A failed job whose error carries the mark holds its entry back; one
	// with another error does not.
	if _, err := s.DB.Exec(`UPDATE jobs SET last_error = 'place entry 3: llm: place output rejected: x' WHERE id = ?`, failed); err != nil {
		t.Fatal(err)
	}
	if got, err = s.UnplacedEntries(ctx, "place", "output rejected"); err != nil || !slices.Equal(got, []int64{d}) {
		t.Fatalf("unplaced skipping rejected = %v, %v, want [%d]", got, err, d)
	}
	if got, err = s.UnplacedEntries(ctx, "place", "no LLM configured"); err != nil || !slices.Equal(got, []int64{c, d}) {
		t.Fatalf("unplaced skipping another error = %v, %v", got, err)
	}
}

func TestSuggest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	ada, bo := ps[0], ps[1]
	sqlite := mustThread(t, s, "Is SQLite enough")
	pricing := mustThread(t, s, "Pricing page")
	placed := saveOne(t, s, bo, "p", true, finding("200 SQLite writers, no lock errors", "WAL on."))
	if err := s.SetEntryThread(ctx, job, placed, sqlite.ID); err != nil {
		t.Fatal(err)
	}
	mine := saveOne(t, s, ada, "m", true, finding("SQLite restore drill", "Lock errors none."))
	draft := saveOne(t, s, bo, "d", false, finding("SQLite lock errors draft", "Only bo."))
	subject := saveOne(t, s, ada, "s", true, finding("SQLite lock errors at 50 writers", "database is locked"))

	sg, err := s.Suggest(ctx, subject, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if sg.Thread == nil || sg.Thread.ID != sqlite.ID || !sg.Provisional || len(sg.Related) != 1 || sg.Related[0].ID != placed {
		t.Fatalf("suggestion = %+v (ada's own %d and bo's draft %d are never related)", sg, mine, draft)
	}
	// A hint naming a thread wins over the matches.
	if sg, _ := s.Suggest(ctx, subject, "pricing PAGE", 3); sg.Thread == nil || sg.Thread.ID != pricing.ID || !sg.Provisional {
		t.Fatalf("with hint: %+v", sg)
	}
	// Once placed, the entry's own thread, not provisional; once decided
	// for no thread, none.
	if _, err := s.ApplyPlacement(ctx, job, Placement{EntryID: subject, ThreadID: pricing.ID}); err != nil {
		t.Fatal(err)
	}
	if sg, _ := s.Suggest(ctx, subject, "", 3); sg.Thread == nil || sg.Thread.ID != pricing.ID || sg.Provisional {
		t.Fatalf("placed: %+v", sg)
	}
	if _, err := s.ApplyPlacement(ctx, job, Placement{EntryID: mine}); err != nil {
		t.Fatal(err)
	}
	if sg, _ := s.Suggest(ctx, mine, "Pricing page", 3); sg.Thread != nil {
		t.Fatalf("decided for none: %+v", sg)
	}
	if sg, _ := s.Suggest(ctx, draft, "", 3); sg.Thread != nil || len(sg.Related) != 0 {
		t.Fatalf("draft: %+v", sg)
	}
	if _, err := s.Suggest(ctx, 999, "", 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown entry: %v", err)
	}
}
