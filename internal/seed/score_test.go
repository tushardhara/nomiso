package seed

import (
	"slices"
	"strings"
	"testing"
)

// perfect is a run that put every shared entry where the key expects, with
// thread ids of its own (100 + the expected thread's index).
func perfect(k Key) map[string]int64 {
	ids := map[string]int64{}
	for i, th := range k.Threads {
		ids[th.Slug] = int64(100 + i)
	}
	got := map[string]int64{}
	for _, e := range k.Entries {
		if e.Outcome == OutcomeShared {
			got[e.Key] = ids[e.Thread] // 0 for the personal entry
		}
	}
	return got
}

func missKeys(s PlacementScore) []string {
	var out []string
	for _, m := range s.Misses {
		out = append(out, m.Entry)
	}
	return out
}

func TestScorePlacementPerfect(t *testing.T) {
	k := M2().AnswerKey()
	s, err := k.ScorePlacement(perfect(k))
	if err != nil {
		t.Fatal(err)
	}
	// 58 shared entries: the draft (e42), the withdrawn entry (e29) and the
	// refused one (e35) are not scored.
	if s.Total != 58 || s.Correct != 58 || s.Percent() != 100 || len(s.Misses) != 0 || len(s.Threads) != 8 {
		t.Fatalf("score = %+v", s)
	}
	if !strings.Contains(s.String(), "58 of 58") {
		t.Fatalf("String() = %s", s)
	}
}

// The scorer can fail: a run that puts the personal entry in a thread,
// moves two entries to a wrong one and splits a thread in two loses exactly
// those entries.
func TestScorePlacementMisses(t *testing.T) {
	k := M2().AnswerKey()
	got := perfect(k)
	pricing, onboarding := got["e01"], got["e05"]
	got["e39"] = pricing              // the personal entry in a research thread
	got["e17"] = got["e12"]           // onboarding entry in email-deliverability
	got["e53"] = got["e04"]           // search entry in offline-mode
	got["e59"], got["e46"] = 900, 900 // two pricing entries split off into a thread of their own
	s, err := k.ScorePlacement(got)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"e17", "e39", "e46", "e53", "e59"}; s.Correct != 53 || !slices.Equal(sortedMisses(s), want) {
		t.Fatalf("score %s, misses %v, want %v", s, missKeys(s), want)
	}
	if s.Threads[900] != "" || s.Threads[pricing] != "pricing-page" || s.Threads[onboarding] != "onboarding-dropoff" {
		t.Fatalf("thread mapping = %v", s.Threads)
	}
	for _, m := range s.Misses {
		if m.Entry == "e17" && (m.Expected != "onboarding-dropoff" || m.GotSlug != "email-deliverability") {
			t.Fatalf("miss = %+v", m)
		}
	}

	// Everything in one thread: it stands for the largest expected thread
	// only.
	one := map[string]int64{}
	for key := range got {
		one[key] = 1
	}
	s, _ = k.ScorePlacement(one)
	if s.Correct != 10 || len(s.Threads) != 1 {
		t.Fatalf("one thread: %s, mapping %v", s, s.Threads)
	}

	// Nothing placed: only the personal entry is right.
	none := map[string]int64{}
	for key := range got {
		none[key] = 0
	}
	if s, _ = k.ScorePlacement(none); s.Correct != 1 {
		t.Fatalf("nothing placed: %s", s)
	}

	delete(got, "e01")
	if _, err := k.ScorePlacement(got); err == nil {
		t.Fatal("a missing entry was not reported")
	}
}

func sortedMisses(s PlacementScore) []string {
	out := missKeys(s)
	slices.Sort(out)
	return out
}
