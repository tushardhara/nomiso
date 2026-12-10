package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/store"
)

// runReview is `nomisod admin review`: queue job review now. Like `place
// --all`, it sends nothing to a model itself, so the call goes through the
// server's LLM and its caps. A review already queued and due, or running,
// is enough: a second would only repeat it.
func runReview(ctx context.Context, dbPath string, args []string, stdout, stderr io.Writer, now func() time.Time) int {
	if len(args) != 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	at := now()
	n, err := s.PendingJobs(ctx, jobs.KindReview, at)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if n > 0 {
		fmt.Fprintln(stdout, "a review is already queued or running; nothing added")
		return 0
	}
	payload, err := json.Marshal(jobs.ReviewPayload{Due: at.UTC().Format(store.TimeLayout), By: "admin"})
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	id, err := s.EnqueueJob(ctx, jobs.KindReview, string(payload), at)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintf(stdout, "queued review job %d; a running nomisod runs it within a minute, or nomisod does at its next start\n", id)
	return 0
}
