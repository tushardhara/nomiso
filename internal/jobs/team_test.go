package jobs

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

var teamLimits = TeamLimits{EntriesPerPerson: 5, ThreadsPerPerson: 5, Threads: 10, Understanding: 2000, Insights: 10,
	Conflicts: 10, Decisions: 10, Questions: 10}

type teamFix struct {
	p                          *people
	th, other                  store.Thread
	kept, draft, gone, outside int64
	open, notUseful, cited     int64
}

// teamSeed: ada captures from two sources this week and withdraws one
// entry; bo last captured 20 days ago, though he saved a draft an hour ago;
// cy never captured. A
// thread's understanding cites a shared entry, bo's draft, a withdrawn entry
// and an entry in another thread.
func teamSeed(t *testing.T, e *env) teamFix {
	t.Helper()
	ctx := context.Background()
	now := e.clock.Now()
	f := teamFix{p: addPeople(e, "ada", "bo", "cy")}
	var err error
	if f.th, err = e.st.CreateThread(ctx, store.Actor{Via: "job"}, store.NewThread{Title: "Is SQLite enough", Objective: "Decide."}); err != nil {
		t.Fatal(err)
	}
	if f.other, err = e.st.CreateThread(ctx, store.Actor{Via: "job"}, store.NewThread{Title: "Offline mode", Objective: "Cache."}); err != nil {
		t.Fatal(err)
	}
	f.kept = f.p.share("ada", "WAL serves 1,200 reads", now.Add(-24*time.Hour))
	f.p.capture("ada", "codex", "standing", now.Add(-72*time.Hour), "", "")
	old := now.Add(-20 * 24 * time.Hour)
	f.outside = f.p.share("bo", "Safari keeps 1 GB offline", old)
	f.gone = f.p.share("ada", "Lock errors at 50 writers", now.Add(-48*time.Hour))
	hourAgo := now.Add(-time.Hour)
	f.draft = f.p.entry("bo", ent{title: "Draft: maybe WAL is wrong", status: "draft", created: hourAgo})
	for id, th := range map[int64]int64{f.kept: f.th.ID, f.gone: f.th.ID, f.outside: f.other.ID} {
		if err := e.st.SetEntryThread(ctx, store.Actor{Via: "job"}, id, th); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.SetEntryThread(ctx, store.Actor{PersonID: f.p.ids["bo"], Via: "web"}, f.draft, f.th.ID); err != nil {
		t.Fatal(err)
	}
	insight := func(kind, body string, ids ...int64) int64 {
		t.Helper()
		in, err := e.st.CreateInsight(ctx, store.Actor{Via: "job"}, store.NewInsight{Kind: kind, Body: body, EntryIDs: ids, ThreadIDs: []int64{f.th.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	f.open = insight("conflict", fmt.Sprintf("Reads may conflict with Safari's limit [#%d, #%d].", f.kept, f.outside), f.kept, f.outside)
	f.notUseful = insight("gap", fmt.Sprintf("Nobody measured writes [#%d].", f.kept), f.kept)
	f.cited = insight("discuss", fmt.Sprintf("Talk about locks [#%d].", f.gone), f.gone)
	if err := e.st.SetInsightFeedback(ctx, store.Actor{PersonID: f.p.ids["ada"], Via: "web"}, f.notUseful, store.FeedbackNotUseful); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.WithdrawEntry(ctx, f.p.ids["ada"], f.gone, "mcp"); err != nil {
		t.Fatal(err)
	}
	// Written after the withdrawal, which scrubs the stored understanding
	// itself (PRD 10.5), so the team context's own cleaning is what keeps
	// the withdrawn entry out here.
	u := fmt.Sprintf("## Where it stands\n- WAL serves reads well. [#%d]\n- A draft says otherwise. [#%d]\n"+
		"- Lock errors appear at 50 writers. [#%d, #%d]\n- Safari keeps data offline. [#%d]\n- An invented claim. [#9999]\n\n"+
		"## Open questions\n- How many writers in production? [#%d]\n", f.kept, f.draft, f.gone, f.kept, f.outside, f.kept)
	if _, err := e.st.SetUnderstanding(ctx, store.Actor{Via: "job"}, f.th.ID, u); err != nil {
		t.Fatal(err)
	}
	return f
}

func team(t *testing.T, e *env, q TeamQuery) Team {
	t.Helper()
	if q.Limits == (TeamLimits{}) {
		q.Limits = teamLimits
	}
	tm, err := TeamContext(context.Background(), e.st, q, e.clock.Now(), kolkata(t))
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

// Each person's capture status is worded as the digest words it: "no
// captures received since", never "no activity", and a capture with
// consent none (bo's draft) does not count.
func TestTeamContextPeople(t *testing.T) {
	e := newEnv(t)
	f := teamSeed(t, e)
	tm := team(t, e, TeamQuery{})
	if tm.Days != TeamDays || tm.DaysCapped || !tm.Since.Equal(e.clock.Now().Add(-14*24*time.Hour)) {
		t.Fatalf("window = %d days from %v", tm.Days, tm.Since)
	}
	var names []string
	for _, p := range tm.People {
		names = append(names, p.Name)
		if strings.Contains(p.CaptureStatus, "activity") {
			t.Errorf("%s: %q speaks of activity", p.Name, p.CaptureStatus)
		}
	}
	if !slices.Equal(names, []string{"ada", "bo", "cy"}) {
		t.Fatalf("people = %v", names)
	}
	ada, bo, cy := tm.People[0], tm.People[1], tm.People[2]
	if ada.CaptureStatus != "captures received; last per source: claude-chat 8 Dec 17:30, codex 6 Dec 17:30" ||
		!ada.LastCapture.Equal(e.clock.Now().Add(-24*time.Hour)) {
		t.Errorf("ada = %q at %v", ada.CaptureStatus, ada.LastCapture)
	}
	if bo.CaptureStatus != "no captures received since 19 Nov 17:30; last per source: claude-chat 19 Nov 17:30" {
		t.Errorf("bo = %q: his draft's capture an hour ago must not count", bo.CaptureStatus)
	}
	if cy.CaptureStatus != "no captures received yet" || !cy.LastCapture.IsZero() || len(cy.Captures) != 0 {
		t.Errorf("cy = %+v", cy)
	}
	if ada.Shared != 1 || len(ada.Entries) != 1 || ada.Entries[0].ID != f.kept || len(ada.Threads) != 1 || ada.Threads[0].ID != f.th.ID {
		t.Errorf("ada's work = %+v", ada)
	}
	// Ada's withdrawn entry is gone; bo's draft never shows, and his shared
	// entry is 20 days old.
	if bo.Shared != 0 || len(bo.Entries) != 0 || len(bo.Threads) != 0 || bo.Entries == nil || bo.Threads == nil {
		t.Errorf("bo's work = %+v", bo)
	}

	// A wider window brings bo's old finding in.
	tm = team(t, e, TeamQuery{Days: 30})
	if tm.People[1].Shared != 1 || tm.People[1].Entries[0].ID != f.outside {
		t.Errorf("30 days: bo = %+v", tm.People[1])
	}
	if tm.People[1].CaptureStatus != "captures received; last per source: claude-chat 19 Nov 17:30" {
		t.Errorf("30 days: bo = %q", tm.People[1].CaptureStatus)
	}
	tm = team(t, e, TeamQuery{Days: 61})
	if tm.Days != TeamMaxDays || !tm.DaysCapped {
		t.Errorf("61 days = %d, capped %v", tm.Days, tm.DaysCapped)
	}
	tm = team(t, e, TeamQuery{Days: -3})
	if tm.Days != TeamDays || tm.DaysCapped {
		t.Errorf("-3 days = %d", tm.Days)
	}

	// One person.
	bob, err := e.st.PersonByName(context.Background(), "bo")
	if err != nil {
		t.Fatal(err)
	}
	tm = team(t, e, TeamQuery{Person: bob})
	if len(tm.People) != 1 || tm.People[0].Name != "bo" || tm.Person != "bo" || len(tm.Threads) != 0 {
		t.Fatalf("bo only = %+v", tm)
	}
}

// The understanding keeps only sentences whose citations are all shared
// entries of the thread, cut in whole lines; nothing from the draft, the
// withdrawn entry, the other thread or an invented id survives.
func TestTeamContextUnderstanding(t *testing.T) {
	e := newEnv(t)
	f := teamSeed(t, e)
	tm := team(t, e, TeamQuery{})
	if len(tm.Threads) != 1 || tm.Threads[0].ID != f.th.ID || tm.MoreThreads != 0 {
		t.Fatalf("threads = %+v", tm.Threads)
	}
	want := fmt.Sprintf("## Where it stands\n- WAL serves reads well. [#%d]\n\n## Open questions\n- How many writers in production? [#%d]\n",
		f.kept, f.kept)
	if got := tm.Threads[0]; got.Understanding != want || got.UnderstandingCut || got.NewEntries != 1 {
		t.Fatalf("understanding = %q (cut %v, new %d), want %q", got.Understanding, got.UnderstandingCut, got.NewEntries, want)
	}
	for _, leak := range []string{"draft", "Lock errors", "Safari", "invented"} {
		if strings.Contains(tm.Threads[0].Understanding, leak) {
			t.Fatalf("understanding leaks %q", leak)
		}
	}
	lim := teamLimits
	lim.Understanding = 50
	tm = team(t, e, TeamQuery{Limits: lim})
	if got := tm.Threads[0]; got.Understanding != fmt.Sprintf("## Where it stands\n- WAL serves reads well. [#%d]\n", f.kept) || !got.UnderstandingCut {
		t.Fatalf("cut understanding = %q (cut %v)", got.Understanding, got.UnderstandingCut)
	}
}

// Open insights only: not one marked not useful, dismissed, or citing a
// withdrawn entry; narrowed by person and topic like everything else.
func TestTeamContextInsightsAndFilters(t *testing.T) {
	e := newEnv(t)
	f := teamSeed(t, e)
	tm := team(t, e, TeamQuery{})
	if len(tm.Insights) != 1 || tm.Insights[0].ID != f.open || tm.MoreInsights != 0 {
		t.Fatalf("insights = %+v", tm.Insights)
	}
	if in := tm.Insights[0]; !slices.Equal(in.People, []string{"ada", "bo"}) || len(in.Cited) != 2 || in.Cited[0].ThreadID != f.th.ID {
		t.Fatalf("insight = %+v", in)
	}
	lim := teamLimits
	lim.Insights = 1
	if _, err := e.st.CreateInsight(context.Background(), store.Actor{Via: "job"}, store.NewInsight{Kind: "gap",
		Body: fmt.Sprintf("Nobody tried Firefox [#%d].", f.outside), EntryIDs: []int64{f.outside}}); err != nil {
		t.Fatal(err)
	}
	tm = team(t, e, TeamQuery{Limits: lim})
	if len(tm.Insights) != 1 || tm.MoreInsights != 1 {
		t.Fatalf("limited insights = %d + %d", len(tm.Insights), tm.MoreInsights)
	}

	cy, err := e.st.PersonByName(context.Background(), "cy")
	if err != nil {
		t.Fatal(err)
	}
	tm = team(t, e, TeamQuery{Person: cy})
	if len(tm.Insights) != 0 || len(tm.Threads) != 0 || len(tm.People) != 1 {
		t.Fatalf("cy's context = %+v", tm)
	}

	// A topic matches shared entries: "Safari" is bo's old finding; "maybe"
	// is only in bo's draft, so it finds nothing at all.
	tm = team(t, e, TeamQuery{Topic: "Safari"})
	if tm.Topic != "Safari" || len(tm.Insights) != 2 || tm.People[1].Shared != 0 {
		t.Fatalf("safari = %+v", tm.Insights)
	}
	tm = team(t, e, TeamQuery{Topic: "maybe", Days: 60})
	for _, p := range tm.People {
		if p.Shared != 0 || len(p.Threads) != 0 {
			t.Fatalf("a draft's word found %s's work: %+v", p.Name, p)
		}
	}
	if len(tm.Threads)+len(tm.Insights)+len(tm.Decisions)+len(tm.Questions)+len(tm.Conflicts) != 0 {
		t.Fatalf("a draft's word found %+v", tm)
	}
	if _, err := TeamContext(context.Background(), e.st, TeamQuery{Topic: "!! a", Limits: teamLimits}, e.clock.Now(), kolkata(t)); !errors.Is(err, ErrTopicWords) {
		t.Fatalf("topic without words: %v", err)
	}
	if _, err := TeamContext(context.Background(), e.st, TeamQuery{}, e.clock.Now(), kolkata(t)); err == nil {
		t.Fatal("no limits accepted")
	}
}

// The team context has no reader: a search, which writes a private audit
// row, and a sign-in, which moves last_seen, change nothing in it.
func TestTeamContextIgnoresSearchesAndSignIns(t *testing.T) {
	e := newEnv(t)
	teamSeed(t, e)
	before := team(t, e, TeamQuery{})
	ctx := context.Background()
	if _, err := e.st.Search(ctx, store.SearchQuery{ReaderID: 2, Text: "WAL", Limit: 5}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Audit(ctx, 2, "mcp", "entry.search", "1 results"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB.Exec(`UPDATE people SET last_seen = ?`, ts(e.clock.Now())); err != nil {
		t.Fatal(err)
	}
	if after := team(t, e, TeamQuery{}); !reflect.DeepEqual(before, after) {
		t.Fatalf("a search or sign-in changed the team context:\n%+v\n%+v", before, after)
	}
}
