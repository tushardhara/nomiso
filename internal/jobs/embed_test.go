package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// batches is a fake embedder that records the size of every call.
type batches struct {
	embed.Fake
	sizes []int
}

func (b *batches) Embed(ctx context.Context, texts []string) ([][]float32, embed.Usage, error) {
	b.sizes = append(b.sizes, len(texts))
	return b.Fake.Embed(ctx, texts)
}

func TestEmbedSweepBatchesSharedEntriesOnly(t *testing.T) {
	e := newPlaceEnv(t, mustNotCall{t})
	ctx := context.Background()
	for i := range EmbedBatch + 5 {
		e.save(e.ada, true, fmt.Sprintf("Finding %d", i), "Shared body.")
	}
	draft := e.save(e.bo, false, "Draft", "Bo's private draft.")
	b := &batches{}
	em := &Embedder{Store: e.st, Embed: b}
	n, tokens, err := em.Sweep(ctx, EmbedRunLimit)
	if err != nil || n != EmbedBatch+5 || tokens == 0 {
		t.Fatalf("stored %d, tokens %d, %v", n, tokens, err)
	}
	if len(b.sizes) != 2 || b.sizes[0] != EmbedBatch || b.sizes[1] != 5 {
		t.Fatalf("batches %v", b.sizes)
	}
	if c := e.count(`SELECT COUNT(*) FROM entry_embeddings WHERE entry_id = ?`, draft); c != 0 {
		t.Fatal("draft embedded")
	}
	// Nothing left: no call.
	if n, _, err := em.Sweep(ctx, EmbedRunLimit); err != nil || n != 0 || len(b.sizes) != 2 {
		t.Fatalf("second sweep %d %v %v", n, err, b.sizes)
	}
	// The run limit bounds one run.
	for i := range 3 {
		e.save(e.ada, true, fmt.Sprintf("Later %d", i), "More.")
	}
	if n, _, _ := em.Sweep(ctx, 2); n != 2 {
		t.Fatal(n)
	}
}

func TestEmbedJobFailureLeavesCaptureAndSearchAlone(t *testing.T) {
	e := newPlaceEnv(t, llm.Disabled{})
	ctx := context.Background()
	id := e.save(e.ada, true, "Pricing page", "Annual default.")
	e.drain() // its place job fails: no model
	em := &Embedder{Store: e.st, Embed: &embed.Fake{Err: errors.New("connection refused")}}
	e.q.Handle(KindEmbed, em.Handle)
	jid, err := e.q.Enqueue(ctx, KindEmbed, nil, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.runOnce()
	if j := e.job(jid); j.State != "queued" || !strings.Contains(j.LastError, "connection refused") {
		t.Fatalf("job %+v", j)
	}
	// The entry is saved and found by words all the same.
	hits, err := e.st.Search(ctx, store.SearchQuery{ReaderID: e.bo.ID, Text: "pricing", Limit: 5})
	if err != nil || len(hits) != 1 || hits[0].ID != id {
		t.Fatalf("%v %v", hits, err)
	}
}

func TestPlaceAddsSemanticCandidates(t *testing.T) {
	var seen placeInput
	brain := &scripted{t: t, dir: t.TempDir(), answer: func(in placeInput) any {
		seen = in
		return answer("none", 0, "", "")
	}}
	e := newPlaceEnv(t, brain)
	brain.usage = e.st
	ctx := context.Background()
	th, err := e.st.CreateThread(ctx, store.Actor{Via: "job"}, store.NewThread{Title: "Checkout", Objective: "Why buyers leave"})
	if err != nil {
		t.Fatal(err)
	}
	// Shares no word with the new entry, so FTS5 cannot offer it, but the
	// fake embedder's stem "abandon~" links them.
	old := e.save(e.bo, true, "Abandonment doubled", "Seen on annual default days.")
	if err := e.st.SetEntryThread(ctx, store.Actor{Via: "job"}, old, th.ID); err != nil {
		t.Fatal(err)
	}
	fake := &embed.Fake{}
	if _, _, err := (&Embedder{Store: e.st, Embed: fake}).Sweep(ctx, 10); err != nil {
		t.Fatal(err)
	}
	e.drain() // the old entry's place job: already in a thread, skipped
	e.p.Embed = fake
	id := e.save(e.ada, true, "Buyers abandoning carts", "Many leave right before paying.")
	e.drain()
	if len(seen.Candidates) != 1 || seen.Candidates[0].ID != old || seen.Candidates[0].ThreadID != th.ID {
		t.Fatalf("candidates %+v", seen.Candidates)
	}
	if c := e.count(`SELECT COUNT(*) FROM entry_embeddings WHERE entry_id = ?`, id); c != 1 {
		t.Fatal("placed entry's vector not kept")
	}

	// A failing embedder leaves the FTS5 candidates as they were.
	fake.Err = errors.New("timeout")
	e.save(e.ada, true, "Carts left behind", "Another one before paying.")
	e.drain()
	for _, c := range seen.Candidates {
		if c.ID == old {
			t.Fatalf("semantic candidate added despite the error: %+v", seen.Candidates)
		}
	}
	if !strings.Contains(e.logs.String(), "embedding failed, FTS5 candidates only") {
		t.Fatal(e.logs.String())
	}
}

// The daily embedding cap ends a run without failing the job, and the
// rows it records are the ones the generative caps leave out.
func TestEmbedCapEndsRunQuietly(t *testing.T) {
	if embed.UsageKind != llm.EmbedUsageKind {
		t.Fatalf("embed.UsageKind %q, llm.EmbedUsageKind %q", embed.UsageKind, llm.EmbedUsageKind)
	}
	e := newPlaceEnv(t, mustNotCall{t})
	ctx := context.Background()
	for i := range 3 {
		e.save(e.ada, true, fmt.Sprintf("Finding %d", i), "Shared body.")
	}
	fake := &embed.Fake{}
	var logs []string
	m := &embed.Metered{Next: fake, Usage: e.st, Daily: 1}
	em := &Embedder{Store: e.st, Embed: m, Logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }}
	if err := em.Handle(ctx, Job{}); err != nil {
		t.Fatalf("capped run failed the job: %v", err)
	}
	if fake.Calls.Load() != 0 || len(logs) != 1 || !strings.Contains(logs[0], "stopped by the daily cap") {
		t.Fatalf("calls %d, logs %q", fake.Calls.Load(), logs)
	}
	m.Daily = embed.DefaultDailyTokens
	if err := em.Handle(ctx, Job{}); err != nil {
		t.Fatal(err)
	}
	used, err := e.st.LLMTokensSince(ctx, time.Time{})
	if err != nil || used[embed.UsageKind] == 0 {
		t.Fatalf("embedding usage not recorded: %v, %v", used, err)
	}
}
