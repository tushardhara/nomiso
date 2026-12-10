package seed

import (
	"fmt"
	"sort"
)

// PlacementScore is how well a run of job place matched the answer key (PRD
// 17, M2: "at least 85% of entries land in the expected thread").
//
// The run's threads have titles of its own choosing, so they are matched to
// the expected threads by their entries, not by title: each thread stands
// for the expected thread most of its entries belong in, and each expected
// thread is stood for by one thread at most, the larger claims first. An
// entry is correct when it is in the thread standing for its expected
// thread, or, if it belongs in none, in no thread. Entries in a thread that
// stands for nothing (a second thread for the same question, say) are
// wrong.
type PlacementScore struct {
	Total   int // the shared entries scored: job place sees no others
	Correct int
	// Threads maps each thread of the run to the expected thread slug it
	// stands for; "" for none.
	Threads map[int64]string
	Misses  []PlacementMiss // in answer key order
}

// PlacementMiss is an entry that did not land where expected.
type PlacementMiss struct {
	Entry    string // entry key
	Expected string // expected thread slug; "" for none
	Got      int64  // the run's thread; 0 for none
	GotSlug  string // what that thread stands for; "" for none
}

// Percent is Correct as a percentage of Total.
func (s PlacementScore) Percent() float64 {
	if s.Total == 0 {
		return 0
	}
	return 100 * float64(s.Correct) / float64(s.Total)
}

func (s PlacementScore) String() string {
	return fmt.Sprintf("%d of %d entries in the expected thread (%.1f%%)", s.Correct, s.Total, s.Percent())
}

// ScorePlacement scores a run. got maps each entry key to the thread the run
// put it in (0 for none); it must hold every entry the key lists as shared,
// the ones job place sees. Drafts, withdrawn and rejected entries are not
// scored.
func (k Key) ScorePlacement(got map[string]int64) (PlacementScore, error) {
	s := PlacementScore{Threads: map[int64]string{}}
	type claim struct {
		thread int64
		slug   string
		n      int
	}
	counts := map[[2]any]int{}
	var scored []KeyEntry
	for _, e := range k.Entries {
		if e.Outcome != OutcomeShared {
			continue
		}
		t, ok := got[e.Key]
		if !ok {
			return PlacementScore{}, fmt.Errorf("seed: score placement: no result for shared entry %s", e.Key)
		}
		scored = append(scored, e)
		if t != 0 {
			s.Threads[t] = ""
			if e.Thread != "" {
				counts[[2]any{t, e.Thread}]++
			}
		}
	}
	claims := make([]claim, 0, len(counts))
	for c, n := range counts {
		claims = append(claims, claim{c[0].(int64), c[1].(string), n})
	}
	sort.Slice(claims, func(i, j int) bool {
		a, b := claims[i], claims[j]
		if a.n != b.n {
			return a.n > b.n
		}
		if a.thread != b.thread {
			return a.thread < b.thread
		}
		return a.slug < b.slug
	})
	taken := map[string]bool{}
	assigned := map[int64]bool{}
	for _, c := range claims {
		if taken[c.slug] || assigned[c.thread] {
			continue
		}
		s.Threads[c.thread], taken[c.slug], assigned[c.thread] = c.slug, true, true
	}
	for _, e := range scored {
		t := got[e.Key]
		ok := (e.Thread == "" && t == 0) || (e.Thread != "" && t != 0 && s.Threads[t] == e.Thread)
		s.Total++
		if ok {
			s.Correct++
			continue
		}
		s.Misses = append(s.Misses, PlacementMiss{Entry: e.Key, Expected: e.Thread, Got: t, GotSlug: s.Threads[t]})
	}
	return s, nil
}
