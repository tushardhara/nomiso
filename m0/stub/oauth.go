package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Token lifetimes from PRD section 9.
const (
	accessTTL  = time.Hour
	refreshTTL = 30 * 24 * time.Hour
	codeTTL    = 5 * time.Minute
)

// supportedScopes are the resource scopes (PRD section 6). The authorization
// server also lists offline_access: Claude appends it when listed, and
// ChatGPT may lose access after expiry without it (docs/M0-notes.md).
var (
	supportedScopes = []string{"read", "write"}
	asScopes        = []string{"read", "write", "offline_access"}
)

// User is a test user. Passphrases come from environment variables only.
type User struct {
	Name     string
	passHash [32]byte
}

// testUserNames are the M0 founders. Each passphrase is read from
// NOMISO_M0_PASS_<UPPERCASE NAME>.
var testUserNames = []string{"tushar", "akshay", "akhil"}

// LoadUsers reads passphrases from the environment. A user whose variable is
// unset or shorter than 12 characters is disabled (fail closed). It returns the
// enabled users and the names that were disabled.
func LoadUsers(getenv func(string) string) (map[string]User, []string) {
	users := map[string]User{}
	var disabled []string
	for _, name := range testUserNames {
		pass := getenv("NOMISO_M0_PASS_" + strings.ToUpper(name))
		if len(pass) < 12 {
			disabled = append(disabled, name)
			continue
		}
		users[name] = User{Name: name, passHash: sha256.Sum256([]byte(pass))}
	}
	return users, disabled
}

type client struct {
	ID           string
	SecretHash   string // empty for public clients
	Name         string
	RedirectURIs []string
	AuthMethod   string
	Created      time.Time
}

type authCode struct {
	ClientID    string
	User        string
	Challenge   string
	RedirectURI string
	Scope       string
	Resource    string
	Expires     time.Time
}

type token struct {
	User     string
	ClientID string
	Kind     string // access or refresh
	Scope    string
	Resource string
	Expires  time.Time
}

// AuthServer is a minimal OAuth 2.1 authorization server: RFC 8414 metadata,
// RFC 9728 protected resource metadata, RFC 7591 dynamic registration,
// authorization code with PKCE S256, refresh with rotation.
// Codes and tokens are stored only as SHA-256 hashes.
type AuthServer struct {
	issuer   string // public URL, no trailing slash
	resource string // issuer + "/mcp"
	users    map[string]User
	now      func() time.Time
	log      *JSONL // oauth.jsonl: never receives secrets

	mu      sync.Mutex
	clients map[string]*client
	codes   map[string]*authCode // by hash
	tokens  map[string]*token    // by hash
}

// NewAuthServer builds an authorization server for publicURL.
func NewAuthServer(publicURL string, users map[string]User, now func() time.Time, log *JSONL) *AuthServer {
	issuer := strings.TrimRight(publicURL, "/")
	return &AuthServer{
		issuer:   issuer,
		resource: issuer + "/mcp",
		users:    users,
		now:      now,
		log:      log,
		clients:  map[string]*client{},
		codes:    map[string]*authCode{},
		tokens:   map[string]*token{},
	}
}

// Register mounts the OAuth endpoints on mux.
func (a *AuthServer) Register(mux *http.ServeMux) {
	// RFC 9728: Claude probes the path-suffixed URL first, then the root one.
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", a.protectedResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", a.protectedResourceMetadata)
	// RFC 8414, plus the OpenID path some clients fall back to.
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", a.authServerMetadata)
	mux.HandleFunc("GET /.well-known/openid-configuration", a.authServerMetadata)
	mux.HandleFunc("POST /register", a.register)
	mux.HandleFunc("GET /authorize", a.authorizeForm)
	mux.HandleFunc("POST /authorize", a.authorizeSubmit)
	mux.HandleFunc("POST /token", a.token)
}

// ResourceMetadataURL is the URL sent in WWW-Authenticate on a 401.
func (a *AuthServer) ResourceMetadataURL() string {
	return a.issuer + "/.well-known/oauth-protected-resource/mcp"
}

func (a *AuthServer) protectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 a.resource,
		"authorization_servers":    []string{a.issuer},
		"scopes_supported":         supportedScopes,
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Nomiso M0 stub",
	})
}

func (a *AuthServer) authServerMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         a.issuer,
		"authorization_endpoint":                         a.issuer + "/authorize",
		"token_endpoint":                                 a.issuer + "/token",
		"registration_endpoint":                          a.issuer + "/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
		"scopes_supported":                               asScopes,
		"authorization_response_iss_parameter_supported": true,
	})
}

// register implements RFC 7591 dynamic client registration.
func (a *AuthServer) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURIs            []string `json:"redirect_uris"`
		ClientName              string   `json:"client_name"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		Scope                   string   `json:"scope"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		a.oauthError(w, r, http.StatusBadRequest, "invalid_client_metadata", "body is not valid JSON")
		return
	}
	if len(req.RedirectURIs) == 0 {
		a.oauthError(w, r, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris is required")
		return
	}
	for _, u := range req.RedirectURIs {
		if !allowedRedirect(u) {
			a.oauthError(w, r, http.StatusBadRequest, "invalid_redirect_uri", "redirect URIs must be https, or http on localhost")
			return
		}
	}
	method := req.TokenEndpointAuthMethod
	if method == "" {
		method = "client_secret_basic" // RFC 7591 section 2 default
	}
	if method != "none" && method != "client_secret_post" && method != "client_secret_basic" {
		a.oauthError(w, r, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}

	c := &client{
		ID:           "m0c_" + randomToken(16),
		Name:         req.ClientName,
		RedirectURIs: req.RedirectURIs,
		AuthMethod:   method,
		Created:      a.now(),
	}
	resp := map[string]any{
		"client_id":                  c.ID,
		"client_id_issued_at":        c.Created.Unix(),
		"client_name":                c.Name,
		"redirect_uris":              c.RedirectURIs,
		"token_endpoint_auth_method": method,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	}
	if method != "none" {
		secret := randomToken(32)
		c.SecretHash = hashToken(secret)
		resp["client_secret"] = secret
		resp["client_secret_expires_at"] = 0
	}
	a.mu.Lock()
	a.clients[c.ID] = c
	a.mu.Unlock()

	// Evidence for the matrix: which redirect URIs and auth method each
	// provider registers. Client IDs and redirect URIs are not secrets.
	a.log.Write(map[string]any{
		"event": "register", "client_id": c.ID, "client_name": c.Name,
		"redirect_uris": c.RedirectURIs, "auth_method": method,
		"grant_types": req.GrantTypes, "scope": req.Scope, "user_agent": r.UserAgent(),
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, resp)
}

func allowedRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	return u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")
}

// authRequest holds validated /authorize parameters.
type authRequest struct {
	ClientID, RedirectURI, State, Challenge, Scope, Resource string
}

// parseAuthRequest validates the client and redirect URI first. If those fail
// the error must be shown to the user, never sent to the redirect URI.
func (a *AuthServer) parseAuthRequest(v url.Values) (authRequest, *client, string, string) {
	ar := authRequest{
		ClientID:    v.Get("client_id"),
		RedirectURI: v.Get("redirect_uri"),
		State:       v.Get("state"),
		Challenge:   v.Get("code_challenge"),
		Scope:       v.Get("scope"),
		Resource:    v.Get("resource"),
	}
	a.mu.Lock()
	c := a.clients[ar.ClientID]
	a.mu.Unlock()
	if c == nil {
		return ar, nil, "invalid_client", "unknown client_id; remove and re-add the connector"
	}
	if !redirectMatches(c, ar.RedirectURI) {
		return ar, nil, "invalid_request", "redirect_uri does not match the registered value"
	}
	if ar.RedirectURI == "" {
		ar.RedirectURI = c.RedirectURIs[0] // allowed only with one registered URI
	}
	switch {
	case v.Get("response_type") != "code":
		return ar, c, "unsupported_response_type", "response_type must be code"
	case ar.Challenge == "":
		return ar, c, "invalid_request", "code_challenge is required (PKCE)"
	case v.Get("code_challenge_method") != "S256":
		return ar, c, "invalid_request", "code_challenge_method must be S256"
	case ar.Resource != "" && !a.resourceOK(ar.Resource):
		return ar, c, "invalid_target", "resource is not this server"
	}
	ar.Scope = normalizeScope(ar.Scope)
	return ar, c, "", ""
}

// redirectMatches is an exact string match, except that loopback redirects
// ignore the port (RFC 8252 section 7.3).
func redirectMatches(c *client, got string) bool {
	if got == "" && len(c.RedirectURIs) == 1 {
		return true
	}
	for _, want := range c.RedirectURIs {
		if got == want {
			return true
		}
		gu, err1 := url.Parse(got)
		wu, err2 := url.Parse(want)
		if err1 == nil && err2 == nil && gu.Scheme == "http" && wu.Scheme == "http" &&
			isLoopback(gu.Hostname()) && gu.Hostname() == wu.Hostname() && gu.Path == wu.Path {
			return true
		}
	}
	return false
}

func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

func (a *AuthServer) resourceOK(res string) bool {
	res = strings.TrimRight(res, "/")
	return res == a.resource || res == a.issuer
}

// normalizeScope keeps known scopes and grants "read write" when the client
// asked for neither (M0 has one permission level).
func normalizeScope(s string) string {
	var keep []string
	resource := false
	for f := range strings.FieldsSeq(s) {
		for _, ok := range asScopes {
			if f == ok {
				keep = append(keep, f)
				resource = resource || f != "offline_access"
			}
		}
	}
	if !resource {
		keep = append(keep, "read", "write")
	}
	sort.Strings(keep)
	return strings.Join(dedupe(keep), " ")
}

func dedupe(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Nōmiso M0 sign in</title>
<style>body{font-family:system-ui,sans-serif;max-width:24rem;margin:3rem auto;padding:0 1rem}
label{display:block;margin-top:1rem}input{width:100%;padding:.5rem;font-size:1rem;box-sizing:border-box}
button{margin-top:1.5rem;padding:.6rem 1.2rem;font-size:1rem}.err{color:#b00020}.muted{color:#666;font-size:.9rem}</style>
</head><body>
<h1>Nōmiso M0</h1>
<p class="muted">Test stub with dummy data. <b>{{.ClientName}}</b> wants to read and write as you.</p>
{{if .Error}}<p class="err">{{.Error}}</p>{{end}}
<form method="post" action="/authorize">
<label>Name <input name="username" autocomplete="username" required></label>
<label>Passphrase <input name="passphrase" type="password" autocomplete="current-password" required></label>
{{range $k, $v := .Hidden}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}
<button type="submit">Sign in and allow</button>
</form></body></html>`))

func (a *AuthServer) authorizeForm(w http.ResponseWriter, r *http.Request) {
	a.renderOrRedirect(w, r, r.URL.Query(), "")
}

func (a *AuthServer) renderOrRedirect(w http.ResponseWriter, r *http.Request, v url.Values, loginErr string) {
	ar, c, code, desc := a.parseAuthRequest(v)
	a.log.Write(map[string]any{
		"event": "authorize", "method": r.Method, "client_id": ar.ClientID,
		"redirect_uri": ar.RedirectURI, "scope": v.Get("scope"), "resource": ar.Resource,
		"has_state": ar.State != "", "has_challenge": ar.Challenge != "",
		"challenge_method": v.Get("code_challenge_method"), "error": code, "user_agent": r.UserAgent(),
	})
	if c == nil {
		http.Error(w, "Sign-in cannot continue: "+desc, http.StatusBadRequest)
		return
	}
	if code != "" {
		redirectWithError(w, r, ar, code, desc, a.issuer)
		return
	}
	hidden := map[string]string{
		"response_type": "code", "client_id": ar.ClientID, "redirect_uri": ar.RedirectURI,
		"state": ar.State, "code_challenge": ar.Challenge, "code_challenge_method": "S256",
		"scope": ar.Scope, "resource": ar.Resource,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self' https: http://localhost:* http://127.0.0.1:*; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	name := c.Name
	if name == "" {
		name = "An app"
	}
	status := http.StatusOK
	if loginErr != "" {
		status = http.StatusUnauthorized
	}
	w.WriteHeader(status)
	_ = loginPage.Execute(w, map[string]any{"ClientName": name, "Error": loginErr, "Hidden": hidden})
}

func (a *AuthServer) authorizeSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	v := r.PostForm
	ar, c, code, _ := a.parseAuthRequest(v)
	if c == nil || code != "" {
		a.renderOrRedirect(w, r, v, "")
		return
	}
	user, ok := a.checkPassphrase(v.Get("username"), v.Get("passphrase"))
	// Log the name only if it is a known user: a passphrase typed into the
	// name field must not reach the log.
	logged := "(unknown name)"
	if _, known := a.users[strings.ToLower(strings.TrimSpace(v.Get("username")))]; known {
		logged = strings.ToLower(strings.TrimSpace(v.Get("username")))
	}
	a.log.Write(map[string]any{"event": "login", "client_id": ar.ClientID, "username": logged, "ok": ok})
	if !ok {
		a.renderOrRedirect(w, r, v, "Name or passphrase is wrong.")
		return
	}
	plain := randomToken(32)
	a.mu.Lock()
	a.codes[hashToken(plain)] = &authCode{
		ClientID: ar.ClientID, User: user, Challenge: ar.Challenge,
		RedirectURI: ar.RedirectURI, Scope: ar.Scope, Resource: ar.Resource,
		Expires: a.now().Add(codeTTL),
	}
	a.mu.Unlock()

	u, _ := url.Parse(ar.RedirectURI) // validated at registration
	q := u.Query()
	q.Set("code", plain)
	if ar.State != "" {
		q.Set("state", ar.State)
	}
	q.Set("iss", a.issuer)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (a *AuthServer) checkPassphrase(name, pass string) (string, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	got := sha256.Sum256([]byte(pass))
	u, ok := a.users[name]
	if !ok {
		// Compare anyway so timing does not reveal which names exist.
		var zero [32]byte
		subtle.ConstantTimeCompare(got[:], zero[:])
		return "", false
	}
	return u.Name, subtle.ConstantTimeCompare(got[:], u.passHash[:]) == 1
}

func redirectWithError(w http.ResponseWriter, r *http.Request, ar authRequest, code, desc, issuer string) {
	u, err := url.Parse(ar.RedirectURI)
	if err != nil || ar.RedirectURI == "" {
		http.Error(w, desc, http.StatusBadRequest)
		return
	}
	q := u.Query()
	q.Set("error", code)
	q.Set("error_description", desc)
	if ar.State != "" {
		q.Set("state", ar.State)
	}
	q.Set("iss", issuer)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// token implements the token endpoint for authorization_code and refresh_token.
func (a *AuthServer) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		a.oauthError(w, r, http.StatusBadRequest, "invalid_request", "body must be application/x-www-form-urlencoded")
		return
	}
	v := r.PostForm
	c, err := a.authenticateClient(r, v)
	if err != nil {
		a.log.Write(map[string]any{"event": "token", "grant_type": v.Get("grant_type"), "error": "invalid_client", "user_agent": r.UserAgent()})
		w.Header().Set("WWW-Authenticate", `Basic realm="nomiso-m0"`)
		a.oauthError(w, r, http.StatusUnauthorized, "invalid_client", err.Error())
		return
	}
	switch gt := v.Get("grant_type"); gt {
	case "authorization_code":
		a.exchangeCode(w, r, c, v)
	case "refresh_token":
		a.refresh(w, r, c, v)
	default:
		a.oauthError(w, r, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func (a *AuthServer) authenticateClient(r *http.Request, v url.Values) (*client, error) {
	id, secret, basic := r.BasicAuth()
	if basic {
		var err error
		if id, err = url.QueryUnescape(id); err != nil {
			return nil, errors.New("bad basic auth")
		}
		if secret, err = url.QueryUnescape(secret); err != nil {
			return nil, errors.New("bad basic auth")
		}
	} else {
		id, secret = v.Get("client_id"), v.Get("client_secret")
	}
	a.mu.Lock()
	c := a.clients[id]
	a.mu.Unlock()
	if c == nil {
		return nil, errors.New("unknown client")
	}
	if c.SecretHash == "" {
		return c, nil // public client, PKCE protects the code
	}
	if secret == "" || subtle.ConstantTimeCompare([]byte(hashToken(secret)), []byte(c.SecretHash)) != 1 {
		return nil, errors.New("client authentication failed")
	}
	return c, nil
}

func (a *AuthServer) exchangeCode(w http.ResponseWriter, r *http.Request, c *client, v url.Values) {
	h := hashToken(v.Get("code"))
	a.mu.Lock()
	ac := a.codes[h]
	delete(a.codes, h) // single use, even on failure
	a.mu.Unlock()

	fail := func(desc string) {
		a.log.Write(map[string]any{"event": "token", "grant_type": "authorization_code", "client_id": c.ID, "error": "invalid_grant", "reason": desc, "resource": v.Get("resource")})
		a.oauthError(w, r, http.StatusBadRequest, "invalid_grant", desc)
	}
	switch {
	case ac == nil:
		fail("code is unknown or already used")
		return
	case a.now().After(ac.Expires):
		fail("code expired")
		return
	case ac.ClientID != c.ID:
		fail("code was issued to another client")
		return
	case v.Get("redirect_uri") != "" && v.Get("redirect_uri") != ac.RedirectURI:
		fail("redirect_uri does not match")
		return
	case !VerifyPKCE(v.Get("code_verifier"), ac.Challenge):
		fail("PKCE verification failed")
		return
	}
	resource := ac.Resource
	if res := v.Get("resource"); res != "" {
		if !a.resourceOK(res) {
			a.oauthError(w, r, http.StatusBadRequest, "invalid_target", "resource is not this server")
			return
		}
		resource = res
	}
	a.issue(w, r, c, ac.User, ac.Scope, resource, "authorization_code")
}

func (a *AuthServer) refresh(w http.ResponseWriter, r *http.Request, c *client, v url.Values) {
	h := hashToken(v.Get("refresh_token"))
	a.mu.Lock()
	t := a.tokens[h]
	valid := t != nil && t.Kind == "refresh" && t.ClientID == c.ID && a.now().Before(t.Expires)
	if valid {
		delete(a.tokens, h) // rotation: the old refresh token dies now
	}
	a.mu.Unlock()
	if !valid {
		a.log.Write(map[string]any{"event": "token", "grant_type": "refresh_token", "client_id": c.ID, "error": "invalid_grant"})
		a.oauthError(w, r, http.StatusBadRequest, "invalid_grant", "refresh token is unknown, expired or already used")
		return
	}
	a.issue(w, r, c, t.User, t.Scope, t.Resource, "refresh_token")
}

func (a *AuthServer) issue(w http.ResponseWriter, r *http.Request, c *client, user, scope, resource, grant string) {
	access, refresh := randomToken(32), randomToken(32)
	now := a.now()
	a.mu.Lock()
	a.tokens[hashToken(access)] = &token{User: user, ClientID: c.ID, Kind: "access", Scope: scope, Resource: resource, Expires: now.Add(accessTTL)}
	a.tokens[hashToken(refresh)] = &token{User: user, ClientID: c.ID, Kind: "refresh", Scope: scope, Resource: resource, Expires: now.Add(refreshTTL)}
	a.mu.Unlock()
	a.log.Write(map[string]any{"event": "token", "grant_type": grant, "client_id": c.ID, "user": user, "scope": scope, "resource": resource, "ok": true})
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(accessTTL.Seconds()),
		"refresh_token": refresh,
		"scope":         scope,
	})
}

// ErrInvalidToken is returned for unknown, expired or wrong-kind tokens.
var ErrInvalidToken = errors.New("invalid or expired access token")

// TokenInfo is what an access token resolves to.
type TokenInfo struct {
	User       string
	Scopes     []string
	Expires    time.Time
	ClientID   string
	ClientName string // as registered; tells Claude and ChatGPT apart in logs
}

// VerifyAccess maps a bearer access token to its user.
func (a *AuthServer) VerifyAccess(plain string) (TokenInfo, error) {
	if plain == "" {
		return TokenInfo{}, ErrInvalidToken
	}
	a.mu.Lock()
	t := a.tokens[hashToken(plain)]
	a.mu.Unlock()
	if t == nil || t.Kind != "access" || !a.now().Before(t.Expires) {
		return TokenInfo{}, ErrInvalidToken
	}
	if t.Resource != "" && !a.resourceOK(t.Resource) {
		return TokenInfo{}, ErrInvalidToken
	}
	info := TokenInfo{User: t.User, Scopes: strings.Fields(t.Scope), Expires: t.Expires, ClientID: t.ClientID}
	a.mu.Lock()
	if c := a.clients[t.ClientID]; c != nil {
		info.ClientName = c.Name
	}
	a.mu.Unlock()
	return info, nil
}

// VerifyPKCE checks an S256 code verifier against its challenge (RFC 7636).
func VerifyPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || challenge == "" {
		return false
	}
	for _, ch := range verifier {
		if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || strings.ContainsRune("-._~", ch)) {
			return false
		}
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) == 1
}

func (a *AuthServer) oauthError(w http.ResponseWriter, r *http.Request, status int, code, desc string) {
	a.log.Write(map[string]any{"event": "error", "path": r.URL.Path, "status": status, "error": code, "description": desc, "user_agent": r.UserAgent()})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "m0stub: encode response: %v\n", err)
	}
}

func randomToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err)) // cannot continue safely
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}
