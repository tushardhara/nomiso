package jobs

import (
	"testing"
	"time"

	_ "time/tzdata"
)

// dues walks now from start for span in one-minute steps and returns each
// distinct due time the schedule reports, checking none is after now and
// none goes back.
func dues(t *testing.T, s Schedule, start time.Time, span time.Duration) []time.Time {
	t.Helper()
	var out []time.Time
	for now := start; now.Before(start.Add(span)); now = now.Add(time.Minute) {
		d := s.Last(now)
		if d.After(now) {
			t.Fatalf("%s: due %v is after now %v", s.Kind, d, now)
		}
		if n := len(out); n > 0 && d.Before(out[n-1]) {
			t.Fatalf("%s: due went back from %v to %v at %v", s.Kind, out[n-1], d, now)
		}
		if n := len(out); n == 0 || !d.Equal(out[n-1]) {
			out = append(out, d)
		}
	}
	return out
}

// With NOMISO_TIMEZONE configurable, the daily jobs and the meeting schedule
// must run once per period across daylight-saving changes, including a
// skipped or repeated hour at the scheduled time (open-source PRD section 3).
func TestSchedulesAcrossDST(t *testing.T) {
	for _, c := range []struct {
		zone  string
		start string // local date three days before a change
	}{
		{"America/New_York", "2027-03-11"}, // 02:00 -> 03:00 on 14 Mar
		{"America/New_York", "2027-11-04"}, // 02:00 -> 01:00 on 7 Nov
		{"Europe/London", "2027-03-25"},    // 01:00 -> 02:00 on 28 Mar
		{"Europe/London", "2027-10-28"},    // 02:00 -> 01:00 on 31 Oct
		{"America/Havana", "2027-03-11"},   // 00:00 -> 01:00 on 14 Mar
		{"America/Havana", "2027-11-04"},   // 01:00 -> 00:00 on 7 Nov
		{"Asia/Kolkata", "2027-03-11"},     // none
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		day, _ := time.ParseInLocation("2006-01-02", c.start, loc)
		for _, s := range []Schedule{Daily("refresh", 0, 30, loc), Daily("review", 2, 0, loc), Daily("x", 1, 30, loc)} {
			ds := dues(t, s, day, 7*24*time.Hour)
			if len(ds) < 7 || len(ds) > 9 { // the day before start, and the window is 7*24h of real time
				t.Errorf("%s %s %s: %d runs in 7 days", c.zone, c.start, s.Kind, len(ds))
			}
			for i := 1; i < len(ds); i++ {
				if gap := ds[i].Sub(ds[i-1]); gap < 22*time.Hour || gap > 26*time.Hour {
					t.Errorf("%s %s %s: %v then %v, %v apart", c.zone, c.start, s.Kind, ds[i-1], ds[i], gap)
				}
			}
		}
		ms, err := ParseMeetings("sun 00:15, sun 02:30, wed 09:00")
		if err != nil {
			t.Fatal(err)
		}
		ds := dues(t, ms.Schedule(loc), day.AddDate(0, 0, -7), 21*24*time.Hour)
		if len(ds) < 8 || len(ds) > 10 {
			t.Errorf("%s %s meetings: %d briefs in 3 weeks: %v", c.zone, c.start, len(ds), ds)
		}
	}
}
