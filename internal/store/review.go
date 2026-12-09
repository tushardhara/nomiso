package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// What job review (PRD 7.2) reads. Like job place's reads, everything here
// reads shared entries only and never goes through visibleTo, which shows a
// reader their own drafts: review must never send a draft or a withdrawn
// entry to a model (PRD 7.1, 10.4).

// ReviewEntry is a shared entry in a thread, as job review sees it.
type ReviewEntry struct {
	ID           int64
	AuthorID     int64
	Author       string
	Kind         string
	Evidence     string
	Title        string
	Body         string // at most ReviewQuery.BodyRunes characters
	ThreadID     int64
	SharedAt     string
	Confirmed    bool  // a decision a person confirmed
	SupersededBy int64 // 0 if none
	// Recent: shared at or after ReviewQuery.Since. The others are older
	// entries of the threads the recent ones are in.
	Recent bool
}

// ReviewQuery says which entries job review reads.
type ReviewQuery struct {
	Since       time.Time // the window's start
	RecentLimit int       // the newest shared entries in the window, at most
	// PerThread is how many older entries, newest first, each thread with
	// a recent entry adds.
	PerThread int
	BodyRunes int // how much of each body
}

// ReviewEntries returns, in id order, the shared entries job review sends:
// those in a thread shared since q.Since (at most q.RecentLimit, newest
// first), and up to q.PerThread older shared entries of each thread they are
// in. An entry in no thread is left out: job place put it in none because it
// is personal or off-topic, or has not placed it yet. Drafts and withdrawn
// entries are never read.
func (s *Store) ReviewEntries(ctx context.Context, q ReviewQuery) ([]ReviewEntry, error) {
	if q.RecentLimit <= 0 || q.PerThread < 0 || q.BodyRunes <= 0 {
		return nil, errors.New("store: review entries: limits must be positive")
	}
	since := fmtTime(q.Since)
	const cols = `e.id, e.author_id, p.name, e.kind, e.evidence, e.title, substr(e.body, 1, ?), e.thread_id,
		COALESCE(e.shared_at, e.created), e.confirmed_by IS NOT NULL, COALESCE(e.superseded_by, 0)`
	const from = ` FROM entries e JOIN people p ON p.id = e.author_id WHERE e.status = 'shared' AND e.thread_id IS NOT NULL`
	scan := func(query string, recent bool, args ...any) ([]ReviewEntry, error) {
		rows, err := s.DB.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []ReviewEntry
		for rows.Next() {
			e := ReviewEntry{Recent: recent}
			if err := rows.Scan(&e.ID, &e.AuthorID, &e.Author, &e.Kind, &e.Evidence, &e.Title, &e.Body, &e.ThreadID,
				&e.SharedAt, &e.Confirmed, &e.SupersededBy); err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, rows.Err()
	}
	recent, err := scan(`SELECT `+cols+from+` AND COALESCE(e.shared_at, e.created) >= ?
		ORDER BY COALESCE(e.shared_at, e.created) DESC, e.id DESC LIMIT ?`, true, q.BodyRunes, since, q.RecentLimit)
	if err != nil {
		return nil, fmt.Errorf("store: review entries: %w", err)
	}
	var threads []int64
	seen := map[int64]bool{}
	for _, e := range recent {
		if !seen[e.ThreadID] {
			seen[e.ThreadID] = true
			threads = append(threads, e.ThreadID)
		}
	}
	sort.Slice(threads, func(i, j int) bool { return threads[i] < threads[j] })
	out := recent
	for _, t := range threads {
		if q.PerThread == 0 {
			break
		}
		older, err := scan(`SELECT `+cols+from+` AND e.thread_id = ? AND COALESCE(e.shared_at, e.created) < ?
			ORDER BY COALESCE(e.shared_at, e.created) DESC, e.id DESC LIMIT ?`, false, q.BodyRunes, t, since, q.PerThread)
		if err != nil {
			return nil, fmt.Errorf("store: review entries: %w", err)
		}
		out = append(out, older...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if out == nil {
		out = []ReviewEntry{}
	}
	return out, nil
}

// ReviewThreads returns the threads with these ids, in id order, with at
// most runes characters of each understanding. Unknown ids are left out.
func (s *Store) ReviewThreads(ctx context.Context, runes int, ids ...int64) ([]PlaceThread, error) {
	out := []PlaceThread{}
	if len(ids) == 0 {
		return out, nil
	}
	args := []any{runes}
	marks := make([]string, 0, len(ids))
	for _, id := range ids {
		args, marks = append(args, id), append(marks, "?")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, title, objective, state, substr(understanding_md, 1, ?)
		FROM threads WHERE id IN (`+strings.Join(marks, ",")+`) ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: review threads: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t PlaceThread
		if err := rows.Scan(&t.ID, &t.Title, &t.Objective, &t.State, &t.Understanding); err != nil {
			return nil, fmt.Errorf("store: review threads: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: review threads: %w", err)
	}
	return out, nil
}

// EntryHead is what a page shows of an entry an insight cites.
type EntryHead struct {
	ID          int64
	Author      string
	Kind        string
	Evidence    string
	Title       string
	Confirmed   bool   // a decision a person confirmed
	ThreadID    int64  // 0: in no thread
	ThreadTitle string // "" in no thread
}

// SharedEntryHeads returns the shared entries among ids, by id. Drafts,
// withdrawn and unknown entries are left out, whoever asks: insights cite
// shared entries only.
func (s *Store) SharedEntryHeads(ctx context.Context, ids []int64) (map[int64]EntryHead, error) {
	out := map[int64]EntryHead{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids))
	marks := make([]string, 0, len(ids))
	for _, id := range sortedIDs(ids) {
		args, marks = append(args, id), append(marks, "?")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT e.id, p.name, e.kind, e.evidence, e.title, e.confirmed_by IS NOT NULL,
			COALESCE(e.thread_id, 0), COALESCE(t.title, '')
		FROM entries e JOIN people p ON p.id = e.author_id LEFT JOIN threads t ON t.id = e.thread_id
		WHERE e.status = 'shared' AND e.id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: entry heads: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h EntryHead
		if err := rows.Scan(&h.ID, &h.Author, &h.Kind, &h.Evidence, &h.Title, &h.Confirmed, &h.ThreadID, &h.ThreadTitle); err != nil {
			return nil, fmt.Errorf("store: entry heads: %w", err)
		}
		out[h.ID] = h
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: entry heads: %w", err)
	}
	return out, nil
}

// PendingJobs counts the jobs of a kind that are running, or queued and due
// by now. A job queued for later, such as a review a token cap postponed to
// the next night, is not counted.
func (s *Store) PendingJobs(ctx context.Context, kind string, now time.Time) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE kind = ?
		AND (state = 'running' OR (state = 'queued' AND run_after <= ?))`, kind, fmtTime(now)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: pending %s jobs: %w", kind, err)
	}
	return n, nil
}
