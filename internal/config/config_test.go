package config

import (
	"strings"
	"testing"
	"time"

	_ "time/tzdata"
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
		c.Zone != time.UTC || c.CaptureMode != "ask" || len(c.Meetings) != 0 || c.ClientIPHeader != "" {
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
