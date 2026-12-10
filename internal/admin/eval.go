package admin

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/eval"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/version"
)

// evalKinds are the job kinds an eval run calls; each needs a model.
var evalKinds = []llm.JobKind{llm.Place, llm.Refresh, llm.Review, llm.Digest}

// newEvalLLM is the model a live eval calls: the Claude API with the
// configured models. Tests replace it with recordings.
var newEvalLLM = func(cfg llm.Config, usage llm.UsageRecorder) (llm.LLM, error) {
	return llm.NewClaude(cfg, usage, "nomisod/"+version.Version)
}

// runEval is `nomisod admin eval`: the M2 and M3 exit checks run live on a
// scratch database loaded with `seed -unplaced` (internal/eval). It runs
// the job queue itself, in this process, on the dataset's calendar, with
// the models and caps of this environment, and prints the scorecard. It
// refuses without an API key, without a model for each kind it calls, on
// any database but a fresh scratch one, and when the caps could stop it
// part way; and it spends nothing without -yes.
func runEval(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("nomisod admin eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	name := fs.String("dataset", "m2", "the dataset the database was seeded with")
	yes := fs.Bool("yes", false, "make the calls and spend")
	timeout := fs.Duration("timeout", 90*time.Minute, "stop the run after this long")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *timeout <= 0 {
		fs.Usage()
		return 2
	}
	ds, err := seed.Get(*name)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	zone, err := time.LoadLocation(jobs.TeamZone)
	if err != nil {
		return fail(stderr, err)
	}
	caps, err := llm.CapsFromEnv(getenv, zone)
	if err != nil {
		return fail(stderr, err)
	}
	prices, err := llm.ParsePrices(getenv(llm.EnvPrices))
	if err != nil {
		return fail(stderr, err)
	}
	cfg := llm.ConfigFromEnv(getenv)
	if cfg.APIKey == "" {
		fmt.Fprintf(stderr, "error: eval calls the Claude API and needs %s; nothing was sent.\n"+
			"The offline eval needs no key: go test ./internal/jobs -run TestEvalSeededDataset -v\n", llm.EnvAPIKey)
		return 1
	}
	var missing []string
	for _, k := range evalKinds {
		if _, err := cfg.Model(k); err != nil {
			missing = append(missing, llm.EnvModel(k))
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(stderr, "error: no model for every job the eval runs; set %s. Nothing was sent.\n", strings.Join(missing, ", "))
		return 1
	}

	// Opening a missing file would create a database; there is nothing to
	// run on in one.
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintf(stderr, "error: no database at %s: load the dataset into a fresh scratch database first (nomisod admin -db FILE seed -dataset %s -unplaced)\n", dbPath, ds.Name)
		return 1
	}
	s, err := openStore(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	if _, err := eval.Ready(ctx, s, ds); err != nil {
		fmt.Fprintf(stderr, "error: %v.\nThe eval runs only on a fresh scratch database holding dataset %s alone, loaded with -unplaced, "+
			"never on the team's: nomisod admin -db FILE seed -dataset %s -unplaced\n", err, ds.Name, ds.Name)
		return 1
	}

	budget, err := eval.EstimateBudget(ds, zone, cfg.Models, prices)
	if err != nil {
		return fail(stderr, err)
	}
	budget.Write(stdout)
	fmt.Fprintf(stdout, "Models: %s.\nCaps: %s.\n", evalModels(cfg), caps.Describe())
	if over := budget.Fits(caps); len(over) > 0 {
		fmt.Fprintln(stderr, "error: the caps could stop the run part way, and a stopped run cannot be resumed (load a fresh database to try again):")
		for _, o := range over {
			fmt.Fprintln(stderr, "  "+o)
		}
		fmt.Fprintln(stderr, "Nothing was sent.")
		return 1
	}
	if !*yes {
		fmt.Fprintf(stderr, "Nothing was sent. To run it, calling the models above and spending up to that budget, add -yes:\n"+
			"  nomisod admin -db %s eval -dataset %s -yes\n", dbPath, ds.Name)
		return 1
	}

	logf := func(format string, args ...any) {
		fmt.Fprintf(stderr, time.Now().Format("15:04:05 ")+format+"\n", args...)
	}
	fmt.Fprintf(stdout, "\nRunning on %s, at most %s. Progress goes to standard error.\n\n", dbPath, *timeout)
	rep, err := eval.Run(ctx, eval.Config{
		Store: s, Dataset: ds, Zone: zone, Caps: caps, Prices: prices, Live: true, Timeout: *timeout, Logf: logf,
		Answers: "the Claude API, " + evalModels(cfg),
		NewLLM:  func(u llm.UsageRecorder) (llm.LLM, error) { return newEvalLLM(cfg, u) },
	})
	if errors.Is(err, eval.ErrNotReady) {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if err != nil {
		return fail(stderr, err)
	}
	rep.Scorecard.Write(stdout)
	if !rep.Scorecard.Passed() {
		return 1
	}
	return 0
}

// evalModels names the model of each kind the eval calls; never the key.
func evalModels(cfg llm.Config) string {
	parts := make([]string, len(evalKinds))
	for i, k := range evalKinds {
		parts[i] = string(k) + "=" + cfg.Models[k]
	}
	return strings.Join(parts, ", ")
}
