package bench

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

var update = flag.Bool("update", false, "rewrite testdata/m2_report.golden")

// goldenReport is the benchmark's printed result on the seeded dataset, the
// numbers docs/M2-benchmark.md reports.
const goldenReport = "testdata/m2_report.golden"

// seeded loads the dataset, threads and links included, into a fresh store
// on the benchmark's clock (PRD 18: harnesses run with a clock pinned near
// the end of the dataset) and finds its entries as the admin command does.
func seeded(t *testing.T, set Set, opts seed.Options) (*store.Store, seed.Loaded) {
	t.Helper()
	ctx := context.Background()
	now, err := set.Clock()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "bench.db"), store.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := seed.Load(ctx, st, seed.M2(), opts); err != nil {
		t.Fatal(err)
	}
	l, err := seed.Identify(ctx, st, seed.M2())
	if err != nil {
		t.Fatal(err)
	}
	return st, l
}

func report(t *testing.T, set Set, opts seed.Options) (Report, string) {
	t.Helper()
	st, l := seeded(t, set, opts)
	r, err := Run(context.Background(), st, set, seed.M2(), l.Entries)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	r.Write(&b)
	return r, b.String()
}

// TestRetrievalBenchmark runs the M2 benchmark and prints its table (go test
// -v, or make benchmark). The printed result is a golden file, so a change
// to search, the dataset or the questions shows up here; rewrite it with
// -update and update docs/M2-benchmark.md with it.
func TestRetrievalBenchmark(t *testing.T) {
	set, err := Get("m2")
	if err != nil {
		t.Fatal(err)
	}
	r, main := report(t, set, seed.Options{})
	if r.Visible != seed.M2().AnswerKey().Counts.Shared || r.Threads != len(seed.M2().Threads) {
		t.Fatalf("%d entries in %d threads visible, want the dataset's shared entries in its threads", r.Visible, r.Threads)
	}

	// The same questions with common English words left out (as job
	// place's candidate search leaves them out): where the paraphrase hits
	// come from. A paraphrase shares no other word with its answers, so no
	// right entry can match.
	content := set
	content.Queries = slices.Clone(set.Queries)
	for i := range content.Queries {
		content.Queries[i].Text = strings.Join(store.ContentWords(content.Queries[i].Text, 0), " ")
	}
	cr, _ := report(t, content, seed.Options{})
	if s := cr.ByType(Paraphrase); s.EntryHit != 0 || s.Recall10 != 0 {
		t.Fatalf("a paraphrase found a right entry without common words: %+v", s)
	}
	var b strings.Builder
	b.WriteString("\nThe same questions with common English words left out of the query (store.ContentWords):\n\n")
	cr.WriteSummary(&b)
	out := main + b.String()
	t.Log("\n" + out)
	if *update {
		if err := os.WriteFile(goldenReport, []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenReport)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != out {
		t.Fatalf("the benchmark result changed; check it, then run go test ./internal/bench -run TestRetrievalBenchmark -update and update docs/M2-benchmark.md")
	}

	// Deterministic: a second load into another fresh database gives the
	// same result, line for line.
	if _, again := report(t, set, seed.Options{}); again != main {
		t.Fatal("a second run on a fresh load gave a different result")
	}
}

// Thread credit comes from the database's threads. With the dataset loaded
// unplaced there are none, so only a right entry passes; the ranking itself
// does not depend on threads.
func TestRunUnplaced(t *testing.T) {
	set, err := Get("m2")
	if err != nil {
		t.Fatal(err)
	}
	placed, _ := report(t, set, seed.Options{})
	unplaced, _ := report(t, set, seed.Options{Unplaced: true})
	if unplaced.Threads != 0 {
		t.Fatalf("%d threads after an unplaced load", unplaced.Threads)
	}
	for i, o := range unplaced.Outcomes {
		p := placed.Outcomes[i]
		if o.ThreadHit || o.Pass() != o.EntryHit() || o.Rank != p.Rank || o.Found10 != p.Found10 || len(o.Results) != len(p.Results) {
			t.Fatalf("%s: unplaced %+v, placed %+v", o.Query.ID, o, p)
		}
		for j := range o.Results {
			if o.Results[j].ID != p.Results[j].ID {
				t.Fatalf("%s: ranking differs without threads", o.Query.ID)
			}
		}
	}
}

// Run refuses ids that do not match the database.
func TestRunNeedsTheDatasetsEntries(t *testing.T) {
	set, err := Get("m2")
	if err != nil {
		t.Fatal(err)
	}
	st, l := seeded(t, set, seed.Options{})
	delete(l.Entries, "e47")
	if _, err := Run(context.Background(), st, set, seed.M2(), l.Entries); err == nil {
		t.Fatal("ran without an answer's id")
	}
	set.Reader = "fictional-zed"
	if _, err := Run(context.Background(), st, set, seed.M2(), l.Entries); err == nil {
		t.Fatal("ran with an invalid set")
	}
}
