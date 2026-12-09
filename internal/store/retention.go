package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Retention deletes. Each one runs in its own transaction with its audit row
// (via 'job', no person), so a count in the audit log always matches what was
// removed. Each is safe to run again: a second run finds nothing to do and
// writes no audit row. The windows are policy and live in internal/jobs; these
// functions take the cutoff.

// purge runs one retention statement and audits how many rows it touched.
func (s *Store) purge(ctx context.Context, action string, before time.Time, stmts ...stmt) (int64, error) {
	var n int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for i, st := range stmts {
			res, err := tx.ExecContext(ctx, st.sql, st.args...)
			if err != nil {
				return err
			}
			// The last statement does the work the count is about; any
			// before it only prepare for it.
			if i == len(stmts)-1 {
				if n, err = res.RowsAffected(); err != nil {
					return err
				}
			}
		}
		if n == 0 {
			return nil
		}
		return audit(ctx, tx, s.Now(), nil, "job", action, fmt.Sprintf("%d rows before %s", n, fmtTime(before)))
	})
	if err != nil {
		return 0, fmt.Errorf("store: %s: %w", action, err)
	}
	return n, nil
}

type stmt struct {
	sql  string
	args []any
}

// PurgeRawText clears the pasted chat text of captures created before the
// cutoff (PRD 10.4 and 10.6: 24 hours at most). The capture row stays: its
// entries reference it, it holds the idempotency key, and it records when
// and from where the person last captured.
func (s *Store) PurgeRawText(ctx context.Context, before time.Time) (int64, error) {
	return s.purge(ctx, "retention.raw_text", before, stmt{
		`UPDATE captures SET raw_text = NULL WHERE raw_text IS NOT NULL AND created < ?`, []any{fmtTime(before)},
	})
}

// PurgeDrafts deletes draft entries created before the cutoff (PRD 10.1 and
// 10.6: unreviewed drafts are deleted after 14 days). Shared and withdrawn
// entries are never touched. An entry marked as superseded by a deleted draft
// is no longer superseded, and links to or from a deleted draft are deleted
// with it (foreign keys would refuse the delete otherwise). The FTS delete
// trigger keeps entries_fts in step.
func (s *Store) PurgeDrafts(ctx context.Context, before time.Time) (int64, error) {
	b := fmtTime(before)
	return s.purge(ctx, "retention.drafts", before,
		stmt{`UPDATE entries SET superseded_by = NULL WHERE superseded_by IN
			(SELECT id FROM entries WHERE status = 'draft' AND created < ?)`, []any{b}},
		stmt{`DELETE FROM links WHERE from_entry IN (SELECT id FROM entries WHERE status = 'draft' AND created < ?)
			OR to_entry IN (SELECT id FROM entries WHERE status = 'draft' AND created < ?)`, []any{b, b}},
		stmt{`DELETE FROM entries WHERE status = 'draft' AND created < ?`, []any{b}},
	)
}

// PurgeAudit deletes audit rows created before the cutoff (PRD 10.6: 180 days).
func (s *Store) PurgeAudit(ctx context.Context, before time.Time) (int64, error) {
	return s.purge(ctx, "retention.audit", before, stmt{
		`DELETE FROM audit WHERE created < ?`, []any{fmtTime(before)},
	})
}

// PurgeLLMUsage deletes llm_usage rows created before the cutoff (PRD 10.6:
// 180 days).
func (s *Store) PurgeLLMUsage(ctx context.Context, before time.Time) (int64, error) {
	return s.purge(ctx, "retention.llm_usage", before, stmt{
		`DELETE FROM llm_usage WHERE created < ?`, []any{fmtTime(before)},
	})
}

// PurgeSignins deletes sign-ins created before the cutoff. The caller keeps
// the cutoff more than 24 hours back: the daily wrong-code cap (PRD 9.1) sums
// attempts over sign-ins created in the last 24 hours.
func (s *Store) PurgeSignins(ctx context.Context, before time.Time) (int64, error) {
	return s.purge(ctx, "retention.signins", before, stmt{
		`DELETE FROM signins WHERE created < ?`, []any{fmtTime(before)},
	})
}

// PurgeCredentials deletes credentials that expired before expiredBefore,
// revoked or not. A revoked credential is kept until it would have expired,
// so the OAuth layer can still tell a replayed, rotated refresh token from an
// unknown one. A revoked credential with no expiry goes once it was created
// before revokedBefore.
func (s *Store) PurgeCredentials(ctx context.Context, expiredBefore, revokedBefore time.Time) (int64, error) {
	return s.purge(ctx, "retention.credentials", expiredBefore, stmt{
		`DELETE FROM credentials WHERE (expires IS NOT NULL AND expires < ?)
			OR (revoked = 1 AND expires IS NULL AND created < ?)`,
		[]any{fmtTime(expiredBefore), fmtTime(revokedBefore)},
	})
}

// PurgeOAuthCodes deletes authorization codes that expired before the cutoff.
func (s *Store) PurgeOAuthCodes(ctx context.Context, before time.Time) (int64, error) {
	return s.purge(ctx, "retention.oauth_codes", before, stmt{
		`DELETE FROM oauth_codes WHERE expires < ?`, []any{fmtTime(before)},
	})
}
