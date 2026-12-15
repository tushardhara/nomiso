package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// Entry embeddings (migration 0014) and hybrid retrieval (open-source PRD
// section 5). The store never calls an embedding provider: job embed
// (internal/jobs) and search_brain (internal/mcpserver) do, and hand the
// vectors here. Only shared entries are embedded or compared, so a draft
// never reaches a provider and never comes back from the vector side.

// EmbedText is what is embedded for an entry: its title and body, each with
// runs of white space folded to one space, on two lines. Its fingerprint is
// stored beside the vector.
func EmbedText(title, body string) string {
	return strings.Join(strings.Fields(title), " ") + "\n" + strings.Join(strings.Fields(body), " ")
}

// Fingerprint is the hex sha256 of text.
func Fingerprint(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// EmbedItem is a shared entry to embed.
type EmbedItem struct {
	EntryID     int64
	Text        string // EmbedText
	Fingerprint string
}

// EntriesToEmbed returns up to limit shared entries with no vector from
// model at version, oldest first: never embedded, embedded by another model
// or version, or changed since (the trigger of migration 0014 deletes the
// vector of an entry whose title or body changes).
func (s *Store) EntriesToEmbed(ctx context.Context, model string, version, limit int) ([]EmbedItem, error) {
	if limit <= 0 {
		return nil, errors.New("store: entries to embed: limit must be positive")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id, e.title, e.body FROM entries e
		LEFT JOIN entry_embeddings v ON v.entry_id = e.id
		WHERE e.status = 'shared' AND (v.entry_id IS NULL OR v.model != ? OR v.version != ?)
		ORDER BY e.id LIMIT ?`, model, version, limit)
	if err != nil {
		return nil, fmt.Errorf("store: entries to embed: %w", err)
	}
	defer rows.Close()
	var out []EmbedItem
	for rows.Next() {
		var id int64
		var title, body string
		if err := rows.Scan(&id, &title, &body); err != nil {
			return nil, fmt.Errorf("store: entries to embed: %w", err)
		}
		t := EmbedText(title, body)
		out = append(out, EmbedItem{EntryID: id, Text: t, Fingerprint: Fingerprint(t)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: entries to embed: %w", err)
	}
	return out, nil
}

// SaveEmbeddings stores vecs[i] for items[i], from model at version, in one
// transaction, replacing any older vector. A vector is stored only if its
// entry is still shared and its text still has the item's fingerprint: one
// computed before a withdrawal or a correction is dropped, as job place
// drops a late answer. It returns how many were stored.
func (s *Store) SaveEmbeddings(ctx context.Context, model string, version int, items []EmbedItem, vecs [][]float32) (int, error) {
	if len(items) != len(vecs) {
		return 0, fmt.Errorf("store: save embeddings: %d items, %d vectors", len(items), len(vecs))
	}
	if model == "" || version < 1 {
		return 0, errors.New("store: save embeddings: model and version are required")
	}
	stored := 0
	now := s.Now()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		stored = 0
		for i, it := range items {
			if len(vecs[i]) == 0 {
				return fmt.Errorf("entry %d: empty vector", it.EntryID)
			}
			var status, title, body string
			err := tx.QueryRowContext(ctx, `SELECT status, title, body FROM entries WHERE id = ?`, it.EntryID).Scan(&status, &title, &body)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if status != StatusShared || Fingerprint(EmbedText(title, body)) != it.Fingerprint {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO entry_embeddings (entry_id, model, dim, version, fingerprint, vec, created)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (entry_id) DO UPDATE SET model = excluded.model, dim = excluded.dim, version = excluded.version,
					fingerprint = excluded.fingerprint, vec = excluded.vec, created = excluded.created`,
				it.EntryID, model, len(vecs[i]), version, it.Fingerprint, encodeVec(vecs[i]), now); err != nil {
				return fmt.Errorf("entry %d: %w", it.EntryID, err)
			}
			stored++
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("store: save embeddings: %w", err)
	}
	return stored, nil
}

func encodeVec(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

// dotBytes is the dot product of q and a vector stored by encodeVec, read
// in place.
func dotBytes(q []float32, b []byte) float32 {
	var s float32
	for i := range q {
		s += q[i] * math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return s
}

// QueryVector is a text's embedding with the model and version that made
// it: only vectors stored from the same model, version and length compare.
type QueryVector struct {
	Model   string
	Version int
	Vec     []float32 // unit length
}

// Neighbour is a shared entry near a query vector.
type Neighbour struct {
	EntryID  int64
	ThreadID int64   // 0: in no thread
	Score    float32 // cosine; a similarity, not a probability
}

// MaxVectorScan bounds the exact scan: at most this many vectors, the
// newest entries first, are compared per query.
// shortcut: older entries beyond it are found by FTS5 only; at 50,000 the
// scan took the time docs/retrieval-benchmark.md reports. Past that, an
// index (an SQLite vector extension) is the upgrade.
const MaxVectorScan = 50000

// nearest scans the vectors of qv's model, version and length for shared
// entries meeting where (conditions on entries e) and returns the n with
// the highest cosine, best first, ties by newer id.
func (s *Store) nearest(ctx context.Context, qv QueryVector, where []string, args []any, n int) ([]Neighbour, error) {
	if n <= 0 || len(qv.Vec) == 0 {
		return nil, nil
	}
	cond := append([]string{`v.model = ?`, `v.version = ?`, `v.dim = ?`, `e.status = 'shared'`}, where...)
	all := append([]any{qv.Model, qv.Version, len(qv.Vec)}, args...)
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id, COALESCE(e.thread_id, 0), v.vec
		FROM entry_embeddings v JOIN entries e ON e.id = v.entry_id
		WHERE `+strings.Join(cond, " AND ")+` ORDER BY v.entry_id DESC LIMIT ?`, append(all, MaxVectorScan)...)
	if err != nil {
		return nil, fmt.Errorf("store: nearest: %w", err)
	}
	defer rows.Close()
	top := make([]Neighbour, 0, n+1)
	var vec sql.RawBytes
	for rows.Next() {
		var nb Neighbour
		if err := rows.Scan(&nb.EntryID, &nb.ThreadID, &vec); err != nil {
			return nil, fmt.Errorf("store: nearest: %w", err)
		}
		if len(vec) != 4*len(qv.Vec) {
			continue
		}
		nb.Score = dotBytes(qv.Vec, vec)
		if len(top) == n && nb.Score <= top[n-1].Score {
			continue
		}
		i, _ := slices.BinarySearchFunc(top, nb.Score, func(a Neighbour, s float32) int {
			switch {
			case a.Score > s:
				return -1
			case a.Score < s:
				return 1
			}
			return -1 // an equal score already kept came from a newer id
		})
		top = slices.Insert(top, i, nb)
		if len(top) > n {
			top = top[:n]
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: nearest: %w", err)
	}
	return top, nil
}

// Hybrid retrieval settings. Each side offers HybridCandidates results;
// weighted reciprocal rank fusion (after Cormack, Clarke and Büttcher,
// SIGIR 2009) scores an entry 1/(RRFK + FTS5 rank) + HybridVectorWeight/
// (RRFK + vector rank) over the sides that returned it, so no bm25 or
// cosine value is compared with the other.
//
// Tuned on the dev teams only (internal/bench/heldout, fernway and
// saltmarsh, 24 queries) with nomic-embed-text on 15 Dec 2026, before any
// held-out scoring: grid RRFK in {10, 60} by weight in {1, 1.5, 2, 3, 5},
// highest dev MRR@10, a tie going to the lower weight. The textbook
// RRFK 60 with equal weights found a right entry in the top 5 for 20 of 24
// dev queries; these settings for 24 (docs/retrieval-benchmark.md).
const (
	HybridCandidates   = 50
	RRFK               = 10
	HybridVectorWeight = 3
)

// SearchHybrid is Search with a second, semantic side: the FTS5 results
// (ranked as Search ranks them) and the shared entries nearest qv, both
// under q's filters, fused by weighted reciprocal rank. An entry found only by its
// vector has no Snippet. With no vector it is Search; with no usable words
// in q.Text it ranks by vector alone. Drafts come from the FTS5 side only
// (the reader's own, as in Search): no draft has a vector.
func (s *Store) SearchHybrid(ctx context.Context, q SearchQuery, qv QueryVector) ([]Hit, error) {
	if len(qv.Vec) == 0 {
		return s.Search(ctx, q)
	}
	if q.Limit <= 0 {
		return nil, errors.New("store: search: limit must be positive")
	}
	where, args, err := q.filters()
	if err != nil {
		return nil, err
	}
	n := max(q.Limit, HybridCandidates)
	var fts []Hit
	if FTSQuery(q.Text) != "" {
		fq := q
		fq.Limit = n
		if fts, err = s.Search(ctx, fq); err != nil {
			return nil, err
		}
	}
	near, err := s.nearest(ctx, qv, where, args, n)
	if err != nil {
		return nil, err
	}
	type fused struct {
		id    int64
		score float64
	}
	byID := map[int64]*fused{}
	var order []*fused
	add := func(id int64, rank int, weight float64) {
		f := byID[id]
		if f == nil {
			f = &fused{id: id}
			byID[id] = f
			order = append(order, f)
		}
		f.score += weight / float64(RRFK+rank)
	}
	for i, h := range fts {
		add(h.ID, i+1, 1)
	}
	for i, nb := range near {
		add(nb.EntryID, i+1, HybridVectorWeight)
	}
	slices.SortStableFunc(order, func(a, b *fused) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		case b.id > a.id:
			return 1
		case b.id < a.id:
			return -1
		}
		return 0
	})
	if len(order) > q.Limit {
		order = order[:q.Limit]
	}
	hits := map[int64]Hit{}
	for _, h := range fts {
		hits[h.ID] = h
	}
	var missing []any
	for _, f := range order {
		if _, ok := hits[f.id]; !ok {
			missing = append(missing, f.id)
		}
	}
	if len(missing) > 0 {
		more, err := s.hits(ctx, `SELECT `+hitCols+`, ''
			FROM entries e JOIN people p ON p.id = e.author_id LEFT JOIN threads t ON t.id = e.thread_id
			WHERE `+strings.Join(where, " AND ")+` AND e.id IN (?`+strings.Repeat(", ?", len(missing)-1)+`)`,
			append(args, missing...))
		if err != nil {
			return nil, err
		}
		for _, h := range more {
			hits[h.ID] = h
		}
	}
	out := make([]Hit, 0, len(order))
	for _, f := range order {
		if h, ok := hits[f.id]; ok {
			out = append(out, h)
		}
	}
	return out, nil
}

// SearchVector ranks the shared entries meeting q's filters by cosine to qv
// alone, best first, at most q.Limit: the embeddings-only side, for the
// benchmark. q.Text is ignored.
func (s *Store) SearchVector(ctx context.Context, q SearchQuery, qv QueryVector) ([]Hit, error) {
	q.Text = ""
	return s.SearchHybrid(ctx, q, qv)
}

// ThreadScore is a thread near a vector: the best cosine among its shared
// entries, and that entry.
type ThreadScore struct {
	ThreadID int64
	EntryID  int64
	Score    float32
}

// NearestThreads returns up to n threads holding the shared entries
// nearest qv, best first, each with its best entry's cosine. Entry exclude
// (the entry being placed) is left out. It looks at the
// HybridCandidates nearest entries in a thread.
func (s *Store) NearestThreads(ctx context.Context, qv QueryVector, exclude int64, n int) ([]ThreadScore, error) {
	near, err := s.nearest(ctx, qv, []string{`e.thread_id IS NOT NULL`, `e.id != ?`}, []any{exclude}, HybridCandidates)
	if err != nil {
		return nil, err
	}
	var out []ThreadScore
	seen := map[int64]bool{}
	for _, nb := range near {
		if seen[nb.ThreadID] {
			continue
		}
		seen[nb.ThreadID] = true
		out = append(out, ThreadScore{ThreadID: nb.ThreadID, EntryID: nb.EntryID, Score: nb.Score})
		if len(out) == n {
			break
		}
	}
	return out, nil
}

// EmbeddingCount returns how many vectors are stored, for tests and the
// start-up line.
func (s *Store) EmbeddingCount(ctx context.Context) (int, error) {
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM entry_embeddings`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count embeddings: %w", err)
	}
	return n, nil
}
