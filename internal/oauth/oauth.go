// Package oauth is nomisod's OAuth 2.1 authorization server (PRD 9.2),
// ported from the M0 stub (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/m0/stub/oauth.go), which Claude and ChatGPT
// both completed live.
//
// It serves RFC 9728 protected-resource metadata and RFC 8414
// authorization-server metadata; takes clients by Client ID Metadata
// Document (CIMD) first and dynamic client registration (DCR) as a
// fallback; restricts redirect URIs to an allowlist; runs the
// authorization code flow with PKCE S256, with the email sign-in of PRD 9.1
// in the middle; and issues access and refresh tokens bound to the MCP URL
// (RFC 8707). Every authorization response carries iss (RFC 9207).
//
// Codes and tokens are 256-bit random values stored only as SHA-256 hashes.
// No code, token, PKCE verifier or state goes to a log.
package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/ui"
)

// Lifetimes (PRD 9.2). The code TTL is the M0 stub's.
const (
	AccessTTL  = time.Hour
	RefreshTTL = 30 * 24 * time.Hour
	CodeTTL    = 5 * time.Minute
	// RefreshGrace is how long after a rotation the same client may present
	// the old refresh token again (a parallel refresh, or a retry after a
	// lost response) and get invalid_grant without its family being revoked.
	RefreshGrace = time.Minute
)

// Scopes. offline_access is listed in the authorization server metadata:
// Claude appends it when listed, and ChatGPT may lose access without it
// (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/archive/M0-notes.md sections 2 and 3).
var (
	resourceScopes = []string{"read", "write"}
	serverScopes   = []string{"offline_access", "read", "write"}
)

// Paths are the routes a Server answers. server.New mounts each of them.
var Paths = []string{
	"/.well-known/oauth-protected-resource",
	"/.well-known/oauth-protected-resource/mcp",
	"/.well-known/oauth-authorization-server",
	"/.well-known/openid-configuration",
	"/authorize",
	"/token",
	"/register",
}

// SignIn shows the email sign-in for a validated authorization request.
// *signin.Handler implements it.
type SignIn interface {
	Begin(w http.ResponseWriter, req signin.Request)
}

// Config is what New needs.
type Config struct {
	Store *store.Store
	// PublicURL is the issuer: the URL people reach the server at, with no
	// path and no trailing slash. https, or http on a loopback host for
	// development.
	PublicURL string
	SignIn    SignIn
	// Fetcher fetches CIMD documents. Nil means NewFetcher(FetcherOptions{}),
	// which dials public addresses only.
	Fetcher ClientFetcher
	// ClientIP keys the per-IP limits. Nil means RemoteIP.
	ClientIP func(*http.Request) string
	Now      func() time.Time
	Logf     func(format string, args ...any)
}

// Server is the authorization server. It is an http.Handler for Paths.
type Server struct {
	store    *store.Store
	issuer   string
	resource string
	signIn   SignIn
	fetcher  ClientFetcher
	clientIP func(*http.Request) string
	now      func() time.Time
	logf     func(format string, args ...any)

	mux     *http.ServeMux
	clients clientCache
	failed  failedClients

	perPerson   *limiter
	authorizeIP *limiter
	tokenIP     *limiter
	registerIP  *limiter
	registerAll *limiter
	signinIP    *limiter
}

// New builds a Server.
func New(cfg Config) (*Server, error) {
	issuer, err := checkPublicURL(cfg.PublicURL)
	if err != nil {
		return nil, err
	}
	if cfg.Store == nil || cfg.SignIn == nil {
		return nil, errors.New("oauth: Store and SignIn are required")
	}
	s := &Server{
		store:       cfg.Store,
		issuer:      issuer,
		resource:    issuer + "/mcp",
		signIn:      cfg.SignIn,
		fetcher:     cfg.Fetcher,
		clientIP:    cfg.ClientIP,
		now:         cfg.Now,
		logf:        cfg.Logf,
		perPerson:   newLimiter(PersonPerMinute, time.Minute),
		authorizeIP: newLimiter(authorizePerMinute, time.Minute),
		tokenIP:     newLimiter(tokenPerMinute, time.Minute),
		registerIP:  newLimiter(registerPerMinute, time.Minute),
		registerAll: newLimiter(registerPerHour, time.Hour),
		signinIP:    newLimiter(SigninPerHour, time.Hour),
	}
	if s.fetcher == nil {
		s.fetcher = NewFetcher(FetcherOptions{})
	}
	if s.clientIP == nil {
		s.clientIP = RemoteIP
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.logf == nil {
		s.logf = log.Printf
	}
	mux := http.NewServeMux()
	// RFC 9728: Claude probes the path-suffixed URL first, then the root one.
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.protectedResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.protectedResourceMetadata)
	// RFC 8414, plus the OpenID path Claude falls back to (M0 served both).
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.authServerMetadata)
	mux.HandleFunc("GET /.well-known/openid-configuration", s.authServerMetadata)
	mux.HandleFunc("GET /authorize", s.authorize)
	mux.HandleFunc("POST /token", s.token)
	mux.HandleFunc("POST /register", s.register)
	s.mux = mux
	return s, nil
}

func checkPublicURL(raw string) (string, error) {
	raw = strings.TrimRight(raw, "/")
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("oauth: public URL: %w", err)
	}
	switch {
	case u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "":
		return "", fmt.Errorf("oauth: public URL %q must be scheme://host[:port] only", raw)
	case u.Scheme == "https":
	case u.Scheme == "http" && (isLoopbackHost(u.Hostname()) || u.Hostname() == "::1"):
		// Development only. The MCP spec requires HTTPS for every
		// authorization server endpoint.
	default:
		return "", fmt.Errorf("oauth: public URL %q must be https (http only on localhost)", raw)
	}
	return raw, nil
}

// ServeHTTP serves the OAuth endpoints.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Issuer is the issuer identifier: the public URL.
func (s *Server) Issuer() string { return s.issuer }

// Resource is the MCP URL: the only audience tokens are issued for.
func (s *Server) Resource() string { return s.resource }

// ResourceMetadataURL goes in WWW-Authenticate on a 401 from /mcp.
func (s *Server) ResourceMetadataURL() string {
	return s.issuer + "/.well-known/oauth-protected-resource/mcp"
}

func (s *Server) protectedResourceMetadata(w http.ResponseWriter, _ *http.Request) {
	writeMetadata(w, map[string]any{
		"resource":                 s.resource,
		"authorization_servers":    []string{s.issuer},
		"scopes_supported":         resourceScopes,
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Nōmiso",
	})
}

// authServerMetadata advertises CIMD with "none" as the auth method, which
// is what makes Claude choose CIMD over DCR; S256, without which ChatGPT
// refuses the server; and iss in authorization responses, which gives
// ChatGPT its stable client_id and redirect (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 2).
func (s *Server) authServerMetadata(w http.ResponseWriter, _ *http.Request) {
	writeMetadata(w, map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.issuer + "/authorize",
		"token_endpoint":                                 s.issuer + "/token",
		"registration_endpoint":                          s.issuer + "/register",
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               serverScopes,
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          true,
	})
}

// writeMetadata serves public discovery JSON, readable cross-origin.
func writeMetadata(w http.ResponseWriter, v any) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// oauthError writes an RFC 6749 section 5.2 error.
func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func retryAfter(d time.Duration) string { return strconv.Itoa(int(d.Seconds()) + 1) }

// tooMany answers a rate-limited /token or /register request: 429 with
// Retry-After, which is what tells a client to wait. RFC 6749 section 5.2
// has no rate-limit code for the token endpoint (temporarily_unavailable is
// an authorization-endpoint code, slow_down a device-flow one), so the body
// carries the generic invalid_request and says why. RFC 7591 section 3.2.2
// has none for registration either.
func tooMany(w http.ResponseWriter, retry time.Duration) {
	w.Header().Set("Retry-After", retryAfter(retry))
	oauthError(w, http.StatusTooManyRequests, "invalid_request", "too many requests; try again in "+retryAfter(retry)+" seconds")
}

func setPageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; "+ui.CSP+"; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}

var errorPage = template.Must(template.New("error").Funcs(template.FuncMap{"styleURL": ui.StyleURL}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Nōmiso sign-in</title>
<link rel="stylesheet" href="{{styleURL}}"><link rel="icon" href="/assets/mark.svg" type="image/svg+xml">
</head><body class="solo"><main class="solo"><h1><img src="/assets/mark.svg" alt="" width="52" height="48">Nōmiso</h1><h2>Sign-in cannot continue</h2><p>{{.}}</p>
<p>Go back to the app and connect again. If it keeps happening, tell whoever runs this Nōmiso server.</p>
</main></body></html>`))

// renderError shows an error page. Used when the client or redirect URI
// cannot be trusted, so redirecting would be unsafe (RFC 6749 4.1.2.1).
func renderError(w http.ResponseWriter, status int, msg string) {
	setPageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = errorPage.Execute(w, msg)
}

// randomToken returns 256 random bits, URL-safe.
func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err)) // cannot continue safely
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashToken is the stored form of a code or token.
func hashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}
