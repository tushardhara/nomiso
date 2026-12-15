package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRetireJobs(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	add := func(kind string) int64 {
		id, err := s.EnqueueJob(ctx, kind, "{}", now)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	queued, running, other := add("digest"), add("meeting_brief"), add("refresh")
	done := add("correction")
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'running' WHERE id = ?`, running); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'done' WHERE id = ?`, done); err != nil {
		t.Fatal(err)
	}
	kinds := []string{"digest", "meeting_brief", "correction"}
	n, err := s.RetireJobs(ctx, kinds, "retired")
	if err != nil || n != 2 {
		t.Fatalf("RetireJobs = %d, %v; want 2", n, err)
	}
	state := func(id int64) (st, last string) {
		t.Helper()
		var l *string
		if err := s.DB.QueryRow(`SELECT state, last_error FROM jobs WHERE id = ?`, id).Scan(&st, &l); err != nil {
			t.Fatal(err)
		}
		if l != nil {
			last = *l
		}
		return st, last
	}
	for id, want := range map[int64]string{queued: "failed", running: "failed", other: "queued", done: "done"} {
		if got, _ := state(id); got != want {
			t.Errorf("job %d state %q, want %q", id, got, want)
		}
	}
	if _, last := state(queued); last != "retired" {
		t.Errorf("last_error %q", last)
	}
	if n, err := s.RetireJobs(ctx, kinds, "retired"); err != nil || n != 0 {
		t.Fatalf("second RetireJobs = %d, %v", n, err)
	}
}

func TestNewestSharedFrom(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{base, base.Add(time.Hour), base.Add(2 * time.Hour), base.Add(2 * time.Hour)} {
		id := insertEntry(t, s, fmt.Sprintf("entry %d", i), "body", "")
		if _, err := s.DB.Exec(`UPDATE entries SET shared_at = ? WHERE id = ?`, fmtTime(at), id); err != nil {
			t.Fatal(err)
		}
	}
	end := base.Add(24 * time.Hour)
	for _, c := range []struct {
		n    int
		cut  bool
		from time.Time
	}{
		{4, false, time.Time{}},
		{10, false, time.Time{}},
		{3, true, base.Add(time.Hour)},
		{2, true, base.Add(2 * time.Hour)},
		{1, true, base.Add(2 * time.Hour)}, // two at the same instant: both kept
	} {
		from, cut, err := s.NewestSharedFrom(ctx, base, end, c.n)
		if err != nil || cut != c.cut || !from.Equal(c.from) {
			t.Errorf("n=%d: %v, %v, %v; want %v, %v", c.n, from, cut, err, c.from, c.cut)
		}
	}
}
