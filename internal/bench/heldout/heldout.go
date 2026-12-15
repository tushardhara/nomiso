// Package heldout is the public retrieval and placement benchmark for
// hybrid retrieval (open-source PRD section 7, "Benchmark harness"): six
// fictional teams, each in its own JSON file here, loaded into its own
// scratch database through the store's own functions, then scored for
// FTS5 only, embeddings only and hybrid on the same inputs.
//
// The teams are split by team, not by item: dev teams tune thresholds,
// held-out teams are scored with the thresholds frozen in thresholds.json.
// docs/retrieval-benchmark.md has the method and the results.
package heldout

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// Splits.
const (
	Dev     = "dev"
	Heldout = "heldout"
)

// Team is one fictional team's file.
type Team struct {
	Team       string      `json:"team"`
	Split      string      `json:"split"`
	Domain     string      `json:"domain"`
	Authors    []string    `json:"authors"` // Authors[0] asks every query
	Threads    []Thread    `json:"threads"`
	Entries    []Entry     `json:"entries"`
	Placements []Placement `json:"placements"`
	Queries    []Query     `json:"queries"`
}

// Thread is one of the team's threads.
type Thread struct {
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	Objective string `json:"objective"`
}

// Entry statuses in the files.
const (
	Shared    = "shared"
	Draft     = "draft"
	Withdrawn = "withdrawn"
)

// Entry is one corpus entry. A shared or withdrawn entry with a thread is
// put in it; a draft stays in no thread (Thread says what it is about); a
// withdrawn entry is withdrawn by its author after everything is embedded.
type Entry struct {
	Key      string `json:"key"`
	Author   string `json:"author"`
	Kind     string `json:"kind"`
	Evidence string `json:"evidence"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Thread   string `json:"thread"`
	Status   string `json:"status"`
}

// Placement is a new shared entry to place: Thread is the gold thread's
// slug, "" for a new topic no thread covers.
type Placement struct {
	Key      string   `json:"key"`
	Author   string   `json:"author"`
	Kind     string   `json:"kind"`
	Evidence string   `json:"evidence"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Thread   string   `json:"thread"`
	Tags     []string `json:"tags"`
}

// Query is a question the reader asks; Entries are the shared corpus
// entries that answer it, all in Thread.
type Query struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Entries []string `json:"entries"`
	Thread  string   `json:"thread"`
	Tags    []string `json:"tags"`
}

var (
	placementTags = []string{"keyword", "paraphrase", "near-neighbour", "collision", "novel", "duplicate", "contradiction", "noisy"}
	queryTags     = []string{"keyword", "paraphrase", "trap", "near-neighbour", "collision"}
)

//go:embed *.json
var files embed.FS

// Teams returns every team, dev teams first, each group by name.
func Teams() ([]Team, error) {
	names, err := fs.Glob(files, "*.json")
	if err != nil {
		return nil, err
	}
	var out []Team
	for _, n := range names {
		if n == "thresholds.json" {
			continue
		}
		b, err := files.ReadFile(n)
		if err != nil {
			return nil, err
		}
		t, err := Parse(b)
		if err != nil {
			return nil, fmt.Errorf("heldout: %s: %w", n, err)
		}
		if want := t.Team + ".json"; path.Base(n) != want {
			return nil, fmt.Errorf("heldout: %s holds team %q", n, t.Team)
		}
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Split != out[j].Split {
			return out[i].Split == Dev
		}
		return out[i].Team < out[j].Team
	})
	return out, nil
}

// Parse reads and validates one team; unknown fields are refused.
func Parse(b []byte) (Team, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var t Team
	if err := dec.Decode(&t); err != nil {
		return Team{}, err
	}
	return t, t.Validate()
}

// Validate checks the labels hold together: known authors, slugs and keys,
// drafts not by the reader, query answers that are shared corpus entries in
// the query's thread, known tags.
func (t Team) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if t.Team == "" || (t.Split != Dev && t.Split != Heldout) || len(t.Authors) < 2 || len(t.Threads) == 0 {
		bad("team, split (dev or heldout), at least 2 authors and a thread are required")
	}
	authors, slugs, keys := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, a := range t.Authors {
		authors[a] = true
	}
	for _, th := range t.Threads {
		if th.Slug == "" || slugs[th.Slug] || th.Title == "" || th.Objective == "" {
			bad("thread %q: slug missing or repeated, or no title or objective", th.Slug)
		}
		slugs[th.Slug] = true
	}
	thread := func(where, slug string, empty bool) {
		if (slug == "" && !empty) || (slug != "" && !slugs[slug]) {
			bad("%s: thread %q", where, slug)
		}
	}
	shared := map[string]string{} // key -> thread
	for _, e := range t.Entries {
		if e.Key == "" || keys[e.Key] || !authors[e.Author] || e.Title == "" || e.Body == "" {
			bad("entry %q: key missing or repeated, unknown author, or empty text", e.Key)
		}
		keys[e.Key] = true
		thread("entry "+e.Key, e.Thread, true)
		switch e.Status {
		case Shared:
			if e.Thread != "" {
				shared[e.Key] = e.Thread
			}
		case Draft:
			if e.Author == t.Authors[0] {
				bad("entry %s: a draft by the reader would be visible to the reader", e.Key)
			}
		case Withdrawn:
		default:
			bad("entry %s: status %q", e.Key, e.Status)
		}
	}
	for _, p := range t.Placements {
		if p.Key == "" || keys[p.Key] || !authors[p.Author] || p.Title == "" || p.Body == "" || len(p.Tags) == 0 {
			bad("placement %q: key missing or repeated, unknown author, empty text or no tag", p.Key)
		}
		keys[p.Key] = true
		thread("placement "+p.Key, p.Thread, true)
		for _, tag := range p.Tags {
			if !slices.Contains(placementTags, tag) {
				bad("placement %s: tag %q", p.Key, tag)
			}
		}
		if slices.Contains(p.Tags, "novel") != (p.Thread == "") {
			bad("placement %s: novel if and only if its thread is empty", p.Key)
		}
	}
	ids := map[string]bool{}
	for _, q := range t.Queries {
		if q.ID == "" || ids[q.ID] || q.Text == "" || len(q.Entries) == 0 || len(q.Tags) == 0 {
			bad("query %q: id missing or repeated, no text, answer or tag", q.ID)
		}
		ids[q.ID] = true
		thread("query "+q.ID, q.Thread, false)
		for _, k := range q.Entries {
			if shared[k] != q.Thread {
				bad("query %s: answer %s is not a shared entry in thread %s", q.ID, k, q.Thread)
			}
		}
		for _, tag := range q.Tags {
			if !slices.Contains(queryTags, tag) {
				bad("query %s: tag %q", q.ID, tag)
			}
		}
	}
	return errors.Join(errs...)
}

// Loaded is a team in its scratch database.
type Loaded struct {
	Team     Team
	Reader   store.Person
	Entries  map[string]int64 // corpus and placement keys to entry ids
	Threads  map[string]int64 // slugs to thread ids
	SlugOf   map[int64]string // thread ids to slugs
	Excluded map[int64]string // ids that must never be returned to the reader: drafts by others, withdrawn
}

// loadClock is the fixed time everything is written at.
var loadClock = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// Load writes the team into st (a fresh database) through the store's own
// functions: people, threads, the corpus (shared entries put in their
// threads, drafts saved unshared, entries to withdraw saved shared and put
// in their threads) and the placements (shared, in no thread). Withdrawals
// are left to Withdraw, so they can happen after embedding.
func Load(ctx context.Context, st *store.Store, t Team) (Loaded, error) {
	l := Loaded{Team: t, Entries: map[string]int64{}, Threads: map[string]int64{}, SlugOf: map[int64]string{}, Excluded: map[int64]string{}}
	people := map[string]store.Person{}
	for _, a := range t.Authors {
		p, err := st.AddPerson(ctx, a, a+"@example.com")
		if err != nil {
			return l, fmt.Errorf("heldout: %s: %w", t.Team, err)
		}
		people[a] = p
	}
	l.Reader = people[t.Authors[0]]
	server := store.Actor{Via: "admin"}
	for _, th := range t.Threads {
		got, err := st.CreateThread(ctx, server, store.NewThread{Title: th.Title, Objective: th.Objective})
		if err != nil {
			return l, fmt.Errorf("heldout: %s: thread %s: %w", t.Team, th.Slug, err)
		}
		l.Threads[th.Slug], l.SlugOf[got.ID] = got.ID, th.Slug
	}
	save := func(key, author string, share bool, e store.NewEntry) (int64, error) {
		consent := store.ConsentExplicit
		if !share {
			consent = store.ConsentNone
		}
		r, err := st.SaveCapture(ctx, store.NewCapture{PersonID: people[author].ID, Via: "mcp", Source: "claude-chat",
			Consent: consent, Share: share, IdempotencyKey: "heldout:" + t.Team + ":" + key, Entries: []store.NewEntry{e}})
		if err != nil {
			return 0, fmt.Errorf("heldout: %s: %s: %w", t.Team, key, err)
		}
		l.Entries[key] = r.Entries[0].ID
		return r.Entries[0].ID, nil
	}
	for _, e := range t.Entries {
		id, err := save(e.Key, e.Author, e.Status != Draft, store.NewEntry{Kind: e.Kind, Evidence: e.Evidence, Title: e.Title, Body: e.Body})
		if err != nil {
			return l, err
		}
		if e.Status == Draft {
			l.Excluded[id] = "draft by " + e.Author
			continue
		}
		if e.Thread != "" {
			if err := st.SetEntryThread(ctx, server, id, l.Threads[e.Thread]); err != nil {
				return l, fmt.Errorf("heldout: %s: %s: %w", t.Team, e.Key, err)
			}
		}
	}
	for _, p := range t.Placements {
		if _, err := save(p.Key, p.Author, true, store.NewEntry{Kind: p.Kind, Evidence: p.Evidence, Title: p.Title, Body: p.Body}); err != nil {
			return l, err
		}
	}
	return l, nil
}

// Withdraw withdraws the corpus entries marked withdrawn, by their authors.
func (l Loaded) Withdraw(ctx context.Context, st *store.Store) error {
	for _, e := range l.Team.Entries {
		if e.Status != Withdrawn {
			continue
		}
		p, err := st.PersonByName(ctx, e.Author)
		if err != nil {
			return err
		}
		if _, err := st.Withdraw(ctx, p.ID, l.Entries[e.Key], "mcp"); err != nil {
			return fmt.Errorf("heldout: %s: withdraw %s: %w", l.Team.Team, e.Key, err)
		}
		l.Excluded[l.Entries[e.Key]] = "withdrawn"
	}
	return nil
}
