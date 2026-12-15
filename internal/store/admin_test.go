package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// openClocked opens a fresh store whose clock the test moves.
func openClocked(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	now := testNow
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, &now
}

// A database from before migration 0013 keeps its people, none of them
// admins, and can bootstrap its first admin once.
func TestAdminMigrationAndBootstrap(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "n.db")
	clock := WithClock(func() time.Time { return testNow })
	old, err := Open(ctx, path, clock, func(s *Store) { s.upTo = 12 })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(ctx, path, clock)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ada, err := s.PersonByName(ctx, "ada")
	if err != nil || ada.Admin || ada.InviteExpires != "" || ada.Status(s.Now()) != "active" {
		t.Fatalf("upgraded person = %+v, %v", ada, err)
	}
	boss, err := s.Bootstrap(ctx, "boss", "boss@example.com")
	if err != nil || !boss.Admin {
		t.Fatalf("Bootstrap = %+v, %v", boss, err)
	}
	if _, err := s.Bootstrap(ctx, "eve", "eve@example.com"); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("second Bootstrap: %v, want ErrAdminExists", err)
	}
	if _, err := s.PersonByName(ctx, "eve"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refused bootstrap added eve: %v", err)
	}
	// The shell grants admin to people already there.
	if err := s.SetAdmin(ctx, 0, "ada", true); err != nil {
		t.Fatal(err)
	}
	if ada, _ = s.PersonByName(ctx, "ada"); !ada.Admin {
		t.Fatal("ada not admin after SetAdmin")
	}
	if got := auditLog(t, s); fmt.Sprint(got) != "[admin person.add ada <nil> admin person.bootstrap boss <nil> admin person.admin ada <nil>]" {
		t.Fatalf("audit = %v", got)
	}
}

func TestInvitationLifecycle(t *testing.T) {
	ctx := context.Background()
	s, now := openClocked(t)
	ada, err := s.Bootstrap(ctx, "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	bo, err := s.Invite(ctx, ada.ID, "bo", "Bo@Example.com")
	if err != nil {
		t.Fatal(err)
	}
	if bo.Email != "bo@example.com" || bo.Admin || bo.Status(s.Now()) != "invited" || bo.Member() {
		t.Fatalf("invited = %+v", bo)
	}
	if bo.InviteExpires != testNow.Add(InviteTTL).Format(TimeLayout) {
		t.Fatalf("expires %s", bo.InviteExpires)
	}
	// Not an admin: refused.
	if _, err := s.Invite(ctx, bo.ID, "cy", "cy@example.com"); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("invite by non-admin: %v", err)
	}
	if _, err := s.Invite(ctx, ada.ID, "bo", "other@example.com"); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := s.Invite(ctx, ada.ID, "Bad Name", "x@example.com"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad name: %v", err)
	}

	// First sign-in uses the invitation up; it cannot be sent again.
	*now = now.Add(InviteTTL - time.Minute)
	if err := s.AcceptInvite(ctx, bo.ID); err != nil {
		t.Fatal(err)
	}
	if bo, _ = s.PersonByName(ctx, "bo"); bo.Status(s.Now()) != "active" || !bo.Member() {
		t.Fatalf("after sign-in: %+v", bo)
	}
	if err := s.AcceptInvite(ctx, bo.ID); err != nil {
		t.Fatalf("second sign-in: %v", err)
	}
	if _, err := s.Reinvite(ctx, ada.ID, "bo"); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("reinvite after sign-in: %v", err)
	}

	// An invitation not used in time is refused until it is sent again.
	cy, err := s.Invite(ctx, ada.ID, "cy", "cy@example.com")
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(InviteTTL)
	if cy, _ = s.PersonByName(ctx, "cy"); cy.Status(s.Now()) != "expired" {
		t.Fatalf("status %q", cy.Status(s.Now()))
	}
	if err := s.AcceptInvite(ctx, cy.ID); !errors.Is(err, ErrInviteExpired) {
		t.Fatalf("expired: %v", err)
	}
	if cy, err = s.Reinvite(ctx, ada.ID, "cy"); err != nil || cy.Status(s.Now()) != "invited" {
		t.Fatalf("reinvite = %+v, %v", cy, err)
	}
	if err := s.AcceptInvite(ctx, cy.ID); err != nil {
		t.Fatal(err)
	}
	got := auditLog(t, s)
	want := fmt.Sprintf("[admin person.bootstrap ada <nil> web person.invite bo %[1]d web person.join bo %[2]d web person.invite cy %[1]d web person.reinvite cy %[1]d web person.join cy %[3]d]", ada.ID, bo.ID, cy.ID)
	if fmt.Sprint(got) != want {
		t.Fatalf("audit =\n%v\nwant\n%s", got, want)
	}
}

func TestInviteRateLimit(t *testing.T) {
	ctx := context.Background()
	s, now := openClocked(t)
	ada, err := s.Bootstrap(ctx, "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for i := range MaxInvitesPerHour {
		if _, err := s.Invite(ctx, ada.ID, fmt.Sprintf("p%d", i), fmt.Sprintf("p%d@example.com", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Invite(ctx, ada.ID, "late", "late@example.com"); !errors.Is(err, ErrTooManyInvites) {
		t.Fatalf("over the limit: %v", err)
	}
	if _, err := s.Reinvite(ctx, ada.ID, "p0"); !errors.Is(err, ErrTooManyInvites) {
		t.Fatalf("reinvite over the limit: %v", err)
	}
	*now = now.Add(time.Hour)
	if _, err := s.Invite(ctx, ada.ID, "late", "late@example.com"); err != nil {
		t.Fatalf("an hour later: %v", err)
	}
}

func TestLastAdminAndSelf(t *testing.T) {
	ctx := context.Background()
	s, _ := openClocked(t)
	ada, err := s.Bootstrap(ctx, "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	bo, err := s.AddPerson(ctx, "bo", "bo@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DisablePersonBy(ctx, ada.ID, "ada"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("disable the last admin, herself: %v", err)
	}
	if _, err := s.DisablePerson(ctx, "ada"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("shell disables the last admin: %v", err)
	}
	if err := s.SetAdmin(ctx, 0, "ada", false); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("shell demotes the last admin: %v", err)
	}
	// A pending invitee made admin does not count until they sign in.
	cy, err := s.Invite(ctx, ada.ID, "cy", "cy@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdmin(ctx, ada.ID, "cy", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdmin(ctx, ada.ID, "ada", false); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote with only a pending admin left: %v", err)
	}
	if _, err := s.Invite(ctx, cy.ID, "dee", "dee@example.com"); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("pending admin invites: %v", err)
	}
	if err := s.SetAdmin(ctx, ada.ID, "bo", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DisablePersonBy(ctx, ada.ID, "ada"); !errors.Is(err, ErrSelf) {
		t.Fatalf("disable herself: %v", err)
	}
	// Two admins: either may go, by the other.
	if _, err := s.DisablePersonBy(ctx, bo.ID, "ada"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Invite(ctx, ada.ID, "eve", "eve@example.com"); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("disabled admin invites: %v", err)
	}
	if err := s.EnablePersonBy(ctx, bo.ID, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdmin(ctx, ada.ID, "bo", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DisablePersonBy(ctx, bo.ID, "ada"); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("demoted admin acts: %v", err)
	}
}

// auditLog lists each audit row as via, action, target and person id.
func auditLog(t *testing.T, s *Store) []any {
	t.Helper()
	rows, err := s.DB.Query(`SELECT via, action, target, person_id FROM audit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []any
	for rows.Next() {
		var via, action, target string
		var who *int64
		if err := rows.Scan(&via, &action, &target, &who); err != nil {
			t.Fatal(err)
		}
		out = append(out, via, action, target)
		if who == nil {
			out = append(out, "<nil>")
		} else {
			out = append(out, *who)
		}
	}
	return out
}

// NOMISO_MAX_PEOPLE: bootstrap, the shell and invitations stop at the
// limit; disabled people do not count, and enabling someone again cannot
// get round it.
func TestMaxPeople(t *testing.T) {
	ctx := context.Background()
	s, _ := openClocked(t)
	s.SetMaxPeople(3)
	boss, err := s.Bootstrap(ctx, "boss", "boss@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Invite(ctx, boss.ID, "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Invite(ctx, boss.ID, "cy", "cy@example.com"); !errors.Is(err, ErrTooManyPeople) {
		t.Fatalf("invite over the limit: %v, want ErrTooManyPeople", err)
	}
	if _, err := s.AddPerson(ctx, "cy", "cy@example.com"); !errors.Is(err, ErrTooManyPeople) {
		t.Fatalf("person add over the limit: %v, want ErrTooManyPeople", err)
	}
	if _, err := s.PersonByName(ctx, "cy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refused person was added: %v", err)
	}
	// Disabling the pending invitation frees its place.
	if _, err := s.DisablePersonBy(ctx, boss.ID, "bo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Invite(ctx, boss.ID, "cy", "cy@example.com"); err != nil {
		t.Fatalf("invite after a disable: %v", err)
	}
	if err := s.EnablePersonBy(ctx, boss.ID, "bo"); !errors.Is(err, ErrTooManyPeople) {
		t.Fatalf("enable over the limit: %v, want ErrTooManyPeople", err)
	}
	if err := s.EnablePerson(ctx, "ada"); err != nil {
		t.Fatalf("enabling someone already enabled takes no place: %v", err)
	}

	// No limit, and a limit on a fresh database stops bootstrap too.
	s.SetMaxPeople(0)
	if err := s.EnablePerson(ctx, "bo"); err != nil {
		t.Fatal(err)
	}
	fresh, _ := openClocked(t)
	fresh.SetMaxPeople(1)
	if _, err := fresh.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Bootstrap(ctx, "boss", "boss@example.com"); !errors.Is(err, ErrTooManyPeople) {
		t.Fatalf("bootstrap over the limit: %v, want ErrTooManyPeople", err)
	}
}
