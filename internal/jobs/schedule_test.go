package jobs

import (
	"context"
	"testing"
	"time"
)

func kolkata(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestDailyLast(t *testing.T) {
	loc := kolkata(t)
	sc := Daily("k", 3, 0, loc)
	ist := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	for _, c := range []struct{ now, want time.Time }{
		{ist(9, 2, 59), ist(8, 3, 0)},
		{ist(9, 3, 0), ist(9, 3, 0)},
		{ist(9, 3, 1), ist(9, 3, 0)},
		{ist(9, 23, 59), ist(9, 3, 0)},
		{ist(1, 0, 0), time.Date(2026, 11, 30, 3, 0, 0, 0, loc)}, // across a month
	} {
		// The schedule must not depend on the zone now is expressed in.
		for _, now := range []time.Time{c.now, c.now.UTC()} {
			if got := sc.Last(now); !got.Equal(c.want) {
				t.Errorf("Last(%v) = %v, want %v", now, got, c.want)
			}
		}
	}
	// 03:00 in Kolkata is 21:30 UTC the day before.
	if got := sc.Last(ist(9, 3, 0)).UTC(); got != time.Date(2026, 12, 8, 21, 30, 0, 0, time.UTC) {
		t.Fatalf("03:00 IST in UTC = %v", got)
	}
}

func TestEveryHourLast(t *testing.T) {
	sc := RetentionSchedule()
	loc := kolkata(t)
	for _, c := range []struct{ now, want time.Time }{
		{time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)},
		{time.Date(2026, 12, 9, 12, 59, 59, 999e6, time.UTC), time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)},
		{time.Date(2026, 12, 9, 18, 0, 0, 0, loc), time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}, // 12:30 UTC
	} {
		if got := sc.Last(c.now); !got.Equal(c.want) {
			t.Errorf("Last(%v) = %v, want %v", c.now, got, c.want)
		}
	}
}

func (e *env) scheduler(scheds ...Schedule) *Scheduler {
	return &Scheduler{Queue: e.q, Now: e.clock.Now, Schedules: scheds}
}

func (e *env) schedule(s *Scheduler) []int64 {
	e.t.Helper()
	ids, err := s.RunOnce(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return ids
}

func noop(context.Context, Job) error { return nil }

func TestSchedulerEnqueuesOncePerPeriod(t *testing.T) {
	loc := kolkata(t)
	nightly := Daily("nightly", 3, 0, loc)
	e := newEnv(t)
	e.q.Handle("nightly", noop)
	s := e.scheduler(nightly)

	// The server starts at 17:30 IST: today's 03:00 run is caught up.
	ids := e.schedule(s)
	if len(ids) != 1 {
		t.Fatalf("first tick added %v, want one job", ids)
	}
	first := ids[0]
	j := e.job(first)
	if j.Kind != "nightly" || j.Payload != `{"due":"2026-12-08T21:30:00.000Z"}` || j.RunAfter != "2026-12-08T21:30:00.000Z" {
		t.Fatalf("scheduled job = %+v", j)
	}
	if ids := e.schedule(s); len(ids) != 0 {
		t.Fatalf("second tick added %v", ids)
	}
	if !e.runOnce() {
		t.Fatal("caught-up job did not run at once")
	}

	// A restart, before and after the job ran, adds nothing for the same period.
	e.restart()
	e.q.Handle("nightly", noop)
	s = e.scheduler(nightly)
	if ids := e.schedule(s); len(ids) != 0 {
		t.Fatalf("tick after restart added %v", ids)
	}

	// One millisecond before the next 03:00 IST: nothing. At 03:00: one job.
	e.clock.Set(time.Date(2026, 12, 9, 21, 29, 59, 999e6, time.UTC))
	if ids := e.schedule(s); len(ids) != 0 {
		t.Fatalf("tick before 03:00 added %v", ids)
	}
	e.clock.Set(time.Date(2026, 12, 9, 21, 30, 0, 0, time.UTC))
	ids = e.schedule(s)
	if len(ids) != 1 || ids[0] == first {
		t.Fatalf("tick at 03:00 added %v", ids)
	}
	if j := e.job(ids[0]); j.Payload != `{"due":"2026-12-09T21:30:00.000Z"}` {
		t.Fatalf("second period job = %+v", j)
	}
	e.restart()
	e.q.Handle("nightly", noop)
	if ids := e.schedule(e.scheduler(nightly)); len(ids) != 0 {
		t.Fatalf("tick after a second restart added %v", ids)
	}
	var n int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = 'nightly'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("nightly jobs = %d, %v; want 2", n, err)
	}
}

func TestSchedulerMissedDaysCatchUpOnce(t *testing.T) {
	e := newEnv(t)
	e.q.Handle("nightly", noop)
	s := e.scheduler(Daily("nightly", 3, 0, kolkata(t)))
	e.schedule(s)
	// Down for three days: only the latest period is caught up.
	e.clock.Advance(3 * 24 * time.Hour)
	if ids := e.schedule(s); len(ids) != 1 {
		t.Fatalf("after three days down added %v, want one job", ids)
	}
}

func TestSchedulerRunStopsOnCancel(t *testing.T) {
	e := newEnv(t)
	e.q.Handle(KindRetention, noop)
	s := e.scheduler(RetentionSchedule())
	s.Tick = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { s.Run(ctx); close(stopped) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		e.st.DB.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n)
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run did not schedule on start")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // many ticks, still one job
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	var n int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n)
	if n != 1 {
		t.Fatalf("jobs = %d, want 1", n)
	}
}
