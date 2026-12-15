package main

import (
	"context"
	"encoding/json"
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
	"github.com/tushardhara/nomiso/internal/mail"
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

// NOMISO_MEETINGS only sets prepare_meeting's period: no schedule emails
// anything, set or not; a typo stops start-up.
func TestMeetingsConfig(t *testing.T) {
	for value, want := range map[string]string{
		"":                   "prepare_meeting covers the last 7 days",
		"mon 10:00,thu 4:30": "mon 10:00, thu 04:30 India time; prepare_meeting covers the time since the previous one",
	} {
		var logs []string
		cfg, _, err := config.Load(func(k string) string { return map[string]string{jobs.EnvMeetings: value}[k] }, "playable")
		if err != nil {
			t.Fatal(err)
		}
		describeMeetings(cfg.Meetings, cfg.Zone, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
		if len(logs) != 1 || !strings.Contains(logs[0], want) {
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
		// Left over from before the digest was retired: it turns on no job.
		"NOMISO_LLM_MODEL_DIGEST": "test-model-digest", "NOMISO_LLM_DAILY_TOKENS_DIGEST": "not a number",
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
	// No NOMISO_MAIL_PROVIDER: Resend, detected as before it existed.
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	if m, ok := chooseMailer(cfg.Mail, logf).(*mail.Resend); !ok || !cfg.Mail.Detected || m.APIKey != "re_test" ||
		m.From != "Nomiso <signin@mail.example.com>" {
		t.Fatalf("mailer = %#v, mail config %+v", m, cfg.Mail)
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
	if want := "llm: jobs: extract off: no model (set NOMISO_LLM_MODEL_EXTRACT); place on (anthropic test-model-small); refresh off"; !strings.HasPrefix(logs[len(logs)-1], want) ||
		!strings.HasSuffix(logs[len(logs)-1], "; review off: no model (set NOMISO_LLM_MODEL_REVIEW)") || strings.Contains(logs[len(logs)-1], "digest") {
		t.Fatalf("last log = %q, want it to start %q, end with review and list no digest job", logs[len(logs)-1], want)
	}
	for _, l := range append(logs, fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg)) {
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

// The configuration decides; the log says which, never with a secret.
// Disabled sends nothing.
func TestChooseMailer(t *testing.T) {
	const key, pw = "re_test-5b9e", "smtp-pw-0d3a"
	for name, c := range map[string]struct {
		env  map[string]string
		want string // type of the result
		log  string
	}{
		"legacy resend": {map[string]string{"RESEND_API_KEY": key, "NOMISO_MAIL_FROM": "signin@example.com", "NOMISO_DEV_MAILDIR": "/tmp/mail"},
			"*mail.Resend", "mail: Resend (NOMISO_MAIL_PROVIDER is not set"},
		"legacy dev": {map[string]string{"NOMISO_DEV_MAILDIR": "/tmp/mail"}, "*mail.Dir",
			"mail: development mode, writing emails to /tmp/mail; never use this on a server (NOMISO_MAIL_PROVIDER is not set"},
		"legacy nothing": {map[string]string{"RESEND_API_KEY": key}, "mail.Disabled",
			"mail: disabled, no email is sent, so nobody can sign in (NOMISO_MAIL_PROVIDER is not set"},
		"resend": {map[string]string{"NOMISO_MAIL_PROVIDER": "resend", "RESEND_API_KEY": key, "NOMISO_MAIL_FROM": "signin@example.com"},
			"*mail.Resend", "mail: Resend"},
		"smtp": {map[string]string{"NOMISO_MAIL_PROVIDER": "smtp", "NOMISO_SMTP_HOST": "smtp.example.com", "NOMISO_MAIL_FROM": "signin@example.com",
			"NOMISO_SMTP_USERNAME": "nomiso", "NOMISO_SMTP_PASSWORD": pw}, "*mail.SMTP", "mail: SMTP via smtp.example.com:587, TLS starttls, AUTH"},
		"dev": {map[string]string{"NOMISO_MAIL_PROVIDER": "dev", "NOMISO_DEV_MAILDIR": "/tmp/mail"}, "*mail.Dir", "mail: development mode"},
		"disabled": {map[string]string{"NOMISO_MAIL_PROVIDER": "disabled", "RESEND_API_KEY": key, "NOMISO_MAIL_FROM": "signin@example.com"},
			"mail.Disabled", "mail: disabled"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _, err := config.Load(func(k string) string { return c.env[k] }, "")
			if err != nil {
				t.Fatal(err)
			}
			var logs []string
			got := chooseMailer(cfg.Mail, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
			if typ := fmt.Sprintf("%T", got); typ != c.want {
				t.Fatalf("chose %s, want %s", typ, c.want)
			}
			if len(logs) != 1 || !strings.HasPrefix(logs[0], c.log) {
				t.Fatalf("log = %q, want it to start %q", logs, c.log)
			}
			if out := fmt.Sprintf("%s %v %+v %#v", logs, got, got, got); strings.Contains(out, key) || strings.Contains(out, pw) {
				t.Fatalf("a secret printed: %s", out)
			}
			if c.want == "mail.Disabled" {
				if err := got.Send(context.Background(), mail.Message{To: "ada@example.com"}); !errors.Is(err, mail.ErrNotConfigured) {
					t.Fatalf("Disabled: err = %v", err)
				}
			}
		})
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
			"llm: Claude API configured; models place=test-model-small; no model for extract, refresh, review, whose"},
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
		"bad kind":   {env: map[string]string{"NOMISO_LLM_DAILY_TOKENS_REVIEW": "0"}, err: "NOMISO_LLM_DAILY_TOKENS_REVIEW"},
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

// countLLM counts calls by job kind and answers none.
type countLLM struct{ calls map[llm.JobKind]int }

func (c *countLLM) Complete(_ context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	c.calls[req.JobKind]++
	return nil, llm.Usage{}, llm.ErrNotConfigured
}

// Upgrading a server that emailed digests and meeting briefs (open-source
// PRD section 4, acceptance 1): jobs of those kinds queued or left running
// before the upgrade are retired, never run, at every restart; 48 hours
// with meetings configured enqueue none (only retention, the nightly
// refresh and review run, none of which sends mail); no LLM call is made
// for them; other jobs are untouched.
func TestUpgradeSendsNoDigest(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// Configured as nomisod is: meetings on Monday and Thursday, both
	// inside the 48 hours.
	cfg, _, err := config.Load(func(k string) string {
		return map[string]string{jobs.EnvMeetings: "mon 10:00, thu 16:00", config.EnvTimezone: "Asia/Kolkata"}[k]
	}, "")
	if err != nil || len(cfg.Meetings) != 2 {
		t.Fatalf("config: %+v, %v", cfg.Meetings, err)
	}
	team := cfg.Zone
	start := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) // Sunday evening: Mon 10:00 is inside
	enqueue := func(kind, payload string) int64 {
		id, err := st.EnqueueJob(ctx, kind, payload, start.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// What the old server left: a queued digest, a brief it was sending
	// when it stopped, a correction notice, and an ordinary job.
	old := []int64{enqueue(jobs.KindDigest, `{}`), enqueue(jobs.KindMeetingBrief, `{}`), enqueue(jobs.KindCorrection, `{"entry_id":1}`)}
	if _, err := st.DB.Exec(`UPDATE jobs SET state = 'running', attempts = 1 WHERE id = ?`, old[1]); err != nil {
		t.Fatal(err)
	}
	retention := enqueue(jobs.KindRetention, `{}`)

	now := start
	clock := func() time.Time { return now }
	brain := &countLLM{calls: map[llm.JobKind]int{}}
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	queue := &jobs.Queue{Store: st, Now: clock, Logf: logf}
	registerJobs(queue, st, brain, nil, team, logf)
	for range 2 { // a second start changes nothing
		if err := recoverQueue(ctx, st, queue, logf); err != nil {
			t.Fatal(err)
		}
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "3 queued digest") {
		t.Fatalf("logs %q", logs)
	}
	sched := &jobs.Scheduler{Queue: queue, Schedules: schedules(team), Now: clock}
	for ; now.Before(start.Add(48 * time.Hour)); now = now.Add(5 * time.Minute) {
		if _, err := sched.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		for {
			ran, err := queue.RunOnce(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !ran {
				break
			}
		}
	}
	for _, id := range old {
		var state string
		var attempts int
		if err := st.DB.QueryRow(`SELECT state, attempts FROM jobs WHERE id = ?`, id).Scan(&state, &attempts); err != nil {
			t.Fatal(err)
		}
		if state != "failed" || (id != old[1] && attempts != 0) {
			t.Errorf("old job %d: %s after %d attempts", id, state, attempts)
		}
	}
	var retired, retentionRuns int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind IN (?, ?, ?)`, jobs.KindDigest, jobs.KindMeetingBrief,
		jobs.KindCorrection).Scan(&retired); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ? AND state = 'done'`, jobs.KindRetention).Scan(&retentionRuns); err != nil {
		t.Fatal(err)
	}
	if retired != len(old) || retentionRuns < 48 {
		t.Fatalf("%d digest/brief/correction jobs (want the %d old ones), %d retention runs", retired, len(old), retentionRuns)
	}
	// Only jobs that send nothing ran: no handler that holds a mailer is
	// registered at all.
	rows, err := st.DB.Query(`SELECT DISTINCT kind FROM jobs WHERE attempts > 0 AND state != 'failed' ORDER BY kind`)
	if err != nil {
		t.Fatal(err)
	}
	var ran []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		ran = append(ran, k)
	}
	rows.Close()
	if strings.Join(ran, " ") != strings.Join([]string{jobs.KindRefreshNightly, jobs.KindRetention, jobs.KindReview}, " ") {
		t.Fatalf("kinds run: %v", ran)
	}
	if n := brain.calls[llm.JobKind("digest")]; n != 0 {
		t.Fatalf("%d digest LLM calls", n)
	}
	if mustJobState(t, st, retention) != "done" {
		t.Fatal("the ordinary job did not run")
	}
}

func mustJobState(t *testing.T, st *store.Store, id int64) string {
	t.Helper()
	var state string
	if err := st.DB.QueryRow(`SELECT state FROM jobs WHERE id = ?`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}
