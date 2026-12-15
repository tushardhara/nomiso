package llm

import (
	"testing"
	"time"

	_ "time/tzdata"
)

// A cap's day runs from local midnight to the next, with no gap or overlap,
// also where a daylight-saving change skips or repeats midnight
// (America/Havana) or another hour (open-source PRD section 3).
func TestCapDayAcrossDST(t *testing.T) {
	for _, zone := range []string{"America/Havana", "America/New_York", "Europe/London", "Asia/Kolkata", "UTC"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		c := Caps{Zone: loc}
		for _, from := range []time.Time{time.Date(2027, 3, 11, 0, 0, 0, 0, loc), time.Date(2027, 11, 4, 0, 0, 0, 0, loc)} {
			var prevEnd time.Time
			for now := from; now.Before(from.AddDate(0, 0, 6)); now = now.Add(time.Minute) {
				start, end := c.Day(now)
				if now.Before(start) || !now.Before(end) {
					t.Fatalf("%s: %v is outside its day [%v, %v)", zone, now, start, end)
				}
				if h := end.Sub(start); h < 23*time.Hour || h > 25*time.Hour {
					t.Fatalf("%s: day [%v, %v) lasts %v", zone, start, end, h)
				}
				if !prevEnd.IsZero() && start.After(prevEnd) {
					t.Fatalf("%s: gap between days: %v to %v", zone, prevEnd, start)
				}
				prevEnd = end
			}
		}
	}
}
