package llm

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Environment variables (PRD 7.3: model names are config, not code; the
// open-source PRD, section 5: provider and model per job). docs/models.md
// says what each provider is sent.
const (
	// EnvProvider names the provider every LLM job uses: one of Providers.
	// Unset, it is chosen as before there were providers (SetupFromEnv).
	EnvProvider = "NOMISO_LLM_PROVIDER"
	// EnvAPIKey is the Claude API key (provider anthropic).
	EnvAPIKey = "ANTHROPIC_API_KEY"
	// EnvOpenAIKey is the OpenAI API key (provider openai).
	EnvOpenAIKey = "OPENAI_API_KEY"
	// EnvBaseURL replaces the OpenAI API's address with another endpoint that
	// serves the Responses API (provider openai only). See checkBaseURL.
	EnvBaseURL = "NOMISO_LLM_BASE_URL"
	// EnvGeminiKey is the Gemini API key (provider gemini).
	EnvGeminiKey = "GEMINI_API_KEY"
	// EnvOllamaURL is the Ollama server's address (provider ollama); unset,
	// DefaultOllamaURL. See checkBaseURL.
	EnvOllamaURL = "NOMISO_OLLAMA_URL"
	// EnvHosted, true, marks a hosted installation, where the people who
	// configure a workspace are not the people who run the machine: no
	// custom model endpoint may be set there.
	EnvHosted = "NOMISO_HOSTED"
	// EnvDevReplay names a directory of recorded outputs. Set, and with no
	// API key, the server replays them through Fake. Development only.
	EnvDevReplay = "NOMISO_DEV_LLM_REPLAY"
)

// The providers EnvProvider names.
const (
	ProviderAnthropic = "anthropic"
	ProviderOpenAI    = "openai"
	ProviderOllama    = "ollama"
	ProviderGemini    = "gemini"
	ProviderReplay    = "replay"   // Fake, from EnvDevReplay; development only
	ProviderDisabled  = "disabled" // nothing is sent
)

// Providers lists the values EnvProvider takes.
var Providers = []string{ProviderAnthropic, ProviderOpenAI, ProviderOllama, ProviderGemini, ProviderReplay, ProviderDisabled}

// EnvModel is the variable that names the model for a job kind, such as
// NOMISO_LLM_MODEL_PLACE.
func EnvModel(k JobKind) string { return "NOMISO_LLM_MODEL_" + strings.ToUpper(string(k)) }

// Secret holds an API key. It prints as "[redacted]" with every fmt verb
// that uses String or GoString, so a logged struct cannot leak it.
type Secret string

func (Secret) String() string   { return "[redacted]" }
func (Secret) GoString() string { return `"[redacted]"` }

// Config is the LLM configuration read from the environment. There are no
// default models: a kind without one fails when it is called.
type Config struct {
	APIKey Secret
	Models map[JobKind]string
}

// ConfigFromEnv reads ANTHROPIC_API_KEY and NOMISO_LLM_MODEL_<KIND> for each
// job kind: the Claude API's configuration, whatever EnvProvider says.
// getenv is os.Getenv outside tests.
func ConfigFromEnv(getenv func(string) string) Config {
	return Config{APIKey: Secret(strings.TrimSpace(getenv(EnvAPIKey))), Models: modelsFromEnv(getenv)}
}

func modelsFromEnv(getenv func(string) string) map[JobKind]string {
	models := map[JobKind]string{}
	for _, k := range JobKinds {
		if m := strings.TrimSpace(getenv(EnvModel(k))); m != "" {
			models[k] = m
		}
	}
	return models
}

// Setup is the provider LLM jobs use and how to reach it.
type Setup struct {
	Provider string // one of Providers
	// Auto is true when EnvProvider is unset and Provider was chosen as
	// before there were providers: ANTHROPIC_API_KEY set, anthropic; else
	// NOMISO_DEV_LLM_REPLAY set, replay; else disabled.
	Auto      bool
	Config    Config // the provider's key, if it takes one, and each kind's model
	BaseURL   string // EnvBaseURL or EnvOllamaURL, checked; "" is the provider's own address
	ReplayDir string // provider replay
}

// SetupFromEnv reads and checks the provider settings. A value it cannot use
// is an error naming the variable, and nomisod does not start: a typo must
// not quietly send research text somewhere, or turn the jobs off.
func SetupFromEnv(getenv func(string) string) (Setup, error) {
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }
	hosted := false
	if v := get(EnvHosted); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Setup{}, fmt.Errorf("llm: %s=%q: want 1 or 0", EnvHosted, v)
		}
		hosted = b
	}
	s := Setup{Provider: strings.ToLower(get(EnvProvider)), Config: Config{Models: modelsFromEnv(getenv)}}
	switch {
	case s.Provider != "":
	case get(EnvAPIKey) != "":
		s.Provider, s.Auto = ProviderAnthropic, true
	case get(EnvDevReplay) != "":
		s.Provider, s.Auto = ProviderReplay, true
	default:
		s.Provider, s.Auto = ProviderDisabled, true
	}

	for _, e := range [][2]string{{EnvBaseURL, ProviderOpenAI}, {EnvOllamaURL, ProviderOllama}} {
		env, provider := e[0], e[1]
		base := get(env)
		if base == "" {
			continue
		}
		if hosted {
			return Setup{}, fmt.Errorf("llm: %s is set, but a hosted installation (%s) takes no custom model endpoint", env, EnvHosted)
		}
		if s.Provider != provider {
			return Setup{}, fmt.Errorf("llm: %s is for %s=%s only (the provider is %s)", env, EnvProvider, provider, s.Provider)
		}
		u, err := checkBaseURL(base)
		if err != nil {
			return Setup{}, fmt.Errorf("llm: %s=%q: %w", env, base, err)
		}
		s.BaseURL = u
	}

	switch s.Provider {
	case ProviderAnthropic:
		s.Config.APIKey = Secret(get(EnvAPIKey))
		if s.Config.APIKey == "" {
			return Setup{}, fmt.Errorf("llm: %s=%s needs %s", EnvProvider, s.Provider, EnvAPIKey)
		}
	case ProviderOpenAI:
		// A custom endpoint may take no key (a local server).
		s.Config.APIKey = Secret(get(EnvOpenAIKey))
		if s.Config.APIKey == "" && s.BaseURL == "" {
			return Setup{}, fmt.Errorf("llm: %s=%s needs %s", EnvProvider, s.Provider, EnvOpenAIKey)
		}
	case ProviderGemini:
		if s.Config.APIKey = Secret(get(EnvGeminiKey)); s.Config.APIKey == "" {
			return Setup{}, fmt.Errorf("llm: %s=%s needs %s", EnvProvider, s.Provider, EnvGeminiKey)
		}
	case ProviderOllama:
		// A local server takes no key.
	case ProviderReplay:
		if s.ReplayDir = get(EnvDevReplay); s.ReplayDir == "" {
			return Setup{}, fmt.Errorf("llm: %s=%s needs %s, a directory of recorded outputs", EnvProvider, s.Provider, EnvDevReplay)
		}
		return s, nil
	case ProviderDisabled:
		return s, nil
	default:
		return Setup{}, fmt.Errorf("llm: %s=%q: want one of %s", EnvProvider, s.Provider, strings.Join(Providers, ", "))
	}
	// Before providers, a key with no model was allowed (each kind is off
	// until its model is set); a provider named on purpose needs one.
	if !s.Auto && len(s.Config.Models) == 0 {
		return Setup{}, fmt.Errorf("llm: %s=%s names no model: set NOMISO_LLM_MODEL_<KIND> for the jobs that should use it (docs/models.md)",
			EnvProvider, s.Provider)
	}
	return s, nil
}

// checkBaseURL accepts an https URL, or http to this machine only, with no
// user, query or fragment, and returns it without a trailing slash.
//
// Why so narrow (server-side request forgery): whoever sets the endpoint
// decides where nomisod sends research text and the API key, and can aim it
// at an address only the server reaches. On a self-hosted install that is
// the admin, who already controls the machine, so any https endpoint is
// theirs to choose; plain http would show the key and the text to the
// network, so it is allowed only to loopback, which never leaves the host.
// A host name other than localhost is not trusted to stay loopback (DNS can
// change), so http needs a literal loopback address or localhost. A hosted
// install refuses any custom endpoint (EnvHosted). Redirects are never
// followed (noRedirects).
func checkBaseURL(v string) (string, error) {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("want https://host[:port][/path], such as https://llm.example.com/v1")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !loopback(u.Hostname()) {
			return "", fmt.Errorf("http is allowed only to this machine (localhost, 127.0.0.1, ::1); use https")
		}
	default:
		return "", fmt.Errorf("want https, or http to this machine")
	}
	return strings.TrimRight(v, "/"), nil
}

// loopback is internal/config's rule, copied: llm cannot import config.
func loopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// New returns the LLM for s, recording usage in usage.
func (s Setup) New(usage UsageRecorder, userAgent string) (LLM, error) {
	switch s.Provider {
	case ProviderAnthropic:
		return NewClaude(s.Config, usage, userAgent)
	case ProviderOpenAI:
		return NewOpenAI(s.Config, s.BaseURL, usage, userAgent)
	case ProviderGemini:
		return NewGemini(s.Config, usage, userAgent)
	case ProviderOllama:
		return NewOllama(s.Config, s.BaseURL, usage, userAgent)
	case ProviderReplay:
		return &Fake{Dir: s.ReplayDir, Usage: usage}, nil
	}
	return Disabled{Reason: s.disabledReason()}, nil
}

func (s Setup) disabledReason() string {
	if s.Auto {
		return fmt.Sprintf("no provider: set %s (docs/models.md)", EnvProvider)
	}
	return EnvProvider + "=" + ProviderDisabled
}

// Describe says what s means, for the start-up log. It never includes a key.
func (s Setup) Describe() string {
	switch s.Provider {
	case ProviderAnthropic:
		return "Claude API configured; " + s.Config.Describe()
	case ProviderOpenAI:
		base := s.BaseURL
		if base == "" {
			base = DefaultOpenAIBaseURL
		}
		return "OpenAI API configured (" + base + "); " + s.Config.Describe()
	case ProviderGemini:
		return "Gemini API configured; " + s.Config.Describe()
	case ProviderOllama:
		base := s.BaseURL
		if base == "" {
			base = DefaultOllamaURL
		}
		return "Ollama configured (" + base + "); " + s.Config.Describe()
	case ProviderReplay:
		return "development mode, replaying recorded outputs from " + s.ReplayDir + "; nothing is sent to a model"
	}
	if s.Auto {
		return fmt.Sprintf("%s not set and no %s; nothing is sent to a model and LLM jobs will fail (docs/models.md)", EnvAPIKey, EnvProvider)
	}
	return fmt.Sprintf("%s=%s; nothing is sent to a model and LLM jobs are off", EnvProvider, ProviderDisabled)
}

// Model returns the model for kind, or an error wrapping ErrNoModel that
// names the variable to set.
func (c Config) Model(kind JobKind) (string, error) {
	if !kind.Valid() {
		return "", fmt.Errorf("llm: unknown job kind %q", kind)
	}
	if m := c.Models[kind]; m != "" {
		return m, nil
	}
	return "", fmt.Errorf("%w: %s (set %s)", ErrNoModel, kind, EnvModel(kind))
}

// Missing lists the job kinds with no model, in JobKinds order.
func (c Config) Missing() []JobKind {
	var out []JobKind
	for _, k := range JobKinds {
		if c.Models[k] == "" {
			out = append(out, k)
		}
	}
	return out
}

// Describe says which model each kind uses and which kinds have none, for
// the start-up log. It never includes the key.
func (c Config) Describe() string {
	var set, missing, vars []string
	for _, k := range JobKinds {
		if m := c.Models[k]; m != "" {
			set = append(set, string(k)+"="+m)
		} else {
			missing = append(missing, string(k))
			vars = append(vars, EnvModel(k))
		}
	}
	var parts []string
	if len(set) > 0 {
		parts = append(parts, "models "+strings.Join(set, ", "))
	}
	if len(missing) > 0 {
		parts = append(parts, fmt.Sprintf("no model for %s, whose jobs will fail (set %s)",
			strings.Join(missing, ", "), strings.Join(vars, ", ")))
	}
	return strings.Join(parts, "; ")
}
