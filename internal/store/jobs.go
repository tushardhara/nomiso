package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Job is one row of the durable job queue (PRD sections 6 and 11.3).
type Job struct {
	ID        int64
	Kind      string
	Payload   string // JSON
	State     string // queued, running, done, failed
	Attempts  int    // runs started, counted when claimed
	RunAfter  string
	LastError string // "" if none
	Created   string
}

// MaxJobError caps how much of an error is kept in jobs.last_error.
const MaxJobError = 1000

// ErrNotRunning is returned when a job is finished, retried or released but
// is no longer in state running.
var ErrNotRunning = errors.New("job is not running")

const jobCols = `id, kind, payload, state, attempts, run_after, COALESCE(last_error, ''), created`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.Kind, &j.Payload, &j.State, &j.Attempts, &j.RunAfter, &j.LastError, &j.Created)
	return j, err
}

func fmtTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

// EnqueueJob adds a queued job that may run from runAfter on.
func (s *Store) EnqueueJob(ctx context.Context, kind, payload string, runAfter time.Time) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO jobs (kind, payload, run_after, created) VALUES (?, ?, ?, ?)`,
		kind, payload, fmtTime(runAfter), s.Now())
	if err != nil {
		return 0, fmt.Errorf("store: enqueue %s job: %w", kind, err)
	}
	return res.LastInsertId()
}

// EnqueueJobOnce adds a job unless one with the same kind and payload already
// exists, in any state. The scheduler uses it with a payload naming the
// period, so a restart never enqueues the same period twice. Check and insert
// are one statement, and write transactions take the write lock at BEGIN
// (_txlock=immediate), so two callers cannot both insert.
func (s *Store) EnqueueJobOnce(ctx context.Context, kind, payload string, runAfter time.Time) (id int64, added bool, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, payload, run_after, created)
			SELECT ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM jobs WHERE kind = ? AND payload = ?)`,
			kind, payload, fmtTime(runAfter), s.Now(), kind, payload)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			added = true
			id, err = res.LastInsertId()
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id FROM jobs WHERE kind = ? AND payload = ? ORDER BY id LIMIT 1`,
			kind, payload).Scan(&id)
	})
	if err != nil {
		return 0, false, fmt.Errorf("store: enqueue %s job once: %w", kind, err)
	}
	return id, added, nil
}

// ClaimJob takes the oldest queued job that is due at now, marks it running
// and counts the attempt. It returns ErrNotFound when nothing is due. Select
// and update share one write transaction, so two workers never claim the
// same job.
func (s *Store) ClaimJob(ctx context.Context, now time.Time) (Job, error) {
	var j Job
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs
			WHERE state = 'queued' AND run_after <= ? ORDER BY run_after, id LIMIT 1`, fmtTime(now)))
		if err != nil {
			return err
		}
		j.State = "running"
		j.Attempts++
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET state = 'running', attempts = ? WHERE id = ?`, j.Attempts, j.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, fmt.Errorf("store: claim job: %w", err)
	}
	return j, nil
}

// Job returns one job by id.
func (s *Store) Job(ctx context.Context, id int64) (Job, error) {
	j, err := scanJob(s.DB.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, fmt.Errorf("store: job %d: %w", id, err)
	}
	return j, nil
}

// updateRunning changes a running job. A job that is not running is left
// alone and ErrNotRunning returned.
func (s *Store) updateRunning(ctx context.Context, what string, id int64, set string, args ...any) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE jobs SET `+set+` WHERE id = ? AND state = 'running'`, append(args, id)...)
	if err != nil {
		return fmt.Errorf("store: %s job %d: %w", what, id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: %s job %d: %w", what, id, err)
	}
	if n == 0 {
		return fmt.Errorf("store: %s job %d: %w", what, id, ErrNotRunning)
	}
	return nil
}

// CompleteJob marks a running job done.
func (s *Store) CompleteJob(ctx context.Context, id int64) error {
	return s.updateRunning(ctx, "complete", id, `state = 'done'`)
}

// RetryJob puts a running job back in the queue to run again from runAfter,
// keeping why it failed.
func (s *Store) RetryJob(ctx context.Context, id int64, runAfter time.Time, lastErr string) error {
	return s.updateRunning(ctx, "retry", id, `state = 'queued', run_after = ?, last_error = ?`,
		fmtTime(runAfter), truncateError(lastErr))
}

// FailJob marks a running job failed for good.
func (s *Store) FailJob(ctx context.Context, id int64, lastErr string) error {
	return s.updateRunning(ctx, "fail", id, `state = 'failed', last_error = ?`, truncateError(lastErr))
}

// ReleaseJob puts a running job back in the queue without counting the
// attempt: the server stopped it, the job did not fail.
func (s *Store) ReleaseJob(ctx context.Context, id int64, runAfter time.Time) error {
	return s.updateRunning(ctx, "release", id, `state = 'queued', attempts = MAX(attempts - 1, 0), run_after = ?`,
		fmtTime(runAfter))
}

// RequeueRunningJobs recovers jobs left running by a server that stopped
// without finishing them (PRD 11.3: running jobs are requeued on start). A
// job that has already used maxAttempts runs is marked failed instead, so a
// job that crashes the server cannot loop for ever. Call it once at start,
// before any worker runs: only one nomisod serves a database.
func (s *Store) RequeueRunningJobs(ctx context.Context, now time.Time, maxAttempts int) (requeued, failed int64, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'failed',
			last_error = 'interrupted by a server restart with no attempts left'
			WHERE state = 'running' AND attempts >= ?`, maxAttempts)
		if err != nil {
			return err
		}
		if failed, err = res.RowsAffected(); err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', run_after = ?,
			last_error = 'interrupted by a server restart' WHERE state = 'running'`, fmtTime(now))
		if err != nil {
			return err
		}
		requeued, err = res.RowsAffected()
		return err
	})
	if err != nil {
		return 0, 0, fmt.Errorf("store: requeue running jobs: %w", err)
	}
	return requeued, failed, nil
}

// JobStates counts the queue's jobs by state at now: what a worker would
// run now, what waits for later (a retry's backoff, or a token cap's reset),
// what runs, and what has finished. The eval harness (internal/eval) drains
// the queue with it and reports what was left.
type JobStates struct {
	Due     int // queued and due at now
	Later   int // queued for after now
	Running int
	Done    int
	Failed  int
	// NextLater is the earliest run_after of the jobs queued for later;
	// zero when there is none.
	NextLater time.Time
	// Attempted counts jobs that were ever claimed, in any state.
	Attempted int
}

// JobStates reads the queue's counts at now.
func (s *Store) JobStates(ctx context.Context, now time.Time) (JobStates, error) {
	var js JobStates
	var next sql.NullString
	at := fmtTime(now)
	err := s.DB.QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE state = 'queued' AND run_after <= ?),
		COUNT(*) FILTER (WHERE state = 'queued' AND run_after > ?),
		COUNT(*) FILTER (WHERE state = 'running'),
		COUNT(*) FILTER (WHERE state = 'done'),
		COUNT(*) FILTER (WHERE state = 'failed'),
		MIN(run_after) FILTER (WHERE state = 'queued' AND run_after > ?),
		COUNT(*) FILTER (WHERE attempts > 0)
		FROM jobs`, at, at, at).Scan(&js.Due, &js.Later, &js.Running, &js.Done, &js.Failed, &next, &js.Attempted)
	if err != nil {
		return JobStates{}, fmt.Errorf("store: job states: %w", err)
	}
	if next.Valid {
		t, err := time.Parse(TimeLayout, next.String)
		if err != nil {
			return JobStates{}, fmt.Errorf("store: job states: run_after %q: %w", next.String, err)
		}
		js.NextLater = t
	}
	return js, nil
}

// JobsInState lists up to limit jobs in state (queued, running, done or
// failed), oldest first.
func (s *Store) JobsInState(ctx context.Context, state string, limit int) ([]Job, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("store: jobs in state %s: limit must be positive", state)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE state = ? ORDER BY id LIMIT ?`, state, limit)
	if err != nil {
		return nil, fmt.Errorf("store: jobs in state %s: %w", state, err)
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("store: jobs in state %s: %w", state, err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: jobs in state %s: %w", state, err)
	}
	return out, nil
}

// truncateError keeps at most MaxJobError bytes of msg, cut on a rune
// boundary.
func truncateError(msg string) string {
	if len(msg) <= MaxJobError {
		return msg
	}
	cut := MaxJobError
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

// KindQueue is one job kind's part of the queue at a moment.
type KindQueue struct {
	Kind                              string
	Due, Later, Running, Done, Failed int
	// Retried counts jobs claimed more than once, in any state.
	Retried int
	// OldestDue is when the oldest due job was queued; zero with none due.
	OldestDue time.Time
}

// JobQueue reads the queue at now by job kind, in kind order.
func (s *Store) JobQueue(ctx context.Context, now time.Time) ([]KindQueue, error) {
	at := fmtTime(now)
	rows, err := s.DB.QueryContext(ctx, `SELECT kind,
		COUNT(*) FILTER (WHERE state = 'queued' AND run_after <= ?1),
		COUNT(*) FILTER (WHERE state = 'queued' AND run_after > ?1),
		COUNT(*) FILTER (WHERE state = 'running'),
		COUNT(*) FILTER (WHERE state = 'done'),
		COUNT(*) FILTER (WHERE state = 'failed'),
		COUNT(*) FILTER (WHERE attempts > 1),
		MIN(created) FILTER (WHERE state = 'queued' AND run_after <= ?1)
		FROM jobs GROUP BY kind ORDER BY kind`, at)
	if err != nil {
		return nil, fmt.Errorf("store: job queue: %w", err)
	}
	defer rows.Close()
	var out []KindQueue
	for rows.Next() {
		var q KindQueue
		var oldest sql.NullString
		if err := rows.Scan(&q.Kind, &q.Due, &q.Later, &q.Running, &q.Done, &q.Failed, &q.Retried, &oldest); err != nil {
			return nil, fmt.Errorf("store: job queue: %w", err)
		}
		if oldest.Valid {
			if q.OldestDue, err = time.Parse(TimeLayout, oldest.String); err != nil {
				return nil, fmt.Errorf("store: job queue: created %q: %w", oldest.String, err)
			}
		}
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: job queue: %w", err)
	}
	return out, nil
}

// JobFailure counts the failed jobs of one kind that failed for one reason.
type JobFailure struct {
	Kind, Reason string
	Count        int
}

// failureReasonRunes is how much of a reason JobFailures keeps.
const failureReasonRunes = 160

// JobFailures groups the failed jobs by kind and reason, most first. The
// reason is last_error with every run of digits replaced by N, so that
// "place entry 12" and "place entry 40" count together. last_error never
// holds entry text (jobs.Handler).
func (s *Store) JobFailures(ctx context.Context) ([]JobFailure, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, COALESCE(last_error, '') FROM jobs WHERE state = 'failed'`)
	if err != nil {
		return nil, fmt.Errorf("store: job failures: %w", err)
	}
	defer rows.Close()
	type key struct{ kind, reason string }
	counts := map[key]int{}
	for rows.Next() {
		var k key
		var msg string
		if err := rows.Scan(&k.kind, &msg); err != nil {
			return nil, fmt.Errorf("store: job failures: %w", err)
		}
		k.reason = failureReason(msg)
		counts[k]++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: job failures: %w", err)
	}
	out := make([]JobFailure, 0, len(counts))
	for k, n := range counts {
		out = append(out, JobFailure{Kind: k.kind, Reason: k.reason, Count: n})
	}
	slices.SortFunc(out, func(a, b JobFailure) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Reason, b.Reason))
	})
	return out, nil
}

func failureReason(msg string) string {
	var b strings.Builder
	digits := false
	n := 0
	for _, r := range strings.Join(strings.Fields(msg), " ") {
		if n == failureReasonRunes {
			b.WriteString("…")
			break
		}
		if unicode.IsDigit(r) {
			if !digits {
				b.WriteByte('N')
				n++
			}
			digits = true
			continue
		}
		digits = false
		b.WriteRune(r)
		n++
	}
	if b.Len() == 0 {
		return "(no error recorded)"
	}
	return b.String()
}

// PlacementBehind is how long a queued entry may wait for job place before
// the capture reply and the threads page say filing is behind: the queue
// normally files one within a minute (PRD 7.2), and a token cap or retries
// can hold it for a day or more (#341).
const PlacementBehind = 10 * time.Minute

// Backlog is where the shared entries in no thread stand with job place.
type Backlog struct {
	// Waiting have a place job queued or running: filed when the queue gets
	// to them (a token cap or a retry can hold them). OldestWaiting is when
	// the first of them was shared; zero with none.
	Waiting       int
	OldestWaiting time.Time
	// Unfiled have none: their job failed for good (no model configured,
	// rejected answers) and only `nomisod admin place --all` or a restart
	// with a model queues them again.
	Unfiled int
	// Placed counts the entries job place decided since the time asked.
	Placed int
}

// PlacementBacklog reads the Backlog, counting Placed since a time.
func (s *Store) PlacementBacklog(ctx context.Context, since time.Time) (Backlog, error) {
	var b Backlog
	var first sql.NullString
	err := s.DB.QueryRowContext(ctx, `WITH open AS (
			SELECT e.shared_at, EXISTS (SELECT 1 FROM jobs j WHERE j.kind = ?1 AND j.state IN ('queued', 'running')
				AND CASE WHEN json_valid(j.payload) THEN json_extract(j.payload, '$.entry_id') END = e.id) AS queued
			FROM entries e WHERE e.status = 'shared' AND e.thread_id IS NULL AND e.placed_at IS NULL)
		SELECT (SELECT COUNT(*) FROM open WHERE queued), (SELECT MIN(shared_at) FROM open WHERE queued),
			(SELECT COUNT(*) FROM open WHERE NOT queued), (SELECT COUNT(*) FROM entries WHERE placed_at >= ?2)`,
		PlaceJobKind, fmtTime(since)).Scan(&b.Waiting, &first, &b.Unfiled, &b.Placed)
	if err != nil {
		return Backlog{}, fmt.Errorf("store: placement backlog: %w", err)
	}
	if first.Valid {
		if b.OldestWaiting, err = time.Parse(TimeLayout, first.String); err != nil {
			return Backlog{}, fmt.Errorf("store: placement backlog: shared_at %q: %w", first.String, err)
		}
	}
	return b, nil
}
