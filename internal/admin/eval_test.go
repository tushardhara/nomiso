package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/eval"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/seed"
)

// evalEnv is a complete environment for a live eval: a key, a model for
// each kind it calls (names from test data, not code), and a daily cap the
// budget fits under.
func evalEnv(over map[string]string) func(string) string {
	env := map[string]string{
		llm.EnvAPIKey:             "test-key-not-real",
		llm.EnvModel(llm.Place):   "test-model-small",
		llm.EnvModel(llm.Refresh): "test-model-strong",
		llm.EnvModel(llm.Review):  "test-model-large",
		llm.EnvDailyTokens:        "1000000",
		llm.EnvPrices:             "test-model-small=0.10/0.50; test-model-strong=2/10; test-model-large=2/10",
	}
	for k, v := range over {
		env[k] = v
	}
	return func(k string) string { return env[k] }
}

// noModel replaces the eval's model with one that fails the test if it is
// ever asked: the refusals spend nothing.
func noModel(t *testing.T) {
	t.Helper()
	old := newEvalLLM
	newEvalLLM = func(llm.Config, llm.UsageRecorder) (llm.LLM, error) {
		t.Error("the eval's model was made, so a call could have been sent")
		return nil, errors.New("not allowed")
	}
	t.Cleanup(func() { newEvalLLM = old })
}

func runEnv(t *testing.T, db string, getenv func(string) string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runWith(context.Background(), append([]string{"-db", db}, args...), &out, &errOut, time.Now, getenv)
	return code, out.String(), errOut.String()
}

func seeded(t *testing.T, args ...string) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "scratch.db")
	if code, _, errOut := run(t, db, append([]string{"seed", "-dataset", "m2"}, args...)...); code != 0 {
		t.Fatalf("seed: %d %s", code, errOut)
	}
	return db
}

// stillReady checks a refusal changed nothing: the database can still be
// run on.
func stillReady(t *testing.T, db string) {
	t.Helper()
	s, err := openStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := eval.Ready(context.Background(), s, seed.M2()); err != nil {
		t.Fatalf("after a refusal: %v", err)
	}
}

func TestEvalRefuses(t *testing.T) {
	noModel(t)
	db := seeded(t, "-unplaced")

	// No key: nothing is opened or sent.
	code, _, errOut := runEnv(t, db, evalEnv(map[string]string{llm.EnvAPIKey: ""}), "eval")
	if code != 1 || !strings.Contains(errOut, "needs ANTHROPIC_API_KEY") || !strings.Contains(errOut, "TestEvalSeededDataset") {
		t.Fatalf("no key: %d %q", code, errOut)
	}
	// No model for one of the kinds it calls. The digest is retired: its
	// model is neither needed nor named.
	code, _, errOut = runEnv(t, db, evalEnv(map[string]string{llm.EnvModel(llm.Review): ""}), "eval", "-yes")
	if code != 1 || !strings.Contains(errOut, "NOMISO_LLM_MODEL_REVIEW") || strings.Contains(errOut, "DIGEST") {
		t.Fatalf("no review model: %d %q", code, errOut)
	}
	// The default daily cap is under the run's budget: refused, with the
	// value to set, before anything is sent, -yes or not.
	code, out, errOut := runEnv(t, db, evalEnv(map[string]string{llm.EnvDailyTokens: ""}), "eval", "-yes")
	if code != 1 || !strings.Contains(errOut, "caps could stop the run") || !strings.Contains(errOut, "NOMISO_LLM_DAILY_TOKENS=") ||
		!strings.Contains(out, "Budget for one eval run") {
		t.Fatalf("default caps: %d %q %q", code, out, errOut)
	}
	code, _, errOut = runEnv(t, db, evalEnv(map[string]string{llm.EnvKindTokens(llm.Refresh): "40000"}), "eval", "-yes")
	if code != 1 || !strings.Contains(errOut, "NOMISO_LLM_DAILY_TOKENS_REFRESH") {
		t.Fatalf("refresh cap: %d %q", code, errOut)
	}
	// Without -yes it prints the budget and spends nothing.
	code, out, errOut = runEnv(t, db, evalEnv(nil), "eval")
	if code != 1 || !strings.Contains(errOut, "Nothing was sent") || !strings.Contains(errOut, "-yes") ||
		!strings.Contains(out, "place    test-model-small") || !strings.Contains(out, "COST AT MOST") || strings.Contains(out, "test-key-not-real") ||
		strings.Contains(out, "digest") {
		t.Fatalf("without -yes: %d %q %q", code, out, errOut)
	}
	stillReady(t, db)

	// Bad usage.
	for _, args := range [][]string{{"eval", "extra"}, {"eval", "-bogus"}, {"eval", "-timeout", "0s"}} {
		if code, _, _ := runEnv(t, db, evalEnv(nil), args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	if code, _, _ := runEnv(t, db, evalEnv(nil), "eval", "-dataset", "nope"); code != 2 {
		t.Errorf("unknown dataset: code %d", code)
	}
}

func TestEvalRefusesOtherDatabases(t *testing.T) {
	noModel(t)
	env := evalEnv(nil)
	dir := t.TempDir()

	// No file: not created.
	missing := filepath.Join(dir, "missing.db")
	if code, _, errOut := runEnv(t, missing, env, "eval", "-yes"); code != 1 || !strings.Contains(errOut, "no database") {
		t.Fatalf("missing: %d %q", code, errOut)
	}
	// A team's database: people who are not the dataset's authors.
	team := filepath.Join(dir, "team.db")
	if code, _, _ := run(t, team, "person", "add", "ada", "ada@example.com"); code != 0 {
		t.Fatal("person add")
	}
	if code, _, errOut := runEnv(t, team, env, "eval", "-yes"); code != 1 || !strings.Contains(errOut, "fresh scratch database") {
		t.Fatalf("team database: %d %q", code, errOut)
	}
	// The dataset loaded with its threads: nothing for job place to do.
	if code, _, errOut := runEnv(t, seeded(t), env, "eval", "-yes"); code != 1 || !strings.Contains(errOut, "-unplaced") {
		t.Fatalf("placed load: %d %q", code, errOut)
	}
	// Loaded beside someone else (-force): not the dataset alone.
	forced := filepath.Join(dir, "forced.db")
	run(t, forced, "person", "add", "ada", "ada@example.com")
	if code, _, errOut := run(t, forced, "seed", "-dataset", "m2", "-unplaced", "-force"); code != 0 {
		t.Fatalf("forced seed: %s", errOut)
	}
	if code, _, errOut := runEnv(t, forced, env, "eval", "-yes"); code != 1 || !strings.Contains(errOut, "fresh scratch database") {
		t.Fatalf("forced load: %d %q", code, errOut)
	}
}

// layered replays from the first recordings directory that has the input.
type layered []llm.LLM

func (l layered) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	var err error
	for _, next := range l {
		var out json.RawMessage
		var u llm.Usage
		if out, u, err = next.Complete(ctx, req); !errors.Is(err, llm.ErrNoRecording) {
			return out, u, err
		}
	}
	return nil, llm.Usage{}, err
}

// With -yes the command runs the whole pipeline and prints the scorecard.
// Here the "model" is the offline eval's recordings (internal/jobs
// testdata), which match because the run is the same: this checks the
// command's wiring, not a model. A second run on the same file is refused.
func TestEvalRunsAndScores(t *testing.T) {
	old := newEvalLLM
	t.Cleanup(func() { newEvalLLM = old })
	newEvalLLM = func(cfg llm.Config, usage llm.UsageRecorder) (llm.LLM, error) {
		if cfg.APIKey != "test-key-not-real" || cfg.Models[llm.Refresh] != "test-model-strong" {
			t.Errorf("config = %#v", cfg)
		}
		return layered{&llm.Fake{Dir: "../jobs/testdata/eval-recordings", Usage: usage},
			&llm.Fake{Dir: "../jobs/testdata/recordings", Usage: usage}}, nil
	}
	db := seeded(t, "-unplaced")
	code, out, errOut := runEnv(t, db, evalEnv(nil), "eval", "-yes", "-timeout", "2m")
	if code != 0 {
		t.Fatalf("eval: %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{"Budget for one eval run", "Nōmiso eval on dataset m2: LIVE", "Result: 12 checks: 12 passed",
		"54 of 58 entries in the expected thread", "withdrew e58", "Every check passed on this live run", "place    test-model-small"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "eval: stage withdraw: done true") {
		t.Errorf("progress: %q", errOut)
	}
	code, _, errOut = runEnv(t, db, evalEnv(nil), "eval", "-yes")
	if code != 1 || !strings.Contains(errOut, "fresh scratch database") {
		t.Fatalf("second run: %d %q", code, errOut)
	}
}
