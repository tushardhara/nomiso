package web

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tushardhara/nomiso/internal/store"
)

// insightPageLimit caps the open insights shown. Review adds at most 8 a
// night.
const insightPageLimit = 100

// insightLabels word each kind as inference (PRD 7.3: "may conflict with").
var insightLabels = map[string]string{
	store.InsightOverlap:  "May overlap",
	store.InsightConflict: "May conflict",
	store.InsightGap:      "Possible gap",
	store.InsightDiscuss:  "To discuss",
}

type insightRef struct{ ID, Thread int64 }

// insightSegment is a run of an insight's text and the citations after it.
type insightSegment struct {
	Text string
	Refs []insightRef
}

type citedRow struct {
	ID                            int64
	Title, Author, Kind, Evidence string
	ThreadTitle                   string
	ThreadID                      int64
	Proposed                      bool // an unconfirmed decision
}

type insightRow struct {
	ID                            int64
	Label, When, People, Feedback string
	Segments                      []insightSegment
	Cited                         []citedRow
}

// insightMessages are the notes the page shows after an action, picked by
// name, with the insight id; nothing else from the URL reaches the page.
var insightMessages = map[string]string{
	"useful":     "Insight #%d is marked useful.",
	"not-useful": "Insight #%d is marked not useful. The nightly review is shown it as an example of what not to raise.",
	"dismiss":    "Insight #%d is dismissed for everyone. Review will not raise it again.",
}

// citationRE is a composed body's citation, such as [#30, #40].
var citationRE = regexp.MustCompile(`\[(#\d+(?:, #\d+)*)\]`)

// insights is the open insights page (PRD 13, question 4: "where are we
// blocked, duplicating or disagreeing?"): every insight from job review
// that is not dismissed and cites only entries still shared, each labelled
// as an AI proposal with its citations linked to the entries, and Useful,
// Not useful and Dismiss. Everything shared is visible to the whole team
// (PRD 10.1), so every reader sees the same list.
func (h *Handler) insights(w http.ResponseWriter, r request) {
	list, err := h.cfg.Store.Insights(r.Context(), store.InsightQuery{OnlyShared: true, Limit: insightPageLimit})
	if err != nil {
		h.fail(w, "load the insights", err)
		return
	}
	var ids []int64
	for _, in := range list {
		ids = append(ids, in.EntryIDs...)
	}
	heads, err := h.cfg.Store.SharedEntryHeads(r.Context(), ids)
	if err != nil {
		h.fail(w, "load the insights", err)
		return
	}
	p := struct {
		base
		Msg      string
		Insights []insightRow
	}{base: r.base("Insights")}
	if f, ok := insightMessages[r.URL.Query().Get("done")]; ok {
		if n, err := strconv.ParseInt(r.URL.Query().Get("n"), 10, 64); err == nil && n > 0 {
			p.Msg = fmt.Sprintf(f, n)
		}
	}
	for _, in := range list {
		p.Insights = append(p.Insights, h.insightRow(in, heads))
	}
	render(w, http.StatusOK, "insights", p)
}

// insightRow is one insight as the insights and team pages show it, with
// heads holding the shared entries it cites.
func (h *Handler) insightRow(in store.Insight, heads map[int64]store.EntryHead) insightRow {
	row := insightRow{ID: in.ID, Label: insightLabels[in.Kind], When: h.when(in.Created),
		Feedback: strings.ReplaceAll(in.Feedback, "_", " "), Segments: segments(in.Body, heads)}
	if row.Label == "" {
		row.Label = in.Kind
	}
	people := map[string]bool{}
	for _, id := range in.EntryIDs {
		e := heads[id]
		people[e.Author] = true
		row.Cited = append(row.Cited, citedRow{ID: e.ID, Title: e.Title, Author: e.Author, Kind: e.Kind, Evidence: e.Evidence,
			ThreadTitle: e.ThreadTitle, ThreadID: e.ThreadID, Proposed: e.Kind == "decision" && !e.Confirmed})
	}
	var names []string
	for n := range people {
		names = append(names, n)
	}
	sort.Strings(names)
	row.People = strings.Join(names, ", ")
	return row
}

// segments splits a body at its citations, each cited entry linked to its
// place on its thread's page. The text stays text: the template escapes it.
func segments(body string, heads map[int64]store.EntryHead) []insightSegment {
	var out []insightSegment
	last := 0
	for _, m := range citationRE.FindAllStringSubmatchIndex(body, -1) {
		seg := insightSegment{Text: body[last:m[0]]}
		for _, f := range strings.Split(body[m[2]:m[3]], ", ") {
			id, _ := strconv.ParseInt(strings.TrimPrefix(f, "#"), 10, 64)
			seg.Refs = append(seg.Refs, insightRef{ID: id, Thread: heads[id].ThreadID})
		}
		out = append(out, seg)
		last = m[1]
	}
	return append(out, insightSegment{Text: body[last:]})
}

// insightAction records Useful or Not useful, or dismisses, from the
// insights page or the team page (the form's back field). Any team member may, for an insight the page can show: one
// citing an entry no longer shared answers like one that does not exist.
// Feedback is one value per insight, the latest wins (PRD 6); each change is
// audited with via = 'web'.
func (h *Handler) insightAction(action string) handlerFunc {
	return func(w http.ResponseWriter, r request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r.Request)
			return
		}
		found, err := h.cfg.Store.Insights(r.Context(), store.InsightQuery{ID: id, IncludeDismissed: true, OnlyShared: true, Limit: 1})
		if err != nil {
			h.fail(w, "change the insight", err)
			return
		}
		if len(found) == 0 {
			h.messageFor(w, r, http.StatusNotFound, "Not found", fmt.Sprintf("Insight #%d does not exist. Nothing changed.", id))
			return
		}
		by := store.Actor{PersonID: r.person.ID, Via: "web"}
		switch action {
		case "useful":
			err = h.cfg.Store.SetInsightFeedback(r.Context(), by, id, store.FeedbackUseful)
		case "not-useful":
			err = h.cfg.Store.SetInsightFeedback(r.Context(), by, id, store.FeedbackNotUseful)
		default:
			err = h.cfg.Store.DismissInsight(r.Context(), by, id)
		}
		if errors.Is(err, store.ErrNotFound) {
			h.messageFor(w, r, http.StatusNotFound, "Not found", fmt.Sprintf("Insight #%d does not exist. Nothing changed.", id))
			return
		}
		if err != nil {
			h.fail(w, "change the insight", err)
			return
		}
		http.Redirect(w, r.Request, fmt.Sprintf("%s?done=%s&n=%d", backTo(r, "/insights"), action, id), http.StatusSeeOther)
	}
}

var _ = template.Must(pages.New("insights").Parse(`{{template "head" .}}
<h1>Insights</h1>
{{if .Msg}}<p class="ok">{{.Msg}}</p>{{end}}
<p>Every night Nōmiso's review reads the last week's shared entries across everyone and points out work that may overlap, results that may conflict, gaps and things to discuss. Each is an AI proposal, not a finding: check the entries it cites. Useful and Not useful teach the next review; Dismiss hides an insight for everyone.</p>
{{range .Insights}}<div class="item" id="i{{.ID}}">
<div class="meta"><span class="tag proposal">AI proposal, not confirmed</span><strong>{{.Label}}</strong> · insight #{{.ID}} · {{.When}}{{if .People}} · {{.People}}{{end}}{{if .Feedback}} · <span class="tag">marked {{.Feedback}}</span>{{end}}</div>
<p>{{range .Segments}}{{.Text}}{{if .Refs}}[{{range $i, $r := .Refs}}{{if $i}}, {{end}}{{if $r.Thread}}<a href="/threads/{{$r.Thread}}#e{{$r.ID}}">#{{$r.ID}}</a>{{else}}#{{$r.ID}}{{end}}{{end}}]{{end}}{{end}}</p>
<details><summary>Cited entries</summary><ul>{{range .Cited}}<li>#{{.ID}} {{.Title}} <span class="meta">{{template "kindtags" .}}{{.Author}}{{if .ThreadID}} · <a href="/threads/{{.ThreadID}}">{{.ThreadTitle}}</a>{{end}}</span></li>{{end}}</ul></details>
<form class="inline" method="post" action="/insights/{{.ID}}/useful"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button>Useful</button></form>
<form class="inline" method="post" action="/insights/{{.ID}}/not-useful"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button>Not useful</button></form>
<form class="inline" method="post" action="/insights/{{.ID}}/dismiss"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button>Dismiss</button></form>
</div>{{else}}<p class="empty">No open insights. Review runs every night at 02:00 {{.Zone}}.</p>{{end}}
{{template "foot"}}`))
