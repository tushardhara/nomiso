package heldout

import (
	"bytes"
	"context"
	"flag"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/embed"
)

var update = flag.Bool("update", false, "rewrite testdata/fake_report.golden")

func TestTeamsValidate(t *testing.T) {
	teams, err := Teams()
	if err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for _, tm := range teams {
		n[tm.Split] += len(tm.Placements)
	}
	if len(teams) != 6 || n[Heldout] < 100 || n[Dev] == 0 {
		t.Fatalf("%d teams, placements %v: want 6 teams and at least 100 held-out placements", len(teams), n)
	}
	if teams[0].Split != Dev || teams[len(teams)-1].Split != Heldout {
		t.Fatal("dev teams first")
	}
}

func TestValidateRefuses(t *testing.T) {
	good := `{"team":"t","split":"dev","domain":"d","authors":["a","b"],
		"threads":[{"slug":"s","title":"T","objective":"O"}],
		"entries":[{"key":"e1","author":"a","kind":"finding","evidence":"tested","title":"x","body":"y","thread":"s","status":"shared"}],
		"placements":[{"key":"p1","author":"b","kind":"finding","evidence":"tested","title":"x","body":"y","thread":"","tags":["novel"]}],
		"queries":[{"id":"q1","text":"x","entries":["e1"],"thread":"s","tags":["keyword"]}]}`
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string][2]string{
		"unknown field":     {`"domain":"d"`, `"domain":"d","extra":1`},
		"draft by reader":   {`"status":"shared"`, `"status":"draft"`},
		"novel with thread": {`"thread":"","tags":["novel"]`, `"thread":"s","tags":["novel"]`},
		"bad query answer":  {`"entries":["e1"]`, `"entries":["p1"]`},
		"unknown tag":       {`"tags":["keyword"]`, `"tags":["easy"]`},
		"unknown slug":      {`"thread":"s","tags":["keyword"]`, `"thread":"z","tags":["keyword"]`},
	} {
		if _, err := Parse([]byte(strings.Replace(good, change[0], change[1], 1))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWilsonAndSign(t *testing.T) {
	lo, hi := Count{K: 9, N: 10}.Wilson()
	if math.Abs(lo-0.5958) > 1e-3 || math.Abs(hi-0.9821) > 1e-3 {
		t.Fatalf("Wilson(9/10) = %.4f, %.4f", lo, hi)
	}
	if lo, hi := (Count{}).Wilson(); lo != 0 || hi != 1 {
		t.Fatal(lo, hi)
	}
	if p := SignP(8, 0); math.Abs(p-2.0/256) > 1e-9 {
		t.Fatal(p)
	}
	if SignP(3, 3) != 1 || SignP(0, 0) != 1 {
		t.Fatal("ties")
	}
}

func TestFuse(t *testing.T) {
	// 2 is second on both sides and beats 1 and 3, each first on one side
	// only; 3 is first on the vector side, so it wins the tie with 1.
	got := fuse([]int64{1, 2}, []int64{3, 2})
	if len(got) != 3 || got[0] != 2 || got[1] != 3 || got[2] != 1 {
		t.Fatal(got)
	}
}

func TestCalibrate(t *testing.T) {
	p := func(gold, top int64, score float32, fts ...int64) PlaceSignals {
		return PlaceSignals{Gold: gold, Vector: []int64{top}, VectorScore: []float32{score}, FTS: fts, Hybrid: []int64{top}}
	}
	places := []PlaceSignals{
		p(1, 1, 0.9, 1), p(1, 1, 0.8, 1), p(2, 2, 0.7, 2), p(2, 1, 0.65), // wrong at 0.65
		p(0, 1, 0.6), p(0, 2, 0.3), p(1, 1, 0.62, 2),
	}
	th := Calibrate("m", places)
	// 0.7 keeps 3 of 3 right; 0.65 would be 3 of 4 = 75%.
	if th.AutoVector != 0.7 {
		t.Fatalf("auto vector %v", th.AutoVector)
	}
	// Agreement: only the first three agree, all right; lowest cut 0.7.
	if th.AutoHybrid != 0.7 {
		t.Fatalf("auto hybrid %v", th.AutoHybrid)
	}
	// The new topics score 0.6 and 0.3, every known one above 0.6: a cut
	// just above 0.6 finds both and nothing else (F1 1).
	if th.NewVector <= 0.6 || th.NewVector > 0.61 {
		t.Fatalf("new vector %v", th.NewVector)
	}
	a := auto(places, func(p PlaceSignals) (int64, float32, bool) { return p.Vector[0], p.Top1Score(), true }, th.AutoVector)
	if a.Coverage != (Count{3, 7}) || a.Precision != (Count{3, 3}) {
		t.Fatalf("%+v", a)
	}
	none := Calibrate("m", []PlaceSignals{p(0, 1, 0.9)})
	if none.AutoVector != Never {
		t.Fatal("a rule that is never 90% right must never fire")
	}
}

// TestOfflineReport runs the whole benchmark with the offline hashing
// embedder: it proves the plumbing (loading, embedding, withdrawal,
// scoring), not semantic quality. The report minus timings is a golden
// file.
func TestOfflineReport(t *testing.T) {
	if testing.Short() {
		t.Skip("loads seven databases")
	}
	var b bytes.Buffer
	if err := Report(context.Background(), &b, t.TempDir(), &embed.Fake{}, false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "| fts |") || strings.HasPrefix(line, "| vector |") || strings.HasPrefix(line, "| hybrid |") {
			if f := strings.Split(line, "|"); len(f) == 9 && strings.TrimSpace(f[7]) != "0" {
				t.Errorf("a draft or withdrawn entry was returned: %s", line)
			}
		}
	}
	// Each of the six teams withdraws 2 entries after embedding.
	if !strings.Contains(out, ": 324 entries embedded by job embed, 12 vectors deleted by withdrawal") {
		t.Error("withdrawal did not delete every withdrawn entry's vector")
	}
	golden := filepath.Join("testdata", "fake_report.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != out {
		t.Errorf("report changed; review and run go test ./internal/bench/heldout -run TestOfflineReport -update\n%s", out)
	}
}
