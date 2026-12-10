package seed

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

// Identify finds every shared entry of a loaded dataset, placed or not, and
// writes nothing.
func TestIdentify(t *testing.T) {
	ctx := context.Background()
	k := M2().AnswerKey()
	for _, unplaced := range []bool{false, true} {
		s := openStore(t)
		load(t, s, Options{Unplaced: unplaced})
		before := dump(t, s)
		l, err := Identify(ctx, s, M2())
		if err != nil {
			t.Fatal(err)
		}
		if l.Unplaced != unplaced || len(l.Entries) != k.Counts.Shared {
			t.Fatalf("unplaced %v: %v, %d entries, want %d", unplaced, l.Unplaced, len(l.Entries), k.Counts.Shared)
		}
		for _, e := range k.Entries {
			if id, ok := l.Entries[e.Key]; ok != (e.Outcome == OutcomeShared) || (ok && id != e.FreshID) {
				t.Fatalf("%s (%s): id %d, want %d", e.Key, e.Outcome, id, e.FreshID)
			}
		}
		if after := dump(t, s); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Fatal("Identify wrote to the database")
		}
	}
}

// Identify refuses anything but the dataset alone: a real team's database
// is never read as the dataset.
func TestIdentifyRefuses(t *testing.T) {
	ctx := context.Background()
	refused := func(name string, s *store.Store) {
		t.Helper()
		if _, err := Identify(ctx, s, M2()); !errors.Is(err, ErrNotSeeded) {
			t.Errorf("%s: err = %v, want ErrNotSeeded", name, err)
		}
	}

	refused("empty", openStore(t))

	s := openStore(t)
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	load(t, s, Options{Force: true})
	refused("beside a real person", s)

	s = openStore(t)
	if _, err := s.AddPerson(ctx, "fictional-ada", "fictional-ada@example.com"); err != nil {
		t.Fatal(err)
	}
	refused("an author but no finished load", s)

	// A finished load plus one more shared entry.
	s = openStore(t)
	load(t, s, Options{})
	bo, err := s.PersonByName(ctx, "fictional-bo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveCapture(ctx, store.NewCapture{PersonID: bo.ID, Via: "mcp", Source: "claude-chat", Consent: store.ConsentExplicit,
		Share: true, IdempotencyKey: "extra", Entries: []store.NewEntry{{Kind: "finding", Evidence: "observation",
			Title: "A real finding", Body: "Something the team found."}}}); err != nil {
		t.Fatal(err)
	}
	refused("an extra shared entry", s)

	// A shared entry missing: withdrawn after the load.
	s = openStore(t)
	res := load(t, s, Options{})
	if bo, err = s.PersonByName(ctx, "fictional-bo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WithdrawEntry(ctx, bo.ID, res.Entries["e03"], "mcp"); err != nil {
		t.Fatal(err)
	}
	refused("a shared entry withdrawn", s)
}
