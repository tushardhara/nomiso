package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// The digest writer of these tests stands in for PR 21's: it sends the
// period's entry ids to the LLM and takes the body it returns.
var digestSchema = llm.MustSchema(`{"type": "object", "properties": {"body": {"type": "string"}}, "required": ["body"]}`)

func digestInput(in store.DigestInput) json.RawMessage {
	ids := []int64{}
	for _, e := range in.Entries {
		ids = append(ids, e.ID)
	}
	b, _ := json.Marshal(map[string]any{"entries": ids})
	return b
}

func llmWriter(brain llm.LLM, calls *int) func(context.Context, store.DigestInput) (string, error) {
	return func(ctx context.Context, in store.DigestInput) (string, error) {
		*calls++
		out, _, err := brain.Complete(ctx, llm.Request{JobKind: llm.Digest, System: "Write the digest.",
			Input: digestInput(in), Schema: digestSchema})
		if err != nil {
			return "", err
		}
		var v struct{ Body string }
		if err := json.Unmarshal(out, &v); err != nil {
			return "", err
		}
		return v.Body, nil
	}
}

// capsBrain is the server's LLM stack with a fake model: the caps over
// recorded outputs, both counting in the store on the test's clock.
func (e *env) capsBrain(dir string, daily int64) *llm.Capped {
	return &llm.Capped{
		Next:  &llm.Fake{Dir: dir, Usage: e.st},
		Usage: e.st,
		Now:   e.clock.Now,
		Caps:  llm.Caps{Daily: daily, Zone: kolkata(e.t)},
	}
}

// Under the cap the LLM writes the digest; the next day, with the cap spent
// by other jobs, the template goes out instead, labelled, and the job is
// done, not failed: everyone still gets a digest.
func TestDigestTemplateFallbackOverCap(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada", "bo")
	first := p.share("ada", "Cache hit rate rose", e1.Add(-time.Hour))
	dir := t.TempDir()
	if _, err := llm.SaveRecording(dir, llm.Digest, digestInput(store.DigestInput{Entries: []store.DigestEntry{{ID: first}}}),
		llm.Usage{Model: "test-model-small", InTokens: 5_000, OutTokens: 500},
		json.RawMessage(`{"body": "Today ada measured the cache hit rate [#1]."}`)); err != nil {
		t.Fatal(err)
	}
	calls := 0
	rs := &resendLike{}
	d := e.digester(rs)
	d.Write = llmWriter(e.capsBrain(dir, 100_000), &calls)
	e.q.Handle(KindDigest, d.Handle)
	sched := e.scheduler(DigestSchedule(kolkata(t)))

	e.clock.Set(e1.Add(30 * time.Second))
	ids := e.schedule(sched)
	e.runOnce()
	ds := e.digests()
	if len(ds) != 1 || ds[0].Synthesis != DigestSynthesisLLM || ds[0].BodyMD != "Today ada measured the cache hit rate [#1]." ||
		!slices.Equal(ds[0].EntryIDs, []int64{first}) || ds[0].DeliveredAt == "" {
		t.Fatalf("LLM digest = %+v", ds)
	}
	if j := e.job(ids[0]); j.State != "done" {
		t.Fatalf("job = %+v", j)
	}

	// Next day: other jobs have used the day's tokens.
	p.share("bo", "Second finding", day(1).Add(-2*time.Hour))
	e.clock.Set(day(1).Add(-time.Hour))
	if err := e.st.RecordLLMUsage(context.Background(), "place", "test-model-small", 99_000, 0); err != nil {
		t.Fatal(err)
	}
	e.clock.Set(day(1).Add(30 * time.Second))
	ids = e.schedule(sched)
	e.runOnce()
	if j := e.job(ids[0]); j.State != "done" || j.LastError != "" {
		t.Fatalf("over-cap digest job = %+v", j)
	}
	ds = e.digests()
	if len(ds) != 2 || ds[1].Synthesis != DigestSynthesis || ds[1].DeliveredAt == "" {
		t.Fatalf("digests = %+v", ds)
	}
	golden(t, "digest_fallback.golden", ds[1].BodyMD)
	if !strings.Contains(ds[1].BodyMD, "It replaces today's written digest, which was not made: the daily LLM token cap was reached.") {
		t.Fatalf("fallback not labelled:\n%s", ds[1].BodyMD)
	}
	if calls != 2 {
		t.Fatalf("writer called %d times, want 2", calls)
	}
	if !strings.Contains(e.logs.String(), "sending the template, labelled, instead of the LLM digest: llm: digest: daily token cap reached") {
		t.Fatalf("logs = %s", e.logs)
	}
	// Only the first digest reached the model.
	rows, _ := e.st.LLMUsageSince(context.Background(), time.Time{})
	var digestRows int
	for _, r := range rows {
		if r.JobKind == "digest" {
			digestRows++
		}
	}
	if digestRows != 1 {
		t.Fatalf("digest usage rows = %d, want 1", digestRows)
	}
	if len(rs.delivered) != 4 {
		t.Fatalf("delivered %d messages, want 2 per day", len(rs.delivered))
	}
}

// Every way the writer can fail sends the labelled template, with a reason
// that names no detail of the error.
func TestDigestFallbackReasons(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		body   string
		reason string
	}{
		"cap":           {err: &llm.CapError{JobKind: llm.Digest}, reason: "the daily LLM token cap was reached"},
		"not set up":    {err: llm.ErrNotConfigured, reason: "no LLM is configured for it"},
		"no model":      {err: llm.ErrNoModel, reason: "no LLM is configured for it"},
		"bad output":    {err: &llm.OutputError{JobKind: llm.Digest, Reason: "cut off at max_tokens"}, reason: "the LLM call failed"},
		"api error":     {err: &llm.APIError{Status: 529, Type: "overloaded_error"}, reason: "the LLM call failed"},
		"empty":         {body: "  \n", reason: "the LLM call failed"},
		"wrapped error": {err: errors.New("digest: citations: [#999] is not in the period"), reason: "the LLM call failed"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			p := addPeople(e, "ada")
			p.share("ada", "a finding", e1.Add(-time.Hour))
			d := e.digester(&resendLike{})
			d.Write = func(context.Context, store.DigestInput) (string, error) { return c.body, c.err }
			res := e.runDigest(d, e1)
			if res.Digest.Synthesis != DigestSynthesis || res.Sent != 1 {
				t.Fatalf("result = %+v", res)
			}
			want := "It replaces today's written digest, which was not made: " + c.reason + ".\n"
			if !strings.Contains(res.Digest.BodyMD, want) {
				t.Fatalf("body does not say %q:\n%s", want, res.Digest.BodyMD)
			}
			if strings.Contains(res.Digest.BodyMD, "999") || strings.Contains(res.Digest.BodyMD, "529") {
				t.Fatalf("error detail in the digest:\n%s", res.Digest.BodyMD)
			}
		})
	}
}

// An entry withdrawn while the LLM was writing: the written digest is not
// stored (it may quote the entry), and the template is rendered from what is
// shared now.
func TestDigestInputChangedFallsBack(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada")
	keep := p.share("ada", "kept finding", e1.Add(-2*time.Hour))
	gone := p.share("ada", "withdrawn finding", e1.Add(-time.Hour))
	d := e.digester(&resendLike{})
	d.Write = func(_ context.Context, in store.DigestInput) (string, error) {
		if len(in.Entries) != 2 {
			t.Errorf("writer saw %d entries", len(in.Entries))
		}
		p.exec(`UPDATE entries SET status = 'withdrawn' WHERE id = ?`, gone)
		return "Ada withdrew [#2] later.", nil
	}
	res := e.runDigest(d, e1)
	dg := res.Digest
	if dg.Synthesis != DigestSynthesis || !slices.Equal(dg.EntryIDs, []int64{keep}) ||
		strings.Contains(dg.BodyMD, "withdrawn finding") || strings.Contains(dg.BodyMD, "Ada withdrew") ||
		!strings.Contains(dg.BodyMD, "which was not made: entries changed while it was being written.") {
		t.Fatalf("digest = %+v\n%s", dg, dg.BodyMD)
	}
}

// Sticky: a digest whose send failed is resent as stored on retry. The
// writer is not called again, even though it would now succeed.
func TestDigestRetrySendsStoredFallback(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada", "bo")
	p.share("ada", "a finding", e1.Add(-time.Hour))
	rs := &resendLike{fail: map[string]int{"bo@example.com": 1}}
	calls := 0
	d := e.digester(rs)
	d.Write = func(context.Context, store.DigestInput) (string, error) {
		calls++
		if calls == 1 {
			return "", &llm.CapError{JobKind: llm.Digest}
		}
		return "written", nil
	}
	if _, err := d.Run(context.Background(), e1); err == nil {
		t.Fatal("a failed send was not an error")
	}
	res := e.runDigest(d, e1)
	if calls != 1 || res.Created || res.Digest.Synthesis != DigestSynthesis || res.Sent != 2 {
		t.Fatalf("retry: %d writer calls, result %+v", calls, res)
	}
	if got := recipients(rs.delivered); !slices.Equal(got, []string{"ada@example.com", "bo@example.com"}) {
		t.Fatalf("delivered to %v", got)
	}
	if a, b := rs.attempts[0], rs.attempts[2]; a != b {
		t.Fatalf("retry changed the message:\n%+v\n%+v", a, b)
	}
}

// A shutdown during the write stores nothing, so the next start writes the
// digest again instead of sending a template the LLM could still replace.
func TestDigestWriteCancelledStoresNothing(t *testing.T) {
	e := newEnv(t)
	p := addPeople(e, "ada")
	p.share("ada", "a finding", e1.Add(-time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	d := e.digester(&resendLike{})
	d.Write = func(ctx context.Context, _ store.DigestInput) (string, error) {
		cancel()
		return "", ctx.Err()
	}
	if _, err := d.Run(ctx, e1); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if ds := e.digests(); len(ds) != 0 {
		t.Fatalf("digests = %+v", ds)
	}
}
