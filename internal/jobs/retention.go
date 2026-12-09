package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// KindRetention is the hourly retention job.
const KindRetention = "retention"

// RetentionEvery is how often retention runs. PRD 10.6 allows raw pasted
// text 24 hours at most, so a daily run cannot meet it: text pasted just
// after a run would wait almost a day for the next one.
const RetentionEvery = time.Hour

// Retention windows. PRD 10.6: raw pasted text 24 hours at most, drafts 14
// days, audit and LLM usage rows 180 days. The rest clean up after sign-in
// and OAuth (PRD 10.6 records them).
const (
	// RawTextKeep leaves room for the run interval plus the scheduler's tick
	// and the worker's poll: text is cleared by 22 h + 1 h + about a minute.
	RawTextKeep  = 22 * time.Hour
	DraftKeep    = 14 * 24 * time.Hour
	AuditKeep    = 180 * 24 * time.Hour
	LLMUsageKeep = 180 * 24 * time.Hour
	// SigninKeep is counted from creation. It must stay above 24 hours: the
	// daily wrong-code cap (PRD 9.1) sums sign-ins created in the last day.
	SigninKeep = 25 * time.Hour
	// ExpiredKeep is how long a credential or OAuth code is kept after it
	// expires. Revoked credentials are kept until they expire too.
	ExpiredKeep = 24 * time.Hour
	// RevokedKeep applies to a revoked credential with no expiry, counted
	// from creation: the longest token lifetime (CLI, 90 days; PRD 9.2).
	RevokedKeep = 90 * 24 * time.Hour
)

// RetentionSchedule runs retention at the top of every hour (UTC).
func RetentionSchedule() Schedule {
	return Every(KindRetention, RetentionEvery)
}

// RetentionCounts is what one retention run removed.
type RetentionCounts struct {
	RawText, Drafts, Audit, LLMUsage, Signins, Credentials, OAuthCodes int64
}

// RunRetention applies every retention rule as of now. Each rule is its own
// transaction with its own audit row, and running again removes nothing more,
// so a retry after a partial failure is safe.
func RunRetention(ctx context.Context, st *store.Store, now time.Time) (RetentionCounts, error) {
	var c RetentionCounts
	var errs []error
	run := func(n *int64, f func() (int64, error)) {
		v, err := f()
		*n = v
		errs = append(errs, err)
	}
	run(&c.RawText, func() (int64, error) { return st.PurgeRawText(ctx, now.Add(-RawTextKeep)) })
	run(&c.Drafts, func() (int64, error) { return st.PurgeDrafts(ctx, now.Add(-DraftKeep)) })
	run(&c.Audit, func() (int64, error) { return st.PurgeAudit(ctx, now.Add(-AuditKeep)) })
	run(&c.LLMUsage, func() (int64, error) { return st.PurgeLLMUsage(ctx, now.Add(-LLMUsageKeep)) })
	run(&c.Signins, func() (int64, error) { return st.PurgeSignins(ctx, now.Add(-SigninKeep)) })
	run(&c.Credentials, func() (int64, error) {
		return st.PurgeCredentials(ctx, now.Add(-ExpiredKeep), now.Add(-RevokedKeep))
	})
	run(&c.OAuthCodes, func() (int64, error) { return st.PurgeOAuthCodes(ctx, now.Add(-ExpiredKeep)) })
	if err := errors.Join(errs...); err != nil {
		return c, fmt.Errorf("retention: %w", err)
	}
	return c, nil
}

// RetentionHandler is the job handler for KindRetention. Windows are counted
// back from when the job runs, not from when it was due.
func RetentionHandler(st *store.Store, now func() time.Time, logf func(string, ...any)) Handler {
	return func(ctx context.Context, _ Job) error {
		c, err := RunRetention(ctx, st, now())
		if logf != nil {
			logf("retention: removed raw_text=%d drafts=%d audit=%d llm_usage=%d signins=%d credentials=%d oauth_codes=%d",
				c.RawText, c.Drafts, c.Audit, c.LLMUsage, c.Signins, c.Credentials, c.OAuthCodes)
		}
		return err
	}
}
