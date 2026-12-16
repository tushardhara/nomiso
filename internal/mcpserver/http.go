// Package mcpserver is nomisod's MCP endpoint, /mcp (PRD sections 5 and 8),
// ported from the M0 stub (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/m0/stub/mcp.go), which Claude and ChatGPT both
// used live.
//
// Transport: Streamable HTTP in the SDK's stateless mode with JSON
// responses. No Mcp-Session-Id is issued or needed, every POST is answered
// with application/json, and GET returns 405, so nothing depends on server
// state between requests or on a proxy carrying SSE.
//
// Tools: sync_research, search_brain, delete_entry, get_thread,
// correct_entry, prepare_meeting and get_team_context. The person is always
// the bearer token's; no argument can name another author.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/version"
)

// Config is what NewHandler needs.
type Config struct {
	Store *store.Store
	// Auth verifies bearer tokens (audience, expiry, revocation, disabled
	// people) and limits each person to 60 requests a minute.
	Auth *oauth.Server
	// PublicURL is the URL people reach the server at (scheme://host[:port]),
	// as given to oauth.New.
	PublicURL string
	// Mode is the capture mode ($NOMISO_CAPTURE_MODE): ModeAsk ("" too) or
	// ModeAsked.
	Mode string
	// Org is the organization the texts name. The zero Org is an unnamed
	// team on the default profile ("your team").
	Org org.Org
	// Zone is where a since date like 2026-12-09 starts, and the zone of
	// the meeting times. Nil means UTC.
	Zone *time.Location
	// Meetings are the team's weekly meetings ($NOMISO_MEETINGS), for
	// prepare_meeting's next meeting. None is fine.
	Meetings jobs.Meetings
	// Embedder, set only with hybrid retrieval (NOMISO_RETRIEVAL=hybrid),
	// embeds search_brain's query text so search ranks by meaning as well
	// as words (store.SearchHybrid). Nil: FTS5 only, nothing sent.
	Embedder embed.Embedder
	Now      func() time.Time
	Logf     func(format string, args ...any)
}

// maxBody bounds one request: ten entries at their maximum length fit with
// room to spare.
const maxRequestBytes = 1 << 20

// grantKey is where the bridge puts the oauth.Grant in auth.TokenInfo.Extra.
const grantKey = "nomiso.grant"

// NewHandler builds the /mcp handler. In order, a request passes:
//
//  1. guard: Host and Origin checks (DNS rebinding);
//  2. oauth.Server.RequireBearer: a valid token for this server's MCP URL,
//     else 401 with resource_metadata; then the per-person rate limit;
//  3. the SDK's auth.RequireBearerToken with a verifier that only copies
//     the grant from step 2 into auth.TokenInfo, which is the one way the
//     SDK hands it to a tool (CallToolRequest.Extra.TokenInfo);
//  4. the SDK's Streamable HTTP handler, stateless, JSON responses.
func NewHandler(cfg Config) (http.Handler, error) {
	if cfg.Store == nil || cfg.Auth == nil {
		return nil, errors.New("mcpserver: Store and Auth are required")
	}
	mode, err := ModeFor(cfg.Mode, cfg.Org)
	if err != nil {
		return nil, err
	}
	pub, err := url.Parse(strings.TrimRight(cfg.PublicURL, "/"))
	if err != nil || pub.Host == "" || (pub.Scheme != "https" && pub.Scheme != "http") {
		return nil, fmt.Errorf("mcpserver: public URL %q must be scheme://host[:port]", cfg.PublicURL)
	}
	t := &tools{store: cfg.Store, mode: mode, org: cfg.Org, meetings: cfg.Meetings, zone: cfg.Zone, now: cfg.Now, logf: cfg.Logf,
		embedder: cfg.Embedder, resourceMetadataURL: cfg.Auth.ResourceMetadataURL()}
	if t.zone == nil {
		t.zone = time.UTC
	}
	if t.now == nil {
		t.now = time.Now
	}
	if t.logf == nil {
		t.logf = log.Printf
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: "nomiso", Title: "Nōmiso", Version: version.Version},
		&mcp.ServerOptions{Instructions: mode.Instructions, Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
	if err := t.register(srv); err != nil {
		return nil, err
	}
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The SDK's own DNS-rebinding check refuses any request that reaches
		// a loopback address with a non-loopback Host, which is exactly what
		// a reverse proxy on the same machine sends (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/archive/M0-notes.md
		// section 1). guard does the job instead, by name.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        maxRequestBytes,
	})
	bridged := auth.RequireBearerToken(bridge, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: cfg.Auth.ResourceMetadataURL(),
		// The token's expiry was checked against the store's clock in step 2;
		// the SDK would compare it with the wall clock again.
		AllowMissingExpiration: true,
	})(h)
	return guard(pub, t.logf, cfg.Auth.RequireBearer(bridged)), nil
}

// bridge is the SDK verifier. RequireBearer has already verified the token;
// this only carries its grant to the tools.
func bridge(_ context.Context, _ string, r *http.Request) (*auth.TokenInfo, error) {
	g, ok := oauth.GrantFromContext(r.Context())
	if !ok {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{Scopes: g.Scopes, UserID: strconv.FormatInt(g.Person.ID, 10),
		Extra: map[string]any{grantKey: g}}, nil
}

// guard protects against DNS rebinding, in place of the SDK's check.
//
//   - Host must be the public URL's host or a loopback name. A page that
//     rebinds its own name to this server's address still sends its own
//     name as Host. A same-machine proxy that forwards the public Host
//     passes, as does one that rewrites it to the loopback upstream.
//   - Origin, when present, must be the public URL's origin, or, when the
//     public URL is itself on loopback (development), any loopback origin.
//     The MCP spec requires this: "Servers MUST validate the Origin header
//     on all incoming connections to prevent DNS rebinding attacks. If the
//     Origin header is present and invalid, servers MUST respond with HTTP
//     403 Forbidden"
//     (modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http,
//     checked 10 Dec 2026). Claude and ChatGPT call from their servers;
//     https://claude.ai and https://chatgpt.com are allowed too in case
//     those calls carry their web origin (not observed in M0, which did not
//     record Origin).
//
// Either way the bearer token is the real protection: a browser page has no
// way to attach it.
func guard(pub *url.URL, logf func(string, ...any), next http.Handler) http.Handler {
	pubHost := strings.ToLower(pub.Hostname())
	devPublic := isLoopback(pubHost)
	origins := map[string]bool{
		strings.ToLower(pub.Scheme + "://" + pub.Host): true,
		"https://claude.ai":                            true,
		"https://chatgpt.com":                          true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(hostname(r.Host))
		if host != pubHost && !isLoopback(host) {
			logf("mcp: refused Host %q: not %s or loopback (a reverse proxy must forward the public Host)", r.Host, pubHost)
			http.Error(w, "Forbidden: unknown Host", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			o := strings.ToLower(origin)
			ok := origins[o]
			if !ok && devPublic {
				if u, err := url.Parse(o); err == nil && isLoopback(u.Hostname()) {
					ok = true
				}
			}
			if !ok {
				// The origin only, quoted: it is what a client sent, and
				// it shows which client to allow if a real one is refused.
				logf("mcp: refused Origin %q: not an allowed origin", origin)
				http.Error(w, "Forbidden: Origin not allowed", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func hostname(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}

func isLoopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
