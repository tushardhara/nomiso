package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	EntryIDs  []int64 // sorted, no repeats
	ThreadIDs []int64 // sorted, no repeats
	Feedback  string  // "", useful or not_useful
	Dismissed bool
	Created   string
}

// CreateInsight stores an insight. Every cited entry must exist
// (ErrNotFound) and be shared (ErrNotShared, or ErrWithdrawn), and every
// thread must exist: the review job checks its output the same way (PRD 7.2),
// and this is the last line. Entry and thread ids are stored sorted without
// repeats, so an insight's entries compare as a set. An insight of the same
// kind citing the same entries as one already stored, open or dismissed, is
// ErrExists: a dismissed insight is not raised again, as a dismissed link is
// not proposed again.
func (s *Store) CreateInsight(ctx context.Context, by Actor, ni NewInsight) (Insight, error) {
	var in Insight
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		in, err = createInsight(ctx, tx, s.Now(), by, ni)
		return err
	})
	if isInsightSkip(err) {
		return Insight{}, err
	}
	if err != nil {
		return Insight{}, fmt.Errorf("store: create insight: %w", err)
	}
	return in, nil
}

// InsightOutcome is what CreateInsights did with one insight.
type InsightOutcome struct {
	Insight Insight // ID 0 when it was not stored
	// Skipped is why it was not stored, matching ErrExists (the same kind
	// and entries are stored already), ErrWithdrawn or ErrNotShared (an
	// entry stopped being shared while the job worked) or ErrNotFound (an
	// entry or thread is gone). nil when it was stored.
	Skipped error
}

// CreateInsights stores a review run's insights in one transaction, checking
// each as CreateInsight does. One that cites an entry no longer shared, or
// repeats a stored insight, is skipped and reported, not an error; any other
// failure stores none of them.
func (s *Store) CreateInsights(ctx context.Context, by Actor, nis []NewInsight) ([]InsightOutcome, error) {
	var out []InsightOutcome
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = out[:0]
		now := s.Now()
		for _, ni := range nis {
			in, err := createInsight(ctx, tx, now, by, ni)
			switch {
			case isInsightSkip(err):
				out = append(out, InsightOutcome{Skipped: err})
			case err != nil:
				return err
			default:
				out = append(out, InsightOutcome{Insight: in})
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: create insights: %w", err)
	}
	return out, nil
}

func isInsightSkip(err error) bool {
	for _, sentinel := range []error{ErrNotFound, ErrWithdrawn, ErrNotShared, ErrExists} {
		if errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}

// sortedIDs returns ids sorted, without repeats, never nil.
func sortedIDs(ids []int64) []int64 {
	out := append([]int64{}, ids...)
	slices.Sort(out)
	return slices.Compact(out)
}

func createInsight(ctx context.Context, tx *sql.Tx, now string, by Actor, ni NewInsight) (Insight, error) {
	in := Insight{Kind: ni.Kind, Body: strings.TrimSpace(ni.Body), EntryIDs: sortedIDs(ni.EntryIDs),
		ThreadIDs: sortedIDs(ni.ThreadIDs), Created: now}
	if len(in.EntryIDs) == 0 {
		return Insight{}, errors.New("it must cite at least one entry")
	}
	entries, _ := json.Marshal(in.EntryIDs)
	threads, _ := json.Marshal(in.ThreadIDs)
	for _, id := range in.EntryIDs {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT status FROM entries WHERE id = ?`, id).Scan(&status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return Insight{}, fmt.Errorf("entry %d: %w", id, ErrNotFound)
		case err != nil:
			return Insight{}, err
		case status == StatusWithdrawn:
			return Insight{}, fmt.Errorf("entry %d: %w", id, ErrWithdrawn)
		case status != StatusShared:
			return Insight{}, fmt.Errorf("entry %d: %w", id, ErrNotShared)
		}
	}
	for _, id := range in.ThreadIDs {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM threads WHERE id = ?`, id).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return Insight{}, fmt.Errorf("thread %d: %w", id, ErrNotFound)
		}
		if err != nil {
			return Insight{}, err
		}
	}
	// entry_ids is always written sorted by this function, so equal sets
	// are equal text.
	var dup int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM insights WHERE kind = ? AND entry_ids = ? ORDER BY id LIMIT 1`,
		in.Kind, string(entries)).Scan(&dup)
	switch {
	case err == nil:
		return Insight{}, fmt.Errorf("insight %d has the same kind and entries: %w", dup, ErrExists)
	case !errors.Is(err, sql.ErrNoRows):
		return Insight{}, err
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO insights (kind, body, entry_ids, thread_ids, created) VALUES (?, ?, ?, ?, ?)`,
		in.Kind, in.Body, string(entries), string(threads), in.Created)
	if err != nil {
		return Insight{}, err
	}
	if in.ID, err = r.LastInsertId(); err != nil {
		return Insight{}, err
	}
	if err := audit(ctx, tx, in.Created, by.person(), by.Via, "insight.create", fmt.Sprintf("insight %d: entries %s", in.ID, entries)); err != nil {
		return Insight{}, err
	}
	return in, nil
}

// InsightQuery selects insights.
type InsightQuery struct {
	ID               int64 // 0 for any
	IncludeDismissed bool
	Feedback         string // "" for any; not_useful gives review its negative examples (PRD 7.2)
	// OnlyShared leaves out an insight citing an entry that is no longer
	// shared: its body may repeat what a withdrawn entry said, so it is
	// neither shown nor sent to a model again (PRD 10.5).
	OnlyShared bool
	Limit      int
}

// insightOnlyShared is InsightQuery.OnlyShared as SQL, for insights aliased
// i: every entry the insight cites exists and is shared. The digest's input
// (digestContext) uses it too.
const insightOnlyShared = `NOT EXISTS (SELECT 1 FROM json_each(i.entry_ids) j LEFT JOIN entries e ON e.id = j.value
	WHERE e.id IS NULL OR e.status != 'shared')`

// Insights lists insights, newest first: open ones only unless
// IncludeDismissed.
func (s *Store) Insights(ctx context.Context, q InsightQuery) ([]Insight, error) {
	if q.Limit <= 0 {
		return nil, errors.New("store: insights: limit must be positive")
	}
	where, args := []string{"1"}, []any{}
	if q.ID != 0 {
		where, args = append(where, `i.id = ?`), append(args, q.ID)
	}
	if !q.IncludeDismissed {
		where = append(where, `i.dismissed = 0`)
	}
	if q.Feedback != "" {
		where, args = append(where, `i.feedback = ?`), append(args, q.Feedback)
	}
	if q.OnlyShared {
		where = append(where, insightOnlyShared)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, i.kind, i.body, i.entry_ids, i.thread_ids, COALESCE(i.feedback, ''), i.dismissed, i.created
		FROM insights i WHERE `+strings.Join(where, " AND ")+` ORDER BY i.created DESC, i.id DESC LIMIT ?`, append(args, q.Limit)...)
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
