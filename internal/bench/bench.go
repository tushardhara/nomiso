// Package bench is the M2 retrieval benchmark (PRD section 12): fixed
// questions over the seeded dataset, run through store.Search exactly as
// search_brain runs it, scored against the entries that answer them.
//
// The questions and their answers live in testdata as JSON, embedded here so
// that `nomisod admin benchmark` can run them against a scratch database on
// the server shell. Results and the embeddings decision are in
// docs/M2-benchmark.md.
package bench

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// Query types.
const (
	// Keyword questions use the words of the entries that answer them.
	Keyword = "keyword"
	// Paraphrase questions are written in other words than the entries
	// that answer them (PRD 12: "written in different words from the
	// entries they should find"): none of their content words matches a
	// word of those entries as FTS5 would match it. The PRD rule is read on
	// these.
	Paraphrase = "paraphrase"
)

// Set is a benchmark: questions over one dataset, asked by one reader at one
// moment.
type Set struct {
	Dataset string `json:"dataset"`
	About   string `json:"about"`
	// Now is the clock the benchmark runs at: the dataset's dates are
	// fixed, and search_brain's recency boost counts the 7 days before now.
	Now string `json:"now"` // RFC 3339
	// Reader is who asks: search_brain shows the reader's own drafts too.
	Reader  string  `json:"reader"`
	Queries []Query `json:"queries"`
}

// Query is one question and its answer.
type Query struct {
	ID   string `json:"id"`
	Type string `json:"type"` // Keyword or Paraphrase
	Text string `json:"text"` // what is passed to search as the query
	// Thread is the expected thread (answer-key slug) of every entry in
	// Entries.
	Thread string `json:"thread"`
	// Entries are the answer-key keys of the entries that answer it: shared
	// entries only, at most 5, so that recall at 5 can reach 1.
	Entries []string `json:"entries"`
}

// MaxRelevant is the most entries a query may list as its answer.
const MaxRelevant = 5

//go:embed testdata/m2_queries.json
var m2JSON []byte

// Get returns the benchmark for a dataset.
func Get(dataset string) (Set, error) {
	switch dataset {
	case "m2":
		return Parse(m2JSON)
	}
	return Set{}, fmt.Errorf("bench: no benchmark for dataset %q (have: m2)", dataset)
}

// Parse reads a benchmark from JSON; unknown fields are refused.
func Parse(b []byte) (Set, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var s Set
	if err := dec.Decode(&s); err != nil {
		return Set{}, fmt.Errorf("bench: %w", err)
	}
	return s, nil
}

// Clock is the moment the benchmark runs at.
func (s Set) Clock() (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s.Now)
	if err != nil {
		return time.Time{}, fmt.Errorf("bench: now %q: %w", s.Now, err)
	}
	return t, nil
}

// Validate checks the benchmark against its dataset: every answer is a
// shared entry in the query's thread, and every query's type holds (Shared).
func (s Set) Validate(ds seed.Dataset) error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if s.Dataset != ds.Name {
		bad("benchmark is for dataset %q, not %q", s.Dataset, ds.Name)
	}
	if _, err := s.Clock(); err != nil {
		bad("%v", err)
	}
	if !slices.ContainsFunc(ds.Authors, func(a seed.Author) bool { return a.Name == s.Reader }) {
		bad("reader %q is not a dataset author", s.Reader)
	}
	key := ds.AnswerKey()
	entries := map[string]seed.KeyEntry{}
	for _, e := range key.Entries {
		entries[e.Key] = e
	}
	ids, texts := map[string]bool{}, map[string]bool{}
	for _, q := range s.Queries {
		before := len(errs)
		t := strings.ToLower(strings.TrimSpace(q.Text))
		switch {
		case q.ID == "" || ids[q.ID]:
			bad("query %q: id missing or repeated", q.ID)
		case t == "" || texts[t]:
			bad("query %s: text missing or repeated", q.ID)
		case q.Type != Keyword && q.Type != Paraphrase:
			bad("query %s: type %q", q.ID, q.Type)
		case len(q.Entries) == 0 || len(q.Entries) > MaxRelevant:
			bad("query %s: %d entries, want 1 to %d", q.ID, len(q.Entries), MaxRelevant)
		}
		ids[q.ID], texts[t] = true, true
		seen := map[string]bool{}
		for _, k := range q.Entries {
			e, ok := entries[k]
			switch {
			case !ok || seen[k]:
				bad("query %s: entry %q unknown or repeated", q.ID, k)
			case e.Outcome != seed.OutcomeShared:
				bad("query %s: entry %s is %s; only shared entries can be found", q.ID, k, e.Outcome)
			case e.Thread != q.Thread || q.Thread == "":
				bad("query %s: entry %s is in thread %q, not %q", q.ID, k, e.Thread, q.Thread)
			}
			seen[k] = true
		}
		if len(errs) > before {
			continue
		}
		shared := Shared(q.Text, ds, q.Entries)
		switch {
		case q.Type == Keyword && len(shared) == 0:
			bad("query %s: keyword, but none of its words is in its entries", q.ID)
		case q.Type == Paraphrase && len(shared) > 0:
			bad("query %s: paraphrase, but its entries have %q", q.ID, shared)
		}
	}
	return errors.Join(errs...)
}

// Shared returns the query's content words (store.ContentWords: common
// English words left out) that match a word of the given entries' title,
// body or detail as search would match them: FTS5 matches each query word
// as a prefix, so "plan" matches "plans" but "plans" does not match "plan".
// Entry text is split as FTS5's unicode61 tokenizer splits ASCII text, in
// lower case on anything but letters and digits.
func Shared(query string, ds seed.Dataset, keys []string) []string {
	var tokens []string
	for _, c := range ds.Captures {
		for _, e := range c.Entries {
			if slices.Contains(keys, e.Key) {
				tokens = append(tokens, strings.FieldsFunc(strings.ToLower(e.Title+"\n"+e.Body+"\n"+e.Detail), func(r rune) bool {
					return !unicode.IsLetter(r) && !unicode.IsDigit(r)
				})...)
			}
		}
	}
	var out []string
	for _, w := range store.ContentWords(query, 0) {
		if slices.ContainsFunc(tokens, func(t string) bool { return strings.HasPrefix(t, w) }) {
			out = append(out, w)
		}
	}
	return out
}
