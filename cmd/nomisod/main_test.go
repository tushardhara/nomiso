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
	// No NOMISO_MAIL_PROVIDER: Resend, detected as before it existed.
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	if m, ok := chooseMailer(cfg.Mail, logf).(*mail.Resend); !ok || !cfg.Mail.Detected || m.APIKey != "re_test" ||
		m.From != "Nomiso <signin@mail.example.com>" {
		t.Fatalf("mailer = %#v, mail config %+v", m, cfg.Mail)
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

// The key decides; the replaying fake only on its explicit flag; otherwise
// nothing is sent. The log says which, and never shows the key.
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
				"no prices (NOMISO_LLM_PRICES unset), so `nomisod admin usage` shows tokens without cost"}},
		"set": {env: map[string]string{"NOMISO_LLM_DAILY_TOKENS": "400000", "NOMISO_LLM_DAILY_TOKENS_REVIEW": "40000",
			"NOMISO_LLM_PRICES": "test-model-small=0.10/0.50; test-model-large=2/10"}, logs: []string{
			"llm: daily token cap 400000, per Asia/Kolkata day; per kind: review 40000; " +
				"prices for test-model-large, test-model-small (from NOMISO_LLM_PRICES)"}},
		"too small": {env: map[string]string{"NOMISO_LLM_DAILY_TOKENS_PLACE": "5000"}, logs: []string{
			"llm: daily token cap 300000 (the default; set NOMISO_LLM_DAILY_TOKENS), per Asia/Kolkata day; per kind: place 5000; no prices",
			"llm: warning: the place token cap 5000 is below one call's default allowance (17000)"}},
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
