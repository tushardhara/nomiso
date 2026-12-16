package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestJobQueueFailuresBacklog(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada")
	// Sharing queues a place job each (at testNow).
	a := saveOne(t, s, ps[0], "a", true, finding("A", "b"))
	saveOne(t, s, ps[0], "b", true, finding("B", "b"))
	saveOne(t, s, ps[0], "d", false, finding("Draft", "b"))
	later, err := s.EnqueueJob(ctx, "review", `{}`, testNow.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for i, msg := range []string{"place entry 12: llm: place output rejected: x", "place entry 40: llm: place output rejected: x", "place entry 7: boom"} {
		id, err := s.EnqueueJob(ctx, "place", `{"entry_id":99}`, testNow)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec(`UPDATE jobs SET state = 'failed', attempts = ?, last_error = ? WHERE id = ?`, i+1, msg, id); err != nil {
			t.Fatal(err)
		}
	}
	q, err := s.JobQueue(ctx, testNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := []KindQueue{
		{Kind: "place", Due: 2, Failed: 3, Retried: 2, OldestDue: testNow},
		{Kind: "review", Later: 1},
	}
	if !slices.Equal(q, want) {
		t.Fatalf("queue = %+v, want %+v (review job %d)", q, want, later)
	}
	f, err := s.JobFailures(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f, []JobFailure{
		{Kind: "place", Reason: "place entry N: llm: place output rejected: x", Count: 2},
		{Kind: "place", Reason: "place entry N: boom", Count: 1},
	}) {
		t.Fatalf("failures = %+v", f)
	}
	if _, err := s.ApplyPlacement(ctx, job, Placement{EntryID: a}); err != nil {
		t.Fatal(err)
	}
	b, err := s.PlacementBacklog(ctx, testNow.Add(-time.Hour))
	if err != nil || b != (Backlog{Waiting: 1, OldestWaiting: testNow, Placed: 1}) {
		t.Fatalf("backlog = %+v, %v", b, err)
	}
	// A place job that failed for good leaves its entry unfiled, not waiting.
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'failed' WHERE kind = 'place' AND state = 'queued'`); err != nil {
		t.Fatal(err)
	}
	if b, err = s.PlacementBacklog(ctx, testNow.Add(-time.Hour)); err != nil || b != (Backlog{Unfiled: 1, Placed: 1}) {
		t.Fatalf("backlog after failure = %+v, %v", b, err)
	}
}

func TestFailureReason(t *testing.T) {
	for in, want := range map[string]string{
		"":                                 "(no error recorded)",
		"a  b\n c 2026-12-16":              "a b c N-N-N",
		string(make([]rune, 0)) + "x1y22z": "xNyNz",
	} {
		if got := failureReason(in); got != want {
			t.Errorf("failureReason(%q) = %q, want %q", in, got, want)
		}
	}
	long := failureReason(string(slices.Repeat([]byte("a"), 500)))
	if n := len([]rune(long)); n != failureReasonRunes+1 {
		t.Errorf("long reason has %d runes", n)
	}
}
