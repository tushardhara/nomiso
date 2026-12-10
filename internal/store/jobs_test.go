package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustJob(t *testing.T, s *Store, id int64) Job {
	t.Helper()
	j, err := s.Job(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestJobLifecycle(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id, err := s.EnqueueJob(ctx, "k", `{"a":1}`, testNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if j := mustJob(t, s, id); j.State != "queued" || j.Attempts != 0 || j.Payload != `{"a":1}` || j.Created != s.Now() {
		t.Fatalf("enqueued job = %+v", j)
	}
	if _, err := s.ClaimJob(ctx, testNow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim before run_after = %v, want ErrNotFound", err)
	}
	j, err := s.ClaimJob(ctx, testNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if j.ID != id || j.State != "running" || j.Attempts != 1 || j.Kind != "k" {
		t.Fatalf("claimed = %+v", j)
	}
	if got := mustJob(t, s, id); got.State != "running" || got.Attempts != 1 {
		t.Fatalf("stored after claim = %+v", got)
	}
	if _, err := s.ClaimJob(ctx, testNow.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second claim = %v, want ErrNotFound", err)
	}
	if err := s.CompleteJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := mustJob(t, s, id); got.State != "done" {
		t.Fatalf("state = %s, want done", got.State)
	}
	// Finishing twice, or retrying a finished job, changes nothing.
	for _, err := range []error{
		s.CompleteJob(ctx, id),
		s.RetryJob(ctx, id, testNow, "x"),
		s.FailJob(ctx, id, "x"),
		s.ReleaseJob(ctx, id, testNow),
	} {
		if !errors.Is(err, ErrNotRunning) {
			t.Errorf("change to a done job = %v, want ErrNotRunning", err)
		}
	}
	if got := mustJob(t, s, id); got.State != "done" || got.LastError != "" {
		t.Fatalf("done job changed: %+v", got)
	}
}

func TestClaimTakesOldestDueFirst(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	late, _ := s.EnqueueJob(ctx, "k", "{}", testNow.Add(-time.Minute))
	early, _ := s.EnqueueJob(ctx, "k", "{}", testNow.Add(-time.Hour))
	future, _ := s.EnqueueJob(ctx, "k", "{}", testNow.Add(time.Hour))
	for _, want := range []int64{early, late} {
		j, err := s.ClaimJob(ctx, testNow)
		if err != nil || j.ID != want {
			t.Fatalf("claim = %d, %v; want %d", j.ID, err, want)
		}
	}
	if _, err := s.ClaimJob(ctx, testNow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("job %d claimed before it was due", future)
	}
}

func TestConcurrentClaimRunsEachJobOnce(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()

	// One job, two workers: exactly one wins.
	id, _ := s.EnqueueJob(ctx, "k", "{}", testNow)
	var wg sync.WaitGroup
	results := make([]error, 2)
	start := make(chan struct{})
	for i := range results {
		wg.Go(func() {
			<-start
			_, results[i] = s.ClaimJob(ctx, testNow)
		})
	}
	close(start)
	wg.Wait()
	won, lost := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			won++
		case errors.Is(err, ErrNotFound):
			lost++
		default:
			t.Fatalf("claim: %v", err)
		}
	}
	if won != 1 || lost != 1 {
		t.Fatalf("won %d, lost %d; want 1 and 1", won, lost)
	}
	if j := mustJob(t, s, id); j.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", j.Attempts)
	}

	// Many jobs, many workers: every job claimed once, none twice.
	const jobs, workers = 40, 6
	for range jobs {
		if _, err := s.EnqueueJob(ctx, "k", "{}", testNow); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	seen := map[int64]int{}
	for range workers {
		wg.Go(func() {
			for {
				j, err := s.ClaimJob(ctx, testNow)
				if errors.Is(err, ErrNotFound) {
					return
				}
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				seen[j.ID]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(seen) != jobs {
		t.Fatalf("claimed %d distinct jobs, want %d", len(seen), jobs)
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("job %d claimed %d times", id, n)
		}
	}
}

func TestRetryFailRelease(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id, _ := s.EnqueueJob(ctx, "k", "{}", testNow)

	if _, err := s.ClaimJob(ctx, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryJob(ctx, id, testNow.Add(time.Minute), "boom"); err != nil {
		t.Fatal(err)
	}
	j := mustJob(t, s, id)
	if j.State != "queued" || j.Attempts != 1 || j.LastError != "boom" || j.RunAfter != fmtTime(testNow.Add(time.Minute)) {
		t.Fatalf("after retry = %+v", j)
	}

	// Released by a shutdown: back in the queue, attempt not counted.
	if _, err := s.ClaimJob(ctx, testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseJob(ctx, id, testNow.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if j := mustJob(t, s, id); j.State != "queued" || j.Attempts != 1 {
		t.Fatalf("after release = %+v", j)
	}

	if _, err := s.ClaimJob(ctx, testNow.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("é", MaxJobError) // two bytes each
	if err := s.FailJob(ctx, id, long); err != nil {
		t.Fatal(err)
	}
	j = mustJob(t, s, id)
	if j.State != "failed" || j.Attempts != 2 {
		t.Fatalf("after fail = %+v", j)
	}
	if len(j.LastError) > MaxJobError || len(j.LastError) < MaxJobError-1 || !strings.HasPrefix(long, j.LastError) {
		t.Fatalf("last_error not cut to %d bytes on a rune boundary: %d bytes", MaxJobError, len(j.LastError))
	}
	if _, err := s.ClaimJob(ctx, testNow.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatal("a failed job was claimed")
	}
}

func TestRequeueRunningJobs(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	const maxAttempts = 3
	fresh, _ := s.EnqueueJob(ctx, "k", "{}", testNow)
	spent, _ := s.EnqueueJob(ctx, "k", "{}", testNow)
	queued, _ := s.EnqueueJob(ctx, "k", "{}", testNow.Add(time.Hour))
	if _, err := s.DB.ExecContext(ctx, `UPDATE jobs SET state = 'running', attempts = 1 WHERE id = ?`, fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE jobs SET state = 'running', attempts = ? WHERE id = ?`, maxAttempts, spent); err != nil {
		t.Fatal(err)
	}

	restart := testNow.Add(10 * time.Minute)
	requeued, failed, err := s.RequeueRunningJobs(ctx, restart, maxAttempts)
	if err != nil {
		t.Fatal(err)
	}
	if requeued != 1 || failed != 1 {
		t.Fatalf("requeued %d, failed %d; want 1 and 1", requeued, failed)
	}
	if j := mustJob(t, s, fresh); j.State != "queued" || j.Attempts != 1 || j.RunAfter != fmtTime(restart) || j.LastError == "" {
		t.Fatalf("interrupted job = %+v", j)
	}
	if j := mustJob(t, s, spent); j.State != "failed" || !strings.Contains(j.LastError, "restart") {
		t.Fatalf("job with no attempts left = %+v", j)
	}
	if j := mustJob(t, s, queued); j.State != "queued" || j.LastError != "" {
		t.Fatalf("queued job touched: %+v", j)
	}
	// Running again finds nothing.
	if r, f, err := s.RequeueRunningJobs(ctx, restart, maxAttempts); err != nil || r != 0 || f != 0 {
		t.Fatalf("second requeue = %d, %d, %v", r, f, err)
	}
}

func TestEnqueueJobOnce(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id, added, err := s.EnqueueJobOnce(ctx, "k", `{"due":"x"}`, testNow)
	if err != nil || !added {
		t.Fatalf("first = %d, %v, %v", id, added, err)
	}
	again, added, err := s.EnqueueJobOnce(ctx, "k", `{"due":"x"}`, testNow)
	if err != nil || added || again != id {
		t.Fatalf("second = %d, %v, %v; want %d, false", again, added, err, id)
	}
	// Still a duplicate after the job ran.
	if _, err := s.ClaimJob(ctx, testNow); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, added, _ := s.EnqueueJobOnce(ctx, "k", `{"due":"x"}`, testNow); added {
		t.Fatal("re-added a job that is done")
	}
	// Another period, or another kind, is a new job.
	for _, kp := range [][2]string{{"k", `{"due":"y"}`}, {"other", `{"due":"x"}`}} {
		if _, added, err := s.EnqueueJobOnce(ctx, kp[0], kp[1], testNow); err != nil || !added {
			t.Fatalf("%s %s not added: %v", kp[0], kp[1], err)
		}
	}

	// Concurrent callers add one job between them.
	var wg sync.WaitGroup
	var mu sync.Mutex
	adds := 0
	for range 8 {
		wg.Go(func() {
			_, added, err := s.EnqueueJobOnce(ctx, "k", `{"due":"z"}`, testNow)
			if err != nil {
				t.Error(err)
			}
			if added {
				mu.Lock()
				adds++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE payload = '{"due":"z"}'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if adds != 1 || n != 1 {
		t.Fatalf("concurrent once: %d adds, %d rows; want 1 and 1", adds, n)
	}
}

func TestJobStates(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if js, err := s.JobStates(ctx, testNow); err != nil || js != (JobStates{}) {
		t.Fatalf("empty queue = %+v, %v", js, err)
	}
	enqueue := func(at time.Time) int64 {
		t.Helper()
		id, err := s.EnqueueJob(ctx, "k", `{}`, at)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	later := testNow.Add(time.Hour)
	enqueue(testNow.Add(-time.Minute)) // runs and is done
	enqueue(testNow.Add(-time.Second)) // runs and fails
	enqueue(testNow)                   // runs and stays running
	due := enqueue(testNow)            // due, never claimed
	enqueue(later)                     // queued for later
	enqueue(later.Add(time.Hour))      // later still
	for i, finish := range []func(int64) error{
		func(id int64) error { return s.CompleteJob(ctx, id) },
		func(id int64) error { return s.FailJob(ctx, id, "boom") },
		func(int64) error { return nil },
	} {
		j, err := s.ClaimJob(ctx, testNow)
		if err != nil {
			t.Fatalf("claim %d: %v", i, err)
		}
		if err := finish(j.ID); err != nil {
			t.Fatal(err)
		}
	}
	js, err := s.JobStates(ctx, testNow)
	if err != nil {
		t.Fatal(err)
	}
	want := JobStates{Due: 1, Later: 2, Running: 1, Done: 1, Failed: 1, NextLater: later, Attempted: 3}
	if js != want {
		t.Fatalf("states = %+v, want %+v", js, want)
	}
	// At the later time the first later job is due too.
	if js, _ := s.JobStates(ctx, later); js.Due != 2 || js.Later != 1 || !js.NextLater.Equal(later.Add(time.Hour)) {
		t.Fatalf("states later = %+v", js)
	}

	failed, err := s.JobsInState(ctx, "failed", 10)
	if err != nil || len(failed) != 1 || failed[0].LastError != "boom" {
		t.Fatalf("failed = %+v, %v", failed, err)
	}
	queued, err := s.JobsInState(ctx, "queued", 2)
	if err != nil || len(queued) != 2 || queued[0].ID != due {
		t.Fatalf("queued = %+v, %v", queued, err)
	}
	if _, err := s.JobsInState(ctx, "queued", 0); err == nil {
		t.Fatal("limit 0 accepted")
	}
}
