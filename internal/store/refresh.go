package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
)

// What job refresh (PRD 7.2) reads and writes. As for job place, everything
// here reads shared entries only, never through visibleTo: a draft is
// visible to its author, and job refresh must never send one to a model
// (PRD 7.1, 10.4), nor a withdrawn entry.

// RefreshJobKind is job refresh's kind in the jobs table (jobs.KindRefresh).
// Its payload names the thread: {"thread_id": N}.
const RefreshJobKind = "refresh"

// RefreshEntry is one entry job refresh may use: shared and in the thread.
type RefreshEntry struct {
	ID       int64  `json:"id"`
	Author   string `json:"author"`
	Kind     string `json:"kind"`
	Evidence string `json:"evidence"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Detail   string `json:"detail"`
	SharedAt string `json:"shared_at"`
	// Confirmed: a decision a person confirmed (confirmed_by set).
	Confirmed bool `json:"confirmed"`
	// Resolved: a question marked resolved.
	Resolved     bool  `json:"resolved"`
	SupersededBy int64 `json:"superseded_by"` // 0 if not superseded
}

// Digest identifies what the entry says now: SHA-256 of its fields, cut to
// 128 bits, in hex. A correction, a supersede, a confirmation or a change of
// author changes it; it carries no text (migration 0010).
func (e RefreshEntry) Digest() string {
	b, err := json.Marshal(e)
	if err != nil {
		panic(err) // strings, ints and bools always encode
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// Digests maps each entry's id to its Digest.
func Digests(entries []RefreshEntry) map[int64]string {
	out := make(map[int64]string, len(entries))
	for _, e := range entries {
		out[e.ID] = e.Digest()
	}
	return out
}

// RefreshLink is a link between two of a thread's RefreshEntries, proposed or
// confirmed.
type RefreshLink struct {
	From, To int64
	Relation string
	Origin   string
	State    string
	Note     string
}

// RefreshSubject is a thread as job refresh reads it.
type RefreshSubject struct {
	Thread
	// Seen is refresh_seen: entry id to the Digest the thread's last
	// refresh read. Empty before the first refresh.
	Seen map[int64]string
	// Entries are the thread's shared entries (never a draft or a
	// withdrawn one), oldest first by shared_at, then id.
	Entries []RefreshEntry
	// Links are the proposed and confirmed links whose two ends are both in
	// Entries, oldest first.
	Links []RefreshLink
}

// RefreshSubject reads a thread for job refresh. An unknown thread is
// ErrNotFound. The reads are not one transaction: ApplyRefresh checks again,
// in its own, that the entries and the understanding are as read here.
func (s *Store) RefreshSubject(ctx context.Context, threadID int64) (RefreshSubject, error) {
	var sub RefreshSubject
	var seen sql.NullString
	err := scanThread(s.DB.QueryRowContext(ctx, `SELECT `+threadCols+`, t.refresh_seen FROM threads t WHERE t.id = ?`, threadID),
		&sub.Thread, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return RefreshSubject{}, ErrNotFound
	}
	if err != nil {
		return RefreshSubject{}, fmt.Errorf("store: refresh subject %d: %w", threadID, err)
	}
	if sub.Seen, err = decodeSeen(seen); err != nil {
		return RefreshSubject{}, fmt.Errorf("store: refresh subject %d: %w", threadID, err)
	}
	if sub.Entries, err = refreshEntries(ctx, s.DB, threadID); err != nil {
		return RefreshSubject{}, fmt.Errorf("store: refresh subject %d: %w", threadID, err)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT l.from_entry, l.to_entry, l.relation, l.origin, l.state, COALESCE(l.note, '')
		FROM links l JOIN entries a ON a.id = l.from_entry JOIN entries b ON b.id = l.to_entry
		WHERE a.status = 'shared' AND b.status = 'shared' AND a.thread_id = ? AND b.thread_id = ?
			AND l.state IN ('proposed', 'confirmed')
		ORDER BY l.id`, threadID, threadID)
	if err != nil {
		return RefreshSubject{}, fmt.Errorf("store: refresh subject %d: links: %w", threadID, err)
	}
	defer rows.Close()
	sub.Links = []RefreshLink{}
	for rows.Next() {
		var l RefreshLink
		if err := rows.Scan(&l.From, &l.To, &l.Relation, &l.Origin, &l.State, &l.Note); err != nil {
			return RefreshSubject{}, fmt.Errorf("store: refresh subject %d: links: %w", threadID, err)
		}
		sub.Links = append(sub.Links, l)
	}
	if err := rows.Err(); err != nil {
		return RefreshSubject{}, fmt.Errorf("store: refresh subject %d: links: %w", threadID, err)
	}
	return sub, nil
}

// querier is what refreshEntries needs of a *sql.DB or a *sql.Tx.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// refreshEntries lists a thread's shared entries, oldest first.
func refreshEntries(ctx context.Context, q querier, threadID int64) ([]RefreshEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT e.id, p.name, e.kind, e.evidence, e.title, e.body, COALESCE(e.detail, ''),
			COALESCE(e.shared_at, ''), e.confirmed_by IS NOT NULL, e.resolved, COALESCE(e.superseded_by, 0)
		FROM entries e JOIN people p ON p.id = e.author_id
		WHERE e.thread_id = ? AND e.status = 'shared'
		ORDER BY e.shared_at, e.id`, threadID)
	if err != nil {
		return nil, fmt.Errorf("entries: %w", err)
	}
	defer rows.Close()
	out := []RefreshEntry{}
	for rows.Next() {
		var e RefreshEntry
		if err := rows.Scan(&e.ID, &e.Author, &e.Kind, &e.Evidence, &e.Title, &e.Body, &e.Detail, &e.SharedAt,
			&e.Confirmed, &e.Resolved, &e.SupersededBy); err != nil {
			return nil, fmt.Errorf("entries: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("entries: %w", err)
	}
	return out, nil
}

func decodeSeen(v sql.NullString) (map[int64]string, error) {
	out := map[int64]string{}
	if !v.Valid {
		return out, nil
	}
	var raw map[string]string
	if err := json.Unmarshal([]byte(v.String), &raw); err != nil {
		return nil, fmt.Errorf("refresh_seen: %w", err)
	}
	for k, d := range raw {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("refresh_seen: key %q", k)
		}
		out[id] = d
	}
	return out, nil
}

func encodeSeen(m map[int64]string) (string, error) {
	raw := make(map[string]string, len(m))
	for id, d := range m {
		raw[strconv.FormatInt(id, 10)] = d
	}
	b, err := json.Marshal(raw) // keys sorted
	return string(b), err
}

// Refresh is job refresh's result for one thread, checked against what the
// job read (RefreshSubject).
type Refresh struct {
	ThreadID int64
	// Was is the understanding the job read, and Basis the Digests of the
	// thread's entries when it read them. If either differs now, the thread
	// changed while the model worked and nothing is written.
	Was   string
	Basis map[int64]string
	// Understanding is the new understanding_md.
	Understanding string
	// Seen is what Understanding covers, stored as refresh_seen. The thread
	// stays stale unless Seen equals Basis (every entry covered as it is
	// now); a refresh that sent only part of a large thread leaves it
	// stale.
	Seen map[int64]string
	// Links are proposed from From to To, each stored as an AI proposal.
	Links []NewLink
}

// RefreshResult is what ApplyRefresh did.
type RefreshResult struct {
	// Applied is false when the thread changed while the model worked: an
	// entry joined, left, was corrected, superseded or withdrawn, or another
	// refresh wrote the understanding. Nothing was written then, and the
	// thread stays stale.
	Applied bool
	Rev     int  // the revision saved (the replaced understanding), 0 if none
	Stale   bool // the thread is still stale (Seen did not cover every entry)
	Links   []Link
	// Skipped counts links not stored: a link between the same two entries
	// with the same relation exists already, either way round and in any
	// state (a dismissed proposal is never proposed again), or an end is not
	// shared any more.
	Skipped int
}

// ApplyRefresh writes job refresh's result in one transaction (PRD 7.2,
// "Effect"), after checking that the thread is as the job read it: the
// understanding is still r.Was and the Digests of its entries still equal
// r.Basis. If so it saves the old understanding as a revision (unless it was
// empty or is unchanged), writes the new one, stores r.Seen, proposes the
// links and clears stale if r.Seen covers every entry. An unknown thread is
// ErrNotFound.
func (s *Store) ApplyRefresh(ctx context.Context, by Actor, r Refresh) (RefreshResult, error) {
	now := s.Now()
	seen, err := encodeSeen(r.Seen)
	if err != nil {
		return RefreshResult{}, fmt.Errorf("store: apply refresh of thread %d: %w", r.ThreadID, err)
	}
	var res RefreshResult
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res = RefreshResult{}
		var cur string
		err := tx.QueryRowContext(ctx, `SELECT understanding_md FROM threads WHERE id = ?`, r.ThreadID).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		entries, err := refreshEntries(ctx, tx, r.ThreadID)
		if err != nil {
			return err
		}
		if cur != r.Was || !maps.Equal(Digests(entries), r.Basis) {
			return nil
		}
		res.Applied = true
		res.Stale = !maps.Equal(r.Seen, r.Basis)
		if res.Rev, err = setUnderstanding(ctx, tx, now, r.ThreadID, r.Understanding, res.Stale); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET refresh_seen = ? WHERE id = ?`, seen, r.ThreadID); err != nil {
			return err
		}
		for _, nl := range r.Links {
			nl.Origin, nl.State = OriginAI, LinkProposed
			l, err := newLink(nl, now)
			if err != nil {
				return fmt.Errorf("link %d %s %d: %w", nl.From, nl.Relation, nl.To, err)
			}
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM links WHERE relation = ?
				AND ((from_entry = ? AND to_entry = ?) OR (from_entry = ? AND to_entry = ?))`,
				l.Relation, l.From, l.To, l.To, l.From).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				res.Skipped++
				continue
			}
			err = createLink(ctx, tx, by, &l)
			switch {
			case err == nil:
				res.Links = append(res.Links, l)
			case errors.Is(err, ErrNotFound), errors.Is(err, ErrWithdrawn), errors.Is(err, ErrNotShared), errors.Is(err, ErrExists):
				res.Skipped++
			default:
				return err
			}
		}
		return audit(ctx, tx, now, by.person(), by.Via, "thread.refresh",
			fmt.Sprintf("thread %d: rev %d saved, %d links proposed, stale %t", r.ThreadID, res.Rev, len(res.Links), res.Stale))
	})
	if errors.Is(err, ErrNotFound) {
		return RefreshResult{}, ErrNotFound
	}
	if err != nil {
		return RefreshResult{}, fmt.Errorf("store: apply refresh of thread %d: %w", r.ThreadID, err)
	}
	return res, nil
}

// StaleThreadsWaiting lists the stale threads that no job of kind jobKind is
// queued or running for (payload {"thread_id": N}), in id order: what the
// nightly refresh and `nomisod admin refresh --all` queue.
func (s *Store) StaleThreadsWaiting(ctx context.Context, jobKind string) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id FROM threads t
		WHERE t.stale = 1 AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind = ? AND j.state IN ('queued', 'running')
			AND CASE WHEN json_valid(j.payload) THEN json_extract(j.payload, '$.thread_id') END = t.id)
		ORDER BY t.id`, jobKind)
	if err != nil {
		return nil, fmt.Errorf("store: stale threads: %w", err)
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: stale threads: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: stale threads: %w", err)
	}
	return out, nil
}

// ThreadJobPending reports whether a job of kind jobKind for the thread
// (payload {"thread_id": N}) is queued or running.
func (s *Store) ThreadJobPending(ctx context.Context, jobKind string, threadID int64) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs j WHERE j.kind = ? AND j.state IN ('queued', 'running')
		AND CASE WHEN json_valid(j.payload) THEN json_extract(j.payload, '$.thread_id') END = ?`, jobKind, threadID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: thread %d job pending: %w", threadID, err)
	}
	return n > 0, nil
}
