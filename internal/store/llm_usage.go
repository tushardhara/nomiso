package store

import (
	"context"
	"fmt"
	"time"
)

// LLMUsage is one row of llm_usage: the tokens one LLM call was billed for
// (PRD sections 7.3 and 15).
type LLMUsage struct {
	ID        int64
	JobKind   string
	Model     string
	InTokens  int64
	OutTokens int64
	Created   string
}

// RecordLLMUsage writes one llm_usage row. internal/llm calls it once for
// every response the provider billed, whether or not its output was accepted.
func (s *Store) RecordLLMUsage(ctx context.Context, jobKind, model string, inTokens, outTokens int64) error {
	if jobKind == "" || model == "" {
		return fmt.Errorf("store: llm usage needs a job kind and a model")
	}
	if inTokens < 0 || outTokens < 0 {
		return fmt.Errorf("store: llm usage for %s: negative token count", jobKind)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO llm_usage (job_kind, model, in_tokens, out_tokens, created) VALUES (?, ?, ?, ?, ?)`,
		jobKind, model, inTokens, outTokens, s.Now())
	if err != nil {
		return fmt.Errorf("store: record llm usage for %s: %w", jobKind, err)
	}
	return nil
}

// LLMUsageSince returns the llm_usage rows created at or after since, oldest
// first. The token caps (PR 20) and the cost check in PRD 18 read it.
func (s *Store) LLMUsageSince(ctx context.Context, since time.Time) ([]LLMUsage, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, job_kind, model, in_tokens, out_tokens, created
		FROM llm_usage WHERE created >= ? ORDER BY id`, fmtTime(since))
	if err != nil {
		return nil, fmt.Errorf("store: list llm usage: %w", err)
	}
	defer rows.Close()
	var out []LLMUsage
	for rows.Next() {
		var u LLMUsage
		if err := rows.Scan(&u.ID, &u.JobKind, &u.Model, &u.InTokens, &u.OutTokens, &u.Created); err != nil {
			return nil, fmt.Errorf("store: scan llm usage: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list llm usage: %w", err)
	}
	return out, nil
}
