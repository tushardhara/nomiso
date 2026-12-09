package bench

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func docs(ids ...int64) []Doc {
	out := make([]Doc, len(ids))
	for i, id := range ids {
		out[i] = Doc{ID: id, Thread: id / 100} // thread is the hundreds digit
	}
	return out
}

func set(ids ...int64) map[int64]bool {
	m := map[int64]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func TestJudge(t *testing.T) {
	for name, tc := range map[string]struct {
		ranked            []Doc
		relevant, threads map[int64]bool
		rank, found5, f10 int
		threadHit, pass   bool
		recall5, recall10 float64
		reciprocal        float64
		entryHit          bool
	}{
		"first":             {docs(101, 102, 201), set(101, 201), set(1, 2), 1, 2, 2, true, true, 1, 1, 1, true},
		"third, one of two": {docs(301, 302, 101, 303), set(101, 102), set(1), 3, 1, 1, true, true, 0.5, 0.5, 1.0 / 3, true},
		// The right entry at 6 is past the top 5: no entry hit, but it
		// counts for recall at 10 and the reciprocal rank.
		"sixth": {docs(301, 302, 303, 304, 305, 101), set(101), set(1), 6, 0, 1, false, false, 0, 1, 1.0 / 6, false},
		// Its thread in the top 5 passes the PRD test without the entry.
		"thread only": {docs(301, 102, 303), set(101), set(1), 0, 0, 0, true, true, 0, 0, 0, false},
		// An entry in no thread gives no thread credit.
		"no thread": {[]Doc{{ID: 5}, {ID: 6}}, set(7), map[int64]bool{}, 0, 0, 0, false, false, 0, 0, 0, false},
		"nothing":   {nil, set(101), set(1), 0, 0, 0, false, false, 0, 0, 0, false},
		// Results past Limit are ignored.
		"eleventh": {docs(301, 302, 303, 304, 305, 306, 307, 308, 309, 310, 101), set(101), set(9), 0, 0, 0, false, false, 0, 0, 0, false},
	} {
		o := Judge(tc.ranked, tc.relevant, tc.threads)
		if o.Rank != tc.rank || o.Found5 != tc.found5 || o.Found10 != tc.f10 || o.ThreadHit != tc.threadHit ||
			o.Pass() != tc.pass || o.EntryHit() != tc.entryHit || !near(o.Recall5(), tc.recall5) ||
			!near(o.Recall10(), tc.recall10) || !near(o.ReciprocalRank(), tc.reciprocal) {
			t.Errorf("%s: rank %d found %d/%d thread %v pass %v entry %v recall %.2f/%.2f rr %.3f", name, o.Rank, o.Found5, o.Found10,
				o.ThreadHit, o.Pass(), o.EntryHit(), o.Recall5(), o.Recall10(), o.ReciprocalRank())
		}
	}
}

func TestChanceAny(t *testing.T) {
	for _, tc := range []struct {
		n, m, k int
		want    float64
	}{
		{10, 1, 5, 0.5},      // one marked in ten, five drawn
		{10, 2, 1, 0.2},      // one draw
		{58, 1, 5, 5.0 / 58}, // one marked: k/n
		{10, 6, 5, 1},        // too few unmarked to fill the draw
		{10, 0, 5, 0},        // nothing marked
		{3, 1, 5, 1},         // draw everything
		{58, 10, 5, 1 - (48.0*47*46*45*44)/(58.0*57*56*55*54)},
	} {
		if got := ChanceAny(tc.n, tc.m, tc.k); !near(got, tc.want) {
			t.Errorf("ChanceAny(%d, %d, %d) = %f, want %f", tc.n, tc.m, tc.k, got, tc.want)
		}
	}
}

func TestSummarize(t *testing.T) {
	hit := Outcome{Rank: 1, Found5: 1, Found10: 1, Relevant: 2, Results: docs(101), Chance: 0.5, EntryChance: 0.2}
	thread := Outcome{ThreadHit: true, Relevant: 1, Results: docs(102), Chance: 0.3, EntryChance: 0.1}
	late := Outcome{Rank: 8, Found10: 1, Relevant: 1, Results: docs(301), Chance: 0.1}
	none := Outcome{Relevant: 1}
	s := Summarize([]Outcome{hit, thread, late, none})
	if s.N != 4 || s.Pass != 2 || s.EntryHit != 1 || s.NoResults != 1 {
		t.Fatalf("%+v", s)
	}
	if !near(s.Recall5, 0.5/4) || !near(s.Recall10, 1.5/4) || !near(s.MRR, (1+1.0/8)/4) ||
		!near(s.Chance, 0.9/4) || !near(s.EntryChance, 0.3/4) || !near(s.PassRate(), 0.5) || !near(s.EntryRate(), 0.25) {
		t.Fatalf("%+v", s)
	}
	if s.Passes() {
		t.Fatal("2 of 4 passes the 80% mark")
	}
	if (Summary{}).Passes() || Summarize(nil).N != 0 {
		t.Fatal("an empty group passes")
	}
	// The mark is inclusive: 20 of 25 is exactly 80%.
	if !(Summary{N: 25, Pass: 20}).Passes() || (Summary{N: 25, Pass: 19}).Passes() {
		t.Fatal("the 80% mark is wrong")
	}
}
