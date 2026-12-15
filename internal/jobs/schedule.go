package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// TeamZone is the Playable founding team's zone: the m2 dataset's calendar
// (internal/eval, internal/seed) and the Playable profile's default
// (org.Org.DefaultZone). nomisod's own zone is configuration
// (NOMISO_TIMEZONE, internal/config). The server loads zones without the
// host's zone files, so cmd/nomisod imports time/tzdata ("go doc
// time/tzdata" and "go doc time.LoadLocation", Go 1.26.4, checked 10 Dec
// 2026: LoadLocation falls back to the embedded copy when the system has
// none).
const TeamZone = "Asia/Kolkata"

// DefaultTick is how often the scheduler looks for a due period.
const DefaultTick = time.Minute

// Schedule is one recurring job.
type Schedule struct {
	Kind string
	// Last returns the most recent time at or before now the job was due.
	Last func(now time.Time) time.Time
}

// Daily is due every day at hour:minute in loc. A time a daylight-saving
// change skips or repeats is normalised by time.Date, so the job still runs
// once that day (schedule_dst_test.go).
func Daily(kind string, hour, minute int, loc *time.Location) Schedule {
	return Schedule{Kind: kind, Last: func(now time.Time) time.Time {
		n := now.In(loc)
		t := time.Date(n.Year(), n.Month(), n.Day(), hour, minute, 0, 0, loc)
		if t.After(now) {
			t = time.Date(n.Year(), n.Month(), n.Day()-1, hour, minute, 0, 0, loc)
		}
		return t
	}}
}

// Every is due at each whole multiple of d, as time.Truncate counts them:
// for time.Hour, at the top of every UTC hour.
func Every(kind string, d time.Duration) Schedule {
	return Schedule{Kind: kind, Last: func(now time.Time) time.Time {
		return now.UTC().Truncate(d)
	}}
}

// Due is the payload of a scheduled job: the time it was due, in UTC.
// A digest handler (PR 11) reads its period from it.
type Due struct {
	Due string `json:"due"`
}

// Scheduler enqueues recurring jobs. On each tick, and once at start, it
// enqueues the most recent due period of each schedule unless a job for that
// period already exists, in any state. So a restart neither repeats a period
// nor misses the last one (PRD 11.3).
type Scheduler struct {
	Queue     *Queue
	Schedules []Schedule
	Now       func() time.Time // default time.Now
	Tick      time.Duration    // default DefaultTick
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// RunOnce enqueues whatever is due now. It returns the ids of jobs it added.
func (s *Scheduler) RunOnce(ctx context.Context) ([]int64, error) {
	now := s.now()
	var added []int64
	for _, sc := range s.Schedules {
		due := sc.Last(now)
		id, ok, err := s.Queue.EnqueueOnce(ctx, sc.Kind, Due{Due: due.UTC().Format(store.TimeLayout)}, due)
		if err != nil {
			return added, fmt.Errorf("jobs: schedule %s: %w", sc.Kind, err)
		}
		if ok {
			added = append(added, id)
		}
	}
	return added, nil
}

// Run calls RunOnce at start and on every tick until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	tick := s.Tick
	if tick <= 0 {
		tick = DefaultTick
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		if _, err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
			s.Queue.logf("%v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
