package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Insight kinds and feedback (PRD section 6, 7.2 review).
const (
	InsightOverlap  = "overlap"
	InsightConflict = "conflict"
	InsightGap      = "gap"
	InsightDiscuss  = "discuss"

	FeedbackUseful    = "useful"
	FeedbackNotUseful = "not_useful"
)

// NewInsight is an insight from job review, before it is stored.
type NewInsight struct {
	Kind      string
	Body      string
	EntryIDs  []int64 // at least one; each must be shared
	ThreadIDs []int64 // each must exist
}

// Insight is one cross-person observation. It is a proposal wherever it is
// shown (PRD 7.3).
type Insight struct {
	ID        int64
	Kind      string
	Body      string
	EntryIDs  []int64
	ThreadIDs []int64
	Feedback  string // "", useful or not_useful
	Dismissed bool
	Created   string
}

// CreateInsight stores an insight. Every cited entry must exist
// (ErrNotFound) and be shared (ErrNotShared, or ErrWithdrawn), and every
// thread must exist: the review job checks its output the same way (PRD 7.2),
// and this is the last line.
func (s *Store) CreateInsight(ctx context.Context, by Actor, ni NewInsight) (Insight, error) {
	in := Insight{Kind: ni.Kind, Body: strings.TrimSpace(ni.Body), EntryIDs: ni.EntryIDs, ThreadIDs: ni.ThreadIDs,
		Created: s.Now()}
	if in.ThreadIDs == nil {
		in.ThreadIDs = []int64{}
	}
	if len(in.EntryIDs) == 0 {
		return Insight{}, errors.New("store: create insight: it must cite at least one entry")
	}
	entries, _ := json.Marshal(in.EntryIDs)
	threads, _ := json.Marshal(in.ThreadIDs)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, id := range in.EntryIDs {
			var status string
			err := tx.QueryRowContext(ctx, `SELECT status FROM entries WHERE id = ?`, id).Scan(&status)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf("entry %d: %w", id, ErrNotFound)
			case err != nil:
				return err
			case status == StatusWithdrawn:
				return fmt.Errorf("entry %d: %w", id, ErrWithdrawn)
			case status != StatusShared:
				return fmt.Errorf("entry %d: %w", id, ErrNotShared)
			}
		}
		for _, id := range in.ThreadIDs {
			var one int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM threads WHERE id = ?`, id).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("thread %d: %w", id, ErrNotFound)
			}
			if err != nil {
				return err
			}
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES (?, ?, ?, ?, ?)`,
			in.Kind, in.Body, string(entries), string(threads), in.Created)
		if err != nil {
			return err
		}
		if in.ID, err = r.LastInsertId(); err != nil {
			return err
		}
		return audit(ctx, tx, in.Created, by.person(), by.Via, "insight.create", fmt.Sprintf("insight %d: entries %s", in.ID, entries))
	})
	for _, sentinel := range []error{ErrNotFound, ErrWithdrawn, ErrNotShared} {
		if errors.Is(err, sentinel) {
			return Insight{}, err
		}
	}
	if err != nil {
		return Insight{}, fmt.Errorf("store: create insight: %w", err)
	}
	return in, nil
}

// InsightQuery selects insights.
type InsightQuery struct {
	IncludeDismissed bool
	Feedback         string // "" for any; not_useful gives review its negative examples (PRD 7.2)
	Limit            int
}

// Insights lists insights, newest first: open ones only unless
// IncludeDismissed.
func (s *Store) Insights(ctx context.Context, q InsightQuery) ([]Insight, error) {
	if q.Limit <= 0 {
		return nil, errors.New("store: insights: limit must be positive")
	}
	where, args := []string{"1"}, []any{}
	if !q.IncludeDismissed {
		where = append(where, `dismissed = 0`)
	}
	if q.Feedback != "" {
		where, args = append(where, `feedback = ?`), append(args, q.Feedback)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, kind, body, entry_ids, thread_ids, COALESCE(feedback, ''), dismissed, created
		FROM insights WHERE `+strings.Join(where, " AND ")+` ORDER BY created DESC, id DESC LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: insights: %w", err)
	}
	defer rows.Close()
	out := []Insight{}
	for rows.Next() {
		var in Insight
		var entries, threads string
		if err := rows.Scan(&in.ID, &in.Kind, &in.Body, &entries, &threads, &in.Feedback, &in.Dismissed, &in.Created); err != nil {
			return nil, fmt.Errorf("store: insights: %w", err)
		}
		if err := json.Unmarshal([]byte(entries), &in.EntryIDs); err != nil {
			return nil, fmt.Errorf("store: insight %d entry_ids: %w", in.ID, err)
		}
		if err := json.Unmarshal([]byte(threads), &in.ThreadIDs); err != nil {
			return nil, fmt.Errorf("store: insight %d thread_ids: %w", in.ID, err)
		}
		out = append(out, in)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: insights: %w", err)
	}
	return out, nil
}

// SetInsightFeedback records a person's Useful or Not useful (PRD 13). An
// insight holds one feedback value: the latest wins. An unknown insight is
// ErrNotFound.
func (s *Store) SetInsightFeedback(ctx context.Context, by Actor, insightID int64, feedback string) error {
	if feedback != FeedbackUseful && feedback != FeedbackNotUseful {
		return fmt.Errorf("store: insight feedback %q is not %s or %s", feedback, FeedbackUseful, FeedbackNotUseful)
	}
	return s.updateInsight(ctx, by, insightID, "insight."+feedback, `UPDATE insights SET feedback = ? WHERE id = ?`, feedback, insightID)
}

// DismissInsight hides an insight from the open list. Dismissing it again
// is harmless. An unknown insight is ErrNotFound.
func (s *Store) DismissInsight(ctx context.Context, by Actor, insightID int64) error {
	return s.updateInsight(ctx, by, insightID, "insight.dismiss", `UPDATE insights SET dismissed = 1 WHERE id = ?`, insightID)
}

func (s *Store) updateInsight(ctx context.Context, by Actor, id int64, action, query string, args ...any) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrNotFound
		}
		return audit(ctx, tx, s.Now(), by.person(), by.Via, action, fmt.Sprintf("insight %d", id))
	})
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: %s %d: %w", action, id, err)
	}
	return nil
}
