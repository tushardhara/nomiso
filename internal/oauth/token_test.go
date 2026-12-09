package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Ported from the M0 stub, plus the RFC 7636 appendix B vector.
func TestVerifyPKCE(t *testing.T) {
	v := strings.Repeat("a", 43)
	tests := []struct {
		name, verifier, challenge string
		want                      bool
	}{
		{"rfc vector", "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", true},
		{"matching", v, challengeFor(v), true},
		{"wrong verifier", strings.Repeat("b", 43), challengeFor(v), false},
		{"plain method value is not accepted", v, v, false},
		{"too short", "abc", challengeFor("abc"), false},
		{"too long", strings.Repeat("a", 129), challengeFor(strings.Repeat("a", 129)), false},
		{"bad characters", strings.Repeat("a", 42) + "!", challengeFor(strings.Repeat("a", 42) + "!"), false},
		{"empty challenge", v, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := VerifyPKCE(tc.verifier, tc.challenge); got != tc.want {
				t.Fatalf("VerifyPKCE = %v, want %v", got, tc.want)
			}
		})
	}
}

// codeExchange is a valid code exchange for the callback cb; over
// overrides fields.
func codeExchange(cb *url.URL, over url.Values) url.Values {
	v := url.Values{
		"grant_type": {"authorization_code"}, "code": {cb.Query().Get("code")}, "redirect_uri": {chatgptCB},
		"client_id": {chatgptClientID}, "code_verifier": {verifier}, "resource": {testMCPURL},
	}
	for k, x := range over {
		v[k] = x
	}
	return v
}

func TestCodeExchangeErrors(t *testing.T) {
	cases := []struct {
		name    string
		over    url.Values
		advance time.Duration
		status  int
		err     string
		burnt   bool // the code is spent: the right request fails afterwards
	}{
		{"wrong verifier", url.Values{"code_verifier": {strings.Repeat("w", 50)}}, 0, 400, "invalid_grant", true},
		{"no verifier", url.Values{"code_verifier": nil}, 0, 400, "invalid_grant", true},
		{"expired code", nil, CodeTTL + time.Second, 400, "invalid_grant", true},
		{"other client", url.Values{"client_id": {claudeCodeID}}, 0, 400, "invalid_grant", true},
		{"other redirect_uri", url.Values{"redirect_uri": {claudeCB}}, 0, 400, "invalid_grant", true},
		{"unknown code", url.Values{"code": {"nope"}}, 0, 400, "invalid_grant", false},
		{"other resource", url.Values{"resource": {"https://elsewhere.example/mcp"}}, 0, 400, "invalid_target", false},
		{"no client_id", url.Values{"client_id": nil}, 0, 401, "invalid_client", false},
		{"no code", url.Values{"code": nil}, 0, 400, "invalid_request", false},
		{"repeated code", url.Values{"code": {"a", "b"}}, 0, 400, "invalid_request", false},
		{"no grant_type", url.Values{"grant_type": nil}, 0, 400, "invalid_request", false},
		{"password grant", url.Values{"grant_type": {"password"}}, 0, 400, "unsupported_grant_type", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			cb := e.connect(chatgptClientID, chatgptCB, verifier)
			e.advance(tc.advance)
			status, body := e.postToken(codeExchange(cb, tc.over))
			if status != tc.status || body["error"] != tc.err {
				t.Fatalf("status %d body %v, want %d %s", status, body, tc.status, tc.err)
			}
			if tc.advance > 0 {
				return
			}
			status, body = e.postToken(codeExchange(cb, nil))
			if burnt := status != http.StatusOK; burnt != tc.burnt {
				t.Fatalf("then the right request: %d %v; want burnt=%v", status, body, tc.burnt)
			}
			if tc.burnt && body["error"] != "invalid_grant" {
				t.Fatalf("reused code: %v", body)
			}
		})
	}
}

// A code used twice: the second exchange gets invalid_grant and the tokens
// from the first are revoked (RFC 6749 4.1.2).
func TestCodeReuseRevokesTokens(t *testing.T) {
	e := newEnv(t)
	cb := e.connect(chatgptClientID, chatgptCB, verifier)
	first := e.exchange(chatgptClientID, chatgptCB, verifier, cb)
	other := e.exchange(claudeCodeID, "http://127.0.0.1:4000/callback", verifier, e.connect(claudeCodeID, "http://127.0.0.1:4000/callback", verifier))

	for range 2 {
		if status, body := e.postToken(codeExchange(cb, nil)); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
			t.Fatalf("reused code: %d %v", status, body)
		}
	}
	if _, err := e.srv.Verify(context.Background(), first.access); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("access token from a reused code still works: %v", err)
	}
	if status, body := e.refresh(chatgptClientID, first.refresh); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("refresh token from a reused code: %d %v", status, body)
	}
	if _, err := e.srv.Verify(context.Background(), other.access); err != nil {
		t.Fatalf("another connection was revoked: %v", err)
	}
	if n := e.auditCount("oauth.code.reuse"); n != 1 {
		t.Fatalf("code reuse audited %d times, want 1", n)
	}
}

func TestPublicClientMayUseBasicAuth(t *testing.T) {
	e := newEnv(t)
	cb := e.connect(chatgptClientID, chatgptCB, verifier)
	form := codeExchange(cb, url.Values{"client_id": nil})
	r := httptest.NewRequest("POST", testPublicURL+"/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth(url.QueryEscape(chatgptClientID), "")
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("basic auth public client: %d %s", w.Code, w.Body)
	}
}

func TestAccessTokenExpires(t *testing.T) {
	e := newEnv(t)
	tok := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
	e.advance(AccessTTL - time.Second)
	if _, err := e.srv.Verify(context.Background(), tok.access); err != nil {
		t.Fatalf("rejected before expiry: %v", err)
	}
	e.advance(2 * time.Second)
	if _, err := e.srv.Verify(context.Background(), tok.access); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired access token: %v", err)
	}
}

// Rotation, and reuse of a rotated token after the grace: invalid_grant and
// the whole family revoked, other connections untouched.
func TestRefreshReuseRevokesFamily(t *testing.T) {
	e := newEnv(t)
	first := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
	other := e.exchange(claudeCodeID, "http://127.0.0.1:4000/callback", verifier, e.connect(claudeCodeID, "http://127.0.0.1:4000/callback", verifier))

	status, body := e.refresh(chatgptClientID, first.refresh)
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %v", status, body)
	}
	second := tokens{access: body["access_token"].(string), refresh: body["refresh_token"].(string)}

	e.advance(RefreshGrace + time.Second)
	status, body = e.refresh(chatgptClientID, first.refresh)
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("reused refresh token: %d %v", status, body)
	}
	if status, body = e.refresh(chatgptClientID, second.refresh); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("newest refresh token after reuse: %d %v", status, body)
	}
	for _, tok := range []string{first.access, second.access} {
		if _, err := e.srv.Verify(context.Background(), tok); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("access token survived reuse: %v", err)
		}
	}
	if _, err := e.srv.Verify(context.Background(), other.access); err != nil {
		t.Fatalf("another connection was revoked: %v", err)
	}
	if e.auditCount("oauth.refresh.reuse") != 1 {
		t.Fatal("reuse not audited")
	}
}

// The same client retrying a refresh it already made (a lost response, or
// two refreshes at once) gets invalid_grant, and the pair from the first
// refresh keeps working.
func TestRefreshRetryWithinGraceKeepsFamily(t *testing.T) {
	e := newEnv(t)
	first := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
	status, body := e.refresh(chatgptClientID, first.refresh)
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %v", status, body)
	}
	second := tokens{access: body["access_token"].(string), refresh: body["refresh_token"].(string)}

	e.advance(RefreshGrace - time.Second)
	if status, body := e.refresh(chatgptClientID, first.refresh); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("retry within the grace: %d %v", status, body)
	}
	if _, err := e.srv.Verify(context.Background(), second.access); err != nil {
		t.Fatalf("a retry revoked the new access token: %v", err)
	}
	if status, body := e.refresh(chatgptClientID, second.refresh); status != http.StatusOK {
		t.Fatalf("the new refresh token after a retry: %d %v", status, body)
	}
	if n := e.auditCount("oauth.refresh.reuse"); n != 0 {
		t.Fatalf("a retry audited as reuse %d times", n)
	}
}

// A rotated token presented by another client is a reuse even within the
// grace: the family goes.
func TestRefreshReuseByOtherClientRevokesFamily(t *testing.T) {
	e := newEnv(t)
	first := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
	status, body := e.refresh(chatgptClientID, first.refresh)
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %v", status, body)
	}
	second := tokens{access: body["access_token"].(string), refresh: body["refresh_token"].(string)}

	if status, body := e.refresh(claudeCodeID, first.refresh); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("reuse by another client: %d %v", status, body)
	}
	if _, err := e.srv.Verify(context.Background(), second.access); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("access token survived another client's reuse: %v", err)
	}
	if status, _ := e.refresh(chatgptClientID, second.refresh); status != http.StatusBadRequest {
		t.Fatalf("newest refresh token after reuse: %d", status)
	}
	if e.auditCount("oauth.refresh.reuse") != 1 {
		t.Fatal("reuse not audited")
	}
}

// A bad refresh request must neither rotate nor revoke the token.
func TestRefreshRefusalsKeepToken(t *testing.T) {
	cases := []struct {
		name string
		form url.Values
		err  string
	}{
		{"other client", url.Values{"client_id": {claudeCodeID}}, "invalid_grant"},
		{"other resource", url.Values{"resource": {"https://elsewhere.example/mcp"}}, "invalid_target"},
		{"no client_id", url.Values{"client_id": nil}, "invalid_client"},
		{"no token", url.Values{"refresh_token": nil}, "invalid_request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			tok := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
			form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.refresh}, "client_id": {chatgptClientID}, "resource": {testMCPURL}}
			for k, v := range tc.form {
				form[k] = v
			}
			if _, body := e.postToken(form); body["error"] != tc.err {
				t.Fatalf("got %v, want %s", body, tc.err)
			}
			if status, body := e.refresh(chatgptClientID, tok.refresh); status != http.StatusOK {
				t.Fatalf("token dead after a refused request: %d %v", status, body)
			}
		})
	}
}

func TestRefreshTokenExpires(t *testing.T) {
	e := newEnv(t)
	tok := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
	e.advance(RefreshTTL + time.Second)
	if status, body := e.refresh(chatgptClientID, tok.refresh); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("expired refresh token: %d %v", status, body)
	}
}

func TestDisabledPersonCannotRefresh(t *testing.T) {
	e := newEnv(t)
	cb := e.connect(chatgptClientID, chatgptCB, verifier)
	if _, err := e.st.DisablePerson(context.Background(), "ada"); err != nil {
		t.Fatal(err)
	}
	if status, body := e.postToken(codeExchange(cb, nil)); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("code for a disabled person: %d %v", status, body)
	}
}

// Each person's token resolves to that person (ported from M0's
// TestTokenMapsToUser). PR 4's authorisation tests rest on this.
func TestTokenMapsToPerson(t *testing.T) {
	e := newEnv(t)
	if _, err := e.st.AddPerson(context.Background(), "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, email := range []string{"ada@example.com", "bo@example.com"} {
		b := e.browser()
		_, raw := b.signInPage(authorizeQuery(chatgptClientID, chatgptCB, verifier, nil))
		final, _ := b.signInAs(email, raw)
		tok := e.exchange(chatgptClientID, chatgptCB, verifier, mustRedirect(t, final))
		g, err := e.srv.Verify(context.Background(), tok.access)
		if err != nil {
			t.Fatal(err)
		}
		got[email] = g.Person.Name
	}
	if got["ada@example.com"] != "ada" || got["bo@example.com"] != "bo" {
		t.Fatalf("tokens map to %v", got)
	}
}

// Concurrent uses of one refresh token by its client: exactly one rotates
// it; the others are retries within the grace, so they get invalid_grant and
// the winner's new pair stays valid.
func TestConcurrentRefresh(t *testing.T) {
	e := newEnv(t)
	tok := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
	const n = 8
	type result struct {
		status int
		body   map[string]any
	}
	results := make(chan result, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			r := httptest.NewRequest("POST", testPublicURL+"/token", strings.NewReader(url.Values{
				"grant_type": {"refresh_token"}, "refresh_token": {tok.refresh}, "client_id": {chatgptClientID},
			}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			e.mux.ServeHTTP(w, r)
			var body map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			results <- result{w.Code, body}
		})
	}
	wg.Wait()
	close(results)
	var winner map[string]any
	ok := 0
	for res := range results {
		switch {
		case res.status == http.StatusOK:
			ok++
			winner = res.body
		case res.status == http.StatusBadRequest && res.body["error"] == "invalid_grant":
		default:
			t.Fatalf("status %d body %v", res.status, res.body)
		}
	}
	if ok != 1 {
		t.Fatalf("%d of %d concurrent refreshes succeeded, want exactly 1", ok, n)
	}
	if e.auditCount("oauth.refresh") != 1 || e.auditCount("oauth.refresh.reuse") != 0 {
		t.Fatalf("audit: refresh %d, reuse %d", e.auditCount("oauth.refresh"), e.auditCount("oauth.refresh.reuse"))
	}
	if _, err := e.srv.Verify(context.Background(), winner["access_token"].(string)); err != nil {
		t.Fatalf("the winner's access token was revoked: %v", err)
	}
	if status, body := e.refresh(chatgptClientID, winner["refresh_token"].(string)); status != http.StatusOK {
		t.Fatalf("the winner's refresh token: %d %v", status, body)
	}
}
