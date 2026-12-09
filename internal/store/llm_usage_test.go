package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestRecordLLMUsage(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.RecordLLMUsage(ctx, "place", "test-model-small", 1200, 80); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordLLMUsage(ctx, "refresh", "test-model-large", 0, 0); err != nil {
		t.Fatal(err)
	}
	got, err := s.LLMUsageSince(ctx, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2", len(got))
	}
	u := got[0]
	if u.JobKind != "place" || u.Model != "test-model-small" || u.InTokens != 1200 || u.OutTokens != 80 || u.Created != fmtTime(testNow) {
		t.Fatalf("first row = %+v", u)
	}
	later, err := s.LLMUsageSince(ctx, testNow.Add(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if len(later) != 0 {
		t.Fatalf("rows after now: %+v", later)
	}
}

// The caps sum input and output per kind from a time on; earlier rows do
// not count.
func TestLLMTokensSince(t *testing.T) {
	now := testNow
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "nomiso.db"), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, r := range []struct {
		at      time.Time
		kind    string
		in, out int64
	}{
		{testNow.Add(-time.Hour), "place", 1000, 100}, // before the window
		{testNow, "place", 1200, 80},
		{testNow.Add(time.Minute), "place", 300, 20},
		{testNow.Add(time.Minute), "refresh", 5000, 600},
	} {
		now = r.at
		if err := s.RecordLLMUsage(ctx, r.kind, "test-model", r.in, r.out); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LLMTokensSince(ctx, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int64{"place": 1600, "refresh": 5600}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %v, want %v", got, want)
	}
	none, err := s.LLMTokensSince(ctx, testNow.Add(time.Hour))
	if err != nil || len(none) != 0 {
		t.Fatalf("later window: %v, %v", none, err)
	}
}

func TestRecordLLMUsageRejectsBadRows(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	for _, c := range []struct {
		name, kind, model string
		in, out           int64
	}{
		{"no kind", "", "m", 1, 1},
		{"no model", "place", "", 1, 1},
		{"negative in", "place", "m", -1, 1},
		{"negative out", "place", "m", 1, -1},
	} {
		if err := s.RecordLLMUsage(ctx, c.kind, c.model, c.in, c.out); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}
	if got, _ := s.LLMUsageSince(ctx, time.Time{}); len(got) != 0 {
		t.Fatalf("bad rows written: %+v", got)
	}
}
