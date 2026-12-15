package llm

import (
	"fmt"
	"strings"
)

// Capability says whether one job kind can reach a model and, if not, why
// (the open-source PRD, section 5: "Show precisely which intelligence
// capabilities are off"). Working it out sends nothing.
type Capability struct {
	Kind     JobKind
	On       bool
	Provider string // one of Providers; "" when there is none
	Model    string // when on; "" for replay, whose recordings name it
	Off      string // when off: why, and what to set
}

// router is an LLM that can say where a job kind goes, and why not.
type router interface {
	route(JobKind) (provider, model, off string)
}

func (c Config) route(provider string, kind JobKind) (string, string, string) {
	if m := c.Models[kind]; m != "" {
		return provider, m, ""
	}
	return provider, "", "no model (set " + EnvModel(kind) + ")"
}

func (c *Claude) route(kind JobKind) (string, string, string) {
	return c.Config.route(ProviderAnthropic, kind)
}

func (*Fake) route(JobKind) (string, string, string) { return ProviderReplay, "", "" }

func (d Disabled) route(JobKind) (string, string, string) {
	if d.Reason == "" {
		return "", "", "no provider (set " + EnvProvider + ")"
	}
	return "", "", d.Reason
}

// Capabilities reports, for each job kind, whether its calls can go through:
// a provider, a model for the kind and a token cap above 0. An LLM this
// package does not know counts as on.
func (c *Capped) Capabilities() []Capability {
	out := make([]Capability, 0, len(JobKinds))
	for _, k := range JobKinds {
		cp := Capability{Kind: k}
		if r, ok := c.Next.(router); ok {
			cp.Provider, cp.Model, cp.Off = r.route(k)
		}
		if limit, ok := c.Caps.Kind[k]; cp.Off == "" && ok && limit <= 0 {
			cp.Off = fmt.Sprintf("its daily token cap is %d", limit)
		}
		if cp.Off == "" && c.Caps.Daily <= 0 {
			cp.Off = fmt.Sprintf("the daily token cap is %d", c.Caps.Daily)
		}
		cp.On = cp.Off == ""
		if !cp.On {
			cp.Model = ""
		}
		out = append(out, cp)
	}
	return out
}

// DescribeCapabilities is the start-up line: each kind, on with its provider
// and model, or off and why; or, when every kind is off for one reason, that.
func DescribeCapabilities(cs []Capability) string {
	same := len(cs) > 0
	for _, c := range cs {
		same = same && !c.On && c.Off == cs[0].Off
	}
	if same {
		return "jobs: all off: " + cs[0].Off
	}
	parts := make([]string, len(cs))
	for i, c := range cs {
		switch {
		case !c.On:
			parts[i] = fmt.Sprintf("%s off: %s", c.Kind, c.Off)
		case c.Model != "":
			parts[i] = fmt.Sprintf("%s on (%s %s)", c.Kind, c.Provider, c.Model)
		case c.Provider != "":
			parts[i] = fmt.Sprintf("%s on (%s)", c.Kind, c.Provider)
		default:
			parts[i] = string(c.Kind) + " on"
		}
	}
	return "jobs: " + strings.Join(parts, "; ")
}
