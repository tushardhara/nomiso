package store

import (
	"context"
	"slices"
	"testing"
)

// An id withdrawn elsewhere that is another author's entry here (a backup
// from another installation) is left alone; ids not here are skipped; a
// credential not live elsewhere is revoked.
func TestCarryOverMatchesWholeEntry(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	ps := addPeople(t, s, "ada", "bo")
	a := saveOne(t, s, ps[0], "a", true, finding("Ada's finding", "b"))
	b := saveOne(t, s, ps[1], "b", true, finding("Bo's finding", "b"))
	created := func(id int64) string {
		var c string
		if err := s.DB.QueryRow(`SELECT created FROM entries WHERE id = ?`, id).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if _, err := s.DB.Exec(`INSERT INTO credentials (person_id, kind, token_hash, scope, created) VALUES (?, 'cli', 'aa', 'read', ?), (?, 'cli', 'bb', 'read', ?)`,
		ps[0].ID, s.Now(), ps[1].ID, s.Now()); err != nil {
		t.Fatal(err)
	}
	c, err := s.CarryOver(ctx, Revocations{
		Withdrawn: []WithdrawnRef{{ID: a, AuthorID: ps[0].ID, Created: created(a)}, {ID: b, AuthorID: ps[0].ID, Created: created(b)}, {ID: 999, AuthorID: ps[0].ID}},
		Live:      map[string]bool{"aa": true},
	})
	if err != nil || c.Withdrawn != 1 || !slices.Equal(c.Mismatched, []int64{b}) || c.Revoked != 1 {
		t.Fatalf("carried %+v, %v", c, err)
	}
	var st string
	if err := s.DB.QueryRow(`SELECT status FROM entries WHERE id = ?`, b).Scan(&st); err != nil || st != StatusShared {
		t.Fatalf("bo's entry: %s, %v", st, err)
	}
	var revoked bool
	if err := s.DB.QueryRow(`SELECT revoked FROM credentials WHERE token_hash = 'aa'`).Scan(&revoked); err != nil || revoked {
		t.Fatalf("live token revoked: %v, %v", revoked, err)
	}
}
