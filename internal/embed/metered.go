package embed

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UsageKind is the job_kind of embedding calls in llm_usage. The generative
// caps do not count these rows (llm.EmbedUsageKind); Metered has its own.
const UsageKind = "embed"

// EnvDailyTokens is the daily cap on embedding input tokens. Unset:
// DefaultDailyTokens.
const EnvDailyTokens = "NOMISO_EMBED_DAILY_TOKENS"

// DefaultDailyTokens allows embedding every entry of a 2,000-entry team once
// in a day (an entry is at most 1,640 characters, a few hundred tokens: job
// embed's EmbedRunLimit run) with room left for searches, which embed only
// the query. A runaway loop stops here.
const DefaultDailyTokens int64 = 2_000_000

// ErrCapReached is returned, before anything is sent, for a call that could
// take the day's embedding tokens over the cap. Search and job place then
// use FTS5 only; job embed continues after the day ends.
var ErrCapReached = errors.New("embed: daily token cap reached")

// Meter records embedding calls and reads the day's usage by kind.
// *store.Store implements it.
type Meter interface {
	RecordLLMUsage(ctx context.Context, jobKind, model string, inTokens, outTokens int64) error
	LLMTokensSince(ctx context.Context, since time.Time) (map[string]int64, error)
}

// Metered records every call in llm_usage, so `nomisod admin usage` shows
// and prices embeddings, and refuses a call that could take the day (in
// Zone) over Daily. As llm.Capped does, it reserves an estimate (Estimate)
// while a call runs, so calls in flight together count.
type Metered struct {
	Next  Embedder
	Usage Meter
	Daily int64
	Zone  *time.Location
	Now   func() time.Time // default time.Now

	mu      sync.Mutex
	pending int64
}

// Estimate is what a call reserves: half a token per byte of text, which
// is high for prose (about four bytes a token), and 8 tokens a text.
func Estimate(texts []string) int64 {
	var n int64
	for _, t := range texts {
		n += int64(len(t)+1)/2 + 8
	}
	return n
}

func (m *Metered) Model() string { return m.Next.Model() }
func (m *Metered) Dim() int      { return m.Next.Dim() }

// Embed reserves, calls Next and records what the provider reported, or
// the estimate when it reports nothing, so the cap still counts the call.
// A call it cannot record fails: the cap must not lose count.
func (m *Metered) Embed(ctx context.Context, texts []string) ([][]float32, Usage, error) {
	need := Estimate(texts)
	if err := m.reserve(ctx, need); err != nil {
		return nil, Usage{}, err
	}
	defer m.release(need)
	vecs, u, err := m.Next.Embed(ctx, texts)
	if err != nil {
		return nil, u, err
	}
	billed := u.Tokens
	if billed <= 0 {
		billed = need
	}
	if err := m.Usage.RecordLLMUsage(ctx, UsageKind, m.Next.Model(), billed, 0); err != nil {
		return nil, u, fmt.Errorf("embed: %w", err)
	}
	return vecs, u, nil
}

func (m *Metered) reserve(ctx context.Context, need int64) error {
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	zone := m.Zone
	if zone == nil {
		zone = time.UTC
	}
	t := now.In(zone)
	start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, zone)
	m.mu.Lock()
	defer m.mu.Unlock()
	used, err := m.Usage.LLMTokensSince(ctx, start)
	if err != nil {
		return fmt.Errorf("embed: read today's usage: %w", err)
	}
	if total := used[UsageKind] + m.pending + need; total > m.Daily {
		return fmt.Errorf("%w: %d of %d tokens used today, %d more needed (set %s)",
			ErrCapReached, used[UsageKind]+m.pending, m.Daily, need, EnvDailyTokens)
	}
	m.pending += need
	return nil
}

func (m *Metered) release(need int64) {
	m.mu.Lock()
	m.pending -= need
	m.mu.Unlock()
}

// DailyFromEnv reads EnvDailyTokens: a whole number of tokens, at least 1.
func DailyFromEnv(getenv func(string) string) (int64, error) {
	v := strings.TrimSpace(getenv(EnvDailyTokens))
	if v == "" {
		return DefaultDailyTokens, nil
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(v, "_", ""), 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("embed: %s=%q: want a whole number of tokens, at least 1", EnvDailyTokens, v)
	}
	return n, nil
}
