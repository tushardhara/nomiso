package admin

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // load Asia/Kolkata whatever the host has, as nomisod does

	"github.com/tushardhara/nomiso/internal/store"
)

var india = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		panic(err)
	}
	return loc
}()

// usageNow is 15:00 India time on Thu 10 Dec 2026.
var usageNow = time.Date(2026, 12, 10, 15, 0, 0, 0, india)

func runUsage(t *testing.T, db string, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runWith(context.Background(), append([]string{"-db", db, "usage"}, args...), &out, &errOut,
		func() time.Time { return usageNow }, func(k string) string {
			// The team's zone is configuration; these reports are in India time.
			if v, ok := env[k]; ok || k != "NOMISO_TIMEZONE" {
				return v
			}
			return "Asia/Kolkata"
		})
	return code, out.String(), errOut.String()
}

// seedUsage writes llm_usage rows at chosen times, as the jobs would have.
func seedUsage(t *testing.T, db string, rows ...struct {
	at      time.Time
	kind    string
	model   string
	in, out int64
}) {
	t.Helper()
	var now time.Time
	s, err := store.Open(context.Background(), db, store.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, r := range rows {
		now = r.at
		if err := s.RecordLLMUsage(context.Background(), r.kind, r.model, r.in, r.out); err != nil {
			t.Fatal(err)
		}
	}
}

type usageRow = struct {
	at      time.Time
	kind    string
	model   string
	in, out int64
}

const prices = "claude-haiku-5-5=0.10/0.50,>100000=0.50/2.50; claude-sonnet-5-5=2/10"

func TestUsageReport(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	seedUsage(t, db,
		usageRow{time.Date(2026, 12, 3, 23, 0, 0, 0, india), "place", "claude-haiku-5-5", 1_000_000, 0}, // 8 days ago: out
		usageRow{time.Date(2026, 12, 4, 0, 0, 0, 0, india), "place", "claude-haiku-5-5", 3_000, 300},    // first moment of the week
		usageRow{time.Date(2026, 12, 9, 23, 59, 0, 0, india), "place", "claude-haiku-5-5", 3_000, 300},
		usageRow{time.Date(2026, 12, 10, 1, 0, 0, 0, india), "refresh", "claude-sonnet-5-5", 6_000, 800},
		usageRow{time.Date(2026, 12, 10, 2, 0, 0, 0, india), "review", "claude-sonnet-5-5", 10_000, 1_500},
		usageRow{time.Date(2026, 12, 10, 3, 0, 0, 0, india), "extract", "claude-haiku-5-5", 120_000, 2_000},
		usageRow{time.Date(2026, 12, 10, 20, 0, 0, 0, india), "digest", "claude-haiku-5-5", 99, 1}, // after now: still a row; and of the retired digest kind, still shown
	)
	env := map[string]string{"NOMISO_LLM_PRICES": prices, "NOMISO_LLM_DAILY_TOKENS_REFRESH": "80000"}
	code, out, errOut := runUsage(t, db, env)
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	// 120,000 input tokens is over Haiku's 100,000 threshold: 0.06 + 0.005.
	for _, want := range []string{
		"LLM usage for 7 days, Fri 4 Dec 2026 00:00 to Thu 10 Dec 2026 15:00, Asia/Kolkata time\n",
		"Cost is estimated from NOMISO_LLM_PRICES",
		"KIND     MODEL              CALLS  INPUT   OUTPUT  COST\n",
		"extract  claude-haiku-5-5   1      120000  2000    $0.0650\n",
		"place    claude-haiku-5-5   2      6000    600     $0.0009\n",
		"refresh  claude-sonnet-5-5  1      6000    800     $0.0200\n",
		"review   claude-sonnet-5-5  1      10000   1500    $0.0350\n",
		"digest   claude-haiku-5-5   1      99      1       $0.0000\n",
		"MODEL              CALLS  INPUT   OUTPUT  COST\n",
		"claude-haiku-5-5   4      126099  2601    $0.0659\n",
		"claude-sonnet-5-5  2      16000   2300    $0.0550\n",
		"total              6      142099  4901    $0.1209\n",
		"Fri 4 Dec 2026   3300    1%\n",
		"Wed 9 Dec 2026   3300    1%\n",
		"Thu 10 Dec 2026  140400  46%\n",
		"Caps: daily token cap 300000 (the default; set NOMISO_LLM_DAILY_TOKENS), per Asia/Kolkata day; per kind: refresh 80000.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "1000000") || strings.Contains(out, "Thu 3 Dec") {
		t.Errorf("row from before the period counted:\n%s", out)
	}
	if strings.Index(out, "extract ") > strings.Index(out, "place ") {
		t.Errorf("kinds not in config order:\n%s", out)
	}

	// One day: today only.
	_, out, _ = runUsage(t, db, env, "-days", "1")
	if !strings.Contains(out, "for 1 day, Thu 10 Dec 2026 00:00") || strings.Contains(out, "Wed 9 Dec") {
		t.Errorf("-days 1:\n%s", out)
	}
}

func TestUsageReportWithoutPrices(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	seedUsage(t, db,
		usageRow{time.Date(2026, 12, 10, 1, 0, 0, 0, india), "place", "claude-haiku-5-5", 3_000, 300},
		usageRow{time.Date(2026, 12, 10, 2, 0, 0, 0, india), "digest", "local-model", 1_000, 100},
	)
	_, out, _ := runUsage(t, db, map[string]string{"NOMISO_LLM_PRICES": "claude-haiku-5-5=0.10/0.50"})
	for _, want := range []string{
		"digest  local-model       1      1000   100     -\n",
		"local-model       1      1000   100     -\n",
		"total             2      4000   400     $0.0004 + unpriced\n",
		"No price for local-model, so their calls are not in the cost (set NOMISO_LLM_PRICES).",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q\n%s", want, out)
		}
	}

	_, out, _ = runUsage(t, db, nil)
	if strings.Contains(out, "Cost is estimated") || !strings.Contains(out, "No price for claude-haiku-5-5, local-model") {
		t.Errorf("no prices:\n%s", out)
	}
}

func TestUsageReportEmptyAndErrors(t *testing.T) {
	db := filepath.Join(t.TempDir(), "nomiso.db")
	code, out, _ := runUsage(t, db, map[string]string{"NOMISO_LLM_DAILY_TOKENS": "50000"})
	if code != 0 || !strings.Contains(out, "No LLM calls in this period.") || !strings.Contains(out, "Caps: daily token cap 50000, per Asia/Kolkata day") {
		t.Fatalf("empty: code %d\n%s", code, out)
	}
	for _, args := range [][]string{{"-days", "0"}, {"-days", "181"}, {"-days", "x"}, {"extra"}} {
		if code, _, errOut := runUsage(t, db, nil, args...); code != 2 || !strings.Contains(errOut, "usage:") {
			t.Errorf("%v: code %d, %q", args, code, errOut)
		}
	}
	if code, _, errOut := runUsage(t, db, map[string]string{"NOMISO_LLM_PRICES": "m=1"}); code != 1 || !strings.Contains(errOut, "NOMISO_LLM_PRICES") {
		t.Errorf("bad prices: code %d, %q", code, errOut)
	}
	if code, _, errOut := runUsage(t, db, map[string]string{"NOMISO_LLM_DAILY_TOKENS": "0"}); code != 1 || !strings.Contains(errOut, "NOMISO_LLM_DAILY_TOKENS") {
		t.Errorf("bad cap: code %d, %q", code, errOut)
	}
}
