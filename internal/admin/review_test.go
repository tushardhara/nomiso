package admin

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/store"
)

// review queues one review job due now, and no second while that one waits
// or runs; once it is done, another.
func TestReviewCommand(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	if code, _, errOut := run(t, db, "review", "extra"); code != 2 || !strings.Contains(errOut, "usage:") {
		t.Fatalf("review extra: code=%d err=%q", code, errOut)
	}
	if code, out, errOut := run(t, db, "review"); code != 0 || !strings.Contains(out, "queued review job 1") {
		t.Fatalf("review: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ := run(t, db, "review"); code != 0 || !strings.Contains(out, "already queued or running") {
		t.Fatalf("second review: code=%d out=%q", code, out)
	}
	s, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	var kind, payload string
	if err := s.DB.QueryRow(`SELECT kind, payload FROM jobs WHERE id = 1`).Scan(&kind, &payload); err != nil {
		t.Fatal(err)
	}
	if kind != "review" || !strings.Contains(payload, `"by":"admin"`) || !strings.Contains(payload, `"due":"`) {
		t.Fatalf("job = %s %s", kind, payload)
	}
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'done' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if code, out, _ := run(t, db, "review"); code != 0 || !strings.Contains(out, "queued review job 2") {
		t.Fatalf("review after the first is done: code=%d out=%q", code, out)
	}
}
