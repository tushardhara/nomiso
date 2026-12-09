package seed

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/tushardhara/nomiso/internal/store"
)

// ErrNotSeeded means a database is not a scratch database holding only the
// dataset: harnesses that read the database as the dataset (the retrieval
// benchmark) refuse it, so they never run over a real team's entries.
var ErrNotSeeded = errors.New("the database does not hold only this dataset")

// Loaded is a database found to hold the dataset and nothing else.
type Loaded struct {
	// Unplaced: the dataset was loaded without threads and links (Options
	// Unplaced); any thread an entry is in now was given by job place.
	Unplaced bool
	// Entries maps the key of every entry the answer key lists as shared to
	// its id in this database.
	Entries map[string]int64
}

// Identify checks that the database holds the dataset and nothing else, and
// finds its entries. It writes nothing. It refuses (ErrNotSeeded) an empty
// database, one with anyone who is not a dataset author, one whose load did
// not finish, and one whose shared entries are not exactly the dataset's,
// matched by title (titles are unique in a dataset; ids differ after a
// forced load). Drafts are not compared: draft retention deletes the
// dataset's draft on a server with a real clock.
func Identify(ctx context.Context, st *store.Store, ds Dataset) (Loaded, error) {
	refuse := func(format string, args ...any) (Loaded, error) {
		return Loaded{}, fmt.Errorf("seed: dataset %s: %w: %s", ds.Name, ErrNotSeeded, fmt.Sprintf(format, args...))
	}
	people, err := st.People(ctx)
	if err != nil {
		return Loaded{}, fmt.Errorf("seed: %w", err)
	}
	if len(people) == 0 {
		return refuse("it has no people; load the dataset first")
	}
	for _, p := range people {
		if !slices.ContainsFunc(ds.Authors, func(a Author) bool { return a.Name == p.Name && a.Email == p.Email }) {
			return refuse("it has people who are not the dataset's authors")
		}
	}
	if len(people) != len(ds.Authors) {
		return refuse("some of the dataset's authors are missing")
	}
	var l Loaded
	placed, err := st.Audited(ctx, loadedAction, loadedTarget(ds.Name, false))
	if err != nil {
		return Loaded{}, fmt.Errorf("seed: %w", err)
	}
	if !placed {
		if l.Unplaced, err = st.Audited(ctx, loadedAction, loadedTarget(ds.Name, true)); err != nil {
			return Loaded{}, fmt.Errorf("seed: %w", err)
		}
		if !l.Unplaced {
			return refuse("its load did not finish")
		}
	}

	want := map[string]string{} // title -> key, shared entries only
	for _, e := range ds.AnswerKey().Entries {
		if e.Outcome == OutcomeShared {
			want[e.Title] = e.Key
		}
	}
	// Every shared entry, as a reader with no drafts sees them; one more
	// than the dataset has, to notice an extra one.
	hits, err := st.Search(ctx, store.SearchQuery{Limit: len(want) + 1})
	if err != nil {
		return Loaded{}, fmt.Errorf("seed: %w", err)
	}
	if len(hits) > len(want) {
		return refuse("it has more shared entries than the dataset's %d", len(want))
	}
	l.Entries = map[string]int64{}
	for _, h := range hits {
		k, ok := want[h.Title]
		if !ok {
			return refuse("shared entry %d is not in the dataset", h.ID)
		}
		l.Entries[k] = h.ID
	}
	if len(l.Entries) != len(want) {
		return refuse("%d of the dataset's %d shared entries are missing or were changed", len(want)-len(l.Entries), len(want))
	}
	return l, nil
}
