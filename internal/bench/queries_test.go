package bench

import (
	"slices"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/seed"
)

// The query set is valid against the dataset: answers are shared entries
// in the query's thread, keyword questions share a word with their answers
// and paraphrases none, and the PRD's 25 paraphrase questions are there.
func TestM2QueriesValid(t *testing.T) {
	set, err := Get("m2")
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Validate(seed.M2()); err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	threads := map[string]bool{}
	for _, q := range set.Queries {
		n[q.Type]++
		threads[q.Thread] = true
	}
	if n[Paraphrase] < 25 || n[Keyword] < 10 {
		t.Fatalf("%d paraphrase and %d keyword questions; PRD 12 asks for 25 in other words", n[Paraphrase], n[Keyword])
	}
	if len(threads) != len(seed.M2().Threads) {
		t.Fatalf("questions cover %d threads, want all %d", len(threads), len(seed.M2().Threads))
	}
	if _, err := Get("m9"); err == nil {
		t.Fatal("unknown dataset accepted")
	}
}

// Validate catches each kind of mistake in a query set.
func TestValidateCatchesMistakes(t *testing.T) {
	ds := seed.M2()
	good := Query{ID: "x", Type: Keyword, Text: "android cold start", Thread: "android-cold-start", Entries: []string{"e10"}}
	for name, tc := range map[string]struct {
		mod  func(*Set)
		want string
	}{
		"dataset":      {func(s *Set) { s.Dataset = "m9" }, "not \"m2\""},
		"clock":        {func(s *Set) { s.Now = "yesterday" }, "now"},
		"reader":       {func(s *Set) { s.Reader = "ada" }, "reader"},
		"repeated id":  {func(s *Set) { s.Queries = append(s.Queries, good) }, "repeated"},
		"bad type":     {func(s *Set) { s.Queries[0].Type = "fuzzy" }, "type"},
		"no entries":   {func(s *Set) { s.Queries[0].Entries = nil }, "0 entries"},
		"too many":     {func(s *Set) { s.Queries[0].Entries = []string{"e10", "e20", "e33", "e50", "e58", "e29"} }, "6 entries"},
		"unknown":      {func(s *Set) { s.Queries[0].Entries = []string{"e99"} }, "unknown"},
		"withdrawn":    {func(s *Set) { s.Queries[0].Entries = []string{"e29"} }, "withdrawn"},
		"rejected":     {func(s *Set) { s.Queries[0].Entries = []string{"e35"}; s.Queries[0].Thread = "search-quality" }, "rejected"},
		"draft":        {func(s *Set) { s.Queries[0].Entries = []string{"e42"}; s.Queries[0].Thread = "onboarding-dropoff" }, "draft"},
		"wrong thread": {func(s *Set) { s.Queries[0].Thread = "offline-mode" }, "not \"offline-mode\""},
		"keyword":      {func(s *Set) { s.Queries[0].Text = "slow launch on cheap phones" }, "keyword, but"},
		"paraphrase":   {func(s *Set) { s.Queries[0].Type = Paraphrase }, "paraphrase, but"},
	} {
		s := Set{Dataset: "m2", Now: "2026-12-04T10:00:00+05:30", Reader: "fictional-ada", Queries: []Query{good}}
		s.Queries[0].Entries = slices.Clone(good.Entries)
		tc.mod(&s)
		err := s.Validate(ds)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestShared(t *testing.T) {
	ds := seed.M2()
	// e21: "Plan cards with a "best for" line beat the comparison table".
	for q, want := range map[string][]string{
		"plan cards":                 {"plan", "cards"},
		"plans":                      nil, // a longer word never matches a shorter one
		"the comparison of the CARD": {"comparison", "card"},
		"what about it":              nil, // common words are left out
	} {
		if got := Shared(q, ds, []string{"e21"}); !slices.Equal(got, want) {
			t.Errorf("Shared(%q) = %q, want %q", q, got, want)
		}
	}
}

func TestParseRefusesUnknownFields(t *testing.T) {
	if _, err := Parse([]byte(`{"dataset":"m2","queries":[{"id":"x","relevant":["e1"]}]}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}
