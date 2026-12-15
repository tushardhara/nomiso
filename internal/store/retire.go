package store

import (
	"context"
	"fmt"
	"strings"
)

// RetireJobs fails every queued or running job of the given kinds, with
// reason as its last error, so no worker runs it again. Jobs in any other
// state, and jobs of other kinds, are left alone; nothing is deleted. A
// second call changes nothing. It returns how many jobs it retired.
//
// nomisod calls it at start-up, before the queue recovers running jobs, for
// the kinds that sent email nobody reads any more (open-source PRD section
// 4): a digest or meeting brief queued before the upgrade is never sent.
// Failed rows also keep the old scheduler from enqueuing those periods again
// if an older binary is started on this database.
func (s *Store) RetireJobs(ctx context.Context, kinds []string, reason string) (int64, error) {
	if len(kinds) == 0 {
		return 0, nil
	}
	args := []any{reason}
	for _, k := range kinds {
		args = append(args, k)
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE jobs SET state = 'failed', last_error = ?
		WHERE state IN ('queued', 'running') AND kind IN (?`+strings.Repeat(", ?", len(kinds)-1)+`)`, args...)
	if err != nil {
		return 0, fmt.Errorf("store: retire jobs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: retire jobs: %w", err)
	}
	return n, nil
}
