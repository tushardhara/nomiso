package llm

import (
	"fmt"
	"strings"
	"testing"
)

func TestSetupFromEnv(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want string // provider, auto, base URL, key set
	}{
		// Unset: exactly as before providers.
		"legacy key":     {map[string]string{"ANTHROPIC_API_KEY": testKey, "NOMISO_DEV_LLM_REPLAY": "/r"}, "anthropic auto  key"},
		"legacy replay":  {map[string]string{"NOMISO_DEV_LLM_REPLAY": "/r", "OPENAI_API_KEY": testKey}, "replay auto  "},
		"legacy nothing": {map[string]string{"OPENAI_API_KEY": testKey, "NOMISO_LLM_MODEL_PLACE": "m"}, "disabled auto  "},
		"openai": {map[string]string{"NOMISO_LLM_PROVIDER": " OpenAI ", "OPENAI_API_KEY": testKey, "ANTHROPIC_API_KEY": "other",
			"NOMISO_LLM_MODEL_PLACE": "m"}, "openai named  key"},
		"openai endpoint": {map[string]string{"NOMISO_LLM_PROVIDER": "openai", "NOMISO_LLM_BASE_URL": "https://llm.example.com/v1/",
			"NOMISO_LLM_MODEL_PLACE": "m", "NOMISO_HOSTED": "0"}, "openai named https://llm.example.com/v1 "},
		"disabled": {map[string]string{"NOMISO_LLM_PROVIDER": "disabled", "ANTHROPIC_API_KEY": testKey}, "disabled named  "},
		"gemini": {map[string]string{"NOMISO_LLM_PROVIDER": "gemini", "GEMINI_API_KEY": testKey, "OPENAI_API_KEY": "other",
			"NOMISO_LLM_MODEL_REVIEW": "m"}, "gemini named  key"},
		"ollama": {map[string]string{"NOMISO_LLM_PROVIDER": "ollama", "NOMISO_LLM_MODEL_PLACE": "m"}, "ollama named  "},
		"ollama elsewhere": {map[string]string{"NOMISO_LLM_PROVIDER": "ollama", "NOMISO_OLLAMA_URL": "http://[::1]:11434",
			"NOMISO_LLM_MODEL_PLACE": "m"}, "ollama named http://[::1]:11434 "},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := SetupFromEnv(func(k string) string { return c.env[k] })
			if err != nil {
				t.Fatal(err)
			}
			auto, key := "named", ""
			if s.Auto {
				auto = "auto"
			}
			if s.Config.APIKey != "" {
				key = "key"
			}
			if got := strings.Join([]string{s.Provider, auto, s.BaseURL, key}, " "); got != c.want {
				t.Fatalf("setup = %q, want %q", got, c.want)
			}
			if d := s.Describe(); strings.Contains(d, testKey) || strings.Contains(fmt.Sprintf("%+v %#v", s, s), testKey) {
				t.Fatal("key shown")
			}
		})
	}
}

// The endpoint rule (checkBaseURL): https anywhere, http to this machine
// only, nothing hidden in the URL.
func TestCheckBaseURL(t *testing.T) {
	for v, ok := range map[string]bool{
		"https://llm.example.com/v1": true, "https://llm.example.com:8443": true,
		"http://localhost:11434/v1": true, "http://127.0.0.1:8000/v1": true, "http://[::1]:8000/v1": true,
		"http://llm.example.com/v1": false, "http://10.0.0.5/v1": false, "http://169.254.169.254/latest": false,
		"http://localhost.example.com/v1": false, "ftp://llm.example.com": false, "llm.example.com/v1": false,
		"https://user:pass@llm.example.com/v1": false, "https://llm.example.com/v1?key=x": false,
		"https://llm.example.com/v1?": false, "https://llm.example.com/v1#x": false, "https:///v1": false,
	} {
		if _, err := checkBaseURL(v); (err == nil) != ok {
			t.Errorf("checkBaseURL(%q) = %v, want ok %v", v, err, ok)
		}
	}
}

type otherLLM struct{ LLM }

func TestCapabilities(t *testing.T) {
	models := Config{Models: map[JobKind]string{Place: "test-model-small", Refresh: "test-model-large"}}
	caps := Caps{Daily: DefaultDailyTokens}
	for name, c := range map[string]struct {
		next LLM
		caps Caps
		want string
	}{
		"openai": {&OpenAI{Config: models}, caps, "jobs: extract off: no model (set NOMISO_LLM_MODEL_EXTRACT); " +
			"place on (openai test-model-small); refresh on (openai test-model-large); " +
			"review off: no model (set NOMISO_LLM_MODEL_REVIEW); digest off: no model (set NOMISO_LLM_MODEL_DIGEST)"},
		"claude, cap 0": {&Claude{Config: models}, Caps{Daily: 0}, "jobs: extract off: no model (set NOMISO_LLM_MODEL_EXTRACT); " +
			"place off: the daily token cap is 0; refresh off: the daily token cap is 0; " +
			"review off: no model (set NOMISO_LLM_MODEL_REVIEW); digest off: no model (set NOMISO_LLM_MODEL_DIGEST)"},
		"kind cap 0":  {&Claude{Config: models}, Caps{Daily: 1000, Kind: map[JobKind]int64{Place: 0}}, "place off: its daily token cap is 0; refresh on"},
		"ollama":      {&Ollama{Config: models}, caps, "place on (ollama test-model-small)"},
		"gemini":      {&Gemini{Config: models}, caps, "refresh on (gemini test-model-large)"},
		"no provider": {Disabled{}, caps, "jobs: all off: no provider (set NOMISO_LLM_PROVIDER)"},
		"disabled":    {Disabled{Reason: "NOMISO_LLM_PROVIDER=disabled"}, caps, "jobs: all off: NOMISO_LLM_PROVIDER=disabled"},
		"replay":      {&Fake{}, caps, "jobs: extract on (replay); place on (replay); refresh on (replay)"},
		"other":       {otherLLM{}, caps, "jobs: extract on; place on"},
	} {
		t.Run(name, func(t *testing.T) {
			got := DescribeCapabilities((&Capped{Next: c.next, Caps: c.caps}).Capabilities())
			if !strings.Contains(got, c.want) {
				t.Fatalf("got  %s\nwant %s", got, c.want)
			}
		})
	}
	cs := (&Capped{Next: &OpenAI{Config: models}, Caps: caps}).Capabilities()
	if p := cs[1]; p.Kind != Place || !p.On || p.Provider != ProviderOpenAI || p.Model != "test-model-small" || p.Off != "" {
		t.Fatalf("place = %+v", p)
	}
	if r := cs[3]; r.Kind != Review || r.On || r.Model != "" || !strings.Contains(r.Off, "NOMISO_LLM_MODEL_REVIEW") {
		t.Fatalf("review = %+v", r)
	}
}
