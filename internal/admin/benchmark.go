package admin

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tushardhara/nomiso/internal/bench"
	"github.com/tushardhara/nomiso/internal/bench/heldout"
	"github.com/tushardhara/nomiso/internal/bench/placement"
	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/version"
)

// runBenchmark is `nomisod admin benchmark`: the M2 retrieval benchmark
// (docs/M2-benchmark.md) on a scratch database loaded with `admin seed`,
// and, if the dataset was loaded unplaced, the placement score of whatever
// job place did there. It refuses any other database, so it never reads a
// real team's entries, and it changes no data (store.Open applies any
// pending migration, as for every admin command). It runs at the benchmark's
// pinned clock, not the server's: the dataset's dates are fixed.
func runBenchmark(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("nomisod admin benchmark", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	name := fs.String("dataset", "m2", "the dataset the database was seeded with")
	held := fs.Bool("heldout", false, "run the hybrid retrieval benchmark in temporary databases instead")
	fake := fs.Bool("fake", false, "with -heldout: the offline hashing embedder")
	place := fs.Bool("placement", false, "measure job place's input on the merged held-out teams instead")
	live := fs.Bool("live", false, "with -placement: also ask the configured model (paid with a paid provider)")
	threads := fs.String("threads", "50,20,10,5", "with -placement: recent-thread limits to compare")
	underst := fs.String("understanding", "300,120", "with -placement: understanding lengths to compare")
	split := fs.String("split", "dev", "with -placement: dev, heldout or all")
	maxCalls := fs.Int("max-calls", 120, "with -placement -live: refuse to run if it would make more calls")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || (*fake && !*held) || (*live && !*place) {
		fs.Usage()
		return 2
	}
	if *place {
		return runPlacement(ctx, placementArgs{live: *live, threads: *threads, understanding: *underst, split: *split, maxCalls: *maxCalls},
			stdout, stderr, getenv)
	}
	if *held {
		return runHeldout(ctx, *fake, stdout, stderr, getenv)
	}
	ds, err := seed.Get(*name)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	set, err := bench.Get(*name)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	// Opening a missing file would create a database; there is nothing to
	// benchmark in one.
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintf(stderr, "error: no database at %s: load the dataset into a scratch database first (nomisod admin -db FILE seed)\n", dbPath)
		return 1
	}
	s, err := openStore(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()

	l, err := seed.Identify(ctx, s, ds)
	if errors.Is(err, seed.ErrNotSeeded) {
		fmt.Fprintf(stderr, "error: %v.\nThe benchmark runs only on a scratch database holding dataset %s alone (nomisod admin -db FILE seed), never on the team's.\n", err, ds.Name)
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	r, err := bench.Run(ctx, s, set, ds, l.Entries)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	switch {
	case !l.Unplaced:
		fmt.Fprintf(stdout, "Threads: as loaded from the answer key (seed without -unplaced).\n\n")
	case r.Threads == 0:
		fmt.Fprintf(stdout, "Threads: none yet (loaded -unplaced, and job place has put nothing in a thread), so only a right entry passes.\n\n")
	default:
		fmt.Fprintf(stdout, "Threads: given by job place on this database (loaded -unplaced).\n\n")
	}
	r.Write(stdout)
	fmt.Fprintln(stdout)
	if !l.Unplaced {
		fmt.Fprintln(stdout, "Placement: not scored. The threads were loaded from the answer key; load the dataset with -unplaced into a fresh database and let job place run to score it.")
		return 0
	}
	return writePlacement(ctx, s, ds, l, stdout, stderr)
}

// runHeldout is `nomisod admin benchmark -heldout`: internal/bench/heldout
// with the configured embedding provider, or the offline one, in a
// temporary directory removed afterwards.
func runHeldout(ctx context.Context, fake bool, stdout, stderr io.Writer, getenv func(string) string) int {
	var e embed.Embedder = &embed.Fake{}
	if !fake {
		cfg, err := embed.Load(getenv)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		if !cfg.Enabled() {
			fmt.Fprintf(stderr, "error: set %s and %s, or use -fake\n", embed.EnvProvider, embed.EnvModel)
			return 2
		}
		e = cfg.New("nomisod/" + version.Version)
	}
	dir, err := os.MkdirTemp("", "nomiso-heldout-")
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	if err := heldout.Report(ctx, stdout, dir, e, true); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

// writePlacement scores what job place did on an unplaced load against the
// answer key (PRD 17, M2: at least 85% of entries in the expected thread).
// The score is of whatever model ran here; the offline harness with
// authored recordings is TestPlaceSeededDataset.
func writePlacement(ctx context.Context, s *store.Store, ds seed.Dataset, l seed.Loaded, stdout, stderr io.Writer) int {
	got := map[string]int64{}
	waiting := map[string]bool{}
	for k, id := range l.Entries {
		e, err := s.PlaceSubject(ctx, id)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		got[k] = e.ThreadID
		if e.Waiting() {
			waiting[k] = true
		}
	}
	score, err := ds.AnswerKey().ScorePlacement(got)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Placement by job place on this database, against the answer key: %s (M2 needs 85%%).\n", score)
	if len(waiting) > 0 {
		fmt.Fprintf(stdout, "%d shared entries are still waiting for job place and are scored as in no thread; run nomisod until they are placed.\n", len(waiting))
	}
	for _, m := range score.Misses {
		if waiting[m.Entry] {
			continue
		}
		exp, gotSlug := m.Expected, m.GotSlug
		if exp == "" {
			exp = "no thread"
		}
		switch {
		case m.Got == 0:
			gotSlug = "no thread"
		case gotSlug == "":
			gotSlug = fmt.Sprintf("thread %d, which stands for no expected thread", m.Got)
		default:
			gotSlug = fmt.Sprintf("thread %d (%s)", m.Got, gotSlug)
		}
		fmt.Fprintf(stdout, "  miss: %s expected in %s, is in %s\n", m.Entry, exp, gotSlug)
	}
	return 0
}

type placementArgs struct {
	live                   bool
	threads, understanding string
	split                  string
	maxCalls               int
}

// runPlacement is `nomisod admin benchmark -placement`: internal/bench/placement
// in a temporary database removed afterwards. Without -live no model is
// asked and nothing leaves the machine.
func runPlacement(ctx context.Context, a placementArgs, stdout, stderr io.Writer, getenv func(string) string) int {
	policies := []placement.Policy{placement.Current}
	ts, err := positiveInts(a.threads)
	if err != nil {
		fmt.Fprintln(stderr, "error: -threads:", err)
		return 2
	}
	us, err := positiveInts(a.understanding)
	if err != nil {
		fmt.Fprintln(stderr, "error: -understanding:", err)
		return 2
	}
	for _, t := range ts {
		for _, u := range us {
			if t == placement.Current.ThreadLimit && u == placement.Current.UnderstandingRunes {
				continue
			}
			policies = append(policies, placement.Policy{Name: fmt.Sprintf("t%d/u%d", t, u), ThreadLimit: t, UnderstandingRunes: u})
		}
	}
	teams, err := heldout.Teams()
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "nomiso-placement-")
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	st, err := store.Open(ctx, filepath.Join(dir, "bench.db"))
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	defer st.Close()
	c, err := placement.Load(ctx, st, teams)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if a.split != "all" {
		if a.split != heldout.Dev && a.split != heldout.Heldout {
			fmt.Fprintln(stderr, "error: -split: want dev, heldout or all")
			return 2
		}
		c.Items = slices.DeleteFunc(c.Items, func(it placement.Item) bool { return it.Split != a.split })
	}
	var brain llm.LLM
	model := ""
	if a.live {
		if n := len(c.Items) * len(policies); n > a.maxCalls {
			fmt.Fprintf(stderr, "error: %d calls (%d items x %d policies) is over -max-calls %d\n", n, len(c.Items), len(policies), a.maxCalls)
			return 2
		}
		setup, err := llm.SetupFromEnv(getenv)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		if brain, err = setup.New(st, "nomisod/"+version.Version); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		model = setup.Describe()
	}
	fmt.Fprintf(stdout, "Job place on %d fictional teams merged into one (%d threads), split %s, %d items.\n\n", len(teams), c.Threads, a.split, len(c.Items))
	outs, err := placement.Run(ctx, st, c, policies, brain, nil)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	placement.Write(stdout, model, placement.Summarize(outs))
	return 0
}

func positiveInts(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("%q: want whole numbers above 0, comma separated", s)
		}
		out = append(out, n)
	}
	return out, nil
}
