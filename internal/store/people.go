package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
)

// Person is a registered founder. Only `nomisod admin` on the server shell
// adds or disables people (PRD section 9).
type Person struct {
	ID       int64
	Name     string
	Email    string
	Disabled bool
	LastSeen string // "" if never
	Created  string
}

// ErrNotFound is returned when a looked-up row does not exist.
var ErrNotFound = errors.New("not found")

// ErrExists is returned when a unique name or address is already taken.
var ErrExists = errors.New("already exists")

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// NormalizeEmail returns the address in the form it is stored and compared
// in: a bare address, trimmed and lower-cased. It rejects display names and
// anything net/mail cannot parse.
func NormalizeEmail(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s || !strings.Contains(s, "@") {
		return "", fmt.Errorf("invalid email address %q", s)
	}
	return s, nil
}

// AddPerson registers a founder by short name (lower case, as used for
// attribution) and sign-in address.
func (s *Store) AddPerson(ctx context.Context, name, email string) (Person, error) {
	name = strings.TrimSpace(name)
	if !nameRE.MatchString(name) {
		return Person{}, fmt.Errorf("store: invalid name %q: use a-z, 0-9 and -, starting with a letter, at most 32", name)
	}
	email, err := NormalizeEmail(email)
	if err != nil {
		return Person{}, fmt.Errorf("store: %w", err)
	}
	p := Person{Name: name, Email: email, Created: s.Now()}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM people WHERE name = ? OR email = ?`, name, email).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("person %q or address: %w", name, ErrExists)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO people (name, email, created) VALUES (?, ?, ?)`, name, email, p.Created)
		if err != nil {
			return err
		}
		if p.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), nil, "admin", "person.add", name)
	})
	if err != nil {
		return Person{}, fmt.Errorf("store: add person: %w", err)
	}
	return p, nil
}

// People lists everyone, enabled or not, by name.
func (s *Store) People(ctx context.Context) ([]Person, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, email, disabled, COALESCE(last_seen, ''), created FROM people ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list people: %w", err)
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.Name, &p.Email, &p.Disabled, &p.LastSeen, &p.Created); err != nil {
			return nil, fmt.Errorf("store: list people: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list people: %w", err)
	}
	return out, nil
}

// PersonByEmail returns the enabled person with that sign-in address, or
// ErrNotFound. Disabled people are not found, so they cannot sign in.
func (s *Store) PersonByEmail(ctx context.Context, email string) (Person, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return Person{}, ErrNotFound
	}
	var p Person
	err = s.DB.QueryRowContext(ctx, `SELECT id, name, email, disabled, COALESCE(last_seen, ''), created
		FROM people WHERE email = ? AND disabled = 0`, email).
		Scan(&p.ID, &p.Name, &p.Email, &p.Disabled, &p.LastSeen, &p.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return Person{}, ErrNotFound
	}
	if err != nil {
		return Person{}, fmt.Errorf("store: person by email: %w", err)
	}
	return p, nil
}

// DisablePerson stops a person from signing in and revokes every credential
// they hold (CLI tokens, OAuth tokens, web sessions). Their entries stay.
// It returns the number of credentials revoked.
func (s *Store) DisablePerson(ctx context.Context, name string) (int64, error) {
	var revoked int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM people WHERE name = ?`, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("person %q: %w", name, ErrNotFound)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE people SET disabled = 1 WHERE id = ?`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE credentials SET revoked = 1 WHERE person_id = ? AND revoked = 0`, id)
		if err != nil {
			return err
		}
		if revoked, err = res.RowsAffected(); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), nil, "admin", "person.disable", name)
	})
	if err != nil {
		return 0, fmt.Errorf("store: disable person: %w", err)
	}
	return revoked, nil
}

// EnablePerson lets a disabled person sign in again. Revoked credentials stay
// revoked: they sign in afresh.
func (s *Store) EnablePerson(ctx context.Context, name string) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE people SET disabled = 0 WHERE name = ?`, name)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("person %q: %w", name, ErrNotFound)
		}
		return audit(ctx, tx, s.Now(), nil, "admin", "person.enable", name)
	})
	if err != nil {
		return fmt.Errorf("store: enable person: %w", err)
	}
	return nil
}

// audit writes one audit row inside tx. personID is nil for the server itself.
func audit(ctx context.Context, tx *sql.Tx, now string, personID *int64, via, action, target string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit (person_id, via, action, target, created) VALUES (?, ?, ?, ?, ?)`,
		personID, via, action, target, now)
	if err != nil {
		return fmt.Errorf("audit %s: %w", action, err)
	}
	return nil
}
