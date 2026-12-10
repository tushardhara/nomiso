package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/llm"
	dataset "github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// Exports for the end-to-end eval (eval_seed_test.go, package jobs_test,
// which imports internal/eval, which imports this package).

// Update is the -update flag, which rewrites recordings and golden files.
var Update = update

// EvalOracle answers the eval's refresh, review, digest and brief calls
// from the answer key and records each answer under dir, as the seeded
// harnesses of each job do: refresh by refreshOracle and review by
// reviewOracle (unchanged), the digest and the brief by digestOracle below.
// Each answer is then replayed through llm.Fake, so the schema check and
// the usage row are a recording's. It never answers job place: the eval
// replays TestPlaceSeededDataset's recordings for that, with their four
// misses. None of this is a model; it is what a careful model would say.
func EvalOracle(t *testing.T, dir string, usage llm.UsageRecorder, ds dataset.Dataset, ids map[string]int64) llm.LLM {
	return &evalOracle{
		t:       t,
		dir:     dir,
		usage:   usage,
		refresh: &scriptedRefresh{t: t, dir: dir, usage: usage, answer: refreshOracle(t, ds, ids)},
		review:  &scriptedReview{t: t, dir: dir, usage: usage, answer: reviewOracle(t, ds)},
	}
}

type evalOracle struct {
	t       *testing.T
	dir     string
	usage   llm.UsageRecorder
	refresh *scriptedRefresh
	review  *scriptedReview
}

func (o *evalOracle) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	switch req.JobKind {
	case llm.Refresh:
		return o.refresh.Complete(ctx, req)
	case llm.Review:
		return o.review.Complete(ctx, req)
	case llm.Digest:
		// The digest writer calls from a goroutine of its own, so no
		// t.Fatal here: an error fails the written digest, the template
		// goes out, and the scorecard says so.
		var in writeInput
		if err := json.Unmarshal(req.Input, &in); err != nil {
			return nil, llm.Usage{}, fmt.Errorf("eval oracle: digest input: %w", err)
		}
		out, err := json.Marshal(digestOracle(req.System == BriefSystem, in))
		if err != nil {
			return nil, llm.Usage{}, err
		}
		u := llm.Usage{Model: "test-model-digest", InTokens: int64((len(req.System) + len(req.Input)) / 4), OutTokens: int64(len(out) / 4)}
		if _, err := llm.SaveRecording(o.dir, req.JobKind, req.Input, u, out); err != nil {
			return nil, llm.Usage{}, err
		}
		return (&llm.Fake{Dir: o.dir, Usage: o.usage}).Complete(ctx, req)
	}
	return nil, llm.Usage{}, fmt.Errorf("eval oracle: no answer for job %s: job place replays TestPlaceSeededDataset's recordings", req.JobKind)
}

// digestOracle writes a digest or a brief from its input alone, as the
// prompts ask (DigestSystem, BriefSystem): every point one sentence citing
// the entries it rests on, a decision called a decision only when a person
// confirmed it, an AI suggestion never a decision, links and insights
// worded as proposals ("may").
func digestOracle(brief bool, in writeInput) any {
	type point = map[string]any
	byID := map[int64]writeEntry{}
	for _, e := range append(append([]writeEntry{}, in.Entries...), in.EarlierEntries...) {
		byID[e.ID] = e
	}
	title := func(id int64) string { return strings.TrimSuffix(oneLine(byID[id].Title, 0), ".") }
	label := func(e writeEntry) string {
		switch {
		case e.Kind == "decision" && e.Evidence == "ai_suggestion":
			return "an AI suggestion that nobody has decided"
		case e.Kind == "decision" && e.Confirmed != nil && *e.Confirmed:
			return "a decision the team confirmed"
		case e.Kind == "decision":
			return "a proposed decision"
		case e.Kind == "question":
			return "an open question"
		case e.Kind == "hypothesis":
			return "an untested idea"
		case e.Evidence == "tested":
			return "a tested result"
		}
		return "an " + strings.ReplaceAll(e.Evidence, "_", " ")
	}
	cite := func(ids ...int64) []int64 {
		var out []int64
		for _, id := range ids {
			if _, ok := byID[id]; ok {
				out = append(out, id)
			}
		}
		return out
	}
	pt := func(text string, ids ...int64) point {
		return point{"text": cutRunes(text, 390), "citations": cite(ids...)}
	}
	// group keeps a section within 8 points: the rest go in one last
	// point that cites them all.
	group := func(ps []point, rest string) []point {
		if len(ps) <= 8 {
			return ps
		}
		var ids []int64
		for _, p := range ps[7:] {
			ids = append(ids, p["citations"].([]int64)...)
		}
		return append(ps[:7], pt(rest, ids...))
	}
	var sections []map[string]any
	add := func(heading string, ps []point) {
		var kept []point
		for _, p := range ps {
			if len(p["citations"].([]int64)) > 0 {
				kept = append(kept, p)
			}
		}
		if len(kept) > 0 && len(sections) < 8 {
			sections = append(sections, map[string]any{"heading": heading, "points": group(kept, "More entries in the same vein")})
		}
	}
	var authors []string
	mine := map[string][]int64{}
	for _, e := range in.Entries {
		if _, ok := mine[e.Author]; !ok {
			authors = append(authors, e.Author)
		}
		mine[e.Author] = append(mine[e.Author], e.ID)
	}
	sort.Strings(authors)
	progress := func() []point {
		var ps []point
		for _, a := range authors {
			var ts []string
			for _, id := range mine[a] {
				ts = append(ts, title(id))
			}
			ps = append(ps, pt(fmt.Sprintf("%s shared %d %s: %s", a, len(mine[a]), plural1(len(mine[a]), "entry", "entries"),
				strings.Join(ts, "; ")), mine[a]...))
		}
		return ps
	}
	verb := map[string]string{store.RelContradicts: "may contradict", store.RelDuplicates: "may duplicate",
		store.RelSupersedes: "may replace"}
	linkPoints := func(rels ...string) []point {
		var ps []point
		for _, l := range in.Links {
			for _, r := range rels {
				if l.Relation == r {
					ps = append(ps, pt(fmt.Sprintf("%s %s %s, a proposal nobody has confirmed", title(l.From), verb[r], title(l.To)), l.From, l.To))
				}
			}
		}
		return ps
	}
	insightPoints := func(kinds ...string) []point {
		var ps []point
		for _, ins := range in.Insights {
			for _, k := range kinds {
				if ins.Kind == k {
					ps = append(ps, pt(fmt.Sprintf("The nightly review noted a possible %s between %s", k, joinTitles(title, ins.Entries)), ins.Entries...))
				}
			}
		}
		return ps
	}

	if !brief {
		inThread := map[int64]bool{}
		for i, th := range in.Threads {
			var ps []point
			for _, id := range th.Entries {
				inThread[id] = true
				e := byID[id]
				ps = append(ps, pt(fmt.Sprintf("%s shared %s: %s", e.Author, label(e), title(id)), id))
			}
			if i < 5 {
				add(oneLine(cutRunes(th.Title, 80), 0), ps)
			}
		}
		var other []point
		for _, e := range in.Entries {
			if !inThread[e.ID] {
				other = append(other, pt(fmt.Sprintf("%s shared %s: %s", e.Author, label(e), title(e.ID)), e.ID))
			}
		}
		add("Other entries", other)
		add("Who contributed", progress())
		add("Overlaps and conflicts", append(linkPoints(store.RelContradicts, store.RelDuplicates, store.RelSupersedes),
			insightPoints(store.InsightOverlap, store.InsightConflict)...))
		return map[string]any{"sections": sections}
	}

	var findings, decisions []point
	for _, e := range in.Entries {
		switch {
		case (e.Kind == "finding" || e.Kind == "experiment") && (e.Evidence == "tested" || e.Evidence == "observation"):
			findings = append(findings, pt(fmt.Sprintf("%s reported %s: %s", e.Author, label(e), title(e.ID)), e.ID))
		case e.Kind == "decision" && (e.Confirmed == nil || !*e.Confirmed):
			decisions = append(decisions, pt(fmt.Sprintf("Needs a decision, %s: %s", label(e), title(e.ID)), e.ID))
		case e.Kind == "question" && (e.Resolved == nil || !*e.Resolved):
			decisions = append(decisions, pt(fmt.Sprintf("Unanswered, asked by %s: %s", e.Author, title(e.ID)), e.ID))
		}
	}
	var blocked []point
	for _, th := range in.Threads {
		if th.State == "blocked" {
			blocked = append(blocked, pt("The thread "+oneLine(th.Title, 0)+" is blocked", th.Entries...))
		}
	}
	conflicts := append(linkPoints(store.RelContradicts, store.RelDuplicates), insightPoints(store.InsightConflict, store.InsightOverlap)...)
	add("Progress by person", progress())
	add("Important findings", findings)
	add("Assumptions that changed", linkPoints(store.RelSupersedes))
	add("Contradictions and duplicate work", conflicts)
	add("Blocked threads", blocked)
	add("Decisions needed", decisions)
	var agenda []point
	for _, p := range append(append([]point{}, conflicts...), decisions...) {
		agenda = append(agenda, pt("Discuss: "+p["text"].(string), p["citations"].([]int64)...))
	}
	add("Proposed agenda", agenda)
	return map[string]any{"sections": sections}
}

func joinTitles(title func(int64) string, ids []int64) string {
	ts := make([]string, len(ids))
	for i, id := range ids {
		ts[i] = title(id)
	}
	return strings.Join(ts, " and ")
}

func plural1(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
