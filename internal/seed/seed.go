// Package seed loads a made-up dataset into a scratch database, for the M2
// retrieval benchmark and placement check (PR 17) and the M3 synthesis checks
// (PR 24). PRD section 18 describes the dataset: about 60 entries across 8
// threads from three fictional authors, with planted cases.
//
// The Go dataset is the source of truth. Its answer key (the expected thread
// of every entry, the expected links and the planted cases) is written to
// testdata as a golden file, so harnesses in other languages or other
// packages can read it without running Go.
//
// Loading is deterministic: every write goes through the store's own
// functions on a clock set to the dataset's times, so two loads into fresh
// databases are identical, row for row.
//
// The times are fixed (16 Nov to 3 Dec 2026). Harnesses use the store with
// a clock pinned near the end of the dataset, not a running nomisod: on a
// real clock, draft retention (14 days) deletes the dataset's draft at the
// first hourly run, and 7-day windows (the search recency boost, job review)
// see nothing.
package seed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/redact"
	"github.com/tushardhara/nomiso/internal/store"
)

// Dataset is a made-up team's research: who wrote what, when, through which
// tool, and what happened later. Fields marked "answer key" say what a
// perfect system would conclude; never pass them to a job under test.
type Dataset struct {
	Name     string
	About    string
	Start    string // RFC 3339; the authors are registered then
	Authors  []Author
	Threads  []ThreadLabel // answer key: the threads entries belong in
	Captures []Capture     // in time order
	Events   []Event       // in time order, applied after the captures
	Links    []LinkLabel   // answer key: relations between entries
	Planted  []Planted     // answer key: the PRD section 18 cases
}

// Author is a fictional team member.
type Author struct {
	Name, Email, Role string
}

// ThreadLabel is one expected thread.
type ThreadLabel struct {
	Slug, Title, Objective string
}

// Capture is one sync, paste or hook chunk with its entries.
type Capture struct {
	Key       string // unique in the dataset; the idempotency key is "seed:<dataset>:<Key>"
	Author    string
	At        string // RFC 3339
	Source    string // captures.source
	SourceRef string
	Share     bool // shared at once; false stores drafts (consent none)
	Entries   []Entry
}

// Entry is one entry as an assistant would submit it.
type Entry struct {
	Key                                 string // unique in the dataset
	Kind, Evidence, Title, Body, Detail string
	Thread                              string // answer key: expected thread slug, "" for none
}

// Event is something a person did after the captures.
type Event struct {
	At       string
	By       string
	Withdraw string // entry key: By withdraws their own entry (PRD 10.5 step 1)
	Confirm  string // entry key: By confirms a proposed decision
}

// LinkLabel is a relation between two entries. Seeded links are written to
// the database as the team and job place would have left them; the others
// are only expected, and are the planted cases a job must find.
type LinkLabel struct {
	From, To, Relation string
	Note               string
	// Seed is "human" (a person's link, created by By, confirmed), "ai" (a
	// proposal from job place, which By then confirmed or dismissed if State
	// says so) or "" (not written: the system has to find it).
	Seed string
	// State is a seeded link's state as the team left it. A link to or
	// from an entry the dataset withdraws is dismissed by that withdrawal
	// (PRD 10.5 step 2) when it is loaded: LinkState is the state after
	// loading.
	State   string
	By      string
	Planted string // the Planted case this link belongs to, if any
}

// Planted is one case from PRD section 18 (or an extra the later checks
// use), with what the system is expected to do about it.
type Planted struct {
	Case    string
	Entries []string
	Expect  string
}

// Entry outcomes after loading.
const (
	OutcomeShared    = "shared"
	OutcomeDraft     = "draft"
	OutcomeWithdrawn = "withdrawn"
	OutcomeRejected  = "rejected" // matched a secret pattern; never stored (PRD 10.3)
)

// Get returns a dataset by name.
func Get(name string) (Dataset, error) {
	switch name {
	case "m2":
		return M2(), nil
	}
	return Dataset{}, fmt.Errorf("seed: no dataset %q (have: m2)", name)
}

func (ds Dataset) captureKey(c Capture) string { return "seed:" + ds.Name + ":" + c.Key }

// entryRef locates an entry: its capture and its index there.
type entryRef struct {
	c *Capture
	e *Entry
}

func (ds Dataset) entries() map[string]entryRef {
	m := map[string]entryRef{}
	for i := range ds.Captures {
		c := &ds.Captures[i]
		for j := range c.Entries {
			m[c.Entries[j].Key] = entryRef{c, &c.Entries[j]}
		}
	}
	return m
}

// secretKinds are the credential kinds the server's patterns find in a
// capture (PRD 10.3; mcpserver checks the same fields): a match refuses the
// whole capture.
func secretKinds(c Capture) []string {
	parts := []string{c.SourceRef}
	for _, e := range c.Entries {
		parts = append(parts, e.Title, e.Body, e.Detail)
	}
	return redact.Kinds(strings.Join(parts, "\n"))
}

// Outcome is what becomes of an entry when the dataset is loaded.
func (ds Dataset) Outcome(key string) string {
	r, ok := ds.entries()[key]
	switch {
	case !ok:
		return ""
	case len(secretKinds(*r.c)) > 0:
		return OutcomeRejected
	case !r.c.Share:
		return OutcomeDraft
	}
	for _, ev := range ds.Events {
		if ev.Withdraw == key {
			return OutcomeWithdrawn
		}
	}
	return OutcomeShared
}

// LinkState is a seeded link's state after loading: its State, or
// dismissed if the dataset withdraws either end, since withdrawal dismisses
// every link of the entry (PRD 10.5 step 2). "" for a link that is not
// seeded.
func (ds Dataset) LinkState(l LinkLabel) string {
	if l.Seed == "" {
		return ""
	}
	if ds.Outcome(l.From) == OutcomeWithdrawn || ds.Outcome(l.To) == OutcomeWithdrawn {
		return store.LinkDismissed
	}
	return l.State
}

// placed reports whether loading puts the entry in its thread: shared
// entries (withdrawn ones were shared when placed), never drafts, which job
// place never sees (PRD 7.1).
func (ds Dataset) placed(key string) bool {
	r := ds.entries()[key]
	o := ds.Outcome(key)
	return r.e != nil && r.e.Thread != "" && (o == OutcomeShared || o == OutcomeWithdrawn)
}

// Entry limits and values (PRD section 6), as mcpserver checks them.
var (
	kinds     = []string{"finding", "hypothesis", "experiment", "decision", "question"}
	evidences = []string{"ai_suggestion", "external_claim", "observation", "tested"}
	sources   = []string{"claude-chat", "chatgpt", "claude-code", "codex", "web-paste", "cli"}
	relations = []string{store.RelSupports, store.RelContradicts, store.RelDuplicates, store.RelSupersedes, store.RelRelated}
)

// Validate checks the dataset is internally consistent and that every entry
// would pass the server's checks (kind, evidence, lengths), so loading fails
// only on a real store problem.
func (ds Dataset) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	start, err := time.Parse(time.RFC3339, ds.Start)
	if ds.Name == "" || err != nil {
		bad("dataset needs a name and an RFC 3339 start")
	}
	authors := map[string]bool{}
	for _, a := range ds.Authors {
		if !strings.HasPrefix(a.Name, "fictional-") || a.Email != a.Name+"@example.com" {
			bad("author %q: names start with fictional- and addresses are name@example.com", a.Name)
		}
		authors[a.Name] = true
	}
	slugs, threadTitles := map[string]bool{}, map[string]bool{}
	for _, th := range ds.Threads {
		t := strings.ToLower(th.Title)
		if th.Slug == "" || slugs[th.Slug] || threadTitles[t] || th.Title == "" || utf8.RuneCountInString(th.Title) > 140 || th.Objective == "" {
			bad("thread %q: needs a unique slug, a unique title of at most 140 characters and an objective", th.Slug)
		}
		slugs[th.Slug], threadTitles[t] = true, true
	}
	captureKeys, entryKeys, titles := map[string]bool{}, map[string]bool{}, map[string]bool{}
	prev := start
	for _, c := range ds.Captures {
		at, err := time.Parse(time.RFC3339, c.At)
		switch {
		case c.Key == "" || captureKeys[c.Key]:
			bad("capture %q: key missing or repeated", c.Key)
		case !authors[c.Author]:
			bad("capture %s: unknown author %q", c.Key, c.Author)
		case err != nil || at.Before(prev):
			bad("capture %s: time %q missing or out of order", c.Key, c.At)
		case !slices.Contains(sources, c.Source):
			bad("capture %s: source %q", c.Key, c.Source)
		case len(c.Entries) < 1 || len(c.Entries) > 10:
			bad("capture %s: %d entries, want 1 to 10", c.Key, len(c.Entries))
		}
		if err == nil {
			prev = at
		}
		captureKeys[c.Key] = true
		for _, e := range c.Entries {
			t := strings.ToLower(e.Title)
			switch {
			case e.Key == "" || entryKeys[e.Key]:
				bad("entry %q: key missing or repeated", e.Key)
			case titles[t]:
				bad("entry %s: title %q repeated (titles identify entries across loads)", e.Key, e.Title)
			case !slices.Contains(kinds, e.Kind) || !slices.Contains(evidences, e.Evidence):
				bad("entry %s: kind %q or evidence %q", e.Key, e.Kind, e.Evidence)
			case e.Title == "" || e.Body == "" || utf8.RuneCountInString(e.Title) > 140 ||
				utf8.RuneCountInString(e.Body) > 1500 || utf8.RuneCountInString(e.Detail) > 8000:
				bad("entry %s: title, body or detail empty or too long", e.Key)
			case e.Title != strings.Join(strings.Fields(e.Title), " ") || e.Body != strings.TrimSpace(e.Body) || e.Detail != strings.TrimSpace(e.Detail):
				bad("entry %s: text not trimmed as the server would store it", e.Key)
			case e.Thread != "" && !slugs[e.Thread]:
				bad("entry %s: unknown thread %q", e.Key, e.Thread)
			}
			entryKeys[e.Key], titles[t] = true, true
		}
	}
	refs := ds.entries()
	for _, ev := range ds.Events {
		at, err := time.Parse(time.RFC3339, ev.At)
		key := ev.Withdraw + ev.Confirm
		r, ok := refs[key]
		switch {
		case err != nil || !authors[ev.By] || (ev.Withdraw == "") == (ev.Confirm == "") || !ok:
			bad("event at %q: needs a time, a known person and one known entry", ev.At)
		case at.Before(mustTime(r.c.At)):
			bad("event on %s: before the entry was saved", key)
		case ev.Withdraw != "" && r.c.Author != ev.By:
			bad("event on %s: only the author withdraws an entry", key)
		case ev.Confirm != "" && (r.e.Kind != "decision" || !r.c.Share):
			bad("event on %s: only a shared decision is confirmed", key)
		}
	}
	links := map[string]bool{}
	for _, l := range ds.Links {
		id := l.From + " " + l.Relation + " " + l.To
		_, okFrom := refs[l.From]
		_, okTo := refs[l.To]
		switch {
		case !okFrom || !okTo || l.From == l.To || links[id]:
			bad("link %s: unknown, self or repeated", id)
		case !slices.Contains(relations, l.Relation):
			bad("link %s: relation %q", id, l.Relation)
		case l.Seed == "" && (l.State != "" || l.By != ""):
			bad("link %s: an expected link has no state or person", id)
		case l.Seed != "" && (!authors[l.By] || !slices.Contains([]string{"human", "ai"}, l.Seed)):
			bad("link %s: seed %q by %q", id, l.Seed, l.By)
		case l.Seed == "human" && l.State != store.LinkConfirmed:
			bad("link %s: a person's link is seeded confirmed", id)
		case l.Seed == "ai" && !slices.Contains([]string{store.LinkProposed, store.LinkConfirmed, store.LinkDismissed}, l.State):
			bad("link %s: state %q", id, l.State)
		case l.Seed != "" && (ds.Outcome(l.From) == OutcomeRejected || ds.Outcome(l.To) == OutcomeRejected ||
			ds.Outcome(l.From) == OutcomeDraft || ds.Outcome(l.To) == OutcomeDraft):
			bad("link %s: seeded links join shared entries", id)
		}
		links[id] = true
	}
	for _, p := range ds.Planted {
		for _, k := range p.Entries {
			if _, ok := refs[k]; !ok {
				bad("planted %s: unknown entry %q", p.Case, k)
			}
		}
	}
	return errors.Join(errs...)
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(fmt.Sprintf("seed: bad time %q", s))
	}
	return t
}

// Options change how Load writes the dataset.
type Options struct {
	// Force loads into a database that already has people who are not the
	// dataset's authors. Without it, such a database is refused.
	Force bool
	// Unplaced stores the people and entries only: no threads, no entry in
	// a thread, no links. That is the input for scoring job place (PRs 15
	// and 17), which must start from unplaced entries.
	Unplaced bool
}

// Result says what Load did.
type Result struct {
	Dataset string
	// AlreadyLoaded: the dataset was loaded before and nothing changed.
	AlreadyLoaded bool
	// Unplaced: the entries are in no thread and there are no links, from
	// this load or, with AlreadyLoaded, the earlier one.
	Unplaced bool
	People   int
	Captures int
	Entries  map[string]int64 // entry key -> entry id, for every stored entry
	Threads  map[string]int64 // slug -> thread id
	Links    int
	Rejected []Rejection
}

// Rejection is a capture the server's secret patterns refused (PRD 10.3).
type Rejection struct {
	Capture string
	Entries []string
	Kinds   []string
}

// ErrHasPeople refuses to load into a database that has people other than
// the dataset's authors: a real team's database is no place for made-up
// research.
var ErrHasPeople = errors.New("the database already has people who are not in the dataset")

// ErrPartlyLoaded means some of the dataset's authors exist but the load
// did not finish.
var ErrPartlyLoaded = errors.New("the dataset is partly loaded; start again from a fresh database file")

// Load writes the dataset through the store's functions, at the dataset's
// times. A second load finds it loaded and changes nothing. Writes are not
// one transaction: if a load fails part way, the database is left partly
// loaded and Load refuses it from then on. A finished load is recognised by
// an audit row, which retention removes 180 days after the dataset's dates;
// after that a second load is refused as partial, never repeated.
func Load(ctx context.Context, st *store.Store, ds Dataset, opts Options) (Result, error) {
	if err := ds.Validate(); err != nil {
		return Result{}, fmt.Errorf("seed: dataset %s: %w", ds.Name, err)
	}
	res := Result{Dataset: ds.Name, Entries: map[string]int64{}, Threads: map[string]int64{}}
	people, err := st.People(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("seed: %w", err)
	}
	ours, others := 0, 0
	for _, p := range people {
		if slices.ContainsFunc(ds.Authors, func(a Author) bool { return a.Name == p.Name || a.Email == p.Email }) {
			ours++
		} else {
			others++
		}
	}
	if ours > 0 {
		for _, unplaced := range []bool{false, true} {
			done, err := st.Audited(ctx, loadedAction, loadedTarget(ds.Name, unplaced))
			if err != nil {
				return Result{}, fmt.Errorf("seed: %w", err)
			}
			if done && ours == len(ds.Authors) {
				res.AlreadyLoaded, res.Unplaced = true, unplaced
				return res, nil
			}
		}
		return Result{}, fmt.Errorf("seed: dataset %s: %w", ds.Name, ErrPartlyLoaded)
	}
	res.Unplaced = opts.Unplaced
	if others > 0 && !opts.Force {
		return Result{}, fmt.Errorf("seed: dataset %s: %w (%d of them); use a scratch database, or force", ds.Name, ErrHasPeople, others)
	}

	var cur time.Time
	w := st.Clocked(func() time.Time { return cur })
	server := store.Actor{Via: "admin"}

	cur = mustTime(ds.Start)
	ids := map[string]store.Person{}
	for _, a := range ds.Authors {
		p, err := w.AddPerson(ctx, a.Name, a.Email)
		if err != nil {
			return Result{}, fmt.Errorf("seed: %w", err)
		}
		ids[a.Name] = p
		res.People++
	}
	byKey := map[string]ThreadLabel{}
	for _, th := range ds.Threads {
		byKey[th.Slug] = th
	}

	for _, c := range ds.Captures {
		cur = mustTime(c.At)
		if kinds := secretKinds(c); len(kinds) > 0 {
			rej := Rejection{Capture: c.Key, Kinds: kinds}
			for _, e := range c.Entries {
				rej.Entries = append(rej.Entries, e.Key)
			}
			res.Rejected = append(res.Rejected, rej)
			continue
		}
		nc := store.NewCapture{PersonID: ids[c.Author].ID, Via: "mcp", Source: c.Source, SourceRef: c.SourceRef,
			Consent: store.ConsentExplicit, Share: c.Share, IdempotencyKey: ds.captureKey(c)}
		switch {
		case !c.Share:
			nc.Consent = store.ConsentNone
		case c.Source == "claude-code" || c.Source == "codex":
			nc.Via, nc.Consent = "cli", store.ConsentStanding
		}
		for _, e := range c.Entries {
			nc.Entries = append(nc.Entries, store.NewEntry{Kind: e.Kind, Evidence: e.Evidence, Title: e.Title, Body: e.Body, Detail: e.Detail})
		}
		saved, err := w.SaveCapture(ctx, nc)
		if err != nil {
			return Result{}, fmt.Errorf("seed: capture %s: %w", c.Key, err)
		}
		res.Captures++
		for i, e := range c.Entries {
			res.Entries[e.Key] = saved.Entries[i].ID
			if opts.Unplaced || !ds.placed(e.Key) {
				continue
			}
			tid, ok := res.Threads[e.Thread]
			if !ok {
				th, err := w.CreateThread(ctx, server, store.NewThread{Title: byKey[e.Thread].Title, Objective: byKey[e.Thread].Objective})
				if err != nil {
					return Result{}, fmt.Errorf("seed: thread %s: %w", e.Thread, err)
				}
				tid = th.ID
				res.Threads[e.Thread] = tid
			}
			if err := w.SetEntryThread(ctx, server, saved.Entries[i].ID, tid); err != nil {
				return Result{}, fmt.Errorf("seed: place %s: %w", e.Key, err)
			}
		}
	}

	// Links, before the events: a link to an entry withdrawn later was made
	// while it was shared, and stays for withdrawal to deal with (PR 23).
	refs := ds.entries()
	if !opts.Unplaced {
		for _, l := range ds.Links {
			if l.Seed == "" {
				continue
			}
			cur = mustTime(refs[l.From].c.At)
			if to := mustTime(refs[l.To].c.At); to.After(cur) {
				cur = to
			}
			by := store.Actor{PersonID: ids[l.By].ID, Via: "web"}
			nl := store.NewLink{From: res.Entries[l.From], To: res.Entries[l.To], Relation: l.Relation, Origin: store.OriginHuman,
				State: store.LinkConfirmed, Note: l.Note}
			creator := by
			if l.Seed == "ai" {
				nl.Origin, nl.State, creator = store.OriginAI, store.LinkProposed, server
			}
			link, err := w.CreateLink(ctx, creator, nl)
			if err != nil {
				return Result{}, fmt.Errorf("seed: link %s %s %s: %w", l.From, l.Relation, l.To, err)
			}
			if l.State != link.State {
				if _, err := w.SetLinkState(ctx, by, link.ID, l.State); err != nil {
					return Result{}, fmt.Errorf("seed: link %s %s %s: %w", l.From, l.Relation, l.To, err)
				}
			}
			res.Links++
		}
	}

	for _, ev := range ds.Events {
		cur = mustTime(ev.At)
		p := ids[ev.By]
		switch {
		case ev.Withdraw != "":
			if _, err := w.WithdrawEntry(ctx, p.ID, res.Entries[ev.Withdraw], "mcp"); err != nil {
				return Result{}, fmt.Errorf("seed: withdraw %s: %w", ev.Withdraw, err)
			}
		case ev.Confirm != "":
			if _, err := w.ConfirmDecision(ctx, store.Actor{PersonID: p.ID, Via: "web"}, res.Entries[ev.Confirm]); err != nil {
				return Result{}, fmt.Errorf("seed: confirm %s: %w", ev.Confirm, err)
			}
		}
	}

	// The last write marks the load as finished.
	if err := w.AuditAction(ctx, server, loadedAction, loadedTarget(ds.Name, opts.Unplaced)); err != nil {
		return Result{}, fmt.Errorf("seed: %w", err)
	}
	return res, nil
}

// loadedAction is the audit action Load writes last, with loadedTarget as
// target: its presence means the load finished.
const loadedAction = "seed.loaded"

func loadedTarget(name string, unplaced bool) string {
	if unplaced {
		return name + " unplaced"
	}
	return name
}

// Key is the answer key: what a perfect system would conclude from the
// dataset. It is written to testdata/<name>_answer_key.json.
type Key struct {
	Dataset string       `json:"dataset"`
	About   string       `json:"about"`
	Counts  KeyCounts    `json:"counts"`
	Threads []KeyThread  `json:"threads"`
	Entries []KeyEntry   `json:"entries"`
	Links   []KeyLink    `json:"links"`
	Planted []KeyPlanted `json:"planted"`
}

// KeyCounts are the totals a load must reproduce.
type KeyCounts struct {
	Entries   int `json:"entries"`   // in the dataset
	Stored    int `json:"stored"`    // rows in entries after loading
	Shared    int `json:"shared"`    // status shared
	Drafts    int `json:"drafts"`    // status draft
	Withdrawn int `json:"withdrawn"` // status withdrawn
	Rejected  int `json:"rejected"`  // refused by the secret patterns
	Threads   int `json:"threads"`
	Placed    int `json:"placed"`   // entries with a thread after loading
	NoThread  int `json:"noThread"` // shared entries that belong in no thread
	Seeded    int `json:"seededLinks"`
	Expected  int `json:"expectedLinks"` // links the system has to find
}

// KeyThread is an expected thread with the entries in it.
type KeyThread struct {
	Slug      string   `json:"slug"`
	FreshID   int64    `json:"freshId"` // its id after a placed load into an empty database
	Title     string   `json:"title"`
	Objective string   `json:"objective"`
	Entries   []string `json:"entries"` // keys of the entries that belong in it, drafts included
}

// KeyEntry is one entry's expected outcome. Titles are unique, so a harness
// can find an entry's id by title in any database the dataset was loaded
// into; FreshID is the id in an empty one.
type KeyEntry struct {
	Key     string `json:"key"`
	FreshID int64  `json:"freshId,omitempty"` // its id after loading into an empty database; 0 if rejected
	Author  string `json:"author"`
	Title   string `json:"title"`
	Thread  string `json:"thread"`  // expected thread slug, "" for none
	Outcome string `json:"outcome"` // shared, draft, withdrawn or rejected
	Placed  bool   `json:"placed"`  // in its thread after a (placed) load
}

// KeyLink is a relation between two entries.
type KeyLink struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"`
	Seeded   string `json:"seeded,omitempty"` // human or ai: written by the load
	State    string `json:"state,omitempty"`  // seeded links: state after loading
	Planted  string `json:"planted,omitempty"`
}

// KeyPlanted is one planted case.
type KeyPlanted struct {
	Case    string   `json:"case"`
	Entries []string `json:"entries"`
	Expect  string   `json:"expect"`
}

// AnswerKey derives the answer key from the dataset.
func (ds Dataset) AnswerKey() Key {
	k := Key{Dataset: ds.Name, About: ds.About}
	members := map[string][]string{}
	threadIDs := map[string]int64{}
	var nextID int64
	for _, c := range ds.Captures {
		for _, e := range c.Entries {
			o := ds.Outcome(e.Key)
			ke := KeyEntry{Key: e.Key, Author: c.Author, Title: e.Title, Thread: e.Thread, Outcome: o, Placed: ds.placed(e.Key)}
			if o != OutcomeRejected {
				nextID++
				ke.FreshID = nextID
			}
			if _, ok := threadIDs[e.Thread]; ke.Placed && !ok {
				threadIDs[e.Thread] = int64(len(threadIDs) + 1)
			}
			k.Entries = append(k.Entries, ke)
			k.Counts.Entries++
			switch o {
			case OutcomeShared:
				k.Counts.Shared++
				if e.Thread == "" {
					k.Counts.NoThread++
				}
			case OutcomeDraft:
				k.Counts.Drafts++
			case OutcomeWithdrawn:
				k.Counts.Withdrawn++
			case OutcomeRejected:
				k.Counts.Rejected++
			}
			if ke.Placed {
				k.Counts.Placed++
			}
			if e.Thread != "" {
				members[e.Thread] = append(members[e.Thread], e.Key)
			}
		}
	}
	k.Counts.Stored = k.Counts.Shared + k.Counts.Drafts + k.Counts.Withdrawn
	for _, th := range ds.Threads {
		k.Threads = append(k.Threads, KeyThread{Slug: th.Slug, FreshID: threadIDs[th.Slug], Title: th.Title, Objective: th.Objective,
			Entries: members[th.Slug]})
	}
	k.Counts.Threads = len(ds.Threads)
	for _, l := range ds.Links {
		k.Links = append(k.Links, KeyLink{From: l.From, To: l.To, Relation: l.Relation, Seeded: l.Seed, State: ds.LinkState(l),
			Planted: l.Planted})
		if l.Seed != "" {
			k.Counts.Seeded++
		} else {
			k.Counts.Expected++
		}
	}
	for _, p := range ds.Planted {
		es := slices.Clone(p.Entries)
		sort.Strings(es)
		k.Planted = append(k.Planted, KeyPlanted{Case: p.Case, Entries: es, Expect: p.Expect})
	}
	return k
}
