package admin

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

func TestJobsReport(t *testing.T) {
	db := filepath.Join(t.TempDir(), "n.db")
	ctx := context.Background()
	shared := usageNow.Add(-3 * time.Hour)
	s, err := store.Open(ctx, db, store.WithClock(func() time.Time { return shared }))
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.AddPerson(ctx, "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, title := range []string{"Secret title one", "Secret title two", "Secret title three"} {
		r, err := s.SaveCapture(ctx, store.NewCapture{PersonID: p.ID, Via: "mcp", Source: "claude-chat", Consent: store.ConsentExplicit,
			Share: true, IdempotencyKey: title, Entries: []store.NewEntry{{Kind: "finding", Evidence: "observation", Title: title, Body: "b"}}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.Entries[0].ID)
	}
	if _, err := s.ApplyPlacement(ctx, store.Actor{Via: "job"}, store.Placement{EntryID: ids[0]}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`UPDATE jobs SET state = 'failed', attempts = 2, last_error = 'place entry 41: llm: place output rejected: x' WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordLLMUsage(ctx, "place", "m", 5000, 200); err != nil {
		t.Fatal(err)
	}
	s.Close()

	var out, errOut bytes.Buffer
	code := runWith(ctx, []string{"-db", db, "jobs"}, &out, &errOut, func() time.Time { return usageNow },
		func(k string) string {
			switch k {
			case "NOMISO_TIMEZONE":
				return "Asia/Kolkata"
			case "NOMISO_LLM_PRICES":
				return "m=1/5"
			}
			return ""
		})
	got := out.String()
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, got, errOut.String())
	}
	for _, want := range []string{
		"Thu 10 Dec 2026 15:00, Asia/Kolkata time",
		"place  2    0      0        0     1       1        3h",
		"1 shared entry queued for a thread, the oldest shared 3h ago",
		"1 shared entry is in no thread and not queued for one",
		"1 calls, 5000 input and 200 output tokens, 1 entry placed; 5200 tokens per entry placed, 5200000 per 1,000 ($6.00 per 1,000",
		"1  place  place entry N: llm: place output rejected: x",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Secret") {
		t.Errorf("entry text in the report:\n%s", got)
	}
}
