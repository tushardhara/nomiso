package web

import (
	"errors"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/store"
)

// teamPageLimits caps the team page's lists. It shows more than
// get_team_context returns (mcpserver), and nothing it does not.
var teamPageLimits = jobs.TeamLimits{EntriesPerPerson: 15, ThreadsPerPerson: 10, Threads: 20, Understanding: 1500,
	Insights: 20, Conflicts: 20, Decisions: 30, Questions: 30}

type teamEntryRow struct {
	ID, ThreadID                                     int64
	Title, Author, Kind, Evidence, When, ConfirmedBy string
	Proposed                                         bool // an unconfirmed decision
	SupersededBy                                     int64
}

type teamTouchRow struct {
	ID           int64
	Title, State string
	Entries      int
}

type teamPersonRow struct {
	Name, CaptureStatus string
	Shared, More        int
	Entries             []teamEntryRow
	Threads             []teamTouchRow
	MoreThreads         int
}

type teamThreadRow struct {
	ID                 int64
	Title, State, When string
	Stale, Cut         bool
	New                int
	Understanding      []insightSegment
}

type teamConflictRow struct {
	ID, From, To, FromThread, ToThread                 int64
	FromTitle, ToTitle, FromAuthor, ToAuthor, Relation string
	Origin, Note                                       string
}

type teamPage struct {
	base
	Msg, Problem  string
	Days          int
	DaysCapped    bool
	Since         string
	Only          string // the person the page is narrowed to; base.Person is the reader
	Topic         string
	Names         []string // enabled people, for the filter
	People        []teamPersonRow
	Changed       []teamThreadRow // threads with entries shared in the window
	Learned       []teamThreadRow // listed threads with an understanding
	Blocked       []teamThreadRow
	MoreThreads   int
	Insights      []insightRow
	MoreInsights  int
	Conflicts     []teamConflictRow
	MoreConflicts int
	Proposed      []teamEntryRow
	Confirmed     []teamEntryRow
	MoreDecisions int
	Questions     []teamEntryRow
	MoreQuestions int
}

// decisionMessages are the notes after Confirm on a decision.
var decisionMessages = map[string]string{
	"decision-confirmed": "Decision #%d is confirmed: everywhere it shows, it is now a decision, not a proposal.",
	"decision-already":   "Decision #%d was already confirmed, so nothing changed.",
}

// teamMessages are every note the team page shows after a form on it:
// insight feedback, link and decision confirmations, picked by name, with
// an id; nothing else from the URL reaches the page.
var teamMessages = func() map[string]string {
	m := maps.Clone(insightMessages)
	maps.Copy(m, threadMessages)
	maps.Copy(m, decisionMessages)
	return m
}()

// team is the team page (PRD 13): the five questions in order, from the same
// jobs.TeamContext as get_team_context, so it holds shared work only and is
// the same for every reader: never a draft (the reader's own included), a
// withdrawn entry, or a search. The query may set days, person and topic.
//
// Question 2 is answered for the window, not since people.last_seen: that
// moves whenever any credential is issued, a connector's token refresh
// included, so it does not say when the reader last looked.
func (h *Handler) team(w http.ResponseWriter, r request) {
	ctx := r.Context()
	query := r.URL.Query()
	p := teamPage{base: r.base("Team")}
	if f, ok := teamMessages[query.Get("done")]; ok {
		if n, err := strconv.ParseInt(query.Get("n"), 10, 64); err == nil && n > 0 {
			p.Msg = fmt.Sprintf(f, n)
		}
	}
	people, err := h.cfg.Store.People(ctx)
	if err != nil {
		h.fail(w, "load the team page", err)
		return
	}
	q := jobs.TeamQuery{Limits: teamPageLimits, Topic: strings.TrimSpace(query.Get("topic"))}
	q.Days, _ = strconv.Atoi(query.Get("days"))
	name := strings.ToLower(strings.TrimSpace(query.Get("person")))
	var problems []string
	for _, pr := range people {
		if pr.Disabled {
			continue
		}
		p.Names = append(p.Names, pr.Name)
		if pr.Name == name {
			q.Person = pr
		}
	}
	if name != "" && q.Person.ID == 0 {
		problems = append(problems, "Nobody on the team has that name, so everyone is shown.")
	}
	tm, err := jobs.TeamContext(ctx, h.cfg.Store, q, h.cfg.Now(), h.cfg.Zone)
	if errors.Is(err, jobs.ErrTopicWords) {
		problems = append(problems, "The topic needs a word of two or more letters or digits, so every topic is shown.")
		q.Topic = ""
		tm, err = jobs.TeamContext(ctx, h.cfg.Store, q, h.cfg.Now(), h.cfg.Zone)
	}
	if err != nil {
		h.fail(w, "load the team page", err)
		return
	}
	p.Problem = strings.Join(problems, " ")
	p.Days, p.DaysCapped, p.Since, p.Only, p.Topic = tm.Days, tm.DaysCapped, tm.Since.In(h.cfg.Zone).Format("2 Jan 2006 15:04"), tm.Person, tm.Topic

	entry := func(e store.TeamEntry) teamEntryRow {
		return teamEntryRow{ID: e.ID, ThreadID: e.ThreadID, Title: e.Title, Author: e.Author, Kind: e.Kind, Evidence: e.Evidence,
			When: h.when(e.SharedAt), ConfirmedBy: e.ConfirmedBy, Proposed: e.Kind == "decision" && !e.Confirmed, SupersededBy: e.SupersededBy}
	}
	for _, tp := range tm.People {
		row := teamPersonRow{Name: tp.Name, CaptureStatus: tp.CaptureStatus, Shared: tp.Shared, More: tp.Shared - len(tp.Entries),
			MoreThreads: tp.MoreThreads}
		for _, e := range tp.Entries {
			row.Entries = append(row.Entries, entry(e))
		}
		for _, th := range tp.Threads {
			row.Threads = append(row.Threads, teamTouchRow{ID: th.ID, Title: th.Title, State: th.State, Entries: th.Entries})
		}
		p.People = append(p.People, row)
	}
	for _, th := range tm.Threads {
		// The understanding cites shared entries of this thread only
		// (jobs.TeamContext), so each citation links into its page.
		heads := map[int64]store.EntryHead{}
		for _, id := range store.CitedIDs(th.Understanding) {
			heads[id] = store.EntryHead{ID: id, ThreadID: th.ID}
		}
		row := teamThreadRow{ID: th.ID, Title: th.Title, State: th.State, When: h.when(th.LastActivity), Stale: th.Stale,
			Cut: th.UnderstandingCut, New: th.NewEntries}
		if th.Understanding != "" {
			row.Understanding = segments(th.Understanding, heads)
			p.Learned = append(p.Learned, row)
		}
		if th.NewEntries > 0 {
			p.Changed = append(p.Changed, row)
		}
		if th.State == store.ThreadBlocked {
			p.Blocked = append(p.Blocked, row)
		}
	}
	p.MoreThreads = tm.MoreThreads
	for _, in := range tm.Insights {
		heads := map[int64]store.EntryHead{}
		for _, c := range in.Cited {
			heads[c.ID] = c
		}
		p.Insights = append(p.Insights, h.insightRow(in.Insight, heads))
	}
	p.MoreInsights = tm.MoreInsights
	for _, l := range tm.Conflicts {
		p.Conflicts = append(p.Conflicts, teamConflictRow{ID: l.ID, From: l.From, To: l.To, FromThread: l.FromThread, ToThread: l.ToThread,
			FromTitle: l.FromTitle, ToTitle: l.ToTitle, FromAuthor: l.FromAuthor, ToAuthor: l.ToAuthor,
			Relation: relationText(l.Relation, true), Origin: l.Origin, Note: l.Note})
	}
	p.MoreConflicts = tm.MoreConflicts
	for _, d := range tm.Decisions {
		if d.Confirmed {
			p.Confirmed = append(p.Confirmed, entry(d))
		} else {
			p.Proposed = append(p.Proposed, entry(d))
		}
	}
	p.MoreDecisions = tm.MoreDecisions
	for _, qe := range tm.Questions {
		p.Questions = append(p.Questions, entry(qe))
	}
	p.MoreQuestions = tm.MoreQuestions
	render(w, http.StatusOK, "team", p)
}

// confirmDecision confirms a proposed decision from the team page (PRD 6:
// confirmed_by is set only by a human action, "in the web page or CLI").
// Any team member may (store.ConfirmDecision); an id that is not a shared
// decision answers like one that does not exist. The store audits it with
// via = 'web'.
func (h *Handler) confirmDecision(w http.ResponseWriter, r request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r.Request)
		return
	}
	changed, err := h.cfg.Store.ConfirmDecision(r.Context(), store.Actor{PersonID: r.person.ID, Via: "web"}, id)
	if errors.Is(err, store.ErrNotFound) {
		h.messageFor(w, r, http.StatusNotFound, "Not found", fmt.Sprintf("Entry #%d is not a shared decision. Nothing changed.", id))
		return
	}
	if err != nil {
		h.fail(w, "confirm the decision", err)
		return
	}
	done := "decision-confirmed"
	if !changed {
		done = "decision-already"
	}
	http.Redirect(w, r.Request, fmt.Sprintf("/team?done=%s&n=%d", done, id), http.StatusSeeOther)
}

var _ = template.Must(pages.New("team").Parse(`{{define "segments"}}{{range .}}{{.Text}}{{if .Refs}}[{{range $i, $r := .Refs}}{{if $i}}, {{end}}{{if $r.Thread}}<a href="/threads/{{$r.Thread}}#e{{$r.ID}}">#{{$r.ID}}</a>{{else}}#{{$r.ID}}{{end}}{{end}}]{{end}}{{end}}{{end}}
{{define "teamentry"}}{{if .ThreadID}}<a href="/threads/{{.ThreadID}}#e{{.ID}}">#{{.ID}}</a>{{else}}#{{.ID}}{{end}} {{.Title}}{{end}}
{{template "head" .}}
<h1>Team</h1>
{{if .Msg}}<p class="ok">{{.Msg}}</p>{{end}}
{{if .Problem}}<p class="err">{{.Problem}}</p>{{end}}
<form method="get" action="/team" class="filters">
<label for="days">Days back</label><input type="text" id="days" name="days" value="{{.Days}}" inputmode="numeric">
<label for="person">Person</label><select id="person" name="person"><option value="">everyone</option>{{range .Names}}<option{{if eq . $.Only}} selected{{end}}>{{.}}</option>{{end}}</select>
<label for="topic">Topic (words)</label><input type="text" id="topic" name="topic" value="{{.Topic}}">
<button>Show</button></form>
<p class="note">The last {{.Days}} days, since {{.Since}}{{if .DaysCapped}} (at most 60){{end}}{{if .Only}}, {{.Only}}'s work only{{end}}{{if .Topic}}, matching “{{.Topic}}”{{end}}. Shared work only: drafts, withdrawn entries and searches never appear here, and everyone sees the same page. Assistants get the same picture from get_team_context.</p>

<h2>1. What is everyone working on?</h2>
{{range .People}}<div class="item"><h3>{{.Name}}</h3>
<p class="meta">Captures: {{.CaptureStatus}}</p>
{{if .Shared}}<p>Shared {{.Shared}} {{if eq .Shared 1}}entry{{else}}entries{{end}} in these {{$.Days}} days{{if .Threads}}, in {{range $i, $t := .Threads}}{{if $i}}, {{end}}<a href="/threads/{{$t.ID}}">{{$t.Title}}</a> ({{$t.Entries}}){{end}}{{if .MoreThreads}} and {{.MoreThreads}} more threads{{end}}{{end}}:</p>
<ul>{{range .Entries}}<li>{{template "teamentry" .}} <span class="meta">{{template "kindtags" .}}{{.When}}{{if .SupersededBy}} · superseded by #{{.SupersededBy}}{{end}}</span></li>{{end}}</ul>
{{if .More}}<p class="note">And {{.More}} more; <a href="/threads">the threads</a> list everything.</p>{{end}}
{{else}}<p class="note">Nothing shared in these {{$.Days}} days{{if $.Topic}} that matches the topic{{end}}.</p>{{end}}
</div>{{end}}

<h2>2. What changed in these {{.Days}} days?</h2>
<p class="note">Open threads (active or blocked) with entries shared in the period, most recently active first.</p>
{{if .Changed}}<div class="scroll"><table class="wide"><tr><th>Thread</th><th>State</th><th>New entries</th><th>Last activity</th></tr>
{{range .Changed}}<tr><td><a href="/threads/{{.ID}}">{{.Title}}</a></td><td>{{.State}}{{if .Stale}} <span class="tag">needs refresh</span>{{end}}</td><td>{{.New}}</td><td>{{.When}}</td></tr>
{{end}}</table></div>{{if .MoreThreads}}<p class="note">And {{.MoreThreads}} more threads: see <a href="/threads">all threads</a>.</p>{{end}}
{{else}}<p class="empty sm">No thread had an entry shared in this period.</p>{{end}}

<h2>3. What did we learn?</h2>
{{range .Learned}}<div class="item"><h3><a href="/threads/{{.ID}}">{{.Title}}</a></h3>
<pre>{{template "segments" .Understanding}}</pre>
{{if .Cut}}<p class="note">The start only: <a href="/threads/{{.ID}}">the thread</a> has the rest.</p>{{end}}
{{if .Stale}}<p class="note">Entries changed since this was written. It is refreshed nightly.</p>{{end}}
</div>{{else}}<p class="empty sm">No thread above has a summarised understanding yet.</p>{{end}}

<h2>4. Where are we blocked, duplicating or disagreeing?</h2>
<h3>Blocked threads</h3>
{{if .Blocked}}<ul>{{range .Blocked}}<li><a href="/threads/{{.ID}}">{{.Title}}</a> <span class="meta">last activity {{.When}}</span></li>{{end}}</ul>
{{else}}<p class="empty sm">No thread is marked blocked.</p>{{end}}
<h3>Insights</h3>
{{range .Insights}}<div class="item" id="i{{.ID}}">
<div class="meta"><span class="tag proposal">AI proposal, not confirmed</span><strong>{{.Label}}</strong> · insight #{{.ID}} · {{.When}}{{if .People}} · {{.People}}{{end}}{{if .Feedback}} · <span class="tag">marked {{.Feedback}}</span>{{end}}</div>
<p>{{template "segments" .Segments}}</p>
<form class="inline" method="post" action="/insights/{{.ID}}/useful"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="back" value="team"><button>Useful</button></form>
<form class="inline" method="post" action="/insights/{{.ID}}/not-useful"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="back" value="team"><button>Not useful</button></form>
<form class="inline" method="post" action="/insights/{{.ID}}/dismiss"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="back" value="team"><button>Dismiss</button></form>
</div>{{else}}<p class="empty sm">No open insights.</p>{{end}}
{{if .MoreInsights}}<p class="note">And {{.MoreInsights}} more on <a href="/insights">the insights page</a>.</p>{{end}}
<h3>Possible contradictions and duplicates</h3>
{{range .Conflicts}}<div class="item proposal">
<div class="meta"><span class="tag proposal">{{if eq .Origin "ai"}}AI proposal{{else}}proposal{{end}}, not confirmed</span> link #{{.ID}}</div>
<p>{{if .FromThread}}<a href="/threads/{{.FromThread}}#e{{.From}}">#{{.From}}</a>{{else}}#{{.From}}{{end}} {{.FromTitle}} ({{.FromAuthor}}) <strong>{{.Relation}}</strong> {{if .ToThread}}<a href="/threads/{{.ToThread}}#e{{.To}}">#{{.To}}</a>{{else}}#{{.To}}{{end}} {{.ToTitle}} ({{.ToAuthor}})</p>
{{if .Note}}<p class="note">{{.Note}}</p>{{end}}
<form class="inline" method="post" action="/links/{{.ID}}/confirm"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="back" value="team"><button class="primary">Confirm</button></form>
<form class="inline" method="post" action="/links/{{.ID}}/dismiss"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="back" value="team"><button>Dismiss</button></form>
</div>{{else}}<p class="empty sm">None proposed.</p>{{end}}
{{if .MoreConflicts}}<p class="note">And {{.MoreConflicts}} more, on their threads' pages.</p>{{end}}

<h2>5. What decisions are needed?</h2>
<h3>Proposed decisions</h3>
<p class="note">A proposed decision is not decided until a {{.Org.Member}} confirms it.</p>
{{range .Proposed}}<div class="item"><h3>{{template "teamentry" .}}</h3>
<div class="meta">{{template "kindtags" .}}{{.Author}} · {{.When}}</div>
<form class="inline" method="post" action="/entries/{{.ID}}/confirm"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button class="primary">Confirm decision #{{.ID}}</button></form>
</div>{{else}}<p class="empty sm">No proposed decision is waiting.</p>{{end}}
{{if .Confirmed}}<h3>Confirmed in these {{.Days}} days</h3>
<ul>{{range .Confirmed}}<li>{{template "teamentry" .}} <span class="meta"><span class="tag">confirmed{{if .ConfirmedBy}} by {{.ConfirmedBy}}{{end}}</span>{{.Author}} · {{.When}}</span></li>{{end}}</ul>{{end}}
{{if .MoreDecisions}}<p class="note">And {{.MoreDecisions}} more decisions.</p>{{end}}
<h3>Open questions</h3>
{{if .Questions}}<ul>{{range .Questions}}<li>{{template "teamentry" .}} <span class="meta">{{.Author}} · {{.When}}</span></li>{{end}}</ul>
{{if .MoreQuestions}}<p class="note">And {{.MoreQuestions}} more.</p>{{end}}
{{else}}<p class="empty sm">No open questions.</p>{{end}}
{{template "foot"}}`))
