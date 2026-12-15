// Package config reads nomisod's settings from the environment in one place,
// typed and validated at start-up (open-source PRD sections 2 and 3: "Use
// strongly typed config, a single source of truth and versioned schema").
// A value that does not parse stops start-up with a message naming the
// variable; nothing is guessed. No value read here is a secret, and Describe
// prints none of the environment verbatim except the public URL.
//
// The language model's settings stay in internal/llm (ConfigFromEnv,
// CapsFromEnv, ParsePrices), which nomisod reads next to this.
package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/mcpserver"
	"github.com/tushardhara/nomiso/internal/org"
)

// Version is the configuration schema this binary understands. A variable
// that is added keeps the version; one whose meaning changes, or that is
// removed, raises it. NOMISO_CONFIG_VERSION, when set, must not be newer.
const Version = 1

// The environment variables read here.
const (
	EnvVersion        = "NOMISO_CONFIG_VERSION"
	EnvPublicURL      = "NOMISO_PUBLIC_URL"
	EnvProfile        = "NOMISO_PROFILE"
	EnvOrgName        = "NOMISO_ORG_NAME"
	EnvOrgContext     = "NOMISO_ORG_CONTEXT"
	EnvTimezone       = "NOMISO_TIMEZONE"
	EnvClientIPHeader = "NOMISO_CLIENT_IP_HEADER"
	// Read by internal/mcpserver and internal/jobs, validated here.
	EnvCaptureMode = mcpserver.EnvCaptureMode
	EnvMeetings    = jobs.EnvMeetings
)

// DefaultPublicURL is the public URL when none is set: a local install.
const DefaultPublicURL = "http://localhost:8080"

// Config is nomisod's validated configuration.
type Config struct {
	PublicURL string // scheme://host[:port], no trailing slash
	Org       org.Org
	// ProfileFrom says where the profile came from: EnvProfile, "database"
	// (the upgrade marker of migration 0012) or "default".
	ProfileFrom string
	// Zone is the team's time zone: schedules, token-cap days and the times
	// people read. EnvTimezone, else the profile's default.
	Zone        *time.Location
	CaptureMode string        // mcpserver.ModeAsk or mcpserver.ModeAsked
	Meetings    jobs.Meetings // none is fine
	// ClientIPHeader is the header a trusted local reverse proxy writes the
	// client address to; "" uses the TCP peer.
	ClientIPHeader string
}

// Load reads the configuration. storedProfile is the database's profile
// marker (store.SettingProfile), "" if none. It returns warnings to log; an
// error means nomisod must not start.
func Load(getenv func(string) string, storedProfile string) (Config, []string, error) {
	var c Config
	var warn []string
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }

	if v := get(EnvVersion); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return c, nil, fmt.Errorf("config: %s=%q: want a whole number from 1", EnvVersion, v)
		}
		if n > Version {
			return c, nil, fmt.Errorf("config: %s=%d is newer than this nomisod understands (%d); upgrade nomisod or see docs/configuration.md", EnvVersion, n, Version)
		}
	}

	pub, w, err := publicURL(get(EnvPublicURL))
	if err != nil {
		return c, nil, err
	}
	c.PublicURL = pub
	warn = append(warn, w...)

	profile, from := get(EnvProfile), EnvProfile
	switch {
	case profile != "":
	case storedProfile != "":
		profile, from = storedProfile, "database"
	default:
		from = "default"
	}
	o, err := org.New(profile, getenv(EnvOrgName), getenv(EnvOrgContext))
	if err != nil {
		return c, nil, fmt.Errorf("config: %w (%s, %s, %s)", err, EnvProfile, EnvOrgName, EnvOrgContext)
	}
	c.Org, c.ProfileFrom = o, from

	zone := get(EnvTimezone)
	if zone == "" {
		zone = o.DefaultZone()
	}
	// IANA names only: "Local" would follow the host, and a fixed offset
	// like "+05:30" is not a zone.
	if zone == "Local" || !strings.ContainsAny(zone, "/") && zone != "UTC" {
		return c, nil, fmt.Errorf("config: %s=%q: want an IANA time zone such as UTC, Europe/Berlin or Asia/Kolkata", EnvTimezone, zone)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return c, nil, fmt.Errorf("config: %s=%q: %w", EnvTimezone, zone, err)
	}
	c.Zone = loc

	mode, err := mcpserver.ModeFor(getenv(EnvCaptureMode), o)
	if err != nil {
		return c, nil, fmt.Errorf("config: %w", err)
	}
	c.CaptureMode = mode.Name

	if c.Meetings, err = jobs.ParseMeetings(getenv(EnvMeetings)); err != nil {
		return c, nil, fmt.Errorf("config: %w", err)
	}

	c.ClientIPHeader = get(EnvClientIPHeader)
	for _, v := range RetiredVars {
		if get(v) != "" {
			warn = append(warn, fmt.Sprintf("%s is retired and has no effect: nomiso no longer writes or emails digests "+
				"or meeting briefs (prepare_meeting builds a brief on request, with no model); remove it", v))
		}
	}
	return c, warn, nil
}

// RetiredVars configured the LLM digest and meeting brief, which nomisod no
// longer runs (open-source PRD section 4). Still set, they only warn.
var RetiredVars = []string{"NOMISO_LLM_MODEL_DIGEST", "NOMISO_LLM_DAILY_TOKENS_DIGEST"}

// publicURL validates the URL people reach the server at. A remote http URL
// is allowed, with a warning: OAuth clients and browsers need https.
func publicURL(v string) (string, []string, error) {
	if v == "" {
		v = DefaultPublicURL
	}
	v = strings.TrimRight(v, "/")
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", nil, fmt.Errorf("config: %s=%q: want scheme://host[:port], such as https://nomiso.example.com", EnvPublicURL, v)
	}
	var warn []string
	if u.Scheme == "http" && !loopback(u.Hostname()) {
		warn = append(warn, fmt.Sprintf("%s is http on a remote host: browsers, Claude and ChatGPT need https; put nomisod behind a TLS reverse proxy (docs/deploy.md)", EnvPublicURL))
	}
	return v, warn, nil
}

func loopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Describe is the start-up line about the configuration.
func (c Config) Describe() string {
	name := c.Org.Name
	if name == "" {
		name = "(none: texts say \"your team\")"
	}
	ctx := "none"
	if c.Org.Context != "" {
		ctx = fmt.Sprintf("%d characters", len([]rune(c.Org.Context)))
	}
	return fmt.Sprintf("config v%d: profile %s (from %s), organization %s, context %s, time zone %s, capture mode %s, public URL %s",
		Version, c.Org.Profile, c.ProfileFrom, name, ctx, c.Zone, c.CaptureMode, c.PublicURL)
}
