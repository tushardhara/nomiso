package eval

import (
	"fmt"
	"sync"
	"time"

	"github.com/tushardhara/nomiso/internal/seed"
)

// Scenario is when each stage of the pipeline runs, on the dataset's
// calendar. The dataset's dates are fixed, and every job reads its period
// or window from the clock (review's 7 days, the digest's 24 hours, the
// brief's 7 days and its "too late" rule), so the eval runs on this
// calendar, never on the wall clock (PRD 18: harnesses run with a clock
// pinned near the end of the dataset).
type Scenario struct {
	// Place: the shared entries, all waiting, are placed, as at a start of
	// nomisod after the dataset's last capture. Then the draft's author
	// files it in its thread, where it stays a draft.
	Place time.Time
	// Refresh: every stale thread is refreshed, as `nomisod admin refresh
	// --all` queues it.
	Refresh time.Time
	// Review: job review runs once, as `nomisod admin review` queues it.
	Review time.Time
	// DigestDue: the daily digest's period end (20:00). Its period holds
	// the last day's entries and the insights and links made above.
	DigestDue time.Time
	// BriefDue: the meeting brief's period end, jobs.MeetingBriefLead before
	// the meeting; its period reaches back jobs.MeetingFirstPeriod.
	BriefDue time.Time
	// Team: get_team_context is read.
	Team time.Time
	// Withdraw: an entry an understanding cites is withdrawn by its author
	// and the queue runs the refresh that follows.
	Withdraw time.Time
	// WithdrawKey is the entry to withdraw when an understanding cites it;
	// otherwise the first entry outside the planted cases that one cites.
	WithdrawKey string
}

// ScenarioFor returns the scenario for a dataset, in zone (jobs.TeamZone).
func ScenarioFor(ds seed.Dataset, zone *time.Location) (Scenario, error) {
	if ds.Name != "m2" {
		return Scenario{}, fmt.Errorf("eval: no scenario for dataset %q (have: m2)", ds.Name)
	}
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, zone) }
	// The m2 dataset's last capture is Thu 3 Dec 2026 14:00 India time.
	// Thu 3 Dec: place, refresh, review, then the 20:00 digest. Fri 4 Dec:
	// the brief for a 10:00 meeting, the team context, the withdrawal. The
	// token caps count per day in the same zone, so the run spends on these
	// two days of the caps (Budget).
	return Scenario{
		Place:       at(3, 14, 30),
		Refresh:     at(3, 15, 0),
		Review:      at(3, 15, 30),
		DigestDue:   at(3, 20, 0),
		BriefDue:    at(4, 9, 30),
		Team:        at(4, 9, 45),
		Withdraw:    at(4, 10, 0),
		WithdrawKey: "e58",
	}, nil
}

// Clock is the scenario's clock: the time every job, the store and the
// token caps see. A frozen clock (offline) shows exactly the stage's time;
// a live one moves on with the wall clock from there, so a retry's backoff
// and a model's minutes pass as they would. It never goes back.
type Clock struct {
	mu   sync.Mutex
	at   time.Time        // scenario time at the last Set
	set  time.Time        // wall time at the last Set
	wall func() time.Time // nil: frozen
}

// NewClock starts a clock at start. wall is time.Now for a live clock, nil
// for a frozen one.
func NewClock(start time.Time, wall func() time.Time) *Clock {
	c := &Clock{at: start, wall: wall}
	if wall != nil {
		c.set = wall()
	}
	return c
}

// Now is the scenario's time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now()
}

func (c *Clock) now() time.Time {
	if c.wall == nil {
		return c.at
	}
	return c.at.Add(c.wall().Sub(c.set))
}

// Set moves the clock to t, or leaves it where it is if it is past t
// already: a live stage that ran late is not undone.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now := c.now(); now.After(t) {
		t = now
	}
	c.at = t
	if c.wall != nil {
		c.set = c.wall()
	}
}
