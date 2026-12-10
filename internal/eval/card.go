package eval

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// Scorecard is a run's result.
type Scorecard struct {
	Dataset string
	Live    bool
	Answers string // what answered: the models, or the recordings
	Zone    *time.Location
	Stages  []Stage
	Checks  []Check
	// Placement is the M2 placement score; nil if not evaluated.
	Placement *seed.PlacementScore
	// Retrieval is the M2 retrieval benchmark's verdict on this run's
	// threads (bench.Report.Verdict); "" if it did not run.
	Retrieval string
	Usage     llm.UsageReport
	Priced    bool // Usage carries costs from NOMISO_LLM_PRICES
	Caps      string
}

// Count returns how many checks passed, failed and were not evaluated.
func (s Scorecard) Count() (pass, fail, notEvaluated int) {
	for _, c := range s.Checks {
		switch c.Status {
		case Pass:
			pass++
		case Fail:
			fail++
		default:
			notEvaluated++
		}
	}
	return pass, fail, notEvaluated
}

// Passed reports whether every check passed: none failed and none went
// unjudged.
func (s Scorecard) Passed() bool {
	pass, _, _ := s.Count()
	return len(s.Checks) > 0 && pass == len(s.Checks)
}

// Check returns the check with id, and whether there is one.
func (s Scorecard) Check(id string) (Check, bool) {
	for _, c := range s.Checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}

// score reads the database after the run and judges every check.
func (r *run) score(ctx context.Context, f *facts) (Scorecard, error) {
	if err := f.gather(ctx, r.st, r.cfg.Zone); err != nil {
		return Scorecard{}, fmt.Errorf("eval: read the result: %w", err)
	}
	after, before := f.snap, f.before
	done := map[string]bool{}
	stages := make([]Stage, len(r.stages))
	for i, s := range r.stages {
		stages[i] = *s
		done[s.Name] = s.Done
	}
	calls := r.rec.snapshot()
	card := Scorecard{Dataset: f.ds.Name, Live: r.cfg.Live, Answers: r.cfg.Answers, Zone: r.cfg.Zone, Stages: stages,
		Caps: r.cfg.Caps.Describe()}

	placement, score := placementCheck(f, before)
	card.Placement = score
	synthDone := done[StageRefresh] && done[StageReview]
	card.Checks = []Check{
		placement,
		plantedCheck(f, before, "contradiction", "contradiction", "the planted contradiction is found (e30, e40)", "conflict", synthDone),
		plantedCheck(f, before, "duplicate_investigation", "duplicate", "the planted duplicate investigation is found (e12, e13 and e44, e45)", "overlap", synthDone),
		plantedCheck(f, before, "superseded_finding", "superseded", "the superseded finding is found (e43 supersedes e04) and stated as replaced", "", synthDone),
		citeUnderstandings(before, done[StageRefresh]),
		citeInsights(before, done[StageReview]),
		citeWritten("cite-digest", "daily digest", digestOf(before, false), before, done[StageDigest]),
		citeWritten("cite-brief", "meeting brief", digestOf(before, true), before, done[StageBrief]),
		withdrawalCheck(f, after, calls, done[StageWithdraw]),
		inputsCheck(f, calls),
		decisionsCheck(f, after),
		teamCheck(f, before),
	}
	pipe, err := r.pipelineCheck(ctx, stages)
	if err != nil {
		return Scorecard{}, err
	}
	card.Checks = append(card.Checks, pipe)
	if f.retrieval != nil {
		card.Retrieval = f.retrieval.Verdict()
	}

	rows, err := r.st.LLMUsageSince(ctx, time.Time{})
	if err != nil {
		return Scorecard{}, err
	}
	urows := make([]llm.UsageRow, 0, len(rows))
	for _, u := range rows {
		created, err := time.Parse(store.TimeLayout, u.Created)
		if err != nil {
			return Scorecard{}, fmt.Errorf("eval: llm_usage %d: %w", u.ID, err)
		}
		urows = append(urows, llm.UsageRow{JobKind: u.JobKind, Model: u.Model, InTokens: u.InTokens, OutTokens: u.OutTokens, Created: created})
	}
	card.Usage = llm.Summarize(urows, r.cfg.Prices, r.cfg.Zone)
	card.Priced = len(r.cfg.Prices) > 0
	return card, nil
}

func digestOf(s *snapshot, brief bool) *store.Digest {
	if s == nil {
		return nil
	}
	if brief {
		return s.brief
	}
	return s.digest
}

// pipelineCheck: every stage finished, no job failed, nothing is left in
// the queue.
func (r *run) pipelineCheck(ctx context.Context, stages []Stage) (Check, error) {
	c := Check{ID: "pipeline", Exit: "PRD 18", Name: "every stage finished and no job failed or is left waiting"}
	bad := false
	for _, s := range stages {
		if !s.Done {
			bad = true
			c.add("stage %s: %s", s.Name, strings.TrimPrefix(s.Problem, "; "))
		}
	}
	js, err := r.st.JobStates(ctx, r.clock.Now())
	if err != nil {
		return c, err
	}
	if js.Due+js.Later+js.Running > 0 {
		bad = true
		c.add("%d jobs left in the queue (%d due, %d for later)", js.Due+js.Later+js.Running, js.Due, js.Later)
	}
	if js.Failed > 0 {
		bad = true
		failed, err := r.st.JobsInState(ctx, "failed", 10)
		if err != nil {
			return c, err
		}
		for _, j := range failed {
			c.add("job %d (%s) failed: %s", j.ID, j.Kind, cut(j.LastError, 200))
		}
	}
	c.add("%d jobs done, %d failed", js.Done, js.Failed)
	c.verdict(bad, false)
	return c, nil
}

// Write prints the scorecard.
func (s Scorecard) Write(w io.Writer) {
	zone := s.Zone
	if zone == nil {
		zone = time.UTC
	}
	mode := "OFFLINE"
	if s.Live {
		mode = "LIVE"
	}
	fmt.Fprintf(w, "Nōmiso eval on dataset %s: %s\n", s.Dataset, mode)
	fmt.Fprintf(w, "Answers: %s.\n", s.Answers)
	if s.Live {
		fmt.Fprintln(w, "This run is evidence for the M2 and M3 exit checks on the seeded dataset (PRD 17). Keep this output with docs/M3-eval.md.")
	} else {
		fmt.Fprintln(w, "These answers were written from the answer key, not by a model: a pass proves the pipeline and the checks, not")
		fmt.Fprintln(w, "model quality. The M2 and M3 exit checks need `nomisod admin eval` with the configured models (docs/M3-eval.md).")
	}

	fmt.Fprintf(w, "\nPipeline, on the dataset's calendar (%s):\n", zone)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "  STAGE\tAT\tCALLS\tRESULT")
	for _, st := range s.Stages {
		at, result := "-", "done"
		if st.Ran {
			at = st.At.In(zone).Format("Mon 2 Jan 15:04")
		}
		if !st.Done {
			result = strings.TrimPrefix(st.Problem, "; ")
		}
		if st.Note != "" {
			result += "; " + st.Note
		}
		if st.Failed > 0 {
			result += fmt.Sprintf("; %d jobs failed", st.Failed)
		}
		if st.Refused > 0 && st.Done {
			result += fmt.Sprintf("; %d calls refused by the caps", st.Refused)
		}
		fmt.Fprintf(tw, "  %s\t%s\t%d\t%s\n", st.Name, at, st.Calls, result)
	}
	tw.Flush()

	fmt.Fprintln(w, "\nChecks:")
	for _, c := range s.Checks {
		fmt.Fprintf(w, "  %-13s  %-7s  %s: %s\n", c.Status, c.Exit, c.ID, c.Name)
		for _, e := range c.Evidence {
			fmt.Fprintf(w, "  %13s  %7s    %s\n", "", "", e)
		}
	}
	pass, fail, ne := s.Count()
	fmt.Fprintf(w, "\nResult: %d checks: %d passed, %d failed, %d not evaluated.\n", len(s.Checks), pass, fail, ne)
	switch {
	case !s.Live:
		fmt.Fprintln(w, "Offline, so this is not the M2 or M3 exit: it shows the run and its checks work.")
	case s.Passed():
		fmt.Fprintln(w, "Every check passed on this live run.")
	default:
		fmt.Fprintln(w, "Not every check passed on this live run: the exit criteria behind the others are not met by it.")
	}
	if s.Retrieval != "" {
		fmt.Fprintf(w, "\nRetrieval benchmark (M2, no model) on this run's threads: %s.\n", s.Retrieval)
		fmt.Fprintln(w, "The decision on embeddings is the user's (docs/M2-benchmark.md).")
	}

	fmt.Fprintln(w, "\nModel calls recorded in llm_usage:")
	if s.Usage.Total.Calls == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		tw = tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  KIND\tMODEL\tCALLS\tINPUT\tOUTPUT\tCOST")
		for _, l := range append(s.Usage.Lines, s.Usage.Total) {
			kind, model := l.JobKind, l.Model
			if kind == "" {
				kind, model = "total", ""
			}
			fmt.Fprintf(tw, "  %s\t%s\t%d\t%d\t%d\t%s\n", kind, model, l.Calls, l.InTokens, l.OutTokens, costOf(l, s.Priced))
		}
		tw.Flush()
		if !s.Priced {
			fmt.Fprintf(w, "  No cost: %s is not set.\n", llm.EnvPrices)
		}
	}
	if s.Caps != "" {
		fmt.Fprintf(w, "Caps: %s.\n", s.Caps)
	}
}

func costOf(l llm.UsageLine, priced bool) string {
	switch {
	case !priced || l.Unpriced == l.Calls:
		return "-"
	case l.Unpriced > 0:
		return fmt.Sprintf("$%.4f + unpriced", l.Cost)
	}
	return fmt.Sprintf("$%.4f", l.Cost)
}
