package heldout

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// Never is a threshold no cosine reaches: that rule never fires.
const Never = 2

// TargetPrecision is the PRD 7 target among auto-placed entries.
const TargetPrecision = 0.90

// Thresholds are the cut-offs on cosine for one embedding model, tuned on
// the dev teams only (Calibrate) and frozen in thresholds.json before the
// held-out teams are scored. Cosine is a similarity, not a probability:
// these are cut-offs measured on dev data, nothing more.
type Thresholds struct {
	Model string `json:"model"`
	// AutoVector: place in the vector side's top thread when its best
	// cosine is at least this.
	AutoVector float32 `json:"auto_vector"`
	// AutoHybrid: place when FTS5 and the vector side agree on the top
	// thread and its cosine is at least this.
	AutoHybrid float32 `json:"auto_hybrid"`
	// NewVector, NewHybrid: call it a new topic when the top cosine (of
	// the vector side's, or of the hybrid top thread's) is below this.
	NewVector float32 `json:"new_vector"`
	NewHybrid float32 `json:"new_hybrid"`
	Frozen    string  `json:"frozen"` // when and on what
}

//go:embed thresholds.json
var thresholdsJSON []byte

// Frozen returns the thresholds frozen for model, if any.
func Frozen(model string) (Thresholds, bool, error) {
	var all []Thresholds
	dec := json.NewDecoder(bytes.NewReader(thresholdsJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&all); err != nil {
		return Thresholds{}, false, fmt.Errorf("heldout: thresholds.json: %w", err)
	}
	for _, t := range all {
		if t.Model == model {
			return t, true, nil
		}
	}
	return Thresholds{}, false, nil
}

// Calibrate tunes the thresholds on the placements given (the dev teams):
// each auto-place cut-off is the lowest that keeps precision among the
// auto-placed at or above TargetPrecision (most coverage), Never if none
// does; each new-topic cut-off maximises F1 for "new topic".
func Calibrate(model string, places []PlaceSignals) Thresholds {
	t := Thresholds{Model: model}
	t.AutoVector = autoCut(places, func(p PlaceSignals) (int64, float32, bool) {
		if len(p.Vector) == 0 {
			return 0, 0, false
		}
		return p.Vector[0], p.Top1Score(), true
	})
	t.AutoHybrid = autoCut(places, func(p PlaceSignals) (int64, float32, bool) {
		return p.FTS0(), p.Top1Score(), p.Agree()
	})
	t.NewVector = newCut(places, PlaceSignals.Top1Score)
	t.NewHybrid = newCut(places, PlaceSignals.HybridScore)
	return t
}

// FTS0 is FTS5's top thread, 0 for none.
func (p PlaceSignals) FTS0() int64 {
	if len(p.FTS) == 0 {
		return 0
	}
	return p.FTS[0]
}

// autoCut picks the auto-place threshold. pick gives the thread a rule
// would place in, its score, and whether the rule may place at all.
func autoCut(places []PlaceSignals, pick func(PlaceSignals) (int64, float32, bool)) float32 {
	best, bestN := float32(Never), 0
	for _, cand := range places {
		_, cut, ok := pick(cand)
		if !ok {
			continue
		}
		placed, right := 0, 0
		for _, p := range places {
			th, s, ok := pick(p)
			if ok && s >= cut {
				placed++
				if th == p.Gold && p.Gold != 0 {
					right++
				}
			}
		}
		if placed > 0 && float64(right)/float64(placed) >= TargetPrecision && (placed > bestN || placed == bestN && cut > best) {
			best, bestN = cut, placed
		}
	}
	return best
}

// newCut picks the new-topic threshold with the best F1, the lower cut on
// a tie; with no new topic in places it is 0 (never says new).
func newCut(places []PlaceSignals, score func(PlaceSignals) float32) float32 {
	var cuts []float32
	for _, p := range places {
		cuts = append(cuts, score(p))
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	// Cut just above each score: "below cut" then includes that score.
	best, bestF := float32(0), -1.0
	for _, c := range cuts {
		cut := c + 1e-6
		f := newTopic(places, score, cut).F1()
		if f > bestF {
			best, bestF = cut, f
		}
	}
	return best
}

// Count is k successes of n.
type Count struct{ K, N int }

func (c Count) Rate() float64 {
	if c.N == 0 {
		return 0
	}
	return float64(c.K) / float64(c.N)
}

// Wilson is the 95% Wilson score interval of c.
func (c Count) Wilson() (lo, hi float64) {
	if c.N == 0 {
		return 0, 1
	}
	const z = 1.959964
	n, p := float64(c.N), c.Rate()
	den := 1 + z*z/n
	mid := (p + z*z/(2*n)) / den
	half := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n)) / den
	return math.Max(0, mid-half), math.Min(1, mid+half)
}

func (c Count) String() string {
	lo, hi := c.Wilson()
	return fmt.Sprintf("%d/%d = %.0f%% [%.0f–%.0f]", c.K, c.N, 100*c.Rate(), 100*lo, 100*hi)
}

// NewTopic is new-topic detection: precision and recall of "new".
type NewTopic struct{ Precision, Recall Count }

func (n NewTopic) F1() float64 {
	p, r := n.Precision.Rate(), n.Recall.Rate()
	if p+r == 0 {
		return 0
	}
	return 2 * p * r / (p + r)
}

func newTopic(places []PlaceSignals, score func(PlaceSignals) float32, cut float32) NewTopic {
	return newTopicBy(places, func(p PlaceSignals) bool { return score(p) < cut })
}

func newTopicBy(places []PlaceSignals, isNew func(PlaceSignals) bool) NewTopic {
	var n NewTopic
	for _, p := range places {
		said, is := isNew(p), p.Gold == 0
		if said {
			n.Precision.N++
		}
		if is {
			n.Recall.N++
		}
		if said && is {
			n.Precision.K++
			n.Recall.K++
		}
	}
	return n
}

// Auto is an auto-place rule's result over all placements: Coverage is
// placed of all, Precision right of placed.
type Auto struct{ Coverage, Precision Count }

func auto(places []PlaceSignals, pick func(PlaceSignals) (int64, float32, bool), cut float32) Auto {
	var a Auto
	a.Coverage.N = len(places)
	for _, p := range places {
		th, s, ok := pick(p)
		if !ok || s < cut {
			continue
		}
		a.Coverage.K++
		a.Precision.N++
		if th == p.Gold && p.Gold != 0 {
			a.Precision.K++
		}
	}
	return a
}

// SignP is the two-sided exact sign test p-value for wins against losses
// (ties dropped).
func SignP(wins, losses int) float64 {
	n := wins + losses
	if n == 0 {
		return 1
	}
	k := min(wins, losses)
	var p float64
	for i := 0; i <= k; i++ {
		p += binom(n, i)
	}
	return math.Min(1, 2*p/math.Pow(2, float64(n)))
}

func binom(n, k int) float64 {
	r := 1.0
	for i := 1; i <= k; i++ {
		r = r * float64(n-k+i) / float64(i)
	}
	return r
}

func percentile(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	i := int(math.Ceil(p*float64(len(s)))) - 1
	return s[max(0, min(i, len(s)-1))]
}

// Split keeps the outcomes and placements of one split.
func (r Results) Split(split string) Results {
	out := r
	out.Queries, out.Places = nil, nil
	for _, q := range r.Queries {
		if q.Split == split {
			out.Queries = append(out.Queries, q)
		}
	}
	for _, p := range r.Places {
		if p.Split == split {
			out.Places = append(out.Places, p)
		}
	}
	return out
}

// Write prints the report for these results under t. withTimes false
// leaves out timings, which vary run to run (the golden file).
func (r Results) Write(w io.Writer, t Thresholds, withTimes bool) {
	teams := map[string]bool{}
	for _, q := range r.Queries {
		teams[q.Team] = true
	}
	names := make([]string, 0, len(teams))
	for n := range teams {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintf(w, "Teams: %s. Model: %s (%d dimensions). Queries: %d. Placements: %d (%d known thread, %d new topic).\n",
		strings.Join(names, ", "), r.Model, r.Dim, len(r.Queries)/len(Modes), len(r.Places), r.known(), len(r.Places)-r.known())
	fmt.Fprintf(w, "Percentages with 95%% Wilson intervals in brackets.\n\n")

	fmt.Fprintf(w, "Retrieval (top %d, reader authors[0]):\n\n", Limit)
	fmt.Fprintln(w, "| method | entry hit@1 | entry hit@5 | entry MRR@10 | thread hit@1 | thread hit@5 | leaks |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|")
	for _, m := range Modes {
		qs := r.mode(m)
		fmt.Fprintf(w, "| %s | %s | %s | %.2f | %s | %s | %d |\n", m, hits(qs, 1, false), hits(qs, 5, false), mrr(qs),
			hits(qs, 1, true), hits(qs, 5, true), leaks(qs))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Entry hit@5 by query tag (a query can have two tags):")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| tag | "+strings.Join(Modes, " | ")+" |")
	fmt.Fprintln(w, "|---|---|---|---|")
	for _, tag := range queryTags {
		row := "| " + tag
		for _, m := range Modes {
			row += " | " + hits(tagged(r.mode(m), tag), 5, false).String()
		}
		fmt.Fprintln(w, row+" |")
	}
	fmt.Fprintln(w)
	for _, m := range []string{Vector, Hybrid} {
		win, loss := paired(r.mode(FTS), r.mode(m))
		fmt.Fprintf(w, "Paired entry hit@5, %s against fts: %d queries better, %d worse (sign test p = %.3f).\n", m, win, loss, SignP(win, loss))
	}
	fmt.Fprintln(w)

	fmt.Fprintln(w, "Placement candidates (thread ranking for each new entry; known-thread placements only):")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| method | top-1 | top-3 |")
	fmt.Fprintln(w, "|---|---|---|")
	for _, m := range Modes {
		fmt.Fprintf(w, "| %s | %s | %s |\n", m, r.topK(m, 1), r.topK(m, 3))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Top-1 by placement tag:")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| tag | "+strings.Join(Modes, " | ")+" |")
	fmt.Fprintln(w, "|---|---|---|---|")
	for _, tag := range placementTags {
		if tag == "novel" {
			continue
		}
		row := "| " + tag
		for _, m := range Modes {
			row += " | " + r.tagged(tag).topK(m, 1).String()
		}
		fmt.Fprintln(w, row+" |")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Top-1 by team, all known-thread placements, then the collision-pair ones only:")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| team | "+strings.Join(Modes, " | ")+" | collision: "+strings.Join(Modes, " | ")+" |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|")
	for _, name := range names {
		row := "| " + name
		for _, sub := range []Results{r.team(name), r.team(name).tagged("collision")} {
			for _, m := range Modes {
				c := sub.topK(m, 1)
				row += fmt.Sprintf(" | %d/%d", c.K, c.N)
			}
		}
		fmt.Fprintln(w, row+" |")
	}
	fmt.Fprintln(w)
	for _, m := range []string{Vector, Hybrid} {
		win, loss := r.pairedTop1(m)
		fmt.Fprintf(w, "Paired placement top-1, %s against fts: %d better, %d worse (sign test p = %.3f).\n", m, win, loss, SignP(win, loss))
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "Auto-placement without a model, thresholds %s (cosine is not a probability):\n\n", describe(t))
	fmt.Fprintln(w, "| rule | coverage (placed / all) | precision (right / placed) |")
	fmt.Fprintln(w, "|---|---|---|")
	ftsAll := auto(r.Places, func(p PlaceSignals) (int64, float32, bool) { return p.FTS0(), 1, len(p.FTS) > 0 }, 0)
	fmt.Fprintf(w, "| fts top match's thread, always (today's provisional suggestion) | %s | %s |\n", ftsAll.Coverage, ftsAll.Precision)
	v := auto(r.Places, func(p PlaceSignals) (int64, float32, bool) {
		if len(p.Vector) == 0 {
			return 0, 0, false
		}
		return p.Vector[0], p.Top1Score(), true
	}, t.AutoVector)
	fmt.Fprintf(w, "| vector top thread, cosine ≥ %s | %s | %s |\n", cut(t.AutoVector), v.Coverage, v.Precision)
	h := auto(r.Places, func(p PlaceSignals) (int64, float32, bool) { return p.FTS0(), p.Top1Score(), p.Agree() }, t.AutoHybrid)
	fmt.Fprintf(w, "| fts and vector agree, cosine ≥ %s | %s | %s |\n", cut(t.AutoHybrid), h.Coverage, h.Precision)
	fmt.Fprintln(w)

	fmt.Fprintln(w, "New-topic detection (the placement should start a new thread):")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| rule | precision | recall |")
	fmt.Fprintln(w, "|---|---|---|")
	nf := newTopicBy(r.Places, func(p PlaceSignals) bool { return len(p.FTS) == 0 })
	fmt.Fprintf(w, "| fts: no match in any thread | %s | %s |\n", nf.Precision, nf.Recall)
	nv := newTopic(r.Places, PlaceSignals.Top1Score, t.NewVector)
	fmt.Fprintf(w, "| vector: top cosine < %s | %s | %s |\n", cut(t.NewVector), nv.Precision, nv.Recall)
	nh := newTopic(r.Places, PlaceSignals.HybridScore, t.NewHybrid)
	fmt.Fprintf(w, "| hybrid: hybrid top thread's cosine < %s | %s | %s |\n", cut(t.NewHybrid), nh.Precision, nh.Recall)
	fmt.Fprintln(w)

	fmt.Fprintf(w, "Embedding, whole run (all six teams): %d entries embedded by job embed, %d vectors deleted by withdrawal, %d calls, %d input tokens reported.\n",
		r.Entries, r.Withdrew, r.Calls, r.Tokens)
	if withTimes {
		fmt.Fprintf(w, "Latency per query: embedding the query p50 %s p95 %s (all %d questions of the run)", ms(percentile(r.Embed, 0.5)), ms(percentile(r.Embed, 0.95)), len(r.Embed))
		for _, m := range Modes {
			var ds []time.Duration
			for _, q := range r.mode(m) {
				ds = append(ds, q.Search)
			}
			fmt.Fprintf(w, "; %s search p50 %s p95 %s", m, ms(percentile(ds, 0.5)), ms(percentile(ds, 0.95)))
		}
		fmt.Fprintf(w, " (the %d questions above).\n", len(r.mode(FTS)))
	}
}

func ms(d time.Duration) string { return fmt.Sprintf("%.2f ms", float64(d.Microseconds())/1000) }

func cut(c float32) string {
	if c >= Never {
		return "never"
	}
	return fmt.Sprintf("%.3f", c)
}

func describe(t Thresholds) string {
	s := fmt.Sprintf("auto vector %s, auto hybrid %s, new vector %s, new hybrid %s", cut(t.AutoVector), cut(t.AutoHybrid),
		cut(t.NewVector), cut(t.NewHybrid))
	if t.Frozen != "" {
		s += " (frozen " + t.Frozen + ")"
	}
	return s
}

func (r Results) known() int {
	n := 0
	for _, p := range r.Places {
		if p.Gold != 0 {
			n++
		}
	}
	return n
}

func (r Results) mode(m string) []QueryOutcome {
	var out []QueryOutcome
	for _, q := range r.Queries {
		if q.Mode == m {
			out = append(out, q)
		}
	}
	return out
}

func tagged(qs []QueryOutcome, tag string) []QueryOutcome {
	var out []QueryOutcome
	for _, q := range qs {
		if slices.Contains(q.Tags, tag) {
			out = append(out, q)
		}
	}
	return out
}

func (r Results) team(name string) Results {
	out := r
	out.Places = nil
	for _, p := range r.Places {
		if p.Team == name {
			out.Places = append(out.Places, p)
		}
	}
	return out
}

func (r Results) tagged(tag string) Results {
	out := r
	out.Places = nil
	for _, p := range r.Places {
		if slices.Contains(p.Tags, tag) {
			out.Places = append(out.Places, p)
		}
	}
	return out
}

func hits(qs []QueryOutcome, k int, thread bool) Count {
	c := Count{N: len(qs)}
	for _, q := range qs {
		rank := q.EntryRank
		if thread {
			rank = q.ThreadRank
		}
		if rank > 0 && rank <= k {
			c.K++
		}
	}
	return c
}

func mrr(qs []QueryOutcome) float64 {
	if len(qs) == 0 {
		return 0
	}
	var s float64
	for _, q := range qs {
		if q.EntryRank > 0 {
			s += 1 / float64(q.EntryRank)
		}
	}
	return s / float64(len(qs))
}

func leaks(qs []QueryOutcome) int {
	n := 0
	for _, q := range qs {
		n += q.Leaks
	}
	return n
}

// paired counts queries where b has a right entry in the top 5 and a does
// not (wins), and the reverse (losses). a and b list the same queries in
// the same order.
func paired(a, b []QueryOutcome) (win, loss int) {
	for i := range a {
		ha, hb := a[i].EntryRank > 0 && a[i].EntryRank <= 5, b[i].EntryRank > 0 && b[i].EntryRank <= 5
		switch {
		case hb && !ha:
			win++
		case ha && !hb:
			loss++
		}
	}
	return win, loss
}

func (r Results) topK(m string, k int) Count {
	var c Count
	for _, p := range r.Places {
		if p.Gold == 0 {
			continue
		}
		c.N++
		if i := slices.Index(p.Ranked(m), p.Gold); i >= 0 && i < k {
			c.K++
		}
	}
	return c
}

func (r Results) pairedTop1(m string) (win, loss int) {
	for _, p := range r.Places {
		if p.Gold == 0 {
			continue
		}
		f, o := len(p.FTS) > 0 && p.FTS[0] == p.Gold, len(p.Ranked(m)) > 0 && p.Ranked(m)[0] == p.Gold
		switch {
		case o && !f:
			win++
		case f && !o:
			loss++
		}
	}
	return win, loss
}
