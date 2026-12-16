package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/store"
)

// KindEmbed is job embed: store a vector for every shared entry that has
// none from the configured model (open-source PRD section 5). nomisod
// registers and schedules it only when hybrid retrieval is on
// (embed.Config.Hybrid); otherwise nothing is embedded or sent.
const KindEmbed = "embed"

// Limits of job embed.
const (
	// EmbedBatch is the most entries sent in one call.
	EmbedBatch = 32
	// EmbedBatchRunes caps one call's text: 32 entries at their longest
	// (140 + 1,500 characters) stay under it.
	EmbedBatchRunes = 64000
	// EmbedRunLimit is the most entries one run embeds; the next scheduled
	// run continues.
	EmbedRunLimit = 2000
	// EmbedEvery is how often the sweep is scheduled. A new entry is found
	// by FTS5 at once and by meaning within this time.
	EmbedEvery = 5 * time.Minute
)

// EmbedSchedule runs job embed every EmbedEvery.
func EmbedSchedule() Schedule { return Every(KindEmbed, EmbedEvery) }

// Embedder runs job embed.
type Embedder struct {
	Store *store.Store
	Embed embed.Embedder
	Logf  func(format string, args ...any)
}

// Handle is the job handler for KindEmbed. A provider error fails the run,
// which the queue retries; capture and search never wait on it. The daily
// cap (embed.ErrCapReached) ends the run without failing it: the scheduled
// runs continue once the day is over.
func (e *Embedder) Handle(ctx context.Context, _ Job) error {
	n, tokens, err := e.Sweep(ctx, EmbedRunLimit)
	if e.Logf != nil {
		if n > 0 {
			// Counts only: never a text.
			e.Logf("embed: %d entries embedded with %s (%d input tokens reported)", n, e.Embed.Model(), tokens)
		}
		if errors.Is(err, embed.ErrCapReached) {
			e.Logf("embed: stopped by the daily cap; search uses FTS5 for the entries not embedded yet: %v", err)
		}
	}
	if errors.Is(err, embed.ErrCapReached) {
		return nil
	}
	return err
}

// PlaceSemanticLimit is how many entries nearest in meaning job place adds
// to its FTS5 candidates.
const PlaceSemanticLimit = 4

// PlaceEmbedTimeout bounds job place's embedding call.
const PlaceEmbedTimeout = 30 * time.Second

// semantic embeds the entry being placed (and keeps its vector), then adds
// to in.Candidates up to PlaceSemanticLimit shared entries nearest in
// meaning that FTS5 did not already offer, from threads FTS5 did not
// already point at, and returns their threads for the thread list (open-
// source PRD 5, placement rule 2: candidates from FTS5 and semantic
// nearest neighbours). Any failure is logged and leaves the FTS5 candidates
// as they were: embeddings never block placement.
func (p *Placer) semantic(ctx context.Context, e store.PlaceSubject, in *placeInput) []int64 {
	if p.Embed == nil {
		return nil
	}
	text := store.EmbedText(e.Title, e.Body)
	ectx, cancel := context.WithTimeout(ctx, PlaceEmbedTimeout)
	defer cancel()
	vecs, _, err := p.Embed.Embed(ectx, []string{text})
	if err != nil {
		p.logf("place: entry %d: embedding failed, FTS5 candidates only: %v", e.ID, err)
		return nil
	}
	item := store.EmbedItem{EntryID: e.ID, Text: text, Fingerprint: store.Fingerprint(text)}
	if _, err := p.Store.SaveEmbeddings(ctx, p.Embed.Model(), embed.Version, []store.EmbedItem{item}, vecs); err != nil {
		p.logf("place: entry %d: %v", e.ID, err)
	}
	near, err := p.Store.NearestThreads(ctx, store.QueryVector{Model: p.Embed.Model(), Version: embed.Version, Vec: vecs[0]},
		e.ID, PlaceSemanticLimit+len(in.Candidates))
	if err != nil {
		p.logf("place: entry %d: %v", e.ID, err)
		return nil
	}
	entries, inThread := map[int64]bool{}, map[int64]bool{}
	for _, c := range in.Candidates {
		entries[c.ID], inThread[c.ThreadID] = true, true
	}
	var threads []int64
	for _, n := range near {
		if len(threads) == PlaceSemanticLimit {
			break
		}
		if entries[n.EntryID] || inThread[n.ThreadID] {
			continue
		}
		m, err := p.Store.PlaceSubject(ctx, n.EntryID)
		if err != nil || m.Status != store.StatusShared {
			continue
		}
		in.Candidates = append(in.Candidates, placeCandidate{ID: m.ID, Author: m.Author, Kind: m.Kind, Evidence: m.Evidence,
			Title: m.Title, Body: cutRunes(m.Body, store.MatchBodyRunes), ThreadID: m.ThreadID})
		threads = append(threads, m.ThreadID)
	}
	return threads
}

// Sweep embeds up to limit shared entries that have no current vector, in
// batches of at most EmbedBatch entries and EmbedBatchRunes characters,
// and returns how many vectors were stored and the input tokens the
// provider reported. A vector whose entry was withdrawn or corrected while
// the provider worked is dropped (store.SaveEmbeddings).
func (e *Embedder) Sweep(ctx context.Context, limit int) (stored int, tokens int64, err error) {
	model := e.Embed.Model()
	// Entries that keep being dropped (changed during each call) would
	// come back forever; the run stops after limit attempts either way.
	for tried := 0; tried < limit; {
		items, err := e.Store.EntriesToEmbed(ctx, model, embed.Version, min(EmbedBatch, limit-tried))
		if err != nil {
			return stored, tokens, fmt.Errorf("embed: %w", err)
		}
		if len(items) == 0 {
			return stored, tokens, nil
		}
		runes := 0
		for i, it := range items {
			if runes += utf8.RuneCountInString(it.Text); runes > EmbedBatchRunes && i > 0 {
				items = items[:i]
				break
			}
		}
		texts := make([]string, len(items))
		for i, it := range items {
			texts[i] = it.Text
		}
		vecs, u, err := e.Embed.Embed(ctx, texts)
		if err != nil {
			return stored, tokens, fmt.Errorf("embed %d entries: %w", len(items), err)
		}
		tokens += u.Tokens
		n, err := e.Store.SaveEmbeddings(ctx, model, embed.Version, items, vecs)
		if err != nil {
			return stored, tokens, fmt.Errorf("embed: %w", err)
		}
		stored += n
		tried += len(items)
	}
	return stored, tokens, nil
}
