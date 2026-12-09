package llm

import (
	"fmt"
	"strings"
)

// Environment variables (PRD 7.3: model names are config, not code).
const (
	EnvAPIKey = "ANTHROPIC_API_KEY"
	// EnvDevReplay names a directory of recorded outputs. Set, and with no
	// API key, the server replays them through Fake. Development only.
	EnvDevReplay = "NOMISO_DEV_LLM_REPLAY"
)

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
// job kind. getenv is os.Getenv outside tests.
func ConfigFromEnv(getenv func(string) string) Config {
	c := Config{APIKey: Secret(strings.TrimSpace(getenv(EnvAPIKey))), Models: map[JobKind]string{}}
	for _, k := range JobKinds {
		if m := strings.TrimSpace(getenv(EnvModel(k))); m != "" {
			c.Models[k] = m
		}
	}
	return c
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
