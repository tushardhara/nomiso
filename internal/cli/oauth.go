package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
)

// The client half of the OAuth flow nomisod serves (internal/oauth, PRD 9.2):
// discovery, registration, the token endpoint. Sources, read 10 Dec 2026:
//   - RFC 8414 section 3.3: the metadata's issuer must be identical to the
//     URL it was fetched under, or the metadata must not be used
//     (https://www.rfc-editor.org/rfc/rfc8414.html#section-3.3);
//   - RFC 8252 (OAuth for native apps): a public client, PKCE, a loopback
//     redirect on 127.0.0.1 ("the use of localhost is NOT RECOMMENDED") with
//     a port chosen at request time, a listener on the loopback interface
//     only, opened for the request and closed after the response, and a
//     high-entropy state checked on the response
//     (https://www.rfc-editor.org/rfc/rfc8252.html sections 7.3, 8.3, 8.9);
//   - RFC 9207: a server that advertises
//     authorization_response_iss_parameter_supported sends iss on every
//     authorization response; the client compares it with the metadata's
//     issuer by simple string comparison and on a mismatch "MUST reject the
//     authorization response and MUST NOT proceed with the authorization
//     grant" (https://www.rfc-editor.org/rfc/rfc9207.html section 2.4).

// Scope asked for at login: both resource scopes, and offline_access for a
// refresh token (nomisod issues one either way).
const loginScope = "read write offline_access"

// clientName is what the sign-in page names: "Nōmiso CLI (returning to an
// app on this computer)".
const clientName = "Nōmiso CLI"

// maxResponse bounds every response body the CLI reads.
const maxResponse = 64 << 10

// checkServerURL normalises a server URL: scheme and host only, https, or
// http on a loopback host for development. The same rule as nomisod's
// public URL, so tokens never cross the network in clear.
func checkServerURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("server %q is not a URL like https://nomiso.example.com", raw)
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("server %q must be scheme://host[:port] only", raw)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return "", fmt.Errorf("server %q must be https (http only on localhost)", raw)
	}
	return raw, nil
}

func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

// sameOrigin reports whether endpoint is on the server's scheme and host.
func sameOrigin(server, endpoint string) bool {
	s, err1 := url.Parse(server)
	e, err2 := url.Parse(endpoint)
	return err1 == nil && err2 == nil && e.Scheme == s.Scheme && e.Host == s.Host && e.User == nil
}

// serverMetadata is the part of the RFC 8414 document the CLI uses.
type serverMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint"`
	ChallengeMethods      []string `json:"code_challenge_methods_supported"`
	IssParameter          bool     `json:"authorization_response_iss_parameter_supported"`
}

// discover fetches and checks the authorization server metadata.
func discover(ctx context.Context, hc *http.Client, server string) (serverMetadata, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return serverMetadata{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return serverMetadata{}, fmt.Errorf("reaching %s: %w", server, err)
	}
	defer resp.Body.Close()
	body, err := readAllLimited(resp.Body, maxResponse)
	if err != nil {
		return serverMetadata{}, fmt.Errorf("reading %s metadata: %w", server, err)
	}
	if resp.StatusCode != http.StatusOK {
		return serverMetadata{}, fmt.Errorf("%s has no OAuth metadata (HTTP %d); is it a nomisod server?", server, resp.StatusCode)
	}
	var m serverMetadata
	if err := json.Unmarshal(body, &m); err != nil {
		return serverMetadata{}, fmt.Errorf("%s metadata is not valid JSON", server)
	}
	switch {
	case m.Issuer != server:
		// RFC 8414 3.3. Also catches http://localhost against a server whose
		// public URL is http://127.0.0.1: the names must agree.
		return serverMetadata{}, fmt.Errorf("%s says its issuer is %q; use exactly that URL with --server", server, clean(m.Issuer))
	case !sameOrigin(server, m.AuthorizationEndpoint) || !sameOrigin(server, m.TokenEndpoint) || !sameOrigin(server, m.RegistrationEndpoint):
		return serverMetadata{}, fmt.Errorf("%s metadata names endpoints on another host; refusing", server)
	case !slices.Contains(m.ChallengeMethods, "S256"):
		return serverMetadata{}, fmt.Errorf("%s does not support PKCE S256; refusing", server)
	}
	return m, nil
}

// register registers this login as a public DCR client (RFC 7591) whose one
// redirect URI is the loopback listener.
func register(ctx context.Context, hc *http.Client, endpoint, redirect string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"client_name":                clientName,
		"redirect_uris":              []string{redirect},
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("registering the CLI: %w", err)
	}
	defer resp.Body.Close()
	raw, err := readAllLimited(resp.Body, maxResponse)
	if err != nil {
		return "", fmt.Errorf("registering the CLI: %w", err)
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registering the CLI: %w", parseOAuthError(resp.StatusCode, raw))
	}
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ClientID == "" {
		return "", errors.New("registering the CLI: the server sent no client_id")
	}
	return out.ClientID, nil
}

// tokenResponse is RFC 6749 section 5.1.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// postToken sends a form to the token endpoint and returns the tokens, or an
// *oauthError for an RFC 6749 section 5.2 error.
func postToken(ctx context.Context, hc *http.Client, endpoint string, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := readAllLimited(resp.Body, maxResponse)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return tokenResponse{}, parseOAuthError(resp.StatusCode, raw)
	}
	var t tokenResponse
	if err := json.Unmarshal(raw, &t); err != nil {
		return tokenResponse{}, errors.New("token response is not valid JSON")
	}
	if t.AccessToken == "" || !strings.EqualFold(t.TokenType, "Bearer") || t.ExpiresIn <= 0 {
		return tokenResponse{}, errors.New("token response has no bearer access token with an expiry")
	}
	return t, nil
}

// apply puts a token response into c. A response without a refresh token
// keeps the old one (RFC 6749 section 6 allows that; nomisod always rotates).
func (t tokenResponse) apply(c Credentials, now time.Time) Credentials {
	c.AccessToken = t.AccessToken
	c.Expiry = now.Add(time.Duration(t.ExpiresIn) * time.Second)
	if t.RefreshToken != "" {
		c.RefreshToken = t.RefreshToken
	}
	if t.Scope != "" {
		c.Scope = t.Scope
	}
	return c
}

// oauthError is an error response from the token or registration endpoint.
type oauthError struct {
	Status int
	Code   string
	Desc   string
}

func (e *oauthError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	if e.Desc == "" {
		return e.Code
	}
	return e.Code + ": " + e.Desc
}

func parseOAuthError(status int, raw []byte) error {
	var body struct {
		Error string `json:"error"`
		Desc  string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &body)
	return &oauthError{Status: status, Code: clean(body.Error), Desc: clean(body.Desc)}
}

// randomString returns 256 random bits, base64url: a PKCE verifier (43
// characters, RFC 7636 section 4.1) or a state.
func randomString() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err)) // cannot continue safely
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// challenge is the S256 code challenge for verifier (RFC 7636 section 4.2).
func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// clean makes text from a server or a callback safe to print on a terminal:
// no control characters (so no escape sequences), at most 200 characters.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || !unicode.IsPrint(r) && r != ' ' {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// readAllLimited reads at most n bytes, and fails on more.
func readAllLimited(r io.Reader, n int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, n+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > n {
		return nil, fmt.Errorf("response larger than %d bytes", n)
	}
	return b, nil
}
