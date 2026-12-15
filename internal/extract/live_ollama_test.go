package extract

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/org"
)

// liveChat is fictional: no real team, product or person.
const liveChat = `User: We tried the made-up onboarding quiz on 40 fictional testers of the Lantern demo.
Assistant: What happened?
User: 31 of 40 finished it, and the ones who finished came back on day 2 twice as often as those who skipped it.
Assistant: That is worth sharing: quiz completion looks linked to day-2 return. It is one small test, not proof.
User: Open question: does the quiz help, or do keen testers just finish quizzes?`

type liveUsage struct {
	mu   sync.Mutex
	rows []string
}

func (u *liveUsage) RecordLLMUsage(_ context.Context, kind, model string, in, out int64) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rows = append(u.rows, fmt.Sprintf("%s %s in=%d out=%d", kind, model, in, out))
	return nil
}

// TestLiveOllamaExtract runs job extract on a fictional chat through a real
// Ollama server, the Ollama adapter and the full schema check. Opt-in, never
// in CI: NOMISO_LIVE_OLLAMA=1, NOMISO_LIVE_OLLAMA_MODEL naming a model the
// server has pulled, and optionally NOMISO_LIVE_OLLAMA_URL. It reports the
// outcome, tokens and latency; an answer the checks reject fails the test.
func TestLiveOllamaExtract(t *testing.T) {
	if os.Getenv("NOMISO_LIVE_OLLAMA") != "1" {
		t.Skip("live: set NOMISO_LIVE_OLLAMA=1 and NOMISO_LIVE_OLLAMA_MODEL to run against an Ollama server")
	}
	model := os.Getenv("NOMISO_LIVE_OLLAMA_MODEL")
	if model == "" {
		t.Fatal("NOMISO_LIVE_OLLAMA_MODEL is not set")
	}
	usage := &liveUsage{}
	o, err := llm.NewOllama(llm.Config{Models: map[llm.JobKind]string{llm.Extract: model}},
		os.Getenv("NOMISO_LIVE_OLLAMA_URL"), usage, "nomisod/live-test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	start := time.Now()
	items, err := Run(ctx, o, liveChat, org.Org{})
	t.Logf("model %s, %s, usage %v", model, time.Since(start).Round(time.Millisecond), usage.rows)
	if err != nil {
		var oe *llm.OutputError
		if errors.As(err, &oe) {
			t.Logf("validator detail (fictional data): %s", oe.Detail())
		}
		t.Fatalf("extract: %v", err)
	}
	for i, it := range items {
		t.Logf("item %d: %s/%s %q: %q", i+1, it.Kind, it.Evidence, it.Title, it.Body)
	}
}
