package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "time/tzdata" // tests load Asia/Kolkata whatever the host has

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// clock is a fake clock shared by the store and the queue.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(t time.Time)         { c.mu.Lock(); c.t = t; c.mu.Unlock() }
func (c *clock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type env struct {
	t     *testing.T
	path  string
	clock *clock
	st    *store.Store
	q     *Queue
	logs  *strings.Builder
	logMu sync.Mutex
}

var start = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) // 17:30 in Asia/Kolkata

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, path: filepath.Join(t.TempDir(), "n.db"), clock: &clock{t: start}, logs: &strings.Builder{}}
	e.open()
	return e
}

// open opens the database file and a fresh Queue on it, as a server start
// does, with the template a withdrawal renders a stored digest again with.
func (e *env) open() {
	e.t.Helper()
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		e.t.Fatal(err)
	}
	st, err := store.Open(context.Background(), e.path, store.WithClock(e.clock.Now),
		store.WithDigestRender(CorrectedDigestRender(zone)))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { st.Close() })
	e.st = st
	e.q = &Queue{Store: st, Now: e.clock.Now, Logf: func(f string, a ...any) {
		e.logMu.Lock()
		defer e.logMu.Unlock()
		fmt.Fprintf(e.logs, f+"\n", a...)
	}}
}

// restart closes the database and opens it again with a new Queue: what a
// server crash and start look like to the queue.
func (e *env) restart() {
	e.t.Helper()
	if err := e.st.Close(); err != nil {
		e.t.Fatal(err)
	}
	e.open()
}

func (e *env) job(id int64) store.Job {
	e.t.Helper()
	j, err := e.st.Job(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return j
}

func (e *env) runOnce() bool {
	e.t.Helper()
	ran, err := e.q.RunOnce(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return ran
}

func TestEnqueueRunComplete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var got []Job
	e.q.Handle("echo", func(_ context.Context, j Job) error { got = append(got, j); return nil })

	id, err := e.q.Enqueue(ctx, "echo", map[string]int{"entry": 7}, start.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if e.runOnce() {
		t.Fatal("ran a job before run_after")
	}
	e.clock.Advance(time.Minute)
	if !e.runOnce() {
		t.Fatal("due job did not run")
	}
	if len(got) != 1 || got[0].ID != id || got[0].Kind != "echo" || got[0].Attempts != 1 || string(got[0].Payload) != `{"entry":7}` {
		t.Fatalf("handler got %+v", got)
	}
	if j := e.job(id); j.State != "done" || j.Attempts != 1 {
		t.Fatalf("job = %+v", j)
	}
	if e.runOnce() {
		t.Fatal("ran a done job again")
	}
}

func TestUnknownKinds(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.q.Enqueue(ctx, "nope", nil, start); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("enqueue unknown kind = %v, want ErrUnknownKind", err)
	}
	if _, _, err := e.q.EnqueueOnce(ctx, "nope", nil, start); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("enqueue once unknown kind = %v, want ErrUnknownKind", err)
	}
	// A row with no handler (an older binary, or a hand-made row) fails at
	// once, with a clear error, and is not retried.
	id, err := e.st.EnqueueJob(ctx, "ghost", "{}", start)
	if err != nil {
		t.Fatal(err)
	}
	if !e.runOnce() {
		t.Fatal("ghost job not picked up")
	}
	j := e.job(id)
	if j.State != "failed" || !strings.Contains(j.LastError, `unknown job kind: "ghost"`) {
		t.Fatalf("ghost job = %+v", j)
	}
}

func TestHandleTwicePanics(t *testing.T) {
	q := &Queue{}
	q.Handle("k", func(context.Context, Job) error { return nil })
	defer func() {
		if recover() == nil {
			t.Fatal("second Handle for one kind did not panic")
		}
	}()
	q.Handle("k", func(context.Context, Job) error { return nil })
}

func TestBackoffCurve(t *testing.T) {
	want := []time.Duration{time.Minute, 4 * time.Minute, 16 * time.Minute, 64 * time.Minute, 256 * time.Minute, 6 * time.Hour, 6 * time.Hour}
	for i, w := range want {
		if got := Backoff(i + 1); got != w {
			t.Errorf("Backoff(%d) = %v, want %v", i+1, got, w)
		}
	}
	if Backoff(100) != 6*time.Hour {
		t.Error("Backoff not capped at 6 hours")
	}
}

func TestRetryBacksOffThenFails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	calls := 0
	e.q.Handle("flaky", func(context.Context, Job) error { calls++; return fmt.Errorf("upstream said no (%d)", calls) })
	id, err := e.q.Enqueue(ctx, "flaky", nil, start)
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= DefaultMaxAttempts; attempt++ {
		if !e.runOnce() {
			t.Fatalf("attempt %d did not run", attempt)
		}
		j := e.job(id)
		if j.Attempts != attempt || !strings.Contains(j.LastError, fmt.Sprintf("(%d)", attempt)) {
			t.Fatalf("after attempt %d: %+v", attempt, j)
		}
		if attempt == DefaultMaxAttempts {
			if j.State != "failed" {
				t.Fatalf("after the last attempt state = %s, want failed", j.State)
			}
			break
		}
		wait := Backoff(attempt)
		if j.State != "queued" || j.RunAfter != e.clock.Now().Add(wait).Format(store.TimeLayout) {
			t.Fatalf("after attempt %d: state %s, run_after %s; want queued after %v", attempt, j.State, j.RunAfter, wait)
		}
		e.clock.Advance(wait - time.Millisecond)
		if e.runOnce() {
			t.Fatalf("retry %d ran before its backoff was over", attempt)
		}
		e.clock.Advance(time.Millisecond)
	}
	if calls != DefaultMaxAttempts {
		t.Fatalf("handler called %d times, want %d", calls, DefaultMaxAttempts)
	}
	e.clock.Advance(24 * time.Hour)
	if e.runOnce() {
		t.Fatal("a failed job ran again")
	}
}

func TestPermanentErrorFailsAtOnce(t *testing.T) {
	e := newEnv(t)
	e.q.Handle("bad", func(context.Context, Job) error { return Permanent(errors.New("payload names no entry")) })
	id, _ := e.q.Enqueue(context.Background(), "bad", nil, start)
	e.runOnce()
	if j := e.job(id); j.State != "failed" || j.Attempts != 1 || j.LastError != "payload names no entry" {
		t.Fatalf("job = %+v", j)
	}
}

// A job refused by a token cap is not retried: the cap holds until the day
// ends, and backing off 1, 4 and 16 minutes would only be refused again.
// The handler need not wrap the error in Permanent.
func TestCapReachedFailsAtOnce(t *testing.T) {
	e := newEnv(t)
	zone, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	brain := &llm.Capped{Next: llm.Disabled{}, Usage: e.st, Now: e.clock.Now, Caps: llm.Caps{Daily: 1000, Zone: zone}}
	calls := 0
	e.q.Handle("think", func(ctx context.Context, _ Job) error {
		calls++
		_, _, err := brain.Complete(ctx, llm.Request{JobKind: llm.Place, System: "Place it.",
			Input: json.RawMessage(`{"entry": 1}`), Schema: llm.MustSchema(`{"type": "object"}`)})
		return fmt.Errorf("place entry 1: %w", err)
	})
	id, _ := e.q.Enqueue(context.Background(), "think", nil, start)
	e.runOnce()
	j := e.job(id)
	if j.State != "failed" || j.Attempts != 1 || !strings.Contains(j.LastError, "daily token cap reached") ||
		!strings.Contains(j.LastError, "resets 2026-12-10 00:00 IST") {
		t.Fatalf("job = %+v", j)
	}
	if !strings.Contains(e.logs.String(), "skipped, not retried") {
		t.Fatalf("logs = %s", e.logs)
	}
	// Nothing is due again: no retry later in the day.
	e.clock.Advance(6 * time.Hour)
	e.runOnce()
	if calls != 1 {
		t.Fatalf("handler ran %d times", calls)
	}
}

func TestPanicIsRetried(t *testing.T) {
	e := newEnv(t)
	e.q.Handle("boom", func(context.Context, Job) error { panic("nil map") })
	id, _ := e.q.Enqueue(context.Background(), "boom", nil, start)
	e.runOnce()
	if j := e.job(id); j.State != "queued" || !strings.Contains(j.LastError, "panic: nil map") {
		t.Fatalf("job = %+v", j)
	}
}

func TestTimeoutIsRetried(t *testing.T) {
	e := newEnv(t)
	e.q.Timeout = 10 * time.Millisecond
	e.q.Handle("slow", func(ctx context.Context, _ Job) error { <-ctx.Done(); return ctx.Err() })
	id, _ := e.q.Enqueue(context.Background(), "slow", nil, start)
	e.runOnce()
	if j := e.job(id); j.State != "queued" || j.Attempts != 1 || !strings.Contains(j.LastError, "deadline") {
		t.Fatalf("job = %+v", j)
	}
}

func TestRestartMidJobRequeuesIt(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	handle := func(q *Queue, ran *[]int64) {
		q.Handle("work", func(_ context.Context, j Job) error { *ran = append(*ran, j.ID); return nil })
	}
	var ran []int64
	handle(e.q, &ran)
	id, _ := e.q.Enqueue(ctx, "work", nil, start)
	spent, _ := e.q.Enqueue(ctx, "work", nil, start)
	// The server claims both and dies before finishing either. One of them
	// had already used every attempt.
	for range 2 {
		if _, err := e.st.ClaimJob(ctx, start); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.DB.Exec(`UPDATE jobs SET attempts = ? WHERE id = ?`, DefaultMaxAttempts, spent); err != nil {
		t.Fatal(err)
	}
	e.restart()
	handle(e.q, &ran)
	e.clock.Advance(time.Minute)

	if e.runOnce() {
		t.Fatal("a running job was claimed again before Recover")
	}
	if err := e.q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if !e.runOnce() || e.runOnce() {
		t.Fatal("want exactly one job to run after Recover")
	}
	if len(ran) != 1 || ran[0] != id {
		t.Fatalf("ran %v, want [%d]", ran, id)
	}
	if j := e.job(id); j.State != "done" || j.Attempts != 2 {
		t.Fatalf("interrupted job = %+v", j)
	}
	if j := e.job(spent); j.State != "failed" || !strings.Contains(j.LastError, "restart") {
		t.Fatalf("job with no attempts left = %+v", j)
	}
	if !strings.Contains(e.logs.String(), "1 interrupted jobs requeued, 1 failed") {
		t.Fatalf("logs: %s", e.logs)
	}
}

func TestShutdownReleasesTheRunningJob(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.q.Handle("long", func(ctx context.Context, _ Job) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	id, _ := e.q.Enqueue(context.Background(), "long", nil, start)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { e.q.Run(ctx); close(stopped) }()
	<-started
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if j := e.job(id); j.State != "queued" || j.Attempts != 0 {
		t.Fatalf("job after shutdown = %+v; want queued with the attempt not counted", j)
	}
}

func TestRunWorksThroughTheQueue(t *testing.T) {
	e := newEnv(t)
	e.q.PollInterval = 5 * time.Millisecond
	const n = 20
	var mu sync.Mutex
	seen := map[int64]int{}
	var done atomic.Int32
	e.q.Handle("work", func(_ context.Context, j Job) error {
		mu.Lock()
		seen[j.ID]++
		mu.Unlock()
		done.Add(1)
		return nil
	})
	for range n {
		if _, err := e.q.Enqueue(context.Background(), "work", nil, start); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range 3 { // three workers on one queue
		wg.Go(func() { e.q.Run(ctx) })
	}
	deadline := time.Now().Add(5 * time.Second)
	for done.Load() < n && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// One more job enqueued while the workers poll is picked up too.
	late, _ := e.q.Enqueue(context.Background(), "work", nil, start)
	for done.Load() < n+1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	wg.Wait()
	if len(seen) != n+1 {
		t.Fatalf("ran %d distinct jobs, want %d", len(seen), n+1)
	}
	for id, c := range seen {
		if c != 1 {
			t.Errorf("job %d ran %d times", id, c)
		}
	}
	if j := e.job(late); j.State != "done" {
		t.Fatalf("late job = %+v", j)
	}
}

func TestPayloadRoundTrip(t *testing.T) {
	e := newEnv(t)
	type p struct {
		EntryID int64 `json:"entry_id"`
	}
	var got p
	e.q.Handle("place", func(_ context.Context, j Job) error { return json.Unmarshal(j.Payload, &got) })
	e.q.Enqueue(context.Background(), "place", p{EntryID: 412}, start)
	e.runOnce()
	if got.EntryID != 412 {
		t.Fatalf("payload = %+v", got)
	}
}
