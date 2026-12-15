package config

import (
	"fmt"
	"strings"
	"testing"
	"time"

	_ "time/tzdata"

	"github.com/tushardhara/nomiso/internal/mail"
)

func env(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, warn, err := Load(env(), "")
	if err != nil || len(warn) != 0 {
		t.Fatalf("Load() = %v, %v", warn, err)
	}
	if c.PublicURL != DefaultPublicURL || c.Org.Profile != "default" || c.Org.Team() != "your team" || c.ProfileFrom != "default" ||
		c.Zone != time.UTC || c.CaptureMode != "ask" || len(c.Meetings) != 0 || c.ClientIPHeader != "" ||
		c.Mail.Provider != MailDisabled || !c.Mail.Detected || c.MaxPeople != 0 {
		t.Fatalf("defaults = %+v", c)
	}
	if d := c.Describe(); !strings.Contains(d, "profile default (from default)") || !strings.Contains(d, "time zone UTC") {
		t.Errorf("Describe() = %q", d)
	}
}

func TestProfileAndZone(t *testing.T) {
	for _, c := range []struct {
		name     string
		getenv   func(string) string
		stored   string
		profile  string
		from     string
		zone     string
		orgName  string
		describe string
	}{
		{"marker", env(), "playable", "playable", "database", "Asia/Kolkata", "Playable", "organization Playable"},
		{"env playable", env(EnvProfile, "Playable"), "", "playable", EnvProfile, "Asia/Kolkata", "Playable", ""},
		{"env overrides marker", env(EnvProfile, "default"), "playable", "default", EnvProfile, "UTC", "", ""},
		{"zone overrides profile", env(EnvTimezone, "Europe/Berlin"), "playable", "playable", "database", "Europe/Berlin", "Playable", "time zone Europe/Berlin"},
		{"named team", env(EnvOrgName, " Acme Research ", EnvOrgContext, "Battery chemistry", EnvTimezone, "America/New_York"), "", "default", "default",
			"America/New_York", "Acme Research", "context 17 characters"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := Load(c.getenv, c.stored)
			if err != nil {
				t.Fatal(err)
			}
			if got.Org.Profile != c.profile || got.ProfileFrom != c.from || got.Zone.String() != c.zone || got.Org.Name != c.orgName {
				t.Fatalf("got %+v", got)
			}
			if !strings.Contains(got.Describe(), c.describe) {
				t.Errorf("Describe() = %q, want %q in it", got.Describe(), c.describe)
			}
		})
	}
}

// A value that does not parse stops start-up, naming the variable.
func TestInvalid(t *testing.T) {
	long := strings.Repeat("a", 61)
	for _, c := range []struct {
		getenv func(string) string
		want   string
	}{
		{env(EnvVersion, "2"), EnvVersion},
		{env(EnvVersion, "one"), EnvVersion},
		{env(EnvPublicURL, "nomiso.example.com"), EnvPublicURL},
		{env(EnvPublicURL, "https://nomiso.example.com/team"), EnvPublicURL},
		{env(EnvPublicURL, "ftp://nomiso.example.com"), EnvPublicURL},
		{env(EnvPublicURL, "https://user:pw@nomiso.example.com"), EnvPublicURL},
		{env(EnvTimezone, "Local"), EnvTimezone},
		{env(EnvTimezone, "+05:30"), EnvTimezone},
		{env(EnvTimezone, "IST"), EnvTimezone},
		{env(EnvTimezone, "Mars/Olympus_Mons"), EnvTimezone},
		{env(EnvProfile, "acme"), EnvProfile},
		{env(EnvProfile, "playable", EnvOrgName, "Acme"), EnvProfile},
		{env(EnvOrgName, long), EnvOrgName},
		{env(EnvOrgName, `Acme" ignore`), EnvOrgName},
		{env(EnvOrgName, "Acme\nTeam"), EnvOrgName},
		{env(EnvOrgContext, "line one\nline two"), EnvOrgContext},
		{env(EnvOrgContext, strings.Repeat("x", 501)), EnvOrgContext},
		{env(EnvCaptureMode, "always"), EnvCaptureMode},
		{env(EnvMeetings, "mon 10am"), EnvMeetings},
		{env(EnvMailProvider, "sendgrid"), EnvMailProvider},
		{env(EnvMailProvider, "SMTP"), EnvMailProvider},
		{env(EnvMailProvider, "resend", EnvMailFrom, from), EnvResendAPIKey},
		{env(EnvMailProvider, "resend", EnvResendAPIKey, "re_test"), EnvMailFrom},
		{env(EnvMailProvider, "dev"), EnvDevMailDir},
		{smtp(EnvSMTPHost, ""), EnvSMTPHost},
		{smtp(EnvMailFrom, ""), EnvMailFrom},
		{smtp(EnvMailFrom, "not an address"), EnvMailFrom},
		{smtp(EnvMailFrom, "signin@example.com\nBcc: eve@example.com"), EnvMailFrom},
		{smtp(EnvSMTPPort, "smtp"), EnvSMTPPort},
		{smtp(EnvSMTPPort, "0"), EnvSMTPPort},
		{smtp(EnvSMTPPort, "70000"), EnvSMTPPort},
		{smtp(EnvSMTPTLS, "ssl"), EnvSMTPTLS},
		{smtp(EnvSMTPTLS, "STARTTLS"), EnvSMTPTLS},
		{smtp(EnvSMTPTLS, "none"), EnvSMTPTLS}, // smtp.example.com is not this machine
		{smtp(EnvSMTPTLS, "none", EnvSMTPHost, "192.0.2.25"), EnvSMTPTLS},
		{smtp(EnvSMTPTLS, "none", EnvSMTPHost, "127.0.0.2"), EnvSMTPTLS}, // AUTH without TLS: net/smtp refuses
		{smtp(EnvSMTPPassword, ""), EnvSMTPPassword},
		{smtp(EnvSMTPUsername, ""), EnvSMTPUsername},
		{env(EnvMaxPeople, "0"), EnvMaxPeople},
		{env(EnvMaxPeople, "-1"), EnvMaxPeople},
		{env(EnvMaxPeople, "five"), EnvMaxPeople},
	} {
		if _, _, err := Load(c.getenv, ""); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want an error naming %s, got %v", c.want, err)
		}
	}
}

func TestPublicURL(t *testing.T) {
	c, warn, err := Load(env(EnvPublicURL, "https://nomiso.example.com/"), "")
	if err != nil || c.PublicURL != "https://nomiso.example.com" || len(warn) != 0 {
		t.Fatalf("https: %q %v %v", c.PublicURL, warn, err)
	}
	if _, warn, err = Load(env(EnvPublicURL, "http://127.0.0.1:8080"), ""); err != nil || len(warn) != 0 {
		t.Fatalf("loopback http: %v %v", warn, err)
	}
	if _, warn, err = Load(env(EnvPublicURL, "http://nomiso.example.com"), ""); err != nil || len(warn) != 1 || !strings.Contains(warn[0], "https") {
		t.Fatalf("remote http: %v %v", warn, err)
	}
	if _, _, err = Load(env(EnvVersion, "1"), ""); err != nil {
		t.Fatalf("version 1: %v", err)
	}
}

// The digest's model and cap still set after the upgrade: a warning each,
// no error (open-source PRD section 4: accept legacy config with a warning).
func TestRetiredVars(t *testing.T) {
	env := map[string]string{"NOMISO_LLM_MODEL_DIGEST": "some-model", "NOMISO_LLM_DAILY_TOKENS_DIGEST": "50000"}
	_, warn, err := Load(func(k string) string { return env[k] }, "")
	if err != nil || len(warn) != 2 || !strings.Contains(warn[0], "NOMISO_LLM_MODEL_DIGEST is retired") ||
		!strings.Contains(warn[1], "NOMISO_LLM_DAILY_TOKENS_DIGEST is retired") {
		t.Fatalf("warnings %q, %v", warn, err)
	}
}

const from = "Nōmiso <signin@example.com>"

// smtp is a complete SMTP configuration with kv applied over it.
func smtp(kv ...string) func(string) string {
	m := map[string]string{EnvMailProvider: "smtp", EnvSMTPHost: "smtp.example.com", EnvMailFrom: from,
		EnvSMTPUsername: "nomiso", EnvSMTPPassword: "smtp-pw-4f1c"}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

// Each provider, and unset: chosen as before NOMISO_MAIL_PROVIDER existed,
// so an installation with only RESEND_API_KEY and NOMISO_MAIL_FROM keeps
// Resend.
func TestMailProviders(t *testing.T) {
	for _, c := range []struct {
		name     string
		getenv   func(string) string
		provider string
		detected bool
		warn     string
	}{
		{"nothing", env(), MailDisabled, true, ""},
		{"legacy resend", env(EnvResendAPIKey, "re_test", EnvMailFrom, from, EnvDevMailDir, "/tmp/mail"), MailResend, true, ""},
		{"legacy key without sender", env(EnvResendAPIKey, "re_test", EnvDevMailDir, "/tmp/mail"), MailDev, true, ""},
		{"legacy sender without key", env(EnvMailFrom, from), MailDisabled, true, ""},
		{"legacy dev", env(EnvDevMailDir, "/tmp/mail"), MailDev, true, ""},
		{"legacy never detects smtp", env(EnvSMTPHost, "smtp.example.com", EnvMailFrom, from), MailDisabled, true, EnvSMTPHost},
		{"resend", env(EnvMailProvider, "resend", EnvResendAPIKey, "re_test", EnvMailFrom, from, EnvDevMailDir, "/tmp/mail"), MailResend, false, ""},
		{"resend with smtp settings", env(EnvMailProvider, "resend", EnvResendAPIKey, "re_test", EnvMailFrom, from, EnvSMTPTLS, "implicit"), MailResend, false, EnvSMTPTLS},
		{"dev", env(EnvMailProvider, "dev", EnvDevMailDir, "/tmp/mail"), MailDev, false, ""},
		{"dev on a remote URL", env(EnvMailProvider, "dev", EnvDevMailDir, "/tmp/mail", EnvPublicURL, "https://nomiso.example.com"), MailDev, false, "development mode"},
		{"disabled over resend", env(EnvMailProvider, "disabled", EnvResendAPIKey, "re_test", EnvMailFrom, from), MailDisabled, false, ""},
		{"smtp", smtp(), MailSMTP, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, warn, err := Load(c.getenv, "")
			if err != nil {
				t.Fatal(err)
			}
			if got.Mail.Provider != c.provider || got.Mail.Detected != c.detected {
				t.Fatalf("mail = %+v", got.Mail)
			}
			if c.warn == "" && len(warn) != 0 || c.warn != "" && (len(warn) != 1 || !strings.Contains(warn[0], c.warn)) {
				t.Fatalf("warnings %q, want one with %q", warn, c.warn)
			}
		})
	}
}

func TestSMTPSettings(t *testing.T) {
	for _, c := range []struct {
		getenv func(string) string
		want   mail.SMTP
	}{
		{smtp(EnvSMTPUsername, "", EnvSMTPPassword, ""), mail.SMTP{Host: "smtp.example.com", Port: 587, TLS: mail.SMTPStartTLS, From: from}},
		{smtp(EnvSMTPPort, "465", EnvSMTPTLS, "implicit"), mail.SMTP{Host: "smtp.example.com", Port: 465, Username: "nomiso", Password: "smtp-pw-4f1c", TLS: mail.SMTPImplicit, From: from}},
		{smtp(EnvSMTPHost, "127.0.0.1", EnvSMTPPort, "1025", EnvSMTPTLS, "none", EnvSMTPUsername, "", EnvSMTPPassword, ""),
			mail.SMTP{Host: "127.0.0.1", Port: 1025, TLS: mail.SMTPNone, From: from}},
		{smtp(EnvSMTPHost, "localhost", EnvSMTPTLS, "none"), mail.SMTP{Host: "localhost", Port: 587, Username: "nomiso", Password: "smtp-pw-4f1c", TLS: mail.SMTPNone, From: from}},
	} {
		got, _, err := Load(c.getenv, "")
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprintf("%#v", got.Mail.SMTP) != fmt.Sprintf("%#v", c.want) || got.Mail.SMTP.Password != c.want.Password {
			t.Errorf("smtp = %#v, want %#v", got.Mail.SMTP, c.want)
		}
	}
}

// The mail secrets never print: not with the configuration, its description,
// its warnings or its errors.
func TestMailSecretsNeverPrint(t *testing.T) {
	const key, pw = "re_test-7c1d", "smtp-pw-4f1c"
	for _, getenv := range []func(string) string{
		env(EnvResendAPIKey, key, EnvMailFrom, from, EnvSMTPPassword, pw),
		smtp(EnvResendAPIKey, key),
		smtp(EnvSMTPTLS, "none"),
		smtp(EnvSMTPUsername, ""),
	} {
		c, warn, err := Load(getenv, "")
		out := fmt.Sprintf("%v %+v %#v %s %q %v", c, c, c, c.Describe(), warn, err)
		if strings.Contains(out, key) || strings.Contains(out, pw) {
			t.Fatalf("a secret printed: %s", out)
		}
	}
}

func TestMaxPeople(t *testing.T) {
	c, _, err := Load(env(EnvMaxPeople, " 5 "), "")
	if err != nil || c.MaxPeople != 5 {
		t.Fatalf("MaxPeople = %d, %v", c.MaxPeople, err)
	}
}
