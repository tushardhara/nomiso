package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// An installation upgraded from before organization profiles (people in the
// database at migration 0012) keeps the Playable profile; a new one has no
// marker, even after people are added.
func TestProfileMarker(t *testing.T) {
	ctx := context.Background()
	clock := func() time.Time { return time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		name   string
		people bool
		want   string
	}{{"upgraded with people", true, "playable"}, {"upgraded empty", false, ""}} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "n.db")
			old, err := Open(ctx, path, WithClock(clock), func(s *Store) { s.upTo = 11 })
			if err != nil {
				t.Fatal(err)
			}
			if c.people {
				if _, err := old.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
					t.Fatal(err)
				}
			}
			old.Close()
			s, err := Open(ctx, path, WithClock(clock))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			got, err := s.InstallSetting(ctx, SettingProfile)
			if err != nil || got != c.want {
				t.Fatalf("profile marker = %q, %v; want %q", got, err, c.want)
			}
		})
	}
	s, err := Open(ctx, filepath.Join(t.TempDir(), "new.db"), WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.AddPerson(ctx, "ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.InstallSetting(ctx, SettingProfile); err != nil || got != "" {
		t.Fatalf("new database: profile marker = %q, %v; want none", got, err)
	}
}
