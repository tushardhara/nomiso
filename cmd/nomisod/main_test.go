package main

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/config"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/store"
)

// Without NOMISO_CLIENT_IP_HEADER, the per-IP limits key on the TCP peer,
// which behind the reverse proxy is the proxy for everyone: say so once.
func TestChooseClientIP(t *testing.T) {
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }

	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.3:5000"
	r.Header.Set("X-Forwarded-For", "198.51.100.1")

	if got := chooseClientIP("", logf)(r); got != "172.18.0.3" {
		t.Fatalf("no header configured: client %s, want the peer", got)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "NOMISO_CLIENT_IP_HEADER") || !strings.Contains(logs[0], "server-wide") {
		t.Fatalf("startup warning = %q", logs)
	}

	logs = nil
	if got := chooseClientIP("X-Forwarded-For", logf)(r); got != "198.51.100.1" {
		t.Fatalf("header configured: client %s, want the forwarded address", got)
	}
	if len(logs) != 0 {
		t.Fatalf("warned with the header set: %q", logs)
	}
}

// NOMISO_MEETINGS: unset is no brief by email (and says so); set adds the
// brief's schedule; a typo stops start-up.
func TestMeetingsConfig(t *testing.T) {
	kinds := func(ss []jobs.Schedule) []string {
		var out []string
		for _, s := range ss {
			out = append(out, s.Kind)
		}
		return out
	}
	for value, want := range map[string]struct {
		kinds []string
		log   string
	}{
		"":                   {[]string{jobs.KindRetention, jobs.KindDigest, jobs.KindRefreshNightly, jobs.KindReview}, "no meeting brief is emailed"},
		"mon 10:00,thu 4:30": {[]string{jobs.KindRetention, jobs.KindDigest, jobs.KindRefreshNightly, jobs.KindReview, jobs.KindMeetingBrief}, "mon 10:00, thu 04:30 India time"},
	} {
		var logs []string
		cfg, _, err := config.Load(func(k string) string { return map[string]string{jobs.EnvMeetings: value}[k] }, "playable")
		if err != nil {
			t.Fatal(err)
		}
		describeMeetings(cfg.Meetings, cfg.Zone, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
		if got := kinds(schedules(cfg.Zone, cfg.Meetings)); strings.Join(got, " ") != strings.Join(want.kinds, " ") {
			t.Errorf("%q: schedules %v, want %v", value, got, want.kinds)
		}
		if len(logs) != 1 || !strings.Contains(logs[0], want.log) {
			t.Errorf("%q: logs %q", value, logs)
		}
	}
	if _, _, err := config.Load(func(k string) string { return map[string]string{jobs.EnvMeetings: "mon 10am"}[k] }, ""); err == nil ||
		!strings.Contains(err.Error(), jobs.EnvMeetings) {
		t.Fatalf("a bad value = %v", err)
	}
}

// The live Playable installation upgrades with its environment unchanged
// (the variables of deploy/nomisod/config.env.example and
// secrets.env.example, none of the new ones): its database had people, so it
// keeps the Playable profile, its texts and India time.
func TestUpgradeKeepsPlayable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "live.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	// A database made before migration 0012 cannot be built from here
	// (store tests cover the marker on an old schema); writing the marker as
	// the migration does stands in for it.
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO install_settings (key, value, note, set_at) VALUES ('profile', 'playable', 'test', '2026-12-15T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	live := map[string]string{
		"NOMISO_PUBLIC_URL": "https://nomiso.example.com", "NOMISO_MAIL_FROM": "Nomiso <signin@mail.example.com>",
		"NOMISO_CAPTURE_MODE": "", "NOMISO_LLM_MODEL_PLACE": "test-model-small", "NOMISO_MEETINGS": "mon 09:00",
		"NOMISO_CLIENT_IP_HEADER": "Nomiso-Client-IP", "RESEND_API_KEY": "re_test", "ANTHROPIC_API_KEY": "sk-test",
	}
	var logs []string
	cfg, err := loadConfig(ctx, func(k string) string { return live[k] }, st, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Org.IsPlayable() || cfg.ProfileFrom != "database" || cfg.Zone.String() != "Asia/Kolkata" || cfg.CaptureMode != "ask" ||
		cfg.PublicURL != "https://nomiso.example.com" || cfg.ClientIPHeader != "Nomiso-Client-IP" || len(cfg.Meetings) != 1 {
		t.Fatalf("upgraded config = %+v", cfg)
	}
	// No NOMISO_LLM_PROVIDER: the key still means the Claude API, with the
	// models it had, behind the same caps.
	brain, err := capLLM(func(k string) string { return live[k] },
		chooseLLM(func(k string) string { return live[k] }, noUsage{}, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }),
		noTokens{}, cfg.Zone, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := brain.Next.(*llm.Claude); !ok || c.Config.Models[llm.Place] != "test-model-small" {
		t.Fatalf("LLM = %#v", brain.Next)
	}
	if want := "llm: jobs: extract off: no model (set NOMISO_LLM_MODEL_EXTRACT); place on (anthropic test-model-small); refresh off"; !strings.HasPrefix(logs[len(logs)-1], want) {
		t.Fatalf("last log = %q, want it to start %q", logs[len(logs)-1], want)
	}
	for _, l := range logs {
		if strings.Contains(l, "re_test") || strings.Contains(l, "sk-test") {
			t.Fatalf("a secret reached the log: %q", l)
		}
	}
	// NOMISO_PROFILE overrides the marker.
	live["NOMISO_PROFILE"] = "default"
	if cfg, err = loadConfig(ctx, func(k string) string { return live[k] }, st, func(string, ...any) {}); err != nil || cfg.Org.IsPlayable() || cfg.Zone != time.UTC {
		t.Fatalf("override: %+v, %v", cfg, err)
	}
}

type noUsage struct{}

func (noUsage) RecordLLMUsage(context.Context, string, string, int64, int64) error { return nil }

// NOMISO_LLM_PROVIDER decides; unset, the Anthropic key decides as before,
// then the replaying fake on its explicit flag; otherwise nothing is sent.
// The log says which, and never shows a key.
func TestChooseLLM(t *testing.T) {
	const key = "nomiso-test-api-key-8d27"
	for name, c := range map[string]struct {
		env  map[string]string
		want string // type of the result
		log  string
	}{
		"key": {map[string]string{"ANTHROPIC_API_KEY": key, "NOMISO_LLM_MODEL_PLACE": "test-model-small",
			"NOMISO_DEV_LLM_REPLAY": "/tmp/recordings"}, "*llm.Claude",
			"llm: Claude API configured; models place=test-model-small; no model for extract, refresh, review, digest"},
		"dev flag": {map[string]string{"NOMISO_DEV_LLM_REPLAY": "/tmp/recordings"}, "*llm.Fake",
			"llm: development mode, replaying recorded outputs from /tmp/recordings"},
		"nothing": {map[string]string{"NOMISO_LLM_MODEL_PLACE": "test-model-small"}, "llm.Disabled",
			"llm: ANTHROPIC_API_KEY not set"},
		// An OpenAI key alone changes nothing: the provider must be named.
		"OpenAI key alone": {map[string]string{"OPENAI_API_KEY": key, "NOMISO_LLM_MODEL_PLACE": "test-model-small"}, "llm.Disabled",
			"llm: ANTHROPIC_API_KEY not set and no NOMISO_LLM_PROVIDER"},
		"openai": {map[string]string{"NOMISO_LLM_PROVIDER": "openai", "OPENAI_API_KEY": key, "ANTHROPIC_API_KEY": key,
			"NOMISO_LLM_MODEL_PLACE": "test-model-small"}, "*llm.OpenAI",
			"llm: OpenAI API configured (https://api.openai.com/v1); models place=test-model-small; no model for extract"},
		"openai, local endpoint": {map[string]string{"NOMISO_LLM_PROVIDER": "openai", "NOMISO_LLM_BASE_URL": "http://127.0.0.1:8000/v1/",
			"NOMISO_LLM_MODEL_PLACE": "test-model-small"}, "*llm.OpenAI",
			"llm: OpenAI API configured (http://127.0.0.1:8000/v1); models place=test-model-small"},
		"anthropic, named": {map[string]string{"NOMISO_LLM_PROVIDER": "anthropic", "ANTHROPIC_API_KEY": key, "OPENAI_API_KEY": key,
			"NOMISO_LLM_MODEL_REVIEW": "test-model-large"}, "*llm.Claude", "llm: Claude API configured; models review=test-model-large"},
		"replay, named": {map[string]string{"NOMISO_LLM_PROVIDER": "replay", "NOMISO_DEV_LLM_REPLAY": "/tmp/recordings",
			"ANTHROPIC_API_KEY": key}, "*llm.Fake", "llm: development mode, replaying recorded outputs from /tmp/recordings"},
		"gemini": {map[string]string{"NOMISO_LLM_PROVIDER": "gemini", "GEMINI_API_KEY": key, "NOMISO_LLM_MODEL_PLACE": "test-model-small"},
			"*llm.Gemini", "llm: Gemini API configured; models place=test-model-small"},
		"ollama": {map[string]string{"NOMISO_LLM_PROVIDER": "ollama", "NOMISO_LLM_MODEL_PLACE": "test-model-small"},
			"*llm.Ollama", "llm: Ollama configured (http://127.0.0.1:11434); models place=test-model-small"},
		"ollama elsewhere": {map[string]string{"NOMISO_LLM_PROVIDER": "ollama", "NOMISO_OLLAMA_URL": "https://gpu.example.com/",
			"NOMISO_LLM_MODEL_PLACE": "test-model-small"}, "*llm.Ollama", "llm: Ollama configured (https://gpu.example.com); models"},
		"disabled despite keys": {map[string]string{"NOMISO_LLM_PROVIDER": "disabled", "ANTHROPIC_API_KEY": key, "OPENAI_API_KEY": key,
			"NOMISO_LLM_MODEL_PLACE": "test-model-small"}, "llm.Disabled",
			"llm: NOMISO_LLM_PROVIDER=disabled; nothing is sent to a model"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs []string
			logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
			got := chooseLLM(func(k string) string { return c.env[k] }, noUsage{}, logf)
			if typ := fmt.Sprintf("%T", got); typ != c.want {
				t.Fatalf("chose %s, want %s", typ, c.want)
			}
			if len(logs) != 1 || !strings.HasPrefix(logs[0], c.log) {
				t.Fatalf("log = %q, want it to start %q", logs, c.log)
			}
			for _, l := range logs {
				if strings.Contains(l, key) {
					t.Fatalf("key logged: %s", l)
				}
			}
			if strings.Contains(fmt.Sprintf("%v %+v %#v", got, got, got), key) {
				t.Fatal("key printed with the client")
			}
		})
	}

	// Disabled sends nothing.
	d := chooseLLM(func(string) string { return "" }, noUsage{}, func(string, ...any) {})
	if _, _, err := d.Complete(context.Background(), llm.Request{}); !errors.Is(err, llm.ErrNotConfigured) {
		t.Fatalf("Disabled: err = %v", err)
	}
}

// Provider settings that do not check out stop start-up with an error that
// names the variable: chooseLLM gives Disabled, and capLLM, reading the same
// settings, fails.
func TestBadLLMSettingsStopStartUp(t *testing.T) {
	const key = "nomiso-test-api-key-51f0"
	model := "test-model-small"
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"unknown provider":       {map[string]string{"NOMISO_LLM_PROVIDER": "openia"}, "NOMISO_LLM_PROVIDER"},
		"openai without key":     {map[string]string{"NOMISO_LLM_PROVIDER": "openai", "ANTHROPIC_API_KEY": key, "NOMISO_LLM_MODEL_PLACE": model}, "OPENAI_API_KEY"},
		"anthropic without key":  {map[string]string{"NOMISO_LLM_PROVIDER": "anthropic", "OPENAI_API_KEY": key, "NOMISO_LLM_MODEL_PLACE": model}, "ANTHROPIC_API_KEY"},
		"named without a model":  {map[string]string{"NOMISO_LLM_PROVIDER": "openai", "OPENAI_API_KEY": key}, "NOMISO_LLM_MODEL_<KIND>"},
		"replay without dir":     {map[string]string{"NOMISO_LLM_PROVIDER": "replay"}, "NOMISO_DEV_LLM_REPLAY"},
		"gemini without key":     {map[string]string{"NOMISO_LLM_PROVIDER": "gemini", "OPENAI_API_KEY": key, "NOMISO_LLM_MODEL_PLACE": model}, "GEMINI_API_KEY"},
		"ollama without a model": {map[string]string{"NOMISO_LLM_PROVIDER": "ollama"}, "NOMISO_LLM_MODEL_<KIND>"},
		"remote http ollama":     {map[string]string{"NOMISO_LLM_PROVIDER": "ollama", "NOMISO_OLLAMA_URL": "http://gpu-box:11434", "NOMISO_LLM_MODEL_PLACE": model}, "NOMISO_OLLAMA_URL"},
		"ollama URL for openai": {map[string]string{"NOMISO_LLM_PROVIDER": "openai", "OPENAI_API_KEY": key, "NOMISO_OLLAMA_URL": "http://127.0.0.1:11434",
			"NOMISO_LLM_MODEL_PLACE": model}, "NOMISO_OLLAMA_URL"},
		"ollama URL when hosted": {map[string]string{"NOMISO_HOSTED": "true", "NOMISO_LLM_PROVIDER": "ollama", "NOMISO_OLLAMA_URL": "http://127.0.0.1:11434",
			"NOMISO_LLM_MODEL_PLACE": model}, "NOMISO_HOSTED"},
		"remote http endpoint":   {map[string]string{"NOMISO_LLM_PROVIDER": "openai", "NOMISO_LLM_BASE_URL": "http://llm.example.com/v1", "NOMISO_LLM_MODEL_PLACE": model}, "NOMISO_LLM_BASE_URL"},
		"endpoint for anthropic": {map[string]string{"ANTHROPIC_API_KEY": key, "NOMISO_LLM_BASE_URL": "https://llm.example.com/v1"}, "NOMISO_LLM_BASE_URL"},
		"endpoint when hosted": {map[string]string{"NOMISO_HOSTED": "1", "NOMISO_LLM_PROVIDER": "openai", "OPENAI_API_KEY": key,
			"NOMISO_LLM_BASE_URL": "https://llm.example.com/v1", "NOMISO_LLM_MODEL_PLACE": model}, "NOMISO_HOSTED"},
		"hosted typo": {map[string]string{"NOMISO_HOSTED": "yes please"}, "NOMISO_HOSTED"},
	} {
		t.Run(name, func(t *testing.T) {
			getenv := func(k string) string { return c.env[k] }
			var logs []string
			if got := chooseLLM(getenv, noUsage{}, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }); fmt.Sprintf("%T", got) != "llm.Disabled" || len(logs) != 0 {
				t.Fatalf("chose %T, logged %q", got, logs)
			}
			_, err := capLLM(getenv, llm.Disabled{}, noTokens{}, time.UTC, func(string, ...any) {})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to name %s", err, c.want)
			}
			if strings.Contains(err.Error(), key) {
				t.Fatalf("key in the error: %v", err)
			}
		})
	}
}

type noTokens struct{}

func (noTokens) LLMTokensSince(context.Context, time.Time) (map[string]int64, error) { return nil, nil }

// The caps are always on: unset, the default daily cap; set, the values;
// a bad value stops start-up. The log says which, with the priced models.
func TestCapLLM(t *testing.T) {
	zone, err := time.LoadLocation(jobs.TeamZone)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		env  map[string]string
		logs []string
		err  string
	}{
		"defaults": {env: nil, logs: []string{
			"llm: daily token cap 300000 (the default; set NOMISO_LLM_DAILY_TOKENS), per Asia/Kolkata day; no per-kind caps; " +
				"no prices (NOMISO_LLM_PRICES unset), so `nomisod admin usage` shows tokens without cost",
			"llm: jobs: all off: no provider (set NOMISO_LLM_PROVIDER)"}},
		"set": {env: map[string]string{"NOMISO_LLM_DAILY_TOKENS": "400000", "NOMISO_LLM_DAILY_TOKENS_REVIEW": "40000",
			"NOMISO_LLM_PRICES": "test-model-small=0.10/0.50; test-model-large=2/10"}, logs: []string{
			"llm: daily token cap 400000, per Asia/Kolkata day; per kind: review 40000; " +
				"prices for test-model-large, test-model-small (from NOMISO_LLM_PRICES)",
			"llm: jobs: all off"}},
		"too small": {env: map[string]string{"NOMISO_LLM_DAILY_TOKENS_PLACE": "5000"}, logs: []string{
			"llm: daily token cap 300000 (the default; set NOMISO_LLM_DAILY_TOKENS), per Asia/Kolkata day; per kind: place 5000; no prices",
			"llm: warning: the place token cap 5000 is below one call's default allowance (17000)",
			"llm: jobs: all off"}},
		"bad cap":    {env: map[string]string{"NOMISO_LLM_DAILY_TOKENS": "unlimited"}, err: "NOMISO_LLM_DAILY_TOKENS"},
		"bad kind":   {env: map[string]string{"NOMISO_LLM_DAILY_TOKENS_DIGEST": "0"}, err: "NOMISO_LLM_DAILY_TOKENS_DIGEST"},
		"bad prices": {env: map[string]string{"NOMISO_LLM_PRICES": "test-model-small"}, err: "NOMISO_LLM_PRICES"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs []string
			logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
			inner := llm.Disabled{}
			got, err := capLLM(func(k string) string { return c.env[k] }, inner, noTokens{}, zone, logf)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want it to name %s", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Next != llm.LLM(inner) || got.Caps.Zone != zone || got.Usage == nil {
				t.Fatalf("capped = %+v", got)
			}
			if len(logs) != len(c.logs) {
				t.Fatalf("logs = %q, want %d lines", logs, len(c.logs))
			}
			for i, want := range c.logs {
				if !strings.HasPrefix(logs[i], want) {
					t.Errorf("log %d = %q, want it to start %q", i, logs[i], want)
				}
			}
		})
	}
}
