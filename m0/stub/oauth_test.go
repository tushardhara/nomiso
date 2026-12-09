package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testPublicURL = "https://stub.example.test"

// fakeClock is an injectable clock for expiry tests.
type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

func testEnv(name string) string {
	return map[string]string{
		"NOMISO_M0_PASS_TUSHAR": "tushar-test-passphrase",
		"NOMISO_M0_PASS_AKSHAY": "akshay-test-passphrase",
		"NOMISO_M0_PASS_AKHIL":  "akhil-test-passphrase",
	}[name]
}

func newTestAuth(t *testing.T) (*AuthServer, *http.ServeMux, *fakeClock) {
	t.Helper()
	// Start from the real time: the SDK's bearer middleware also checks
	// token expiry against time.Now, so a fixed date would break later.
	clock := &fakeClock{t: time.Now().UTC().Truncate(time.Second)}
	users, _ := LoadUsers(testEnv)
	log, err := OpenJSONL(filepath.Join(t.TempDir(), "oauth.jsonl"), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	a := NewAuthServer(testPublicURL, users, clock.Now, log)
	mux := http.NewServeMux()
	a.Register(mux)
	return a, mux, clock
}

func challengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestVerifyPKCE(t *testing.T) {
	verifier := strings.Repeat("a", 43)
	// RFC 7636 appendix B test vector.
	rfcVerifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	rfcChallenge := "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"

	tests := []struct {
		name      string
		verifier  string
		challenge string
		want      bool
	}{
		{"rfc vector", rfcVerifier, rfcChallenge, true},
		{"matching", verifier, challengeFor(verifier), true},
		{"wrong verifier", strings.Repeat("b", 43), challengeFor(verifier), false},
		{"plain method value is not accepted", verifier, verifier, false},
		{"too short", "abc", challengeFor("abc"), false},
		{"too long", strings.Repeat("a", 129), challengeFor(strings.Repeat("a", 129)), false},
		{"bad characters", strings.Repeat("a", 42) + "!", challengeFor(strings.Repeat("a", 42) + "!"), false},
		{"empty challenge", verifier, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := VerifyPKCE(tc.verifier, tc.challenge); got != tc.want {
				t.Fatalf("VerifyPKCE = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadUsersFailsClosed(t *testing.T) {
	env := func(name string) string {
		if name == "NOMISO_M0_PASS_TUSHAR" {
			return "long-enough-passphrase"
		}
		if name == "NOMISO_M0_PASS_AKSHAY" {
			return "short"
		}
		return ""
	}
	users, disabled := LoadUsers(env)
	if _, ok := users["tushar"]; !ok || len(users) != 1 {
		t.Fatalf("enabled users = %v, want only tushar", users)
	}
	if strings.Join(disabled, ",") != "akshay,akhil" {
		t.Fatalf("disabled = %v, want akshay,akhil", disabled)
	}
}

// oauthFlow runs registration, login and code exchange, and returns the token response.
type flowResult struct {
	ClientID     string
	AccessToken  string
	RefreshToken string
}

func registerClient(t *testing.T, mux http.Handler, redirect string) string {
	t.Helper()
	body := `{"client_name":"test","redirect_uris":["` + redirect + `"],"token_endpoint_auth_method":"none"}`
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/register", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body %s", rec.Code, rec.Body)
	}
	var reg struct {
		ClientID string `json:"client_id"`
		Secret   string `json:"client_secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reg); err != nil {
		t.Fatal(err)
	}
	if reg.Secret != "" {
		t.Fatalf("public client got a secret")
	}
	return reg.ClientID
}

func login(t *testing.T, mux http.Handler, clientID, redirect, challenge, user, pass string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"state": {"xyz"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"scope": {"read write"}, "resource": {testPublicURL + "/mcp"},
		"username": {user}, "passphrase": {pass},
	}
	req := httptest.NewRequest("POST", "/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func postToken(t *testing.T, mux http.Handler, form url.Values) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("POST", "/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func oauthFlow(t *testing.T, mux http.Handler, user, pass string) flowResult {
	t.Helper()
	const redirect = "https://claude.ai/api/mcp/auth_callback"
	clientID := registerClient(t, mux, redirect)
	verifier := strings.Repeat("v", 50)
	rec := login(t, mux, clientID, redirect, challengeFor(verifier), user, pass)
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize status = %d, body %s", rec.Code, rec.Body)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("state") != "xyz" || loc.Query().Get("iss") != testPublicURL {
		t.Fatalf("redirect lost state or iss: %s", loc)
	}
	status, tok := postToken(t, mux, url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"redirect_uri": {redirect}, "client_id": {clientID}, "code_verifier": {verifier},
		"resource": {testPublicURL + "/mcp"},
	})
	if status != http.StatusOK {
		t.Fatalf("token status = %d, body %v", status, tok)
	}
	return flowResult{ClientID: clientID, AccessToken: tok["access_token"].(string), RefreshToken: tok["refresh_token"].(string)}
}

func TestTokenMapsToUser(t *testing.T) {
	a, mux, _ := newTestAuth(t)
	tushar := oauthFlow(t, mux, "tushar", "tushar-test-passphrase")
	akhil := oauthFlow(t, mux, "Akhil", "akhil-test-passphrase") // name is case-insensitive

	for _, tc := range []struct{ tok, want string }{{tushar.AccessToken, "tushar"}, {akhil.AccessToken, "akhil"}} {
		info, err := a.VerifyAccess(tc.tok)
		if err != nil {
			t.Fatalf("VerifyAccess: %v", err)
		}
		if info.User != tc.want {
			t.Fatalf("token user = %q, want %q", info.User, tc.want)
		}
	}
	if _, err := a.VerifyAccess(tushar.RefreshToken); err == nil {
		t.Fatal("refresh token accepted as access token")
	}
	if _, err := a.VerifyAccess("not-a-token"); err == nil {
		t.Fatal("random string accepted as access token")
	}
}

func TestWrongPassphraseRejected(t *testing.T) {
	_, mux, _ := newTestAuth(t)
	const redirect = "https://claude.ai/api/mcp/auth_callback"
	clientID := registerClient(t, mux, redirect)
	rec := login(t, mux, clientID, redirect, challengeFor(strings.Repeat("v", 50)), "tushar", "akhil-test-passphrase")
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("Location") != "" {
		t.Fatalf("wrong passphrase: status %d, location %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestCodeExchangeRequiresPKCE(t *testing.T) {
	_, mux, _ := newTestAuth(t)
	const redirect = "https://chatgpt.example.test/callback"
	clientID := registerClient(t, mux, redirect)
	verifier := strings.Repeat("v", 50)
	rec := login(t, mux, clientID, redirect, challengeFor(verifier), "tushar", "tushar-test-passphrase")
	code := mustLocation(t, rec).Query().Get("code")

	status, body := postToken(t, mux, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"client_id": {clientID}, "code_verifier": {strings.Repeat("w", 50)},
	})
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: status %d body %v", status, body)
	}
	// The code is single use, so even the right verifier now fails.
	status, _ = postToken(t, mux, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"client_id": {clientID}, "code_verifier": {verifier},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("reused code: status %d, want 400", status)
	}
}

func TestAuthorizeRequiresS256(t *testing.T) {
	_, mux, _ := newTestAuth(t)
	const redirect = "https://claude.ai/api/mcp/auth_callback"
	clientID := registerClient(t, mux, redirect)
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"code_challenge": {"abc"}, "code_challenge_method": {"plain"}, "state": {"s"},
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/authorize?"+q.Encode(), nil))
	loc := mustLocation(t, rec)
	if loc.Query().Get("error") != "invalid_request" {
		t.Fatalf("plain PKCE: redirect %s, want error=invalid_request", loc)
	}
	// Unregistered redirect URI must not be redirected to.
	q.Set("redirect_uri", "https://evil.example.test/cb")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/authorize?"+q.Encode(), nil))
	if rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
		t.Fatalf("unregistered redirect: status %d location %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestAccessTokenExpires(t *testing.T) {
	a, mux, clock := newTestAuth(t)
	res := oauthFlow(t, mux, "akshay", "akshay-test-passphrase")
	clock.Advance(accessTTL - time.Second)
	if _, err := a.VerifyAccess(res.AccessToken); err != nil {
		t.Fatalf("token rejected before expiry: %v", err)
	}
	clock.Advance(2 * time.Second)
	if _, err := a.VerifyAccess(res.AccessToken); err == nil {
		t.Fatal("expired access token accepted")
	}
}

func TestRefreshRotates(t *testing.T) {
	a, mux, clock := newTestAuth(t)
	res := oauthFlow(t, mux, "tushar", "tushar-test-passphrase")
	clock.Advance(2 * time.Hour) // access token now expired

	status, body := postToken(t, mux, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {res.RefreshToken}, "client_id": {res.ClientID},
	})
	if status != http.StatusOK {
		t.Fatalf("refresh status %d body %v", status, body)
	}
	info, err := a.VerifyAccess(body["access_token"].(string))
	if err != nil || info.User != "tushar" {
		t.Fatalf("refreshed token: user %q err %v", info.User, err)
	}
	if body["refresh_token"] == res.RefreshToken {
		t.Fatal("refresh token not rotated")
	}
	status, _ = postToken(t, mux, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {res.RefreshToken}, "client_id": {res.ClientID},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("old refresh token reuse: status %d, want 400", status)
	}
}

func TestMetadata(t *testing.T) {
	_, mux, _ := newTestAuth(t)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var prm map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &prm); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if prm["resource"] != testPublicURL+"/mcp" {
			t.Fatalf("%s resource = %v, want %s/mcp", path, prm["resource"], testPublicURL)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/.well-known/oauth-authorization-server", nil))
	var as map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &as); err != nil {
		t.Fatal(err)
	}
	if as["issuer"] != testPublicURL || as["token_endpoint"] != testPublicURL+"/token" {
		t.Fatalf("bad AS metadata: %v", as)
	}
	if m, _ := as["code_challenge_methods_supported"].([]any); len(m) != 1 || m[0] != "S256" {
		t.Fatalf("code_challenge_methods_supported = %v", as["code_challenge_methods_supported"])
	}
}

func mustLocation(t *testing.T, rec *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	if rec.Code != http.StatusFound {
		t.Fatalf("status %d, want 302; body %s", rec.Code, rec.Body)
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u
}
