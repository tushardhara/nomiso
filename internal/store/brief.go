package store

import (
	"context"
	"fmt"
	"time"
)

// PeriodInput reads what a brief of kind for [start, end) covers, as the
// database reads now: its shared entries (never a draft or a withdrawn
// entry), the capture status at end, and the threads, links, insights and
// earlier entries they cite. It writes nothing.
func (s *Store) PeriodInput(ctx context.Context, kind string, start, end time.Time) (DigestInput, error) {
	in, err := periodInput(ctx, s.DB, kind, start, end)
	if err != nil {
		return DigestInput{}, fmt.Errorf("store: %s period %s to %s: %w", kind, fmtTime(start), fmtTime(end), err)
	}
	return in, nil
}

// NewestSharedFrom reports whether more than n (> 0) entries were shared in
// [start, end), and if so when the n newest begin: the shared_at of the
// n-th newest. A period from there holds the n newest, and more only if
// several were shared at that same instant (sharing all drafts at once).
func (s *Store) NewestSharedFrom(ctx context.Context, start, end time.Time, n int) (time.Time, bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT shared_at FROM entries
		WHERE status = 'shared' AND shared_at >= ? AND shared_at < ?
		ORDER BY shared_at DESC, id DESC LIMIT 2 OFFSET ?`, fmtTime(start), fmtTime(end), n-1)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: newest shared: %w", err)
	}
	defer rows.Close()
	var at []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return time.Time{}, false, fmt.Errorf("store: newest shared: %w", err)
		}
		at = append(at, a)
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, false, fmt.Errorf("store: newest shared: %w", err)
	}
	if len(at) < 2 {
		return time.Time{}, false, nil
	}
	t, err := time.Parse(TimeLayout, at[0])
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: newest shared: %q: %w", at[0], err)
	}
	return t, true, nil
}

// Capped names the lists of in that reached their caps and may have left
// some out: "threads", "links", "insights".
func (in DigestInput) Capped() []string {
	var c []string
	if len(in.Threads) >= digestMaxThreads {
		c = append(c, "threads")
	}
	if len(in.Links) >= digestMaxLinks {
		c = append(c, "links")
	}
	if len(in.Insights) >= digestMaxInsights {
		c = append(c, "insights")
	}
	return c
}
