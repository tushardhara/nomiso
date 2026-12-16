package embed

import (
	"context"
	"errors"
	"testing"
	"time"
)

type meter struct {
	rows   map[string]int64
	models []string
}

func (m *meter) RecordLLMUsage(_ context.Context, kind, model string, in, out int64) error {
	m.rows[kind] += in + out
	m.models = append(m.models, model)
	return nil
}

func (m *meter) LLMTokensSince(context.Context, time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	for k, v := range m.rows {
		out[k] = v
	}
	return out, nil
}

func TestMeteredRecordsAndCaps(t *testing.T) {
	ctx := context.Background()
	fake := &Fake{}
	// Generation usage does not count against the embedding cap.
	u := &meter{rows: map[string]int64{"place": 1_000_000}}
	texts := []string{"Plan cards beat the table", "Annual toggle misread"}
	need := Estimate(texts)
	m := &Metered{Next: fake, Usage: u, Daily: 2*need + need/2}

	if _, got, err := m.Embed(ctx, texts); err != nil || got.Tokens == 0 {
		t.Fatalf("first call: %+v, %v", got, err)
	}
	first := u.rows[UsageKind]
	if first == 0 || len(u.models) != 1 || u.models[0] != fake.Model() {
		t.Fatalf("recorded %v %v", u.rows, u.models)
	}
	// The cap refuses before sending: room for one more estimate only if
	// the provider reported less than it, so fill the day first.
	u.rows[UsageKind] = 2 * need
	calls := fake.Calls.Load()
	if _, _, err := m.Embed(ctx, texts); !errors.Is(err, ErrCapReached) {
		t.Fatalf("over the cap: %v", err)
	}
	if fake.Calls.Load() != calls {
		t.Fatal("a refused call reached the provider")
	}
}

// A provider that reports no tokens is counted at the estimate.
func TestMeteredCountsUnreportedCalls(t *testing.T) {
	u := &meter{rows: map[string]int64{}}
	m := &Metered{Next: zeroUsage{&Fake{}}, Usage: u, Daily: DefaultDailyTokens}
	texts := []string{"one text"}
	if _, _, err := m.Embed(context.Background(), texts); err != nil {
		t.Fatal(err)
	}
	if u.rows[UsageKind] != Estimate(texts) {
		t.Fatalf("recorded %d, want the estimate %d", u.rows[UsageKind], Estimate(texts))
	}
}

type zeroUsage struct{ *Fake }

func (z zeroUsage) Embed(ctx context.Context, texts []string) ([][]float32, Usage, error) {
	v, _, err := z.Fake.Embed(ctx, texts)
	return v, Usage{}, err
}

func TestDailyFromEnv(t *testing.T) {
	for v, want := range map[string]int64{"": DefaultDailyTokens, "500_000": 500_000, " 7 ": 7} {
		if got, err := DailyFromEnv(func(string) string { return v }); err != nil || got != want {
			t.Errorf("%q: %d, %v", v, got, err)
		}
	}
	for _, v := range []string{"0", "-1", "lots", "1e6"} {
		if _, err := DailyFromEnv(func(string) string { return v }); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}
