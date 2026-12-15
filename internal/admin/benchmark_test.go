package admin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/bench"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// fingerprint is what benchmark must leave alone: every table's row count
// and the entries' threads.
func fingerprint(t *testing.T, db string) string {
	t.Helper()
	s, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var b strings.Builder
	for _, q := range []string{
		`SELECT COUNT(*) FROM audit`, `SELECT COUNT(*) FROM entries`, `SELECT COUNT(*) FROM threads`,
		`SELECT COUNT(*) FROM links`, `SELECT COUNT(*) FROM jobs`, `SELECT COUNT(*) FROM people`,
		`SELECT COALESCE(SUM(id * COALESCE(thread_id, 0)), 0) FROM entries`,
	} {
		var n int64
		if err := s.DB.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s = %d\n", q, n)
	}
	return b.String()
}

// On the seeded dataset the command prints the same benchmark as the test
// harness (docs/M2-benchmark.md), and writes nothing.
func TestBenchmark(t *testing.T) {
	db := filepath.Join(t.TempDir(), "scratch.db")
	if code, _, errOut := run(t, db, "seed"); code != 0 {
		t.Fatalf("seed: %s", errOut)
	}
	before := fingerprint(t, db)
	code, out, errOut := run(t, db, "benchmark")
	if code != 0 {
		t.Fatalf("benchmark: code=%d err=%q", code, errOut)
	}
	golden, err := os.ReadFile(filepath.Join("..", "bench", "testdata", "m2_report.golden"))
	if err != nil {
		t.Fatal(err)
	}
	// The golden file is the report followed by a variant the command
	// does not print.
	report, _, _ := strings.Cut(string(golden), "\nThe same questions with common English words left out")
	if !strings.Contains(out, "Threads: as loaded from the answer key") || !strings.Contains(out, report) ||
		!strings.Contains(out, "Placement: not scored") {
		t.Fatalf("benchmark output:\n%s", out)
	}
	if after := fingerprint(t, db); after != before {
		t.Fatal("benchmark changed the database")
	}
	// Same numbers again.
	if _, again, _ := run(t, db, "benchmark"); again != out {
		t.Fatal("a second run printed something else")
	}
}

// After an unplaced load the command scores placement too: here job place
// has not run, so every shared entry is waiting, and only the personal
// entry, which belongs in no thread, counts as right.
func TestBenchmarkUnplaced(t *testing.T) {
	db := filepath.Join(t.TempDir(), "scratch.db")
	if code, _, errOut := run(t, db, "seed", "-unplaced"); code != 0 {
		t.Fatalf("seed: %s", errOut)
	}
	code, out, errOut := run(t, db, "benchmark", "-dataset", "m2")
	if code != 0 {
		t.Fatalf("benchmark: code=%d err=%q", code, errOut)
	}
	for _, want := range []string{
		"Threads: none yet",
		"Placement by job place on this database, against the answer key: 1 of 58 entries in the expected thread (1.7%)",
		"58 shared entries are still waiting for job place",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "miss:") {
		t.Fatal("waiting entries listed as misses")
	}

	// Place three entries by hand, one of them wrongly: the score and the
	// misses follow what is in the database.
	ctx := context.Background()
	s, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	l, err := seed.Identify(ctx, s, seed.M2())
	if err != nil {
		t.Fatal(err)
	}
	server := store.Actor{Via: "admin"}
	sq, err := s.CreateThread(ctx, server, store.NewThread{Title: "SQLite", Objective: "Is it enough?"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"e03", "e06", "e10"} {
		if err := s.SetEntryThread(ctx, server, l.Entries[k], sq.ID); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	_, out, _ = run(t, db, "benchmark")
	for _, want := range []string{
		"Threads: given by job place on this database",
		"3 of 58 entries in the expected thread",
		"55 shared entries are still waiting",
		"miss: e10 expected in android-cold-start, is in thread 1 (sqlite-enough)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

// The guard: never a database that is not the dataset alone.
func TestBenchmarkGuard(t *testing.T) {
	dir := t.TempDir()

	// No file: refused, and none created.
	missing := filepath.Join(dir, "missing.db")
	if code, _, errOut := run(t, missing, "benchmark"); code != 1 || !strings.Contains(errOut, "no database at") {
		t.Fatalf("missing database: code=%d err=%q", code, errOut)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("benchmark created a database")
	}

	// A team's database, before and after a forced seed.
	team := filepath.Join(dir, "team.db")
	if code, _, _ := run(t, team, "person", "add", "ada", "ada@example.com"); code != 0 {
		t.Fatal("add person")
	}
	if code, out, errOut := run(t, team, "benchmark"); code != 1 || out != "" || !strings.Contains(errOut, "never on the team's") {
		t.Fatalf("team database: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, _, _ := run(t, team, "seed", "-force"); code != 0 {
		t.Fatal("forced seed")
	}
	if code, out, errOut := run(t, team, "benchmark"); code != 1 || out != "" || !strings.Contains(errOut, "not the dataset's authors") {
		t.Fatalf("team database with the dataset: code=%d out=%q err=%q", code, out, errOut)
	}

	// An empty database.
	empty := filepath.Join(dir, "empty.db")
	if code, _, _ := run(t, empty, "person", "list"); code != 0 {
		t.Fatal("create empty database")
	}
	if code, _, errOut := run(t, empty, "benchmark"); code != 1 || !strings.Contains(errOut, "no people") {
		t.Fatalf("empty database: code=%d err=%q", code, errOut)
	}

	// Unknown dataset, extra arguments.
	if code, _, errOut := run(t, empty, "benchmark", "-dataset", "m9"); code != 2 || !strings.Contains(errOut, `no dataset "m9"`) {
		t.Fatalf("unknown dataset: code=%d err=%q", code, errOut)
	}
	if _, err := bench.Get("m9"); err == nil {
		t.Fatal("benchmark for an unknown dataset")
	}
}

func TestBenchmarkHeldoutFlags(t *testing.T) {
	db := filepath.Join(t.TempDir(), "unused.db")
	if code, _, _ := run(t, db, "benchmark", "-fake"); code != 2 {
		t.Fatalf("-fake without -heldout: code %d", code)
	}
	t.Setenv("NOMISO_EMBED_PROVIDER", "")
	if code, _, errOut := run(t, db, "benchmark", "-heldout"); code != 2 || !strings.Contains(errOut, "NOMISO_EMBED_PROVIDER") {
		t.Fatalf("no provider: code %d, %q", code, errOut)
	}
	if _, err := os.Stat(db); err == nil {
		t.Fatal("-heldout created the -db file")
	}
}
