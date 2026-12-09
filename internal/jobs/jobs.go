// Package jobs runs nomisod's background work: a durable queue on the jobs
// table (PRD sections 6 and 11.3), a scheduler for recurring jobs, and the
// retention job (PRD 10.6). The SQL lives in internal/store.
//
// A job is claimed in a write transaction, so two workers never run the same
// one. Each claim counts an attempt. A failed attempt is retried after a
// growing delay until MaxAttempts, then the job is marked failed with the
// error. On start, jobs a stopped server left running are requeued (Recover).
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// Defaults (PRD 11.3 records the choice).
const (
	DefaultMaxAttempts  = 6
	DefaultPollInterval = 5 * time.Second
	DefaultTimeout      = 10 * time.Minute
)

// Job is what a handler receives.
type Job struct {
	ID       int64
	Kind     string
	Payload  json.RawMessage
	Attempts int // this run included
}

// Handler runs one job. Its error is stored in jobs.last_error, so it must
// never carry a token, key or other secret. The context ends when the job's
// timeout passes or the server stops.
type Handler func(ctx context.Context, j Job) error

// permanentError marks an error that retrying cannot fix.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent wraps err so the job fails at once instead of being retried. An
// error matching llm.ErrCapReached is treated the same without wrapping.
func Permanent(err error) error { return permanentError{err} }

// Backoff is the default wait before retry number n (n = 1 after the first
// failed attempt): 1 minute, then four times longer each time, at most 6
// hours. With 6 attempts the waits are 1 m, 4 m, 16 m, 64 m and 256 m, so a
// job keeps being retried for about 5 hours 40 minutes before it fails.
func Backoff(n int) time.Duration {
	d := time.Minute
	for i := 1; i < n && d < 6*time.Hour; i++ {
		d *= 4
	}
	return min(d, 6*time.Hour)
}

// Queue holds the job handlers and runs jobs from the store.
type Queue struct {
	Store        *store.Store
	Now          func() time.Time          // default time.Now
	MaxAttempts  int                       // default DefaultMaxAttempts
	Backoff      func(n int) time.Duration // default Backoff
	PollInterval time.Duration             // default DefaultPollInterval
	Timeout      time.Duration             // per run; default DefaultTimeout
	Logf         func(format string, args ...any)

	mu       sync.RWMutex
	handlers map[string]Handler
}

func (q *Queue) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

func (q *Queue) maxAttempts() int {
	if q.MaxAttempts > 0 {
		return q.MaxAttempts
	}
	return DefaultMaxAttempts
}

func (q *Queue) backoff(n int) time.Duration {
	if q.Backoff != nil {
		return q.Backoff(n)
	}
	return Backoff(n)
}

func (q *Queue) logf(format string, args ...any) {
	if q.Logf != nil {
		q.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// Handle registers the handler for a job kind. Registering a kind twice
// panics: it is a programming error.
func (q *Queue) Handle(kind string, h Handler) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if kind == "" || h == nil {
		panic("jobs: Handle needs a kind and a handler")
	}
	if q.handlers == nil {
		q.handlers = map[string]Handler{}
	}
	if _, dup := q.handlers[kind]; dup {
		panic(fmt.Sprintf("jobs: kind %q registered twice", kind))
	}
	q.handlers[kind] = h
}

func (q *Queue) handler(kind string) (Handler, bool) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	h, ok := q.handlers[kind]
	return h, ok
}

// ErrUnknownKind is returned for a job kind with no handler.
var ErrUnknownKind = errors.New("unknown job kind")

// encode checks the kind and turns payload into JSON. A nil payload is {}.
func (q *Queue) encode(kind string, payload any) (string, error) {
	if _, ok := q.handler(kind); !ok {
		return "", fmt.Errorf("jobs: enqueue %q: %w", kind, ErrUnknownKind)
	}
	if payload == nil {
		return "{}", nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("jobs: enqueue %q: payload: %w", kind, err)
	}
	return string(b), nil
}

// Enqueue adds a job of a registered kind that may run from runAfter on.
func (q *Queue) Enqueue(ctx context.Context, kind string, payload any, runAfter time.Time) (int64, error) {
	p, err := q.encode(kind, payload)
	if err != nil {
		return 0, err
	}
	return q.Store.EnqueueJob(ctx, kind, p, runAfter)
}

// EnqueueOnce adds a job unless one with the same kind and payload exists,
// in any state. It reports whether it added one.
func (q *Queue) EnqueueOnce(ctx context.Context, kind string, payload any, runAfter time.Time) (int64, bool, error) {
	p, err := q.encode(kind, payload)
	if err != nil {
		return 0, false, err
	}
	return q.Store.EnqueueJobOnce(ctx, kind, p, runAfter)
}

// Recover requeues jobs left running by a server that stopped mid-job
// (PRD 11.3). Call it once at start, before Run.
func (q *Queue) Recover(ctx context.Context) error {
	requeued, failed, err := q.Store.RequeueRunningJobs(ctx, q.now(), q.maxAttempts())
	if err != nil {
		return fmt.Errorf("jobs: recover: %w", err)
	}
	if requeued > 0 || failed > 0 {
		q.logf("jobs: after restart, %d interrupted jobs requeued, %d failed with no attempts left", requeued, failed)
	}
	return nil
}

// RunOnce claims and runs one due job. It reports whether there was one.
// When ctx ends while a job runs, the job is released back to the queue
// without counting the attempt.
func (q *Queue) RunOnce(ctx context.Context) (bool, error) {
	sj, err := q.Store.ClaimJob(ctx, q.now())
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("jobs: claim: %w", err)
	}
	j := Job{ID: sj.ID, Kind: sj.Kind, Payload: json.RawMessage(sj.Payload), Attempts: sj.Attempts}

	// The job's state is written even if ctx has ended.
	wctx := context.WithoutCancel(ctx)

	h, ok := q.handler(j.Kind)
	if !ok {
		q.logf("jobs: job %d: no handler for kind %q", j.ID, j.Kind)
		return true, q.Store.FailJob(wctx, j.ID, fmt.Sprintf("%v: %q", ErrUnknownKind, j.Kind))
	}

	timeout := q.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	runErr := call(rctx, h, j)
	cancel()

	switch {
	case runErr == nil:
		return true, q.Store.CompleteJob(wctx, j.ID)
	case ctx.Err() != nil:
		// The server is stopping: not the job's fault.
		q.logf("jobs: job %d (%s) stopped by shutdown; requeued", j.ID, j.Kind)
		return true, q.Store.ReleaseJob(wctx, j.ID, q.now())
	}
	// A token cap (PRD 7.3) holds until the day ends, so a retry within
	// the hour would be refused again: the run ends here, like a permanent
	// error. Work that can wait is picked up by the job's next scheduled
	// run; *llm.CapError carries the reset time for a job that reschedules
	// itself.
	if errors.Is(runErr, llm.ErrCapReached) {
		q.logf("jobs: job %d (%s) skipped, not retried: %v", j.ID, j.Kind, runErr)
		return true, q.Store.FailJob(wctx, j.ID, runErr.Error())
	}
	var perm permanentError
	if errors.As(runErr, &perm) || j.Attempts >= q.maxAttempts() {
		q.logf("jobs: job %d (%s) failed on attempt %d: %v", j.ID, j.Kind, j.Attempts, runErr)
		return true, q.Store.FailJob(wctx, j.ID, runErr.Error())
	}
	next := q.now().Add(q.backoff(j.Attempts))
	q.logf("jobs: job %d (%s) attempt %d failed, retry at %s: %v", j.ID, j.Kind, j.Attempts,
		next.UTC().Format(store.TimeLayout), runErr)
	return true, q.Store.RetryJob(wctx, j.ID, next, runErr.Error())
}

// call runs h, turning a panic into an error so one bad job cannot stop the
// worker.
func call(ctx context.Context, h Handler, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return h(ctx, j)
}

// Run works through due jobs until ctx ends, then returns once the job in
// hand is released or finished. Between empty polls it waits PollInterval.
// Several goroutines may call Run on one Queue.
func (q *Queue) Run(ctx context.Context) {
	poll := q.PollInterval
	if poll <= 0 {
		poll = DefaultPollInterval
	}
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		ran, err := q.RunOnce(ctx)
		if err != nil {
			q.logf("jobs: %v", err)
		}
		wait := poll
		if ran && err == nil {
			wait = 0 // more may be due
		}
		t.Reset(wait)
	}
}
