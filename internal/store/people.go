package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
)

// Person is someone on the team. `nomisod admin` on the server shell adds,
// disables and makes people admins; an admin can also invite and disable
// people at /admin (migration 0013, docs/admin.md).
type Person struct {
	ID       int64
	Name     string
	Email    string
	Disabled bool
	LastSeen string // "" if never
	Created  string
	// Admin manages the installation: invitations, disabling, settings
	// status. It gives no say over anyone's entries.
	Admin bool
	// InviteExpires is when an unused invitation ends; "" once they have
	// signed in, or if they were added on the server shell.
	InviteExpires string
}

// Status is "disabled", "expired" (an invitation not used in time),
// "invited" (not signed in yet) or "active". now is in TimeLayout.
func (p Person) Status(now string) string {
	switch {
	case p.Disabled:
		return "disabled"
	case p.InviteExpires == "":
		return "active"
	case p.InviteExpires <= now:
		return "expired"
	default:
		return "invited"
	}
}

// Member reports whether p receives the team's email: enabled, and signed
// in at least once if they were invited. An invitee has not yet shown they
// own the address.
func (p Person) Member() bool { return !p.Disabled && p.InviteExpires == "" }

const (
	// InviteTTL is how long an invitation works.
	InviteTTL = 7 * 24 * time.Hour
	// MaxInvitesPerHour caps invitations, first or again, per admin.
	MaxInvitesPerHour = 20
)

var (
	// ErrNotFound is returned when a looked-up row does not exist.
	ErrNotFound = errors.New("not found")
	// ErrExists is returned when a unique name or address is already taken.
	ErrExists = errors.New("already exists")
	// ErrInvalid is returned for a name or address that is not allowed.
	ErrInvalid = errors.New("invalid name or address")
	// ErrAdminExists is returned by Bootstrap once there is an admin.
	ErrAdminExists = errors.New("an admin already exists")
	// ErrNotAdmin is returned when the person acting is not an enabled admin.
	ErrNotAdmin = errors.New("not an admin")
	// ErrLastAdmin is returned for disabling or demoting the last admin.
	ErrLastAdmin = errors.New("the last admin")
	// ErrSelf is returned when an admin tries to disable themselves.
	ErrSelf = errors.New("cannot disable yourself")
	// ErrTooManyInvites is returned over MaxInvitesPerHour.
	ErrTooManyInvites = errors.New("too many invitations in the last hour")
	// ErrNotInvited is returned for inviting again someone who is not
	// waiting on an invitation (signed in already, or disabled).
	ErrNotInvited = errors.New("not waiting on an invitation")
	// ErrInviteExpired is returned when an invitation ended unused.
	ErrInviteExpired = errors.New("invitation expired")
	// ErrTooManyPeople is returned when adding or enabling someone would go
	// over the limit SetMaxPeople set.
	ErrTooManyPeople = errors.New("the limit of people is reached")
)

// SetMaxPeople caps the enabled people, invitations not yet used included,
// at n (NOMISO_MAX_PEOPLE; the hosted cloud sets 5). 0 is no limit. Set it
// once, before the store is used.
func (s *Store) SetMaxPeople(n int) { s.maxPeople = n }

// MaxPeople is the limit SetMaxPeople set; 0 is none.
func (s *Store) MaxPeople() int { return s.maxPeople }

// roomForOne refuses, inside tx, a person who would take the enabled
// people over the limit. Disabled people do not count, so disabling someone
// frees their place.
func (s *Store) roomForOne(ctx context.Context, tx *sql.Tx) error {
	if s.maxPeople <= 0 {
		return nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM people WHERE disabled = 0`).Scan(&n); err != nil {
		return err
	}
	if n >= s.maxPeople {
		return fmt.Errorf("%w: at most %d enabled people, invitations included", ErrTooManyPeople, s.maxPeople)
	}
	return nil
}

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

const personCols = `id, name, email, disabled, COALESCE(last_seen, ''), created, is_admin, COALESCE(invite_expires, '')`

func scanPerson(row interface{ Scan(...any) error }) (Person, error) {
	var p Person
	err := row.Scan(&p.ID, &p.Name, &p.Email, &p.Disabled, &p.LastSeen, &p.Created, &p.Admin, &p.InviteExpires)
	return p, err
}

// usableAdmin is the SQL condition for an admin who can act on /admin.
const usableAdmin = `is_admin = 1 AND disabled = 0 AND invite_expires IS NULL`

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

// AddPerson registers a person by short name (lower case, as used for
// attribution) and sign-in address, from the server shell.
func (s *Store) AddPerson(ctx context.Context, name, email string) (Person, error) {
	var p Person
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		if p, err = s.insertPerson(ctx, tx, name, email, false, nil, ""); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), nil, "admin", "person.add", p.Name)
	})
	if err != nil {
		return Person{}, fmt.Errorf("store: add person: %w", err)
	}
	return p, nil
}

// Bootstrap adds the first admin, from the server shell. It refuses once any
// admin exists, so it works once per installation; there is no public signup.
func (s *Store) Bootstrap(ctx context.Context, name, email string) (Person, error) {
	var p Person
	err := s.inTx(ctx, func(tx *sql.Tx) (err error) {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM people WHERE is_admin = 1`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrAdminExists
		}
		if p, err = s.insertPerson(ctx, tx, name, email, true, nil, ""); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), nil, "admin", "person.bootstrap", p.Name)
	})
	if err != nil {
		return Person{}, fmt.Errorf("store: bootstrap: %w", err)
	}
	return p, nil
}

// Invite adds a person who must sign in within InviteTTL, by admin by. The
// caller emails them; the invitation carries no token, as sign-in is always
// by an emailed code.
func (s *Store) Invite(ctx context.Context, by int64, name, email string) (Person, error) {
	var p Person
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		who, via, err := s.actor(ctx, tx, by)
		if err != nil {
			return err
		}
		if err := s.inviteLimit(ctx, tx, by); err != nil {
			return err
		}
		if p, err = s.insertPerson(ctx, tx, name, email, false, who, s.inviteExpiry()); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), who, via, "person.invite", p.Name)
	})
	if err != nil {
		return Person{}, fmt.Errorf("store: invite: %w", err)
	}
	return p, nil
}

// Reinvite gives someone who has not signed in yet a fresh InviteTTL, by
// admin by. The caller emails them again.
func (s *Store) Reinvite(ctx context.Context, by int64, name string) (Person, error) {
	var p Person
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		who, via, err := s.actor(ctx, tx, by)
		if err != nil {
			return err
		}
		if err := s.inviteLimit(ctx, tx, by); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE people SET invite_expires = ?, invited_by = ?
			WHERE name = ? AND invite_expires IS NOT NULL AND disabled = 0`, s.inviteExpiry(), who, name)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("person %q: %w", name, ErrNotInvited)
		}
		if p, err = scanPerson(tx.QueryRowContext(ctx, `SELECT `+personCols+` FROM people WHERE name = ?`, name)); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), who, via, "person.reinvite", name)
	})
	if err != nil {
		return Person{}, fmt.Errorf("store: reinvite: %w", err)
	}
	return p, nil
}

// AcceptInvite is called at each successful sign-in, before any session or
// token is issued. It uses up a pending invitation (single use), or returns
// ErrInviteExpired if it ended; with no invitation it does nothing.
func (s *Store) AcceptInvite(ctx context.Context, personID int64) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var name, expires string
		err := tx.QueryRowContext(ctx, `SELECT name, COALESCE(invite_expires, '') FROM people WHERE id = ?`, personID).Scan(&name, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || expires == "" {
			return err
		}
		if expires <= s.Now() {
			return ErrInviteExpired
		}
		if _, err := tx.ExecContext(ctx, `UPDATE people SET invite_expires = NULL WHERE id = ?`, personID); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), &personID, "web", "person.join", name)
	})
	if err != nil {
		return fmt.Errorf("store: accept invitation: %w", err)
	}
	return nil
}

// HasPeople reports whether anyone is registered, for the first-run hint.
func (s *Store) HasPeople(ctx context.Context) (bool, error) {
	var ok bool
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM people)`).Scan(&ok); err != nil {
		return false, fmt.Errorf("store: has people: %w", err)
	}
	return ok, nil
}

// People lists everyone, enabled or not, by name.
func (s *Store) People(ctx context.Context) ([]Person, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+personCols+` FROM people ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list people: %w", err)
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		p, err := scanPerson(rows)
		if err != nil {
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
	p, err := scanPerson(s.DB.QueryRowContext(ctx, `SELECT `+personCols+` FROM people WHERE email = ? AND disabled = 0`, email))
	if errors.Is(err, sql.ErrNoRows) {
		return Person{}, ErrNotFound
	}
	if err != nil {
		return Person{}, fmt.Errorf("store: person by email: %w", err)
	}
	return p, nil
}

// DisablePerson is DisablePersonBy from the server shell.
func (s *Store) DisablePerson(ctx context.Context, name string) (int64, error) {
	return s.DisablePersonBy(ctx, 0, name)
}

// DisablePersonBy stops a person from signing in and revokes every
// credential they hold (CLI tokens, OAuth tokens, web sessions). Their
// entries stay. by is the admin acting, or 0 for the server shell. Nobody
// can disable themselves or the last admin. It returns the number of
// credentials revoked.
func (s *Store) DisablePersonBy(ctx context.Context, by int64, name string) (int64, error) {
	var revoked int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		who, via, err := s.actor(ctx, tx, by)
		if err != nil {
			return err
		}
		id, err := s.guardAdmin(ctx, tx, name)
		if err != nil {
			return err
		}
		if id == by {
			return ErrSelf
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
		return audit(ctx, tx, s.Now(), who, via, "person.disable", name)
	})
	if err != nil {
		return 0, fmt.Errorf("store: disable person: %w", err)
	}
	return revoked, nil
}

// EnablePerson is EnablePersonBy from the server shell.
func (s *Store) EnablePerson(ctx context.Context, name string) error {
	return s.EnablePersonBy(ctx, 0, name)
}

// EnablePersonBy lets a disabled person sign in again. Revoked credentials
// stay revoked: they sign in afresh. by is as for DisablePersonBy.
func (s *Store) EnablePersonBy(ctx context.Context, by int64, name string) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		who, via, err := s.actor(ctx, tx, by)
		if err != nil {
			return err
		}
		var disabled bool
		err = tx.QueryRowContext(ctx, `SELECT disabled FROM people WHERE name = ?`, name).Scan(&disabled)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("person %q: %w", name, ErrNotFound)
		}
		if err != nil {
			return err
		}
		if disabled {
			if err := s.roomForOne(ctx, tx); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE people SET disabled = 0 WHERE name = ?`, name)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("person %q: %w", name, ErrNotFound)
		}
		return audit(ctx, tx, s.Now(), who, via, "person.enable", name)
	})
	if err != nil {
		return fmt.Errorf("store: enable person: %w", err)
	}
	return nil
}

// SetAdmin makes a person an admin or not. by is as for DisablePersonBy.
// It refuses to demote the last admin.
func (s *Store) SetAdmin(ctx context.Context, by int64, name string, admin bool) error {
	action := "person.admin"
	if !admin {
		action = "person.unadmin"
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		who, via, err := s.actor(ctx, tx, by)
		if err != nil {
			return err
		}
		var id int64
		if admin {
			err = tx.QueryRowContext(ctx, `SELECT id FROM people WHERE name = ?`, name).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("person %q: %w", name, ErrNotFound)
			}
		} else {
			id, err = s.guardAdmin(ctx, tx, name)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE people SET is_admin = ? WHERE id = ?`, admin, id); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), who, via, action, name)
	})
	if err != nil {
		return fmt.Errorf("store: %s: %w", action, err)
	}
	return nil
}

// guardAdmin returns the id of the person called name, or ErrLastAdmin if
// they are the only usable admin, whom no one may disable or demote.
func (s *Store) guardAdmin(ctx context.Context, tx *sql.Tx, name string) (int64, error) {
	var id int64
	var usable bool
	err := tx.QueryRowContext(ctx, `SELECT id, `+usableAdmin+` FROM people WHERE name = ?`, name).Scan(&id, &usable)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("person %q: %w", name, ErrNotFound)
	}
	if err != nil || !usable {
		return id, err
	}
	var others int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM people WHERE `+usableAdmin+` AND id != ?`, id).Scan(&others); err != nil {
		return 0, err
	}
	if others == 0 {
		return 0, ErrLastAdmin
	}
	return id, nil
}

// actor returns the audit row's person and channel for by: 0 is the server
// shell (`nomisod admin`); anyone else must still be a usable admin, checked
// in the same transaction as the change.
func (s *Store) actor(ctx context.Context, tx *sql.Tx, by int64) (*int64, string, error) {
	if by == 0 {
		return nil, "admin", nil
	}
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT `+usableAdmin+` FROM people WHERE id = ?`, by).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !ok {
		return nil, "", ErrNotAdmin
	}
	if err != nil {
		return nil, "", err
	}
	return &by, "web", nil
}

// inviteLimit refuses an admin's invitation over MaxInvitesPerHour, counted
// from the audit rows; the shell (by 0) has no limit.
func (s *Store) inviteLimit(ctx context.Context, tx *sql.Tx, by int64) error {
	if by == 0 {
		return nil
	}
	since := s.now().UTC().Add(-time.Hour).Format(TimeLayout)
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit
		WHERE person_id = ? AND action IN ('person.invite', 'person.reinvite') AND created > ?`, by, since).Scan(&n); err != nil {
		return err
	}
	if n >= MaxInvitesPerHour {
		return ErrTooManyInvites
	}
	return nil
}

func (s *Store) inviteExpiry() string { return s.now().UTC().Add(InviteTTL).Format(TimeLayout) }

// insertPerson validates and inserts one person inside tx. invitedBy and
// expires are set for an invitation ("" and nil otherwise).
func (s *Store) insertPerson(ctx context.Context, tx *sql.Tx, name, email string, admin bool, invitedBy *int64, expires string) (Person, error) {
	name = strings.TrimSpace(name)
	if !nameRE.MatchString(name) {
		return Person{}, fmt.Errorf("name %q: use a-z, 0-9 and -, starting with a letter, at most 32: %w", name, ErrInvalid)
	}
	email, err := NormalizeEmail(email)
	if err != nil {
		return Person{}, fmt.Errorf("%v: %w", err, ErrInvalid)
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM people WHERE name = ? OR email = ?`, name, email).Scan(&n); err != nil {
		return Person{}, err
	}
	if n > 0 {
		return Person{}, fmt.Errorf("person %q or address: %w", name, ErrExists)
	}
	if err := s.roomForOne(ctx, tx); err != nil {
		return Person{}, err
	}
	p := Person{Name: name, Email: email, Created: s.Now(), Admin: admin, InviteExpires: expires}
	res, err := tx.ExecContext(ctx, `INSERT INTO people (name, email, created) VALUES (?, ?, ?)`, name, email, p.Created)
	if err != nil {
		return Person{}, err
	}
	if p.ID, err = res.LastInsertId(); err != nil {
		return Person{}, err
	}
	// A plain AddPerson writes only the M1 columns, so migration tests can
	// still build an older database with it.
	if !admin && expires == "" {
		return p, nil
	}
	var exp any
	if expires != "" {
		exp = expires
	}
	_, err = tx.ExecContext(ctx, `UPDATE people SET is_admin = ?, invited_by = ?, invite_expires = ? WHERE id = ?`, admin, invitedBy, exp, p.ID)
	return p, err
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
