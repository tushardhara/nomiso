package jobs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/eval"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// The end-to-end eval (PR 24) offline: the M2 dataset loaded unplaced,
// then the whole pipeline through the real queue on the dataset's calendar
// (eval.Scenario): place every entry, refresh every thread, review, the
// daily digest, the meeting brief, get_team_context, and the withdrawal of
// an entry an understanding cites followed by its refresh; then the
// scorecard, read mechanically from the database and from what the jobs
// sent.
//
// What it proves and what it does not: no model answers here. Job place
// replays TestPlaceSeededDataset's recordings (testdata/recordings/place,
// written from the answer key with four misses on purpose: the eval's
// place inputs are the same, so they match). Refresh, review, the digest
// and the brief replay recordings written for this run's inputs by
// jobs.EvalOracle from the answer key (testdata/eval-recordings: the
// threads differ from the other harnesses', so their inputs do too). So a
// pass shows that the stages run in order through the queue and the caps,
// that each stage's output feeds the next, and that every check can be
// scored mechanically and would catch a miss. It says nothing about whether
// a model finds the planted cases or cites honestly. That is the live run,
// `nomisod admin eval` (docs/M3-eval.md).
//
// Regenerate after changing what any of these jobs send (place first):
//
//	go test ./internal/jobs -run 'TestPlaceSeededDataset|TestEvalSeededDataset' -update

const (
	evalRecordings  = "testdata/eval-recordings"
	placeRecordings = "testdata/recordings"
	evalGolden      = "testdata/eval_scorecard.golden"
)

// evalAnswers names what answers in the offline eval, for the scorecard.
const evalAnswers = "recordings written from the answer key (job place: TestPlaceSeededDataset's, with four misses on purpose; " +
	"refresh, review, digest and brief: jobs.EvalOracle's)"

// layered replays from the first recordings directory that has the input.
type layered []llm.LLM

func (l layered) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	var err error
	for _, next := range l {
		var out json.RawMessage
		var u llm.Usage
		out, u, err = next.Complete(ctx, req)
		if !errors.Is(err, llm.ErrNoRecording) {
			return out, u, err
		}
	}
	return nil, llm.Usage{}, err
}

// byKind sends job place to one model and every other job to another.
type byKind struct{ place, other llm.LLM }

func (b byKind) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	if req.JobKind == llm.Place {
		return b.place.Complete(ctx, req)
	}
	return b.other.Complete(ctx, req)
}

// runOfflineEval loads the dataset unplaced into a fresh database and runs
// the eval on recordings, under the default daily cap.
func runOfflineEval(t *testing.T) (eval.Report, *store.Store, seed.Result) {
	t.Helper()
	return runOfflineEvalCapped(t, llm.DefaultDailyTokens)
}

func runOfflineEvalCapped(t *testing.T, daily int64) (eval.Report, *store.Store, seed.Result) {
	t.Helper()
	ctx := context.Background()
	zone, err := time.LoadLocation(jobs.TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "eval.db"), store.WithDigestRender(jobs.CorrectedDigestRender(zone)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ds := seed.M2()
	res, err := seed.Load(ctx, st, ds, seed.Options{Unplaced: true})
	if err != nil {
		t.Fatal(err)
	}
	newLLM := func(usage llm.UsageRecorder) (llm.LLM, error) {
		place := &llm.Fake{Dir: placeRecordings, Usage: usage}
		if *jobs.Update {
			old, _ := filepath.Glob(filepath.Join(evalRecordings, "*", "*.json"))
			for _, f := range old {
				if err := os.Remove(f); err != nil {
					return nil, err
				}
			}
			return byKind{place: place, other: jobs.EvalOracle(t, evalRecordings, usage, ds, res.Entries)}, nil
		}
		return layered{&llm.Fake{Dir: evalRecordings, Usage: usage}, place}, nil
	}
	rep, err := eval.Run(ctx, eval.Config{Store: st, Dataset: ds, Zone: zone, NewLLM: newLLM,
		Caps: llm.Caps{Daily: daily, Zone: zone}, Answers: evalAnswers, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	return rep, st, res
}

func TestEvalSeededDataset(t *testing.T) {
	rep, st, res := runOfflineEval(t)
	card := rep.Scorecard
	var out bytes.Buffer
	card.Write(&out)
	t.Logf("\n%s", out.String())

	// Every check passes on the authored answers, each for the reason it
	// should; none is merely not evaluated.
	for _, c := range card.Checks {
		if c.Status != eval.Pass {
			t.Errorf("%s: %s\n  %s", c.ID, c.Status, strings.Join(c.Evidence, "\n  "))
		}
	}
	if !card.Passed() || card.Live {
		t.Fatalf("scorecard passed %v, live %v", card.Passed(), card.Live)
	}
	if p := card.Placement; p == nil || p.Correct != 54 || p.Total != 58 {
		t.Fatalf("placement = %+v, want the place recordings' 54 of 58", p)
	}
	evidence := func(id, want string) {
		t.Helper()
		c, _ := card.Check(id)
		if !strings.Contains(strings.Join(c.Evidence, "\n"), want) {
			t.Errorf("%s: no evidence %q in\n  %s", id, want, strings.Join(c.Evidence, "\n  "))
		}
	}
	evidence("contradiction", "contradicts link")
	evidence("contradiction", "conflict insight")
	evidence("duplicate", "overlap insight")
	evidence("superseded", "supersedes link")
	evidence("superseded", "state the older one alone")
	evidence("withdrawal", "withdrew e58")
	evidence("withdrawal", "1 refresh call for its thread afterwards")
	evidence("withdrawal", "made again without it")
	evidence("model-inputs", "reached job place")
	evidence("model-inputs", "though its author filed it in a thread")
	evidence("cite-digest", "daily digest")
	evidence("cite-brief", "meeting brief")

	// The calls: one place call per shared entry, one refresh per thread
	// (the oracle's ninth thread included) and one after the withdrawal,
	// one review, the digest and the brief. All sent, none refused.
	want := map[llm.JobKind]int{llm.Place: 58, llm.Refresh: 10, llm.Review: 1, llm.Digest: 2}
	// Each call's input fits the live budget's allowance for its kind
	// (eval.PerCallInput), so the budget admin eval prints stays a ceiling.
	got := map[llm.JobKind]int{}
	largest := map[llm.JobKind]int64{}
	for _, c := range rep.Calls {
		if !c.Sent || c.Err != nil {
			t.Errorf("%s call in stage %s: sent %v, %v", c.Kind, c.Stage, c.Sent, c.Err)
		}
		got[c.Kind]++
		largest[c.Kind] = max(largest[c.Kind], c.InputEstimate())
		if allow := eval.PerCallInput[c.Kind]; c.InputEstimate() > allow {
			t.Errorf("a %s call's input is %d tokens by the caps' estimate, over the budget's %d (eval.PerCallInput)", c.Kind, c.InputEstimate(), allow)
		}
	}
	t.Logf("largest input per kind, as the caps estimate it: %v", largest)
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%d %s calls, want %d", got[k], k, n)
		}
	}
	// Every recording of the eval's own was used, so none is stale; job
	// place used the place harness's and wrote none here.
	for _, k := range []llm.JobKind{llm.Refresh, llm.Review, llm.Digest} {
		files, _ := filepath.Glob(filepath.Join(evalRecordings, string(k), "*.json"))
		if len(files) != got[k] {
			t.Errorf("%d %s recordings in %s, %d calls: run with -update after changing what the job sends", len(files), k, evalRecordings, got[k])
		}
	}
	if files, _ := filepath.Glob(filepath.Join(evalRecordings, string(llm.Place), "*.json")); len(files) != 0 {
		t.Errorf("%d place recordings in %s: place replays the place harness's", len(files), evalRecordings)
	}

	// The digest and the brief were emailed to the three made-up authors
	// only, through the eval's mailer; the brief that cited e58 went out
	// before the withdrawal corrected the stored copy.
	if len(rep.Mail) != 6 {
		t.Errorf("%d messages, want the digest and the brief to 3 people", len(rep.Mail))
	}
	for _, m := range rep.Mail {
		if !strings.HasSuffix(m.To, "@example.com") {
			t.Errorf("mail to %s", m.To)
		}
	}

	// The run leaves nothing queued, and the database is refused for a
	// second run: it is no longer the dataset alone.
	ctx := context.Background()
	if js, err := st.JobStates(ctx, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || js.Due+js.Later+js.Running+js.Failed != 0 {
		t.Errorf("queue after the run = %+v, %v", js, err)
	}
	if _, err := eval.Ready(ctx, st, seed.M2()); !errors.Is(err, eval.ErrNotReady) {
		t.Errorf("Ready after a run = %v, want ErrNotReady", err)
	}
	if id := res.Entries["e58"]; id == 0 {
		t.Fatal("e58 not loaded")
	}

	golden(t, out.String())
}

// A run the token caps stop: the place stage cannot finish (the refused
// placements wait for the cap's reset, which the frozen clock never
// reaches), the later stages do not run, every check that needed them is
// NOT EVALUATED rather than passed, the pipeline check fails, and so does
// the scorecard. This is the path a live run takes when its caps are too
// small; admin eval refuses to start one whose budget does not fit.
func TestEvalStopsAtTheCap(t *testing.T) {
	if *jobs.Update {
		t.Skip("recordings are being rewritten")
	}
	rep, _, _ := runOfflineEvalCapped(t, 60_000)
	card := rep.Scorecard
	var out bytes.Buffer
	card.Write(&out)
	t.Logf("\n%s", out.String())
	if card.Passed() {
		t.Fatal("a stopped run passed")
	}
	place := card.Stages[0]
	if place.Name != eval.StagePlace || place.Done || place.Refused == 0 || place.Calls == 0 ||
		!strings.Contains(place.Problem, "token caps refused") {
		t.Fatalf("place stage = %+v", place)
	}
	for _, s := range card.Stages[1:] {
		if s.Ran || s.Done || !strings.Contains(s.Problem, "not run: stage place did not finish") {
			t.Errorf("stage %s = %+v", s.Name, s)
		}
	}
	for id, want := range map[string]eval.Status{
		"placement": eval.NotEvaluated, "contradiction": eval.NotEvaluated, "duplicate": eval.NotEvaluated,
		"superseded": eval.NotEvaluated, "cite-understandings": eval.NotEvaluated, "cite-insights": eval.NotEvaluated,
		"cite-digest": eval.NotEvaluated, "cite-brief": eval.NotEvaluated, "withdrawal": eval.NotEvaluated,
		"team-context": eval.NotEvaluated, "pipeline": eval.Fail,
		// What it sent is still checked, and the decisions are as loaded.
		"model-inputs": eval.Pass, "decisions": eval.Pass,
	} {
		if c, ok := card.Check(id); !ok || c.Status != want {
			t.Errorf("%s: %s, want %s\n  %s", id, c.Status, want, strings.Join(c.Evidence, "\n  "))
		}
	}
	refused := 0
	for _, c := range rep.Calls {
		if !c.Sent {
			refused++
			if !errors.Is(c.Err, llm.ErrCapReached) {
				t.Errorf("unsent call: %v", c.Err)
			}
		}
	}
	if refused != place.Refused || len(rep.Mail) != 0 {
		t.Fatalf("%d refused calls, stage says %d; %d messages", refused, place.Refused, len(rep.Mail))
	}
}

// golden compares the scorecard with testdata/eval_scorecard.golden, or
// rewrites it with -update. docs/M3-eval.md quotes it.
func golden(t *testing.T, got string) {
	t.Helper()
	if *jobs.Update {
		if err := os.WriteFile(evalGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(evalGolden)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("scorecard differs from %s (run with -update if the change is intended):\n%s", evalGolden, got)
	}
}
