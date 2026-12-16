// Package placement measures job place on the fictional held-out teams
// (internal/bench/heldout) merged into one team, so one call sees about as
// many threads as a busy installation (8 teams of 6 threads: 48): what each
// call would send under an input policy (size, the caps' reservation, which
// threads are offered and whether the right one is among them), and, with a
// model, what it answers. It never applies an answer, so every policy sees
// the same database. Readiness PRD 2-4 (Nōmiso #362-#364).
package placement

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/bench/heldout"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// Policy is one way of building job place's input (jobs.Placer's knobs).
type Policy struct {
	Name               string
	ThreadLimit        int // recent open threads offered besides the candidates' and the hint's
	UnderstandingRunes int // of each thread's understanding
}

// Current is what job place sends today.
var Current = Policy{Name: "current", ThreadLimit: jobs.PlaceThreadLimit, UnderstandingRunes: store.PlaceUnderstandingRunes}

// Item is one placement to make: a shared entry in no thread.
type Item struct {
	Team, Split, Key string
	Tags             []string
	Gold             int64 // the right thread; 0 for a new topic
	Entry            int64
}

// Corpus is the merged teams in one database.
type Corpus struct {
	Items   []Item
	Threads int
}

// understandingLine is how much of an entry's body a synthetic
// understanding line carries.
const understandingLine = 200

// Load writes teams into st (a fresh database) as one team: each team's
// people get the team's name as a prefix, its withdrawals are made, and
// each thread gets a synthetic understanding, one cited line per shared
// entry, so the threads offered carry text the way refreshed ones do (the
// files have none). The placements are left shared in no thread.
func Load(ctx context.Context, st *store.Store, teams []heldout.Team) (Corpus, error) {
	var c Corpus
	for _, t := range teams {
		t = prefixed(t)
		l, err := heldout.Load(ctx, st, t)
		if err != nil {
			return c, err
		}
		if err := l.Withdraw(ctx, st); err != nil {
			return c, err
		}
		lines := map[string][]string{}
		for _, e := range t.Entries {
			if e.Status == heldout.Shared && e.Thread != "" {
				lines[e.Thread] = append(lines[e.Thread], fmt.Sprintf("- %s: %s [#%d]", e.Title, cut(e.Body, understandingLine), l.Entries[e.Key]))
			}
		}
		for _, th := range t.Threads {
			if len(lines[th.Slug]) == 0 {
				continue
			}
			if _, err := st.SetUnderstanding(ctx, store.Actor{Via: "job"}, l.Threads[th.Slug], strings.Join(lines[th.Slug], "\n")); err != nil {
				return c, fmt.Errorf("placement: %s: %w", t.Team, err)
			}
		}
		for _, p := range t.Placements {
			c.Items = append(c.Items, Item{Team: t.Team, Split: t.Split, Key: p.Key, Tags: p.Tags, Gold: l.Threads[p.Thread], Entry: l.Entries[p.Key]})
		}
		c.Threads += len(t.Threads)
	}
	return c, nil
}

// prefixed gives a team's people names of their own ("fernway-maya"), since
// teams share first names.
func prefixed(t heldout.Team) heldout.Team {
	name := func(a string) string { return t.Team + "-" + a }
	authors := make([]string, len(t.Authors))
	for i, a := range t.Authors {
		authors[i] = name(a)
	}
	entries := slices.Clone(t.Entries)
	for i := range entries {
		entries[i].Author = name(entries[i].Author)
	}
	places := slices.Clone(t.Placements)
	for i := range places {
		places[i].Author = name(places[i].Author)
	}
	t.Authors, t.Entries, t.Placements = authors, entries, places
	return t
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Outcome is one item under one policy.
type Outcome struct {
	Item
	Policy      string
	DataBytes   int   // the JSON data block
	Reserve     int64 // the caps' reservation without the output allowance
	Offered     int   // threads offered
	GoldOffered bool  // a known-thread item's right thread was offered
	// With a model:
	Asked     bool
	Placement string // existing, new or none
	ThreadID  int64
	Rejected  bool   // the answer failed the server's checks
	Failed    bool   // the call failed
	Reason    string // why, for a rejected answer (llm.OutputError's fixed text)
	In, Out   int64
	Took      time.Duration
}

// Right says whether the answer was the right one: the gold thread, or
// "new" for a new topic.
func (o Outcome) Right() bool {
	if o.Gold == 0 {
		return o.Placement == "new"
	}
	return o.Placement == "existing" && o.ThreadID == o.Gold
}

// Run builds each item's request under each policy and, with brain set, asks
// it. now times the calls (time.Now if nil).
func Run(ctx context.Context, st *store.Store, c Corpus, policies []Policy, brain llm.LLM, now func() time.Time) ([]Outcome, error) {
	if now == nil {
		now = time.Now
	}
	var out []Outcome
	for _, it := range c.Items {
		for _, pol := range policies {
			p := &jobs.Placer{Store: st, LLM: brain, ThreadLimit: pol.ThreadLimit, UnderstandingRunes: pol.UnderstandingRunes}
			start := now()
			a, err := p.Ask(ctx, it.Entry, "", brain == nil)
			if err != nil {
				return out, fmt.Errorf("placement: %s %s: %w", it.Team, it.Key, err)
			}
			o := Outcome{Item: it, Policy: pol.Name, DataBytes: len(a.Request.Input), Offered: len(a.Offered),
				Reserve: llm.Reservation(a.Request) - int64(a.Request.MaxTokens)}
			o.GoldOffered = it.Gold != 0 && slices.Contains(a.Offered, it.Gold)
			if brain != nil {
				o.Asked, o.Took = true, now().Sub(start)
				o.Placement, o.ThreadID, o.In, o.Out = a.Placement, a.ThreadID, a.Usage.InTokens, a.Usage.OutTokens
				o.Rejected = errors.Is(a.Err, llm.ErrBadOutput)
				o.Failed = a.Err != nil && !o.Rejected
				var oe *llm.OutputError
				if errors.As(a.Err, &oe) {
					o.Reason = oe.Reason
				}
			}
			out = append(out, o)
		}
	}
	return out, nil
}
