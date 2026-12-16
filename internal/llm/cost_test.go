package llm

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The table in the env example has the 10 Dec 2026 prices of the two models
// PRD 7.3 names (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 5).
const testPrices = "claude-haiku-5-5=0.10/0.50,>100000=0.50/2.50; claude-sonnet-5-5=2/10"

func near(a, b float64) bool { return math.Abs(a-b) < 1e-12 }

func TestParsePrices(t *testing.T) {
	p, err := ParsePrices(testPrices)
	if err != nil {
		t.Fatal(err)
	}
	want := Prices{
		"claude-haiku-5-5":  {In: 0.10, Out: 0.50, Over: 100_000, OverIn: 0.50, OverOut: 2.50},
		"claude-sonnet-5-5": {In: 2, Out: 10},
	}
	if !reflect.DeepEqual(p, want) {
		t.Fatalf("prices = %+v", p)
	}
	if p, err := ParsePrices("  "); err != nil || len(p) != 0 {
		t.Fatalf("empty: %v, %v", p, err)
	}
	if p, err := ParsePrices(" m = 1 / 2 , > 10 = 3 / 4 ;; "); err != nil || p["m"] != (Price{In: 1, Out: 2, Over: 10, OverIn: 3, OverOut: 4}) {
		t.Fatalf("spaces: %+v, %v", p, err)
	}
	for _, bad := range []string{
		"m", "m=", "=1/2", "m=1", "m=1/x", "m=-1/2", "m=1/2,100000=3/4", "m=1/2,>0=3/4", "m=1/2,>x=3/4",
		"m=1/2,>10=3", "m=1/2; m=3/4", "a model=1/2", "m=NaN/1", "m=1/Inf",
	} {
		if _, err := ParsePrices(bad); err == nil || !strings.Contains(err.Error(), EnvPrices) {
			t.Errorf("ParsePrices(%q): err = %v", bad, err)
		}
	}
}

// Cost math on the 10 Dec 2026 prices: a call is priced on its own, and a
// Haiku 5.5 call whose prompt is over 100,000 tokens pays the higher prices
// for all its tokens.
func TestCost(t *testing.T) {
	p, _ := ParsePrices(testPrices)
	for _, c := range []struct {
		model   string
		in, out int64
		want    float64
	}{
		{"claude-haiku-5-5", 3_000, 300, 0.00045},          // 3000*0.10/1e6 + 300*0.50/1e6
		{"claude-haiku-5-5", 100_000, 1_000, 0.0105},       // at the threshold: lower prices
		{"claude-haiku-5-5", 100_001, 1_000, 0.0525005},    // over it: 0.50 and 2.50
		{"claude-sonnet-5-5", 6_000, 800, 0.020},           // 0.012 + 0.008
		{"claude-sonnet-5-5", 1_000_000, 1_000_000, 12.00}, // one million of each
	} {
		got, ok := p.Cost(c.model, c.in, c.out)
		if !ok || !near(got, c.want) {
			t.Errorf("Cost(%s, %d, %d) = %v, %v; want %v", c.model, c.in, c.out, got, ok, c.want)
		}
	}
	if _, ok := p.Cost("unknown-model", 1, 1); ok {
		t.Error("an unpriced model has a cost")
	}
}

func TestSummarize(t *testing.T) {
	p, _ := ParsePrices(testPrices)
	d1 := time.Date(2026, 12, 9, 10, 0, 0, 0, india)
	// 23:59 India time on 9 Dec is 18:29 UTC; 00:30 on 10 Dec is 19:00 UTC
	// on 9 Dec. Days are India days.
	late := time.Date(2026, 12, 9, 23, 59, 0, 0, india)
	early := time.Date(2026, 12, 10, 0, 30, 0, 0, india)
	rows := []UsageRow{
		{"place", "claude-haiku-5-5", 3_000, 300, d1},
		{"place", "claude-haiku-5-5", 3_000, 300, late},
		{"refresh", "claude-sonnet-5-5", 6_000, 800, early},
		{"review", "claude-sonnet-5-5", 10_000, 1_500, early},
		{"digest", "local-model", 8_000, 1_500, early},
	}
	rep := Summarize(rows, p, india)

	lines := []UsageLine{
		{JobKind: "place", Model: "claude-haiku-5-5", Calls: 2, InTokens: 6_000, OutTokens: 600, Cost: 0.0009},
		{JobKind: "refresh", Model: "claude-sonnet-5-5", Calls: 1, InTokens: 6_000, OutTokens: 800, Cost: 0.020},
		{JobKind: "review", Model: "claude-sonnet-5-5", Calls: 1, InTokens: 10_000, OutTokens: 1_500, Cost: 0.035},
		{JobKind: "digest", Model: "local-model", Calls: 1, InTokens: 8_000, OutTokens: 1_500, Unpriced: 1},
	}
	checkLines(t, "lines", rep.Lines, lines)
	checkLines(t, "models", rep.Models, []UsageLine{
		{Model: "claude-haiku-5-5", Calls: 2, InTokens: 6_000, OutTokens: 600, Cost: 0.0009},
		{Model: "claude-sonnet-5-5", Calls: 2, InTokens: 16_000, OutTokens: 2_300, Cost: 0.055},
		{Model: "local-model", Calls: 1, InTokens: 8_000, OutTokens: 1_500, Unpriced: 1},
	})
	checkLines(t, "total", []UsageLine{rep.Total}, []UsageLine{
		{Calls: 5, InTokens: 30_000, OutTokens: 4_400, Cost: 0.0559, Unpriced: 1},
	})
	if len(rep.Days) != 2 || !rep.Days[0].Day.Equal(time.Date(2026, 12, 9, 0, 0, 0, 0, india)) ||
		rep.Days[0].Calls != 2 || rep.Days[1].Calls != 3 || rep.Days[1].Tokens() != 27_800 {
		t.Fatalf("days = %+v", rep.Days)
	}
	if !reflect.DeepEqual(rep.Unpriced, []string{"local-model"}) {
		t.Fatalf("unpriced = %v", rep.Unpriced)
	}

	if empty := Summarize(nil, nil, nil); empty.Total.Calls != 0 || len(empty.Lines) != 0 || len(empty.Days) != 0 {
		t.Fatalf("empty report = %+v", empty)
	}
}

func checkLines(t *testing.T, name string, got, want []UsageLine) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %+v, want %+v", name, got, want)
	}
	for i := range got {
		g, w := got[i], want[i]
		gc, wc := g.Cost, w.Cost
		g.Cost, w.Cost = 0, 0
		if g != w || !near(gc, wc) {
			t.Errorf("%s[%d] = %+v (cost %v), want %+v (cost %v)", name, i, g, gc, w, wc)
		}
	}
}

func TestPricesDescribe(t *testing.T) {
	if got := (Prices{}).Describe(); !strings.Contains(got, "no prices") || !strings.Contains(got, EnvPrices) {
		t.Fatalf("empty: %q", got)
	}
	p, _ := ParsePrices("b-model=1/2; a-model=3/4")
	if got, want := p.Describe(), "prices for a-model, b-model (from NOMISO_LLM_PRICES)"; got != want {
		t.Fatalf("Describe = %q, want %q", got, want)
	}
}

// Embedding rows are in the lines and the total, not in the days, which
// are measured against the daily cap they are outside.
func TestSummarizeLeavesEmbeddingsOutOfDays(t *testing.T) {
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	rep := Summarize([]UsageRow{
		{JobKind: "place", Model: "m", InTokens: 100, OutTokens: 10, Created: at},
		{JobKind: EmbedUsageKind, Model: "e", InTokens: 5000, Created: at},
	}, nil, time.UTC)
	if rep.Total.Tokens() != 5110 || len(rep.Lines) != 2 {
		t.Fatalf("total %d, lines %+v", rep.Total.Tokens(), rep.Lines)
	}
	if len(rep.Days) != 1 || rep.Days[0].Tokens() != 110 {
		t.Fatalf("days %+v", rep.Days)
	}
}
