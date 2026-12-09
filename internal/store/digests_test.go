package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestCreateDigest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	end := testNow
	renders := 0
	nd := func(end time.Time) NewDigest {
		return NewDigest{Kind: DigestDaily, End: end, FirstPeriod: 24 * time.Hour, Synthesis: "template",
			Render: func(in DigestInput) (string, error) { renders++; return "body " + fmtTime(in.Start), nil }}
	}

	if _, err := s.DigestByEnd(ctx, DigestDaily, end); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DigestByEnd before = %v", err)
	}
	if _, _, err := s.CreateDigest(ctx, NewDigest{Kind: DigestDaily, End: end, FirstPeriod: time.Hour}); err == nil {
		t.Fatal("no Render accepted")
	}

	d, created, err := s.CreateDigest(ctx, nd(end))
	if err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}
	first := fmtTime(end.Add(-24 * time.Hour))
	if d.PeriodStart != first || d.PeriodEnd != fmtTime(end) || d.BodyMD != "body "+first || len(d.EntryIDs) != 0 ||
		d.EntryIDs == nil || d.DeliveredAt != "" || d.Synthesis != "template" {
		t.Fatalf("digest = %+v", d)
	}
	var raw string
	if err := s.DB.QueryRow(`SELECT entry_ids FROM digests WHERE id = ?`, d.ID).Scan(&raw); err != nil || raw != "[]" {
		t.Fatalf("entry_ids = %q, %v", raw, err)
	}

	// Again for the same end: the stored row, not rendered again.
	again, created, err := s.CreateDigest(ctx, nd(end))
	if err != nil || created || again.ID != d.ID || renders != 1 {
		t.Fatalf("second create = %+v, %v, %v (renders %d)", again, created, err, renders)
	}

	// The next one starts where this one ended.
	next, _, err := s.CreateDigest(ctx, nd(end.Add(24*time.Hour)))
	if err != nil || next.PeriodStart != d.PeriodEnd {
		t.Fatalf("next = %+v, %v", next, err)
	}

	// A period that ends before an existing digest is covered by it.
	if _, _, err := s.CreateDigest(ctx, nd(end.Add(12*time.Hour))); !errors.Is(err, ErrDigestCovered) {
		t.Fatalf("covered create = %v", err)
	}
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM digests`).Scan(&n)
	if n != 2 {
		t.Fatalf("digests = %d, want 2", n)
	}

	if ok, err := s.MarkDigestDelivered(ctx, d.ID, end.Add(time.Minute), 3); err != nil || !ok {
		t.Fatalf("mark = %v, %v", ok, err)
	}
	if ok, err := s.MarkDigestDelivered(ctx, d.ID, end.Add(time.Hour), 3); err != nil || ok {
		t.Fatalf("second mark = %v, %v", ok, err)
	}
	got, err := s.DigestByEnd(ctx, DigestDaily, end)
	if err != nil || got.DeliveredAt != fmtTime(end.Add(time.Minute)) {
		t.Fatalf("delivered digest = %+v, %v", got, err)
	}
	if rows := auditRows(t, s, "digest.deliver"); len(rows) != 1 || rows[0] != "digest 1: 3 recipients" {
		t.Fatalf("deliver audit = %q", rows)
	}
	if rows := auditRows(t, s, "digest.create"); len(rows) != 2 {
		t.Fatalf("create audit = %q", rows)
	}
}

// PeekDigest reads what CreateDigest would render, and writes nothing.
func TestPeekDigest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	nd := NewDigest{Kind: DigestDaily, End: testNow, FirstPeriod: 24 * time.Hour, Synthesis: "template"}
	peeked, err := s.PeekDigest(ctx, nd)
	if err != nil {
		t.Fatal(err)
	}
	if !peeked.Start.Equal(testNow.Add(-24*time.Hour)) || !peeked.End.Equal(testNow) || len(peeked.Captures) != 1 {
		t.Fatalf("peeked = %+v", peeked)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM digests`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("peek wrote %d digests (%v)", n, err)
	}
	var rendered DigestInput
	nd.Render = func(in DigestInput) (string, error) { rendered = in; return "body", nil }
	if _, _, err := s.CreateDigest(ctx, nd); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(peeked, rendered) {
		t.Fatalf("peeked %+v, rendered from %+v", peeked, rendered)
	}
	// An earlier period is covered by the digest just made.
	nd.End = testNow.Add(-time.Hour)
	if _, err := s.PeekDigest(ctx, nd); !errors.Is(err, ErrDigestCovered) {
		t.Fatalf("covered peek = %v", err)
	}
	if _, err := s.PeekDigest(ctx, NewDigest{Kind: DigestDaily, End: testNow}); err == nil {
		t.Fatal("no FirstPeriod accepted")
	}
}
