package bench

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// RecentDays is search_brain's recency window: entries shared in the 7 days
// before now rank higher (mcpserver tools.go, PRD section 12).
const RecentDays = 7

// maxVisible bounds the listing of every entry the reader can see.
const maxVisible = 100000

// Report is one run of a benchmark.
type Report struct {
	Set      Set
	Visible  int // entries the reader can see
	Threads  int // threads those entries are in
	Outcomes []Outcome
	keys     map[int64]string
}

// Run asks every question in set through store.Search, with the arguments
// search_brain passes for a query alone (the reader, the text, limit 10, the
// recency window ending at the set's clock), and scores the results. ids
// maps the answer-key keys of the dataset's shared entries to their ids in
// st (seed.Identify, or seed.Load's result). Run writes nothing.
func Run(ctx context.Context, st *store.Store, set Set, ds seed.Dataset, ids map[string]int64) (Report, error) {
	return RunWith(ctx, st, set, ds, ids, st.Search)
}

// SearchFunc answers one benchmark question: store.Search, or a hybrid or
// vector search wrapped to the same shape (internal/bench/heldout).
type SearchFunc func(ctx context.Context, q store.SearchQuery) ([]store.Hit, error)

// RunWith is Run with each question answered by search instead of
// store.Search. The listing of what the reader can see still uses
// store.Search.
func RunWith(ctx context.Context, st *store.Store, set Set, ds seed.Dataset, ids map[string]int64, search SearchFunc) (Report, error) {
	if err := set.Validate(ds); err != nil {
		return Report{}, err
	}
	now, err := set.Clock()
	if err != nil {
		return Report{}, err
	}
	reader, err := st.PersonByName(ctx, set.Reader)
	if err != nil {
		return Report{}, fmt.Errorf("bench: reader %s: %w", set.Reader, err)
	}
	// Everything the reader can see, for each entry's thread and the
	// chance baselines.
	all, err := st.Search(ctx, store.SearchQuery{ReaderID: reader.ID, Limit: maxVisible})
	if err != nil {
		return Report{}, fmt.Errorf("bench: %w", err)
	}
	r := Report{Set: set, Visible: len(all), keys: map[int64]string{}}
	threadOf := map[int64]int64{}
	threads := map[int64]bool{}
	for _, h := range all {
		threadOf[h.ID] = h.ThreadID
		if h.ThreadID != 0 {
			threads[h.ThreadID] = true
		}
	}
	r.Threads = len(threads)
	for k, id := range ids {
		r.keys[id] = k
	}

	for _, q := range set.Queries {
		relevant, relThreads := map[int64]bool{}, map[int64]bool{}
		for _, k := range q.Entries {
			id, ok := ids[k]
			if _, visible := threadOf[id]; !ok || !visible {
				return Report{}, fmt.Errorf("bench: query %s: entry %s is not in the database or not visible to %s", q.ID, k, set.Reader)
			}
			relevant[id] = true
			if t := threadOf[id]; t != 0 {
				relThreads[t] = true
			}
		}
		hits, err := search(ctx, store.SearchQuery{ReaderID: reader.ID, Text: q.Text, Limit: Limit,
			RecentFrom: now.Add(-RecentDays * 24 * time.Hour)})
		if err != nil {
			return Report{}, fmt.Errorf("bench: query %s: %w", q.ID, err)
		}
		docs := make([]Doc, len(hits))
		for i, h := range hits {
			docs[i] = Doc{ID: h.ID, Thread: h.ThreadID}
		}
		o := Judge(docs, relevant, relThreads)
		o.Query = q
		o.Shared = Shared(q.Text, ds, q.Entries)
		inThread := 0
		for id, t := range threadOf {
			if relevant[id] || (t != 0 && relThreads[t]) {
				inThread++
			}
		}
		o.Chance = ChanceAny(r.Visible, inThread, Top)
		o.EntryChance = ChanceAny(r.Visible, len(relevant), Top)
		r.Outcomes = append(r.Outcomes, o)
	}
	return r, nil
}

// ByType summarises the outcomes of one query type; "" for all.
func (r Report) ByType(typ string) Summary {
	var os []Outcome
	for _, o := range r.Outcomes {
		if typ == "" || o.Query.Type == typ {
			os = append(os, o)
		}
	}
	return Summarize(os)
}

// Verdict is the PRD 12 rule read on the paraphrase questions, the ones
// "written in different words from the entries they should find".
func (r Report) Verdict() string {
	s := r.ByType(Paraphrase)
	word := "FAILS"
	if s.Passes() {
		word = "passes"
	}
	return fmt.Sprintf("PRD 12 rule (right entry or its thread in the top %d for at least %.0f%% of the questions in other words): %d of %d (%.0f%%), %s",
		Top, 100*PassMark, s.Pass, s.N, 100*s.PassRate(), word)
}

// Write prints the report: the summary by query type, the PRD verdict, and
// one line per question.
func (r Report) Write(w io.Writer) {
	fmt.Fprintf(w, "Retrieval benchmark, dataset %s: %d questions over %d entries in %d threads, asked as %s at %s\n",
		r.Set.Dataset, len(r.Outcomes), r.Visible, r.Threads, r.Set.Reader, r.Set.Now)
	fmt.Fprintf(w, "through store.Search as search_brain calls it (limit %d, recency boost for the %d days before).\n\n", Limit, RecentDays)
	r.WriteSummary(w)

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tRANK\tR@5\tR@10\tPASS\tTOP 5 (* right entry, + its thread)\tSHARED WORDS\tQUESTION")
	for _, o := range r.Outcomes {
		rank, pass := "-", "no"
		if o.Rank > 0 {
			rank = fmt.Sprint(o.Rank)
		}
		switch {
		case o.EntryHit():
			pass = "entry"
		case o.ThreadHit:
			pass = "thread"
		}
		shared := strings.Join(o.Shared, " ")
		if shared == "" {
			shared = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%d/%d\t%s\t%s\t%s\t%s\n", o.Query.ID, rank, o.Found5, o.Relevant, o.Found10, o.Relevant,
			pass, r.top(o), shared, o.Query.Text)
	}
	tw.Flush()
}

// WriteSummary prints the summary by query type and the PRD verdict.
func (r Report) WriteSummary(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TYPE\tQUESTIONS\tPASS@5\tCHANCE\tENTRY@5\tCHANCE\tRECALL@5\tRECALL@10\tMRR@10")
	for _, typ := range []string{Keyword, Paraphrase, ""} {
		s := r.ByType(typ)
		name := typ
		if typ == "" {
			name = "all"
		}
		fmt.Fprintf(tw, "%s\t%d\t%d (%.0f%%)\t%.0f%%\t%d (%.0f%%)\t%.0f%%\t%.2f\t%.2f\t%.2f\n", name, s.N,
			s.Pass, 100*s.PassRate(), 100*s.Chance, s.EntryHit, 100*s.EntryRate(), 100*s.EntryChance, s.Recall5, s.Recall10, s.MRR)
	}
	tw.Flush()
	fmt.Fprintln(w, "\nPASS@5: the right entry or its thread in the top 5 (PRD 12). ENTRY@5: a right entry in the top 5.")
	fmt.Fprintln(w, "CHANCE: the same for 5 entries drawn at random. MRR@10: 1/rank of the first right entry, 0 if none in the top 10.")
	fmt.Fprintf(w, "\n%s.\n\n", r.Verdict())
}

// top names the top 5 results by answer-key key, marked.
func (r Report) top(o Outcome) string {
	if len(o.Results) == 0 {
		return "(nothing matched)"
	}
	relevant := map[string]bool{}
	for _, k := range o.Query.Entries {
		relevant[k] = true
	}
	var parts []string
	for i, d := range o.Results {
		if i == Top {
			break
		}
		name, ok := r.keys[d.ID]
		if !ok {
			name = fmt.Sprintf("#%d", d.ID)
		}
		switch {
		case relevant[name]:
			name += "*"
		case d.Thread != 0 && o.Threads[d.Thread]:
			name += "+"
		}
		parts = append(parts, name)
	}
	return strings.Join(parts, " ")
}
