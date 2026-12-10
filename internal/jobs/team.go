package jobs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// The team context's window (PRD 8 get_team_context, PRD 13 team page). PRD
// 8 gave 3 days as the default; the PR 22 brief set 14, at most 60: a
// three-person team shares in bursts, and a 3-day window shows a founder
// who shared on Monday as idle by Friday.
const (
	TeamDays    = 14
	TeamMaxDays = 60
)

// teamInsightScan is how many of the newest open insights the team context
// looks through for its filters. Review adds at most 8 a night.
const teamInsightScan = 200

// ErrTopicWords is a topic with no word FTSQuery keeps.
var ErrTopicWords = errors.New("the topic has no word of two or more letters or digits")

// TeamLimits caps each list of a Team. Every cap is required.
type TeamLimits struct {
	EntriesPerPerson int // each person's newest entries in the window
	ThreadsPerPerson int // the threads each person touched in the window
	Threads          int // open threads
	Understanding    int // runes of each thread's understanding, cut in whole lines
	Insights         int
	Conflicts        int
	Decisions        int
	Questions        int
}

func (l TeamLimits) valid() bool {
	return min(l.EntriesPerPerson, l.ThreadsPerPerson, l.Threads, l.Understanding, l.Insights, l.Conflicts, l.Decisions,
		l.Questions) > 0
}

// TeamQuery asks for the team context.
type TeamQuery struct {
	// Days is the window: 0 or less is TeamDays, more than TeamMaxDays is
	// TeamMaxDays.
	Days int
	// Person narrows everything to one person's work; the zero Person is the
	// whole team. The caller resolves the name, and refuses a disabled one.
	Person store.Person
	// Topic narrows everything to entries matching its words (FTSQuery):
	// the people's entries and threads touched, threads with such entries,
	// insights and conflicts citing one, decisions and questions that match.
	Topic  string
	Limits TeamLimits
}

// Team is the team context: what each person is working on and what needs
// attention. Everything in it is shared: never a draft (the reader's own
// included), a withdrawn entry, or anything that tells who searched or
// signed in. It takes no reader, so every reader gets the same Team.
type Team struct {
	Days       int
	DaysCapped bool // Days was asked for above TeamMaxDays
	Since      time.Time
	Until      time.Time
	Person     string // "" for the whole team
	Topic      string // "" for any

	People []TeamPerson // enabled people, by name; only Person if one was asked for

	Threads     []TeamThread // open threads with work in the window, and blocked ones
	MoreThreads int          // how many more there are than listed

	Insights     []TeamInsight // open insights, newest first
	MoreInsights int

	Conflicts     []store.TeamLink // proposed contradictions and duplicates, newest first
	MoreConflicts int

	Decisions     []store.TeamEntry // proposed, then confirmed in the window
	MoreDecisions int

	Questions     []store.TeamEntry // open questions, newest first
	MoreQuestions int
}

// TeamPerson is one person's part of the team context.
type TeamPerson struct {
	Name string
	// Captures is the person's last capture per source, by the digest's
	// rule (consent 'none' does not count).
	Captures    []store.SourceCapture
	LastCapture time.Time // the latest of Captures; zero if none
	// CaptureStatus words Captures for the window as the digest does: "no
	// captures received since <date>", never "no activity" (PRD 8 and 13).
	CaptureStatus string
	Shared        int                 // entries shared in the window
	Entries       []store.TeamEntry   // the newest of them
	Threads       []store.ThreadTouch // threads they are in, most recently touched first
	MoreThreads   int
}

// TeamThread is an open thread with its understanding prepared for reading.
type TeamThread struct {
	store.TeamThread
	// Understanding is the stored one without any sentence citing an entry
	// that is not now a shared entry of this thread (review's rule,
	// scrubUnderstanding), cut to TeamLimits.Understanding runes in whole
	// lines, so every sentence keeps its citations.
	Understanding    string
	UnderstandingCut bool // lines were left out to fit
}

// TeamInsight is an open insight with the shared entries it cites.
type TeamInsight struct {
	store.Insight
	People []string          // the cited entries' authors, sorted
	Cited  []store.EntryHead // by id
}

// TeamContext reads the team context at now for the window q asks for. Its
// times are now's: entries shared at or before now count. loc words the
// capture status.
func TeamContext(ctx context.Context, st *store.Store, q TeamQuery, now time.Time, loc *time.Location) (Team, error) {
	if !q.Limits.valid() {
		return Team{}, fmt.Errorf("team context: every limit must be positive: %+v", q.Limits)
	}
	tm := Team{Days: q.Days, Until: now, Person: q.Person.Name, Topic: strings.TrimSpace(q.Topic)}
	switch {
	case tm.Days <= 0:
		tm.Days = TeamDays
	case tm.Days > TeamMaxDays:
		tm.Days, tm.DaysCapped = TeamMaxDays, true
	}
	tm.Since = now.Add(-time.Duration(tm.Days) * 24 * time.Hour)
	f := store.TeamFilter{AuthorID: q.Person.ID}
	if tm.Topic != "" {
		if f.Match = store.FTSQuery(tm.Topic); f.Match == "" {
			return Team{}, ErrTopicWords
		}
	}
	// Times are stored to the millisecond: until is just after now, so what
	// was captured or shared at now counts.
	until := now.Add(time.Millisecond)

	caps, err := st.CaptureStatusAt(ctx, until)
	if err != nil {
		return Team{}, fmt.Errorf("team context: %w", err)
	}
	work, err := st.TeamWork(ctx, f, tm.Since, until, q.Limits.EntriesPerPerson)
	if err != nil {
		return Team{}, fmt.Errorf("team context: %w", err)
	}
	tm.People = []TeamPerson{}
	for _, cs := range caps {
		if q.Person.Name != "" && cs.Person != q.Person.Name {
			continue
		}
		tp := TeamPerson{Name: cs.Person, Captures: cs.Sources, CaptureStatus: captureLine(cs, tm.Since, loc),
			Shared: work.Shared[cs.Person], Entries: work.Entries[cs.Person], Threads: work.Threads[cs.Person]}
		for _, s := range cs.Sources {
			if t, err := time.Parse(store.TimeLayout, s.Last); err == nil && t.After(tp.LastCapture) {
				tp.LastCapture = t
			}
		}
		if tp.Entries == nil {
			tp.Entries = []store.TeamEntry{}
		}
		if n := len(tp.Threads) - q.Limits.ThreadsPerPerson; n > 0 {
			tp.Threads, tp.MoreThreads = tp.Threads[:q.Limits.ThreadsPerPerson], n
		}
		if tp.Threads == nil {
			tp.Threads = []store.ThreadTouch{}
		}
		tm.People = append(tm.People, tp)
	}

	threads, total, err := st.TeamThreads(ctx, f, tm.Since, until, q.Limits.Threads)
	if err != nil {
		return Team{}, fmt.Errorf("team context: %w", err)
	}
	if tm.Threads, err = teamThreads(ctx, st, threads, q.Limits.Understanding); err != nil {
		return Team{}, err
	}
	tm.MoreThreads = total - len(threads)

	if tm.Insights, tm.MoreInsights, err = teamInsights(ctx, st, f, q.Person.Name, q.Limits.Insights); err != nil {
		return Team{}, err
	}
	if tm.Conflicts, total, err = st.TeamConflicts(ctx, f, q.Limits.Conflicts); err != nil {
		return Team{}, fmt.Errorf("team context: %w", err)
	}
	tm.MoreConflicts = total - len(tm.Conflicts)
	if tm.Decisions, total, err = st.TeamDecisions(ctx, f, tm.Since, q.Limits.Decisions); err != nil {
		return Team{}, fmt.Errorf("team context: %w", err)
	}
	tm.MoreDecisions = total - len(tm.Decisions)
	if tm.Questions, total, err = st.TeamQuestions(ctx, f, q.Limits.Questions); err != nil {
		return Team{}, fmt.Errorf("team context: %w", err)
	}
	tm.MoreQuestions = total - len(tm.Questions)
	return tm, nil
}

// teamThreads cleans each thread's understanding as job review does
// (cleanUnderstandings): a sentence citing an entry that is not now a shared
// entry of that thread goes whole, since its words may come from that entry
// (a draft, one withdrawn since, one moved elsewhere); then it is cut in
// whole lines.
func teamThreads(ctx context.Context, st *store.Store, threads []store.TeamThread, runes int) ([]TeamThread, error) {
	var cited []int64
	for _, t := range threads {
		for _, s := range parseUnderstanding(t.Understanding) {
			cited = append(cited, s.cites...)
		}
	}
	heads, err := st.SharedEntryHeads(ctx, cited)
	if err != nil {
		return nil, fmt.Errorf("team context: %w", err)
	}
	out := make([]TeamThread, 0, len(threads))
	for _, t := range threads {
		keep := map[int64]bool{}
		for id, h := range heads {
			keep[id] = h.ThreadID == t.ID
		}
		clean := scrubUnderstanding(t.Understanding, keep)
		tt := TeamThread{TeamThread: t, Understanding: cutLines(clean, runes)}
		tt.UnderstandingCut = tt.Understanding != clean
		out = append(out, tt)
	}
	return out, nil
}

// teamInsights lists the open insights (not dismissed, not marked not
// useful, citing shared entries only: InsightQuery.OnlyShared) that cite an
// entry of person's, or one matching f's topic, if asked; the newest limit
// of them and how many more there are.
func teamInsights(ctx context.Context, st *store.Store, f store.TeamFilter, person string, limit int) ([]TeamInsight, int, error) {
	list, err := st.Insights(ctx, store.InsightQuery{OnlyShared: true, Limit: teamInsightScan})
	if err != nil {
		return nil, 0, fmt.Errorf("team context: %w", err)
	}
	var ids []int64
	for _, in := range list {
		ids = append(ids, in.EntryIDs...)
	}
	heads, err := st.SharedEntryHeads(ctx, ids)
	if err != nil {
		return nil, 0, fmt.Errorf("team context: %w", err)
	}
	matching := map[int64]bool{}
	if f.Match != "" {
		if matching, err = st.SharedMatching(ctx, f.Match, ids); err != nil {
			return nil, 0, fmt.Errorf("team context: %w", err)
		}
	}
	out := []TeamInsight{}
	more := 0
	for _, in := range list {
		if in.Feedback == store.FeedbackNotUseful {
			continue
		}
		ti := TeamInsight{Insight: in, People: []string{}, Cited: []store.EntryHead{}}
		byPerson, byTopic := person == "", f.Match == ""
		for _, id := range in.EntryIDs {
			h, ok := heads[id]
			if !ok {
				continue // withdrawn since the query; OnlyShared makes this rare
			}
			ti.Cited = append(ti.Cited, h)
			if !slices.Contains(ti.People, h.Author) {
				ti.People = append(ti.People, h.Author)
			}
			byPerson = byPerson || h.Author == person
			byTopic = byTopic || matching[id]
		}
		if !byPerson || !byTopic || len(ti.Cited) != len(in.EntryIDs) {
			continue
		}
		if len(out) == limit {
			more++
			continue
		}
		slices.Sort(ti.People)
		out = append(out, ti)
	}
	return out, more, nil
}
