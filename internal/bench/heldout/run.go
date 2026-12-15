package heldout

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"time"

	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/store"
)

// Retrieval methods, compared on the same inputs.
const (
	FTS    = "fts"    // store.Search, as search_brain runs it today
	Vector = "vector" // embeddings only (store.SearchVector)
	Hybrid = "hybrid" // store.SearchHybrid: reciprocal rank fusion of both
)

// Modes lists the methods in report order.
var Modes = []string{FTS, Vector, Hybrid}

// Limit is how many results a query asks for, as search_brain by default.
const Limit = 10

// QueryOutcome is one query under one method.
type QueryOutcome struct {
	Team, Split, ID string
	Tags            []string
	Mode            string
	EntryRank       int // rank of the first right entry, 0 if not in the top Limit
	ThreadRank      int // rank of the first result in the right thread, 0 if none
	Leaks           int // drafts by others or withdrawn entries returned (must be 0)
	Search          time.Duration
}

// PlaceSignals is what each method says about one placement, before any
// threshold.
type PlaceSignals struct {
	Team, Split, Key string
	Tags             []string
	Gold             int64   // gold thread id, 0 for a new topic
	FTS              []int64 // threads of the entry's FTS5 matches (store.EntryMatches), best first
	Vector           []int64 // threads by their nearest entry's cosine, best first
	VectorScore      []float32
	Hybrid           []int64 // reciprocal rank fusion of the two
}

// Top1Score is the vector side's best cosine, 0 with no vector neighbour.
func (p PlaceSignals) Top1Score() float32 {
	if len(p.VectorScore) == 0 {
		return 0
	}
	return p.VectorScore[0]
}

// HybridScore is the cosine of the hybrid top thread's nearest entry, 0 if
// the vector side did not rank it.
func (p PlaceSignals) HybridScore() float32 {
	if len(p.Hybrid) == 0 {
		return 0
	}
	if i := slices.Index(p.Vector, p.Hybrid[0]); i >= 0 {
		return p.VectorScore[i]
	}
	return 0
}

// Agree reports whether FTS5 and the vector side have the same top thread.
func (p PlaceSignals) Agree() bool {
	return len(p.FTS) > 0 && len(p.Vector) > 0 && p.FTS[0] == p.Vector[0]
}

// Ranked returns a method's thread ranking.
func (p PlaceSignals) Ranked(mode string) []int64 {
	switch mode {
	case FTS:
		return p.FTS
	case Vector:
		return p.Vector
	}
	return p.Hybrid
}

// Results is one run over some teams with one embedder.
type Results struct {
	Model    string
	Dim      int
	Queries  []QueryOutcome
	Places   []PlaceSignals
	Embed    []time.Duration // one query embedding call each
	Tokens   int64           // input tokens the provider reported, all calls
	Calls    int             // embedding calls, all
	Entries  int             // entries embedded by job embed
	Withdrew int             // vectors deleted by withdrawal (must equal the withdrawn entries embedded)
}

// counting wraps an embedder to count calls and tokens.
type counting struct {
	embed.Embedder
	r *Results
}

func (c counting) Embed(ctx context.Context, texts []string) ([][]float32, embed.Usage, error) {
	v, u, err := c.Embedder.Embed(ctx, texts)
	c.r.Calls++
	c.r.Tokens += u.Tokens
	return v, u, err
}

// Run loads each team into its own database under dir, embeds every shared
// entry with job embed's Sweep, withdraws the withdrawn entries, then asks
// every query and places every placement under each method.
func Run(ctx context.Context, dir string, teams []Team, e embed.Embedder) (Results, error) {
	r := Results{Model: e.Model()}
	ce := counting{Embedder: e, r: &r}
	for _, t := range teams {
		if err := runTeam(ctx, filepath.Join(dir, t.Team+".db"), t, ce, &r); err != nil {
			return r, err
		}
	}
	r.Dim = e.Dim()
	return r, nil
}

func runTeam(ctx context.Context, dbPath string, t Team, e counting, r *Results) error {
	st, err := store.Open(ctx, dbPath, store.WithClock(func() time.Time { return loadClock }))
	if err != nil {
		return err
	}
	defer st.Close()
	l, err := Load(ctx, st, t)
	if err != nil {
		return err
	}
	n, _, err := (&jobs.Embedder{Store: st, Embed: e}).Sweep(ctx, jobs.EmbedRunLimit)
	if err != nil {
		return fmt.Errorf("heldout: %s: %w", t.Team, err)
	}
	r.Entries += n
	before, err := st.EmbeddingCount(ctx)
	if err != nil {
		return err
	}
	if err := l.Withdraw(ctx, st); err != nil {
		return err
	}
	after, err := st.EmbeddingCount(ctx)
	if err != nil {
		return err
	}
	r.Withdrew += before - after
	model := e.Model()

	for _, q := range t.Queries {
		start := time.Now()
		vecs, _, err := e.Embed(ctx, []string{q.Text})
		if err != nil {
			return fmt.Errorf("heldout: %s %s: %w", t.Team, q.ID, err)
		}
		r.Embed = append(r.Embed, time.Since(start))
		qv := store.QueryVector{Model: model, Version: embed.Version, Vec: vecs[0]}
		sq := store.SearchQuery{ReaderID: l.Reader.ID, Text: q.Text, Limit: Limit, RecentFrom: loadClock.Add(-7 * 24 * time.Hour)}
		right := map[int64]bool{}
		for _, k := range q.Entries {
			right[l.Entries[k]] = true
		}
		gold := l.Threads[q.Thread]
		for _, mode := range Modes {
			start := time.Now()
			var hits []store.Hit
			switch mode {
			case FTS:
				hits, err = st.Search(ctx, sq)
			case Vector:
				hits, err = st.SearchVector(ctx, sq, qv)
			case Hybrid:
				hits, err = st.SearchHybrid(ctx, sq, qv)
			}
			if err != nil {
				return fmt.Errorf("heldout: %s %s %s: %w", t.Team, q.ID, mode, err)
			}
			o := QueryOutcome{Team: t.Team, Split: t.Split, ID: q.ID, Tags: q.Tags, Mode: mode, Search: time.Since(start)}
			for i, h := range hits {
				if right[h.ID] && o.EntryRank == 0 {
					o.EntryRank = i + 1
				}
				if h.ThreadID == gold && o.ThreadRank == 0 {
					o.ThreadRank = i + 1
				}
				if _, bad := l.Excluded[h.ID]; bad {
					o.Leaks++
				}
			}
			r.Queries = append(r.Queries, o)
		}
	}

	// Placements: the same text job embed embedded, embedded again in one
	// call (the models used are deterministic), compared with every other
	// shared entry's vector; the entry itself is excluded, and no other
	// placement is in a thread, so none votes.
	texts := make([]string, len(t.Placements))
	for i, p := range t.Placements {
		texts[i] = store.EmbedText(p.Title, p.Body)
	}
	vecs, _, err := e.Embed(ctx, texts)
	if err != nil {
		return fmt.Errorf("heldout: %s placements: %w", t.Team, err)
	}
	for i, p := range t.Placements {
		id := l.Entries[p.Key]
		ps := PlaceSignals{Team: t.Team, Split: t.Split, Key: p.Key, Tags: p.Tags, Gold: l.Threads[p.Thread]}
		matches, err := st.EntryMatches(ctx, id, store.PlaceMatchLimit)
		if err != nil {
			return err
		}
		for _, m := range matches {
			if m.ThreadID != 0 && !slices.Contains(ps.FTS, m.ThreadID) {
				ps.FTS = append(ps.FTS, m.ThreadID)
			}
		}
		near, err := st.NearestThreads(ctx, store.QueryVector{Model: model, Version: embed.Version, Vec: vecs[i]}, id, len(t.Threads))
		if err != nil {
			return err
		}
		for _, n := range near {
			ps.Vector, ps.VectorScore = append(ps.Vector, n.ThreadID), append(ps.VectorScore, n.Score)
		}
		ps.Hybrid = fuse(ps.FTS, ps.Vector)
		r.Places = append(r.Places, ps)
	}
	return nil
}

// fuse ranks threads by the weighted reciprocal rank fusion of
// store.SearchHybrid (store.RRFK, store.HybridVectorWeight); ties go to the
// better vector rank, then the better FTS5 rank.
func fuse(fts, vec []int64) []int64 {
	score := map[int64]float64{}
	var ids []int64
	for side, list := range [][]int64{fts, vec} {
		weight := 1.0
		if side == 1 {
			weight = store.HybridVectorWeight
		}
		for i, id := range list {
			if _, ok := score[id]; !ok {
				ids = append(ids, id)
			}
			score[id] += weight / float64(store.RRFK+i+1)
		}
	}
	rank := func(list []int64, id int64) int {
		if i := slices.Index(list, id); i >= 0 {
			return i
		}
		return math.MaxInt
	}
	slices.SortStableFunc(ids, func(a, b int64) int {
		switch {
		case score[a] > score[b]:
			return -1
		case score[a] < score[b]:
			return 1
		case rank(vec, a) != rank(vec, b):
			return rank(vec, a) - rank(vec, b)
		}
		return rank(fts, a) - rank(fts, b)
	})
	return ids
}
