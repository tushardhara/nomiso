package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

type teamFixture struct {
	ada, bo, cy                    Person
	busy, stuck, done, quiet       Thread
	adaWAL, adaOld, adaDraft       int64
	boQuestion, boGone, boOld      int64
	proposed, confirmedOld, recent int64
	replaced, resolved             int64
	since                          time.Time
}

// teamSetup is three people's work over 30 days: shared entries in and
// before a 14-day window, a draft, a withdrawn entry, decisions proposed,
// confirmed long ago, confirmed recently and superseded, and questions open
// and resolved, in an active, a blocked, a resolved and a quiet thread.
func teamSetup(t *testing.T, s *Store) teamFixture {
	t.Helper()
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo", "cy")
	f := teamFixture{ada: ps[0], bo: ps[1], cy: ps[2], since: testNow.Add(-14 * 24 * time.Hour)}
	f.busy, f.stuck, f.done, f.quiet = mustThread(t, s, "SQLite enough"), mustThread(t, s, "Waiting on legal"),
		mustThread(t, s, "Old question"), mustThread(t, s, "Quiet thread")
	at := func(id int64, ago time.Duration) {
		t.Helper()
		when := fmtTime(testNow.Add(-ago))
		if _, err := s.DB.Exec(`UPDATE entries SET shared_at = ?, created = ? WHERE id = ?`, when, when, id); err != nil {
			t.Fatal(err)
		}
	}
	day := 24 * time.Hour
	decision := func(title string) NewEntry {
		return NewEntry{Kind: "decision", Evidence: "observation", Title: title, Body: title}
	}
	question := func(title string) NewEntry {
		return NewEntry{Kind: "question", Evidence: "observation", Title: title, Body: title}
	}

	f.adaWAL = saveOne(t, s, f.ada, "a1", true, finding("WAL handles SQLite writers", "Staging."))
	at(f.adaWAL, 1*day)
	f.adaOld = saveOne(t, s, f.ada, "a2", true, finding("Old SQLite read test", "Long ago."))
	at(f.adaOld, 20*day)
	f.adaDraft = saveOne(t, s, f.ada, "a3", false, finding("Draft about SQLite locks", "Only ada sees this."))
	f.boQuestion = saveOne(t, s, f.bo, "b1", true, question("Does Safari evict offline data"))
	at(f.boQuestion, 2*day)
	f.boGone = saveOne(t, s, f.bo, "b2", true, finding("Withdrawn SQLite claim", "Gone."))
	at(f.boGone, 3*day)
	f.boOld = saveOne(t, s, f.bo, "b3", true, finding("Legal waits on counsel", "Old."))
	at(f.boOld, 20*day)
	f.proposed = saveOne(t, s, f.ada, "d1", true, decision("Use SQLite in production"))
	at(f.proposed, 30*day)
	f.confirmedOld = saveOne(t, s, f.bo, "d2", true, decision("Ship weekly"))
	at(f.confirmedOld, 30*day)
	f.recent = saveOne(t, s, f.bo, "d3", true, decision("Drop the Android beta"))
	at(f.recent, 2*day)
	f.replaced = saveOne(t, s, f.ada, "d4", true, decision("Use Postgres"))
	at(f.replaced, 25*day)
	f.resolved = saveOne(t, s, f.cy, "q2", true, question("Which region"))
	at(f.resolved, 20*day)
	saveOne(t, s, f.cy, "d5", false, decision("Cy's draft decision"))

	for id, th := range map[int64]int64{f.adaWAL: f.busy.ID, f.adaOld: f.quiet.ID, f.boGone: f.busy.ID,
		f.boOld: f.stuck.ID, f.boQuestion: f.done.ID, f.proposed: f.busy.ID, f.recent: f.busy.ID} {
		if err := s.SetEntryThread(ctx, job, id, th); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetEntryThread(ctx, Actor{PersonID: f.ada.ID, Via: "web"}, f.adaDraft, f.busy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE threads SET state = 'blocked' WHERE id = ?`, f.stuck.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE threads SET state = 'resolved' WHERE id = ?`, f.done.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WithdrawEntry(ctx, f.bo.ID, f.boGone, "mcp"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{f.confirmedOld, f.recent} {
		if _, err := s.ConfirmDecision(ctx, Actor{PersonID: f.ada.ID, Via: "web"}, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec(`UPDATE audit SET created = ? WHERE action = 'decision.confirm'`, fmtTime(testNow.Add(-29*day))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE entries SET superseded_by = ? WHERE id = ?`, f.proposed, f.replaced); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE entries SET resolved = 1 WHERE id = ?`, f.resolved); err != nil {
		t.Fatal(err)
	}
	return f
}

func entryIDs(es []TeamEntry) []int64 {
	out := []int64{}
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}

// Each person's shared entries in the window, newest first, with their
// threads: never a draft, a withdrawn entry or an entry shared before the
// window, and a person with nothing in it has no key.
func TestTeamWork(t *testing.T) {
	s := openTest(t)
	f := teamSetup(t, s)
	ctx := context.Background()
	w, err := s.TeamWork(ctx, TeamFilter{}, f.since, testNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := entryIDs(w.Entries["ada"]); !slices.Equal(got, []int64{f.adaWAL}) || w.Shared["ada"] != 1 {
		t.Fatalf("ada = %v (%d), want only the WAL finding", got, w.Shared["ada"])
	}
	// Bo's question and decision were both shared 2 days ago: newest id first.
	if got := entryIDs(w.Entries["bo"]); !slices.Equal(got, []int64{f.recent, f.boQuestion}) || w.Shared["bo"] != 2 {
		t.Fatalf("bo = %v (%d)", got, w.Shared["bo"])
	}
	if _, ok := w.Entries["cy"]; ok || w.Shared["cy"] != 0 {
		t.Fatalf("cy shared in the window? %v", w.Entries["cy"])
	}
	if e := w.Entries["bo"][0]; !e.Confirmed || e.ConfirmedBy != "ada" || e.ThreadID != f.busy.ID || e.ThreadTitle != "SQLite enough" {
		t.Fatalf("bo's decision = %+v", e)
	}
	if got := w.Threads["ada"]; len(got) != 1 || got[0].ID != f.busy.ID || got[0].Entries != 1 {
		t.Fatalf("ada's threads = %+v, want SQLite enough with 1 entry (no draft, no withdrawn)", got)
	}
	if got := w.Threads["bo"]; len(got) != 2 || got[0].Entries != 1 || got[1].Entries != 1 {
		t.Fatalf("bo's threads = %+v", got)
	}

	// Per-author limit: the newest only, counted in full.
	w, err = s.TeamWork(ctx, TeamFilter{}, f.since, testNow, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := entryIDs(w.Entries["bo"]); !slices.Equal(got, []int64{f.recent}) || w.Shared["bo"] != 2 {
		t.Fatalf("limited bo = %v (%d)", got, w.Shared["bo"])
	}

	// One author.
	w, err = s.TeamWork(ctx, TeamFilter{AuthorID: f.ada.ID}, f.since, testNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Entries) != 1 || len(w.Entries["ada"]) != 1 || len(w.Threads) != 1 {
		t.Fatalf("ada only = %+v", w)
	}

	// A topic matches shared entries only: "sqlite" is in ada's draft and
	// bo's withdrawn entry too, and "locks" only in the draft.
	w, err = s.TeamWork(ctx, TeamFilter{Match: FTSQuery("sqlite")}, f.since, testNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Entries) != 1 || !slices.Equal(entryIDs(w.Entries["ada"]), []int64{f.adaWAL}) {
		t.Fatalf("sqlite = %+v", w.Entries)
	}
	w, err = s.TeamWork(ctx, TeamFilter{Match: FTSQuery("locks")}, f.since, testNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Entries) != 0 || len(w.Threads) != 0 {
		t.Fatalf("a topic only a draft matches found %+v", w)
	}
	if _, err := s.TeamWork(ctx, TeamFilter{}, f.since, testNow, 0); err == nil {
		t.Fatal("no limit accepted")
	}
}

// Open threads with shared work in the window, and blocked threads however
// quiet; never a resolved thread, whatever is in it.
func TestTeamThreads(t *testing.T) {
	s := openTest(t)
	f := teamSetup(t, s)
	ctx := context.Background()
	ids := func(ts []TeamThread) []int64 {
		out := []int64{}
		for _, th := range ts {
			out = append(out, th.ID)
		}
		return out
	}
	ts, total, err := s.TeamThreads(ctx, TeamFilter{}, f.since, testNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := ids(ts)
	slices.Sort(got)
	if !slices.Equal(got, []int64{f.busy.ID, f.stuck.ID}) || total != 2 {
		t.Fatalf("threads = %v (%d), want busy and stuck", got, total)
	}
	for _, th := range ts {
		want := map[int64]int{f.busy.ID: 2, f.stuck.ID: 0}[th.ID] // ada's WAL finding and bo's decision; no draft, no withdrawn
		if th.NewEntries != want {
			t.Fatalf("thread %d new entries = %d, want %d", th.ID, th.NewEntries, want)
		}
	}
	ts, total, err = s.TeamThreads(ctx, TeamFilter{}, f.since, testNow, 1)
	if err != nil || len(ts) != 1 || total != 2 {
		t.Fatalf("limit 1: %v %d %v", ids(ts), total, err)
	}
	// Bo touched the busy thread in the window, and has an older entry in
	// the blocked one; cy has nothing in either.
	ts, _, err = s.TeamThreads(ctx, TeamFilter{AuthorID: f.bo.ID}, f.since, testNow, 10)
	if got := ids(ts); err != nil || len(got) != 2 {
		t.Fatalf("bo's threads = %v %v", got, err)
	}
	ts, _, err = s.TeamThreads(ctx, TeamFilter{AuthorID: f.cy.ID}, f.since, testNow, 10)
	if err != nil || len(ts) != 0 {
		t.Fatalf("cy's threads = %v %v", ids(ts), err)
	}
	// A topic only ada's draft matches finds no thread.
	ts, _, err = s.TeamThreads(ctx, TeamFilter{Match: FTSQuery("locks")}, f.since, testNow, 10)
	if err != nil || len(ts) != 0 {
		t.Fatalf("draft topic threads = %v %v", ids(ts), err)
	}
}

// Decisions: proposed ones however old, confirmed ones shared or confirmed
// in the window, proposed first; never superseded or a draft.
func TestTeamDecisionsAndQuestions(t *testing.T) {
	s := openTest(t)
	f := teamSetup(t, s)
	ctx := context.Background()
	ds, total, err := s.TeamDecisions(ctx, TeamFilter{}, f.since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := entryIDs(ds); !slices.Equal(got, []int64{f.proposed, f.recent}) || total != 2 {
		t.Fatalf("decisions = %v (%d), want the proposed one, then the recent confirmed one", got, total)
	}
	if ds[0].Confirmed || ds[0].ConfirmedBy != "" || !ds[1].Confirmed || ds[1].ConfirmedBy != "ada" {
		t.Fatalf("decisions = %+v", ds)
	}
	// Confirming the old one now brings it back: it was confirmed in the window.
	if _, err := s.DB.Exec(`UPDATE audit SET created = ? WHERE action = 'decision.confirm' AND target = ?`,
		fmtTime(testNow.Add(-time.Hour)), "entry "+itoa(f.confirmedOld)); err != nil {
		t.Fatal(err)
	}
	ds, total, err = s.TeamDecisions(ctx, TeamFilter{}, f.since, 10)
	if err != nil || total != 3 || !slices.Contains(entryIDs(ds), f.confirmedOld) {
		t.Fatalf("after a recent confirmation: %v %d %v", entryIDs(ds), total, err)
	}
	ds, total, err = s.TeamDecisions(ctx, TeamFilter{}, f.since, 1)
	if err != nil || len(ds) != 1 || total != 3 {
		t.Fatalf("limit 1: %v %d %v", entryIDs(ds), total, err)
	}
	// A decision whose successor was withdrawn is current again.
	if _, err := s.DB.Exec(`UPDATE entries SET superseded_by = ? WHERE id = ?`, f.boGone, f.replaced); err != nil {
		t.Fatal(err)
	}
	ds, total, err = s.TeamDecisions(ctx, TeamFilter{}, f.since, 10)
	if err != nil || total != 4 || !slices.Contains(entryIDs(ds), f.replaced) {
		t.Fatalf("successor withdrawn: %v %d %v", entryIDs(ds), total, err)
	}
	ds, _, err = s.TeamDecisions(ctx, TeamFilter{AuthorID: f.cy.ID}, f.since, 10)
	if err != nil || len(ds) != 0 {
		t.Fatalf("cy's decisions (only a draft) = %v %v", entryIDs(ds), err)
	}

	qs, total, err := s.TeamQuestions(ctx, TeamFilter{}, 10)
	if err != nil || !slices.Equal(entryIDs(qs), []int64{f.boQuestion}) || total != 1 {
		t.Fatalf("questions = %v %d %v, want bo's open one only", entryIDs(qs), total, err)
	}
	if _, _, err := s.TeamQuestions(ctx, TeamFilter{}, 0); err == nil {
		t.Fatal("no limit accepted")
	}
}

// Proposed contradictions and duplicates between shared entries only.
func TestTeamConflicts(t *testing.T) {
	s := openTest(t)
	f := teamSetup(t, s)
	ctx := context.Background()
	link := func(from, to int64, rel string) int64 {
		t.Helper()
		l, err := s.CreateLink(ctx, job, NewLink{From: from, To: to, Relation: rel, Origin: OriginAI, Note: "n"})
		if err != nil {
			t.Fatal(err)
		}
		return l.ID
	}
	want := link(f.adaWAL, f.boOld, RelContradicts)
	link(f.adaWAL, f.boQuestion, RelSupports)
	done := link(f.adaOld, f.boOld, RelDuplicates)
	if _, err := s.DecideProposal(ctx, Actor{PersonID: f.bo.ID, Via: "web"}, done, LinkConfirmed); err != nil {
		t.Fatal(err)
	}
	// A link to a draft (ada's own, a human proposal) is never listed.
	if _, err := s.CreateLink(ctx, Actor{PersonID: f.ada.ID, Via: "mcp"}, NewLink{From: f.adaDraft, To: f.adaWAL,
		Relation: RelContradicts, Origin: OriginHuman}); err != nil {
		t.Fatal(err)
	}
	ls, total, err := s.TeamConflicts(ctx, TeamFilter{}, 10)
	if err != nil || len(ls) != 1 || ls[0].ID != want || total != 1 {
		t.Fatalf("conflicts = %+v %d %v", ls, total, err)
	}
	if l := ls[0]; l.FromAuthor != "ada" || l.ToAuthor != "bo" || l.FromTitle != "WAL handles SQLite writers" || l.ToThread != f.stuck.ID {
		t.Fatalf("conflict = %+v", l)
	}
	ls, _, err = s.TeamConflicts(ctx, TeamFilter{AuthorID: f.bo.ID}, 10)
	if err != nil || len(ls) != 1 {
		t.Fatalf("bo's conflicts = %+v %v", ls, err)
	}
	ls, _, err = s.TeamConflicts(ctx, TeamFilter{AuthorID: f.cy.ID}, 10)
	if err != nil || len(ls) != 0 {
		t.Fatalf("cy's conflicts = %+v %v", ls, err)
	}
}

func TestSharedMatching(t *testing.T) {
	s := openTest(t)
	f := teamSetup(t, s)
	got, err := s.SharedMatching(context.Background(), FTSQuery("sqlite"), []int64{f.adaWAL, f.adaDraft, f.boGone, f.boQuestion, f.adaWAL})
	if err != nil || len(got) != 1 || !got[f.adaWAL] {
		t.Fatalf("matching = %v %v, want the shared WAL finding only", got, err)
	}
	if got, err := s.SharedMatching(context.Background(), FTSQuery("sqlite"), nil); err != nil || len(got) != 0 {
		t.Fatalf("no ids = %v %v", got, err)
	}
}
