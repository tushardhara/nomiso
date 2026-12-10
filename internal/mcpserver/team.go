package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/store"
)

// teamLimits caps each list of one get_team_context result; maxTeamBytes
// caps the whole. The SDK sends the result twice, as structured content and
// as its JSON text (go-sdk v1.9.1 mcp/server.go: a typed tool's output is
// set as StructuredContent and, as the spec suggests, as a TextContent), so 20,000 bytes is about 40,000 on the wire: roughly
// 10,000 tokens, less than one get_thread of a long thread. The team page
// shows more.
var teamLimits = jobs.TeamLimits{EntriesPerPerson: 8, ThreadsPerPerson: 6, Threads: 8, Understanding: 600,
	Insights: 5, Conflicts: 5, Decisions: 10, Questions: 10}

const (
	maxTeamBytes = 20_000
	// teamNoteReserve is kept free for the sentence saying lists were cut.
	teamNoteReserve = 300
)

// TeamInput is the get_team_context argument object (PRD section 8).
type TeamInput struct {
	Person string `json:"person,omitempty" jsonschema:"optional: a teammate's name, for their work only"`
	// Author is read as person, as search_brain reads it: ignoring it would
	// answer with the whole team.
	Author string `json:"author,omitempty"`
	Days   int    `json:"days,omitempty" jsonschema:"optional: how many days back, default 14, at most 60"`
	Topic  string `json:"topic,omitempty" jsonschema:"optional: words; only work that matches them"`
}

// TeamOutput is the get_team_context result.
type TeamOutput struct {
	Days   int    `json:"days"`
	Since  string `json:"since"` // RFC 3339, the team's zone
	Until  string `json:"until"`
	Person string `json:"person,omitempty"`
	Topic  string `json:"topic,omitempty"`
	// People are the teammates, by name, or the one asked for.
	People []TeamPersonOut `json:"people"`
	// Threads are the open research threads with work shared in the period,
	// and every blocked one, most recently active first.
	Threads        []TeamThreadOut `json:"threads"`
	OmittedThreads int             `json:"omitted_threads,omitempty"`
	// OpenInsights are the nightly review's observations nobody dismissed or
	// marked not useful: AI proposals, newest first.
	OpenInsights    []TeamInsightOut `json:"open_insights"`
	OmittedInsights int              `json:"omitted_insights,omitempty"`
	// PossibleConflicts are proposed contradictions and duplicates between
	// entries, which nobody has confirmed: newest first.
	PossibleConflicts []TeamConflictOut `json:"possible_conflicts"`
	OmittedConflicts  int               `json:"omitted_conflicts,omitempty"`
	// Decisions are the proposed decisions, however old, then those
	// confirmed or shared in the period.
	Decisions        []TeamDecisionOut `json:"decisions"`
	OmittedDecisions int               `json:"omitted_decisions,omitempty"`
	// OpenQuestions are the questions nobody marked resolved, newest first.
	OpenQuestions    []TeamEntryOut `json:"open_questions"`
	OmittedQuestions int            `json:"omitted_questions,omitempty"`
	Note             string         `json:"note"`
}

// TeamPersonOut is one teammate's part.
type TeamPersonOut struct {
	Name string `json:"name"`
	// CaptureStatus says when their captures last reached Nōmiso. "no
	// captures received since <date>" means nothing arrived since then, not
	// that the person did nothing.
	CaptureStatus       string           `json:"capture_status"`
	LastCapture         string           `json:"last_capture,omitempty"`
	LastCaptureBySource []SourceTimeOut  `json:"last_capture_by_source"`
	SharedInPeriod      int              `json:"shared_in_period"`
	RecentEntries       []TeamEntryOut   `json:"recent_entries"` // newest first
	OmittedEntries      int              `json:"omitted_entries,omitempty"`
	ThreadsTouched      []ThreadTouchOut `json:"threads_touched"` // most recently touched first
	OmittedThreads      int              `json:"omitted_threads,omitempty"`
}

// SourceTimeOut is when captures from one source last arrived.
type SourceTimeOut struct {
	Source string `json:"source"`
	Last   string `json:"last"`
}

// ThreadTouchOut is a thread a person shared entries in during the period.
type ThreadTouchOut struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Entries int    `json:"entries_in_period"`
}

// TeamEntryOut is one shared entry, by title.
type TeamEntryOut struct {
	ID               int64  `json:"id"`
	Author           string `json:"author,omitempty"` // left out inside a person's own list
	Date             string `json:"date"`
	Kind             string `json:"kind"`
	Evidence         string `json:"evidence"`
	Title            string `json:"title"`
	ThreadID         int64  `json:"thread_id,omitempty"`
	ProposedDecision bool   `json:"proposed_decision,omitempty"`
	SupersededBy     int64  `json:"superseded_by,omitempty"`
}

// TeamDecisionOut is one decision, its status spelled out.
type TeamDecisionOut struct {
	ID       int64  `json:"id"`
	Author   string `json:"author"`
	Date     string `json:"date"`
	Evidence string `json:"evidence"`
	Title    string `json:"title"`
	ThreadID int64  `json:"thread_id,omitempty"`
	// Status is "proposed" (nobody has confirmed it: not decided yet) or
	// "confirmed" (a founder confirmed it).
	Status      string `json:"status"`
	ConfirmedBy string `json:"confirmed_by,omitempty"`
}

// TeamThreadOut is one open research thread.
type TeamThreadOut struct {
	ID           int64  `json:"id"`
	Title        string `json:"title"`
	State        string `json:"state"` // active or blocked
	LastActivity string `json:"last_activity"`
	NeedsRefresh bool   `json:"needs_refresh,omitempty"`
	NewEntries   int    `json:"new_entries_in_period"`
	// Understanding is the start of the thread's current understanding,
	// whole lines, each claim citing entries like [#412]; "" until Nōmiso
	// first summarises the thread.
	Understanding          string `json:"understanding"`
	UnderstandingTruncated bool   `json:"understanding_truncated,omitempty"`
}

// TeamInsightOut is one open insight: an AI proposal.
type TeamInsightOut struct {
	ID        int64    `json:"id"`
	Kind      string   `json:"kind"` // overlap, conflict, gap or discuss
	Body      string   `json:"body"` // each sentence ends with the entries it rests on, like [#30, #40]
	EntryIDs  []int64  `json:"entry_ids"`
	ThreadIDs []int64  `json:"thread_ids"`
	People    []string `json:"people"`
	Date      string   `json:"date"`
	Feedback  string   `json:"feedback,omitempty"` // useful, if someone said so
}

// TeamConflictOut is a proposed contradiction or duplicate between two
// entries.
type TeamConflictOut struct {
	LinkID     int64  `json:"link_id"`
	From       int64  `json:"from_entry"`
	FromTitle  string `json:"from_title"`
	FromAuthor string `json:"from_author"`
	Relation   string `json:"relation"` // contradicts or duplicates
	To         int64  `json:"to_entry"`
	ToTitle    string `json:"to_title"`
	ToAuthor   string `json:"to_author"`
	Origin     string `json:"origin"` // ai or human
	Note       string `json:"note,omitempty"`
}

func teamSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[TeamInput](nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: get_team_context schema: %w", err)
	}
	loosen(s)
	delete(s.Properties, "author")
	return s, nil
}

// team is get_team_context (PRD 8), read scope: the team picture an
// assistant needs before starting work, from jobs.TeamContext. It shows
// shared work only, the same for every caller: never a draft, the caller's
// own included (the result is about the team, and an assistant may repeat it
// anywhere), a withdrawn entry, or anything that says who searched or
// signed in. It writes nothing, not even the private audit row search_brain
// writes, and the topic's words are never logged.
func (t *tools) team(ctx context.Context, req *mcp.CallToolRequest, in TeamInput) (*mcp.CallToolResult, TeamOutput, error) {
	g, err := grantOf(req)
	if err != nil {
		return nil, TeamOutput{}, err
	}
	if !g.Has("read") {
		return t.scopeError("read"), TeamOutput{}, nil
	}
	q := jobs.TeamQuery{Days: in.Days, Topic: in.Topic, Limits: teamLimits}
	name := strings.TrimSpace(in.Person)
	if name == "" {
		name = strings.TrimSpace(in.Author)
	}
	if name != "" {
		p, err := t.store.PersonByName(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			return nil, TeamOutput{}, t.unknownPerson(ctx, name)
		}
		if err != nil {
			return nil, TeamOutput{}, t.failed("read the team's work", err)
		}
		if p.Disabled {
			return nil, TeamOutput{}, fmt.Errorf("%s is no longer on the team; search_brain with person %q still finds what they shared", p.Name, p.Name)
		}
		q.Person = p
	}
	tm, err := jobs.TeamContext(ctx, t.store, q, t.now(), t.zone)
	if errors.Is(err, jobs.ErrTopicWords) {
		return nil, TeamOutput{}, errors.New("topic has no word of two or more letters or digits; give a word, or leave topic out for everything")
	}
	if err != nil {
		return nil, TeamOutput{}, t.failed("read the team's work", err)
	}
	return nil, t.teamOutput(tm), nil
}

// teamOutput turns the team context into the result, within maxTeamBytes.
func (t *tools) teamOutput(tm jobs.Team) TeamOutput {
	out := TeamOutput{Days: tm.Days, Since: t.rfc3339(tm.Since), Until: t.rfc3339(tm.Until), Person: tm.Person, Topic: tm.Topic,
		People: []TeamPersonOut{}, Threads: []TeamThreadOut{}, OpenInsights: []TeamInsightOut{},
		PossibleConflicts: []TeamConflictOut{}, Decisions: []TeamDecisionOut{}, OpenQuestions: []TeamEntryOut{},
		OmittedThreads: tm.MoreThreads, OmittedInsights: tm.MoreInsights, OmittedConflicts: tm.MoreConflicts,
		OmittedDecisions: tm.MoreDecisions, OmittedQuestions: tm.MoreQuestions}
	entry := func(e store.TeamEntry, author bool) TeamEntryOut {
		o := TeamEntryOut{ID: e.ID, Date: e.SharedAt, Kind: e.Kind, Evidence: e.Evidence, Title: e.Title, ThreadID: e.ThreadID,
			ProposedDecision: e.Kind == "decision" && !e.Confirmed, SupersededBy: e.SupersededBy}
		if author {
			o.Author = e.Author
		}
		return o
	}
	shared := 0
	for _, p := range tm.People {
		po := TeamPersonOut{Name: p.Name, CaptureStatus: p.CaptureStatus, LastCaptureBySource: []SourceTimeOut{},
			SharedInPeriod: p.Shared, RecentEntries: []TeamEntryOut{}, OmittedEntries: p.Shared - len(p.Entries),
			ThreadsTouched: []ThreadTouchOut{}, OmittedThreads: p.MoreThreads}
		if !p.LastCapture.IsZero() {
			po.LastCapture = p.LastCapture.UTC().Format(store.TimeLayout)
		}
		for _, s := range p.Captures {
			po.LastCaptureBySource = append(po.LastCaptureBySource, SourceTimeOut{Source: s.Source, Last: s.Last})
		}
		for _, e := range p.Entries {
			po.RecentEntries = append(po.RecentEntries, entry(e, false))
		}
		for _, th := range p.Threads {
			po.ThreadsTouched = append(po.ThreadsTouched, ThreadTouchOut{ID: th.ID, Title: th.Title, State: th.State, Entries: th.Entries})
		}
		shared += p.Shared
		out.People = append(out.People, po)
	}
	for _, th := range tm.Threads {
		out.Threads = append(out.Threads, TeamThreadOut{ID: th.ID, Title: th.Title, State: th.State, LastActivity: th.LastActivity,
			NeedsRefresh: th.Stale, NewEntries: th.NewEntries, Understanding: th.Understanding,
			UnderstandingTruncated: th.UnderstandingCut})
	}
	for _, in := range tm.Insights {
		out.OpenInsights = append(out.OpenInsights, TeamInsightOut{ID: in.ID, Kind: in.Kind, Body: in.Body, EntryIDs: in.EntryIDs,
			ThreadIDs: in.ThreadIDs, People: in.People, Date: in.Created, Feedback: in.Feedback})
	}
	for _, l := range tm.Conflicts {
		out.PossibleConflicts = append(out.PossibleConflicts, TeamConflictOut{LinkID: l.ID, From: l.From, FromTitle: l.FromTitle,
			FromAuthor: l.FromAuthor, Relation: l.Relation, To: l.To, ToTitle: l.ToTitle, ToAuthor: l.ToAuthor, Origin: l.Origin, Note: l.Note})
	}
	for _, d := range tm.Decisions {
		do := TeamDecisionOut{ID: d.ID, Author: d.Author, Date: d.SharedAt, Evidence: d.Evidence, Title: d.Title, ThreadID: d.ThreadID,
			Status: "proposed"}
		if d.Confirmed {
			do.Status, do.ConfirmedBy = "confirmed", d.ConfirmedBy
		}
		out.Decisions = append(out.Decisions, do)
	}
	for _, q := range tm.Questions {
		out.OpenQuestions = append(out.OpenQuestions, entry(q, true))
	}

	notes := []string{"Shared work only, the same for every teammate: never drafts (not even the user's own), withdrawn entries or searches.",
		`capture_status says when each person's captures last reached Nōmiso; "no captures received since <date>" means nothing arrived, not that they did nothing.`,
		`Insights and possible_conflicts are AI proposals nobody has confirmed: word them as possible. A decision with status "proposed" is not decided yet.`,
		"Ids are entry ids, which understandings and insights cite as [#412]; search_brain and get_thread show entries and threads in full."}
	if tm.DaysCapped {
		notes = append(notes, fmt.Sprintf("days is at most %d, so this covers %d days.", jobs.TeamMaxDays, jobs.TeamMaxDays))
	}
	if shared == 0 {
		if tm.Topic != "" {
			notes = append(notes, fmt.Sprintf("Nobody here shared an entry matching the topic in the last %d days.", tm.Days))
		} else {
			notes = append(notes, fmt.Sprintf("Nobody here shared an entry in the last %d days.", tm.Days))
		}
	}
	out.Note = strings.Join(notes, " ")
	fitTeam(&out, maxTeamBytes-teamNoteReserve)
	if out.omitted() {
		out.Note += " Lists were cut to fit: each omitted_ count says how many more there are. search_brain finds them " +
			"(person, since, only: unconfirmed_decisions or open_questions), and get_thread reads a thread in full."
	}
	return out
}

func (o *TeamOutput) omitted() bool {
	if o.OmittedThreads+o.OmittedInsights+o.OmittedConflicts+o.OmittedDecisions+o.OmittedQuestions > 0 {
		return true
	}
	for _, p := range o.People {
		if p.OmittedEntries+p.OmittedThreads > 0 {
			return true
		}
	}
	return false
}

// fitTeam drops items from the end of the longest list until the result's
// JSON is at most limit bytes, counting each as omitted. The newest items,
// which come first in every list, stay longest.
func fitTeam(o *TeamOutput, limit int) {
	type list struct {
		n   func() int
		pop func()
	}
	lists := []list{
		{func() int { return len(o.OpenQuestions) }, func() { o.OpenQuestions = o.OpenQuestions[:len(o.OpenQuestions)-1]; o.OmittedQuestions++ }},
		{func() int { return len(o.Decisions) }, func() { o.Decisions = o.Decisions[:len(o.Decisions)-1]; o.OmittedDecisions++ }},
		{func() int { return len(o.PossibleConflicts) }, func() {
			o.PossibleConflicts = o.PossibleConflicts[:len(o.PossibleConflicts)-1]
			o.OmittedConflicts++
		}},
		{func() int { return len(o.OpenInsights) }, func() { o.OpenInsights = o.OpenInsights[:len(o.OpenInsights)-1]; o.OmittedInsights++ }},
		{func() int { return len(o.Threads) }, func() { o.Threads = o.Threads[:len(o.Threads)-1]; o.OmittedThreads++ }},
	}
	for i := range o.People {
		p := &o.People[i]
		lists = append(lists,
			list{func() int { return len(p.RecentEntries) }, func() { p.RecentEntries = p.RecentEntries[:len(p.RecentEntries)-1]; p.OmittedEntries++ }},
			list{func() int { return len(p.ThreadsTouched) }, func() { p.ThreadsTouched = p.ThreadsTouched[:len(p.ThreadsTouched)-1]; p.OmittedThreads++ }})
	}
	for {
		b, err := json.Marshal(o)
		if err != nil || len(b) <= limit {
			return
		}
		longest := -1
		for i, l := range lists {
			if l.n() > 0 && (longest < 0 || l.n() > lists[longest].n()) {
				longest = i
			}
		}
		if longest < 0 {
			return
		}
		lists[longest].pop()
	}
}
