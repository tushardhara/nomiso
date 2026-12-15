package embed

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// The environment variables read here. NOMISO_HOSTED is shared with the
// generative providers' settings: on a hosted instance no setting may point
// server traffic at an address of the admin's choosing.
const (
	EnvProvider  = "NOMISO_EMBED_PROVIDER"
	EnvModel     = "NOMISO_EMBED_MODEL"
	EnvURL       = "NOMISO_EMBED_URL"
	EnvRetrieval = "NOMISO_RETRIEVAL"
	EnvHosted    = "NOMISO_HOSTED"
	EnvOpenAIKey = "OPENAI_API_KEY"
)

// Providers.
const (
	Disabled     = "disabled"
	ProviderOll  = "ollama"
	ProviderOpen = "openai"
)

// Retrieval modes (EnvRetrieval).
const (
	RetrievalFTS    = "fts"
	RetrievalHybrid = "hybrid"
)

// Default base URLs.
const (
	DefaultOllamaURL = "http://127.0.0.1:11434"
	DefaultOpenAIURL = "https://api.openai.com/v1"
)

// Config is the validated embedding configuration.
type Config struct {
	Provider string // Disabled, ProviderOll or ProviderOpen
	Model    string
	URL      string // base URL, no trailing slash
	// Retrieval is RetrievalFTS (the default) or RetrievalHybrid, which
	// needs a provider.
	Retrieval string
	key       string
}

// Load reads and validates the embedding settings. An error means nomisod
// must not start: a typo never sends data somewhere unintended or silently
// turns hybrid retrieval off.
func Load(getenv func(string) string) (Config, error) {
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }
	c := Config{Provider: strings.ToLower(get(EnvProvider)), Model: get(EnvModel), Retrieval: strings.ToLower(get(EnvRetrieval))}
	if c.Provider == "" {
		c.Provider = Disabled
	}
	if c.Retrieval == "" {
		c.Retrieval = RetrievalFTS
	}
	if c.Retrieval != RetrievalFTS && c.Retrieval != RetrievalHybrid {
		return Config{}, fmt.Errorf("embed: %s=%q: want %s or %s", EnvRetrieval, c.Retrieval, RetrievalFTS, RetrievalHybrid)
	}
	hosted := get(EnvHosted)
	if hosted != "" && hosted != "0" && hosted != "1" {
		return Config{}, fmt.Errorf("embed: %s=%q: want 1, 0 or empty", EnvHosted, hosted)
	}
	custom := get(EnvURL)
	switch c.Provider {
	case Disabled:
		if c.Retrieval == RetrievalHybrid {
			return Config{}, fmt.Errorf("embed: %s=%s needs %s set to %s or %s", EnvRetrieval, RetrievalHybrid, EnvProvider, ProviderOll, ProviderOpen)
		}
		return c, nil
	case ProviderOll:
		c.URL = DefaultOllamaURL
	case ProviderOpen:
		c.URL = DefaultOpenAIURL
		c.key = get(EnvOpenAIKey)
		if c.key == "" {
			return Config{}, fmt.Errorf("embed: %s=%s needs %s (secrets.env)", EnvProvider, ProviderOpen, EnvOpenAIKey)
		}
	default:
		return Config{}, fmt.Errorf("embed: %s=%q: want %s, %s or %s", EnvProvider, c.Provider, Disabled, ProviderOll, ProviderOpen)
	}
	if c.Model == "" {
		return Config{}, fmt.Errorf("embed: %s=%s needs %s, such as nomic-embed-text (ollama) or text-embedding-3-small (openai)",
			EnvProvider, c.Provider, EnvModel)
	}
	if len(c.Model) > 200 || strings.ContainsAny(c.Model, " \t\r\n") {
		return Config{}, fmt.Errorf("embed: %s: want a model name of at most 200 characters with no spaces", EnvModel)
	}
	if custom != "" {
		if hosted == "1" {
			return Config{}, fmt.Errorf("embed: %s is not allowed when %s=1: a hosted instance uses the provider's default endpoint", EnvURL, EnvHosted)
		}
		u, err := baseURL(custom)
		if err != nil {
			return Config{}, err
		}
		c.URL = u
	}
	return c, nil
}

// baseURL accepts https anywhere and http to a loopback host only, with no
// user, query or fragment.
func baseURL(v string) (string, error) {
	v = strings.TrimRight(v, "/")
	u, err := url.Parse(v)
	bad := fmt.Errorf("embed: %s=%q: want https://host[:port][/path], or http:// to localhost or a loopback address", EnvURL, v)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", bad
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !loopback(u.Hostname()) {
			return "", bad
		}
	default:
		return "", bad
	}
	return v, nil
}

func loopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Enabled reports whether a provider is configured.
func (c Config) Enabled() bool { return c.Provider != Disabled && c.Provider != "" }

// Hybrid reports whether entries are embedded and search_brain and job
// place use the vectors. A provider with retrieval fts sends nothing.
func (c Config) Hybrid() bool { return c.Enabled() && c.Retrieval == RetrievalHybrid }

// New returns the configured provider's embedder, nil when disabled.
// nomisod uses it only when Hybrid; the benchmark uses it either way.
func (c Config) New(userAgent string) Embedder {
	switch c.Provider {
	case ProviderOll:
		return NewOllama(c.URL, c.Model, userAgent)
	case ProviderOpen:
		return NewOpenAI(c.URL, c.Model, c.key, userAgent)
	}
	return nil
}

// Describe is the start-up line: provider, model, endpoint host and mode,
// never the key.
func (c Config) Describe() string {
	if !c.Enabled() {
		return fmt.Sprintf("embeddings disabled (%s unset): retrieval is FTS5 only and nothing is sent to an embedding provider", EnvProvider)
	}
	host := c.URL
	if u, err := url.Parse(c.URL); err == nil {
		host = u.Host
	}
	if !c.Hybrid() {
		return fmt.Sprintf("embeddings: %s model %s configured, but %s=%s: nothing is embedded or sent; retrieval is FTS5 only",
			c.Provider, c.Model, EnvRetrieval, RetrievalFTS)
	}
	return fmt.Sprintf("embeddings: %s model %s at %s, retrieval hybrid: every shared entry's title and body (in the background) "+
		"and each search_brain query text are sent there; on any embedding error search falls back to FTS5", c.Provider, c.Model, host)
}
