package store

import (
	"context"
	"errors"
	"testing"
)

func TestAddAndListPeople(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.AddPerson(ctx, "cy", " Cy@Example.com "); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	ps, err := s.People(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].Name != "ada" || ps[1].Name != "cy" || ps[1].Email != "cy@example.com" {
		t.Fatalf("people = %+v", ps)
	}
	if ps[0].Created != "2026-12-09T12:00:00.000Z" {
		t.Fatalf("created = %q", ps[0].Created)
	}
}

func TestAddPersonRejects(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, email string }{
		{"ada", "other@example.com"},    // name taken
		{"ada2", "ADA@example.com"},     // address taken, any case
		{"Ada", "a@example.com"},        // upper case name
		{"1ada", "b@example.com"},       // starts with a digit
		{"", "c@example.com"},           // empty
		{"bo", "not-an-address"},        // no @
		{"bo", "Bo <bo@example.com>"},   // display name
		{"bo", "bo@example.com, x@y.z"}, // two addresses
	} {
		if _, err := s.AddPerson(ctx, tc.name, tc.email); err == nil {
			t.Errorf("AddPerson(%q, %q) accepted", tc.name, tc.email)
		}
	}
	if _, err := s.AddPerson(ctx, "ada", "x@example.com"); !errors.Is(err, ErrExists) {
		t.Errorf("duplicate name: err = %v, want ErrExists", err)
	}
}

func TestDisablePerson(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	p, err := s.AddPerson(ctx, "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for i, kind := range []string{"cli", "oauth_access", "oauth_refresh", "web_session"} {
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO credentials (person_id, kind, token_hash, scope, created) VALUES (?, ?, ?, 'read', ?)`,
			p.ID, kind, string(rune('a'+i)), s.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.PersonByEmail(ctx, "ADA@example.com"); err != nil || got.ID != p.ID {
		t.Fatalf("PersonByEmail before disable = %+v, %v", got, err)
	}

	n, err := s.DisablePerson(ctx, "ada")
	if err != nil || n != 4 {
		t.Fatalf("DisablePerson = %d, %v; want 4 revoked", n, err)
	}
	if _, err := s.PersonByEmail(ctx, "ada@example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled person still found: %v", err)
	}
	var live int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM credentials WHERE revoked = 0`).Scan(&live); err != nil || live != 0 {
		t.Fatalf("live credentials after disable = %d, %v", live, err)
	}
	if _, err := s.DisablePerson(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disable unknown: %v", err)
	}

	if err := s.EnablePerson(ctx, "ada"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PersonByEmail(ctx, "ada@example.com"); err != nil {
		t.Fatalf("re-enabled person not found: %v", err)
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM credentials WHERE revoked = 0`).Scan(&live); err != nil || live != 0 {
		t.Fatalf("enable must not restore credentials: live = %d", live)
	}

	var actions []string
	rows, err := s.DB.QueryContext(ctx, `SELECT action FROM audit WHERE via = 'admin' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		rows.Scan(&a)
		actions = append(actions, a)
	}
	if len(actions) != 3 || actions[0] != "person.add" || actions[1] != "person.disable" || actions[2] != "person.enable" {
		t.Fatalf("audit = %v", actions)
	}
}

func TestPersonByEmailUnknownOrInvalid(t *testing.T) {
	s := openTest(t)
	for _, e := range []string{"nobody@example.com", "garbage", ""} {
		if _, err := s.PersonByEmail(context.Background(), e); !errors.Is(err, ErrNotFound) {
			t.Errorf("PersonByEmail(%q) err = %v, want ErrNotFound", e, err)
		}
	}
}
