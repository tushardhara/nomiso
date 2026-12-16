package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/signin"
)

var verifier = strings.Repeat("v", 50)

func TestMetadata(t *testing.T) {
	e := newEnv(t)
	get := func(path string) map[string]any {
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, httptest.NewRequest("GET", testPublicURL+path, nil))
		if w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: %d, CORS %q", path, w.Code, w.Header().Get("Access-Control-Allow-Origin"))
		}
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return m
	}
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		prm := get(path)
		if prm["resource"] != testMCPURL {
			t.Errorf("%s resource = %v", path, prm["resource"])
		}
		if as, _ := prm["authorization_servers"].([]any); len(as) != 1 || as[0] != testPublicURL {
			t.Errorf("%s authorization_servers = %v", path, prm["authorization_servers"])
		}
	}
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		as := get(path)
		want := map[string]any{
			"issuer":                 testPublicURL,
			"authorization_endpoint": testPublicURL + "/authorize",
			"token_endpoint":         testPublicURL + "/token",
			"registration_endpoint":  testPublicURL + "/register",
			"authorization_response_iss_parameter_supported": true,
			"client_id_metadata_document_supported":          true,
		}
		for k, v := range want {
			if as[k] != v {
				t.Errorf("%s %s = %v, want %v", path, k, as[k], v)
			}
		}
		lists := map[string]string{
			"code_challenge_methods_supported":      "S256",
			"token_endpoint_auth_methods_supported": "none",
			"scopes_supported":                      "offline_access read write",
			"grant_types_supported":                 "authorization_code refresh_token",
			"response_types_supported":              "code",
		}
		for k, v := range lists {
			var got []string
			for _, x := range as[k].([]any) {
				got = append(got, x.(string))
			}
			if strings.Join(got, " ") != v {
				t.Errorf("%s %s = %v, want %q", path, k, got, v)
			}
		}
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest("POST", testPublicURL+"/.well-known/oauth-authorization-server", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST metadata: %d", w.Code)
	}
}

// The issuer must be byte-identical in the AS metadata, in the PRM and in
// iss, or ChatGPT falls back to its per-connector client (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 2).
func TestIssuerIdentical(t *testing.T) {
	e := newEnv(t)
	cb := e.connect(chatgptClientID, chatgptCB, verifier)
	b := e.browser()
	errCB := mustRedirect(t, b.do("GET", "/authorize?"+authorizeQuery(chatgptClientID, chatgptCB, verifier,
		url.Values{"resource": {"https://elsewhere.example/mcp"}}).Encode(), nil))
	if cb.Query().Get("iss") != e.srv.Issuer() || errCB.Query().Get("iss") != e.srv.Issuer() || e.srv.Issuer() != testPublicURL {
		t.Fatalf("iss on success %q, on error %q, issuer %q", cb.Query().Get("iss"), errCB.Query().Get("iss"), e.srv.Issuer())
	}
}

func TestFullFlowChatGPT(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	page, raw := b.signInPage(authorizeQuery(chatgptClientID, chatgptCB, verifier, nil))
	if !strings.Contains(page.Body.String(), "<strong>ChatGPT (client: chatgpt.com, returns to: chatgpt.com)</strong>") {
		t.Fatalf("sign-in page does not name the client and its host: %s", page.Body)
	}
	final, wait := b.signIn(raw)
	// The wait page hosts the code form; its CSP must allow the redirect.
	if csp := wait.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' "+RedirectSources) {
		t.Fatalf("wait page CSP %q does not allow the callback", csp)
	}
	if final.Code != http.StatusSeeOther {
		t.Fatalf("after a typed code: %d, want 303", final.Code)
	}
	cb := mustRedirect(t, final)
	if got := cb.Scheme + "://" + cb.Host + cb.Path; got != chatgptCB {
		t.Fatalf("redirected to %s", got)
	}
	q := cb.Query()
	if q.Get("code") == "" || q.Get("state") != "st-123" || q.Get("iss") != testPublicURL || q.Get("error") != "" {
		t.Fatalf("callback query %v", q)
	}
	if _, ok := b.cookies[signin.SessionCookie]; ok {
		t.Fatal("OAuth sign-in also created a web session")
	}
	if c, err := e.st.OAuthClientByID(context.Background(), chatgptClientID); err != nil || c.Name != "ChatGPT" {
		t.Fatalf("CIMD client not stored: %+v %v", c, err)
	}

	tok := e.exchange(chatgptClientID, chatgptCB, verifier, cb)
	if tok.scope != "offline_access read write" {
		t.Fatalf("scope = %q", tok.scope)
	}
	g, err := e.srv.Verify(context.Background(), tok.access)
	if err != nil || g.Person.Name != "ada" || !g.CanWrite() || !g.Has("read") || g.ClientID != chatgptClientID {
		t.Fatalf("grant = %+v, %v", g, err)
	}
	if _, err := e.srv.Verify(context.Background(), tok.refresh); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("refresh token accepted as a bearer token: %v", err)
	}

	e.advance(2 * time.Hour) // the access token has expired
	status, body := e.refresh(chatgptClientID, tok.refresh)
	if status != http.StatusOK || body["refresh_token"] == tok.refresh || body["scope"] != tok.scope {
		t.Fatalf("refresh: %d %v", status, body)
	}
	if g, err := e.srv.Verify(context.Background(), body["access_token"].(string)); err != nil || g.Person.Name != "ada" {
		t.Fatalf("refreshed token: %+v %v", g, err)
	}
	for action, n := range map[string]int{"oauth.client.cimd": 1, "oauth.code": 1, "oauth.token": 1, "oauth.refresh": 1} {
		if got := e.auditCount(action); got != n {
			t.Errorf("audit %s = %d, want %d", action, got, n)
		}
	}
}

// Claude Code's document lists port-less loopback URIs; it uses a random port.
func TestClaudeCodeLoopback(t *testing.T) {
	e := newEnv(t)
	const redirect = "http://localhost:53682/callback"
	b := e.browser()
	page, raw := b.signInPage(authorizeQuery(claudeCodeID, redirect, verifier, nil))
	if !strings.Contains(page.Body.String(), "Claude Code (client: claude.ai, returns to: an app on this computer)") {
		t.Fatalf("loopback client not described: %s", page.Body)
	}
	final, _ := b.signIn(raw)
	cb := mustRedirect(t, final)
	if cb.Host != "localhost:53682" || cb.Path != "/callback" {
		t.Fatalf("callback %s", cb)
	}
	e.exchange(claudeCodeID, redirect, verifier, cb)
}

func TestDCRFlow(t *testing.T) {
	e := newEnv(t)
	id := e.register(claudeCB)
	if e.auditCount("oauth.client.register") != 1 {
		t.Fatal("registration not audited")
	}
	b := e.browser()
	page, raw := b.signInPage(authorizeQuery(id, claudeCB, verifier, url.Values{"scope": nil}))
	if !strings.Contains(page.Body.String(), "Claude (claude.ai)") {
		t.Fatalf("DCR client not described by its callback host: %s", page.Body)
	}
	final, _ := b.signIn(raw)
	tok := e.exchange(id, claudeCB, verifier, mustRedirect(t, final))
	if tok.scope != "read write" {
		t.Fatalf("default scope = %q", tok.scope)
	}
}

func TestRegisterRefusesRedirects(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{
		`{"redirect_uris":["https://evil.example/callback"]}`,
		`{"redirect_uris":["https://claude.ai/api/mcp/auth_callback","https://evil.example/callback"]}`,
		`{"redirect_uris":["https://claude.ai.evil.example/api/mcp/auth_callback"]}`,
		`{"redirect_uris":[]}`,
		`{"client_name":"x"}`,
		`not json`,
	} {
		w := e.post("/register", body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", body, w.Code)
		}
	}
	var n int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM oauth_clients`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d clients registered", n)
	}
}

// Requests whose client or redirect URI cannot be trusted get an error page:
// no redirect, no sign-in form, no client name.
func TestAuthorizeRefusedWithoutRedirect(t *testing.T) {
	e := newEnv(t)
	dcr := e.register(claudeCB)
	cases := []struct {
		name string
		q    url.Values
	}{
		{"unknown DCR client", authorizeQuery("nmc_nope", claudeCB, verifier, nil)},
		{"no client_id", authorizeQuery("", claudeCB, verifier, nil)},
		{"CIMD client without an allowlisted callback", authorizeQuery("https://evil.example/client.json", "https://evil.example/callback", verifier, nil)},
		{"CIMD callback not on the allowlist", authorizeQuery("https://mixed.example/client.json", "https://evil.example/callback", verifier, nil)},
		{"CIMD callback not in the document", authorizeQuery(chatgptClientID, claudeCB, verifier, nil)},
		{"CIMD document missing", authorizeQuery("https://missing.example/client.json", claudeCB, verifier, nil)},
		{"CIMD client_id not a valid URL", authorizeQuery("https://chatgpt.com/", chatgptCB, verifier, nil)},
		{"DCR callback not registered", authorizeQuery(dcr, chatgptCB, verifier, nil)},
		{"DCR callback with a port", authorizeQuery(dcr, "https://claude.ai:8443/api/mcp/auth_callback", verifier, nil)},
		{"repeated client_id", authorizeQuery(dcr, claudeCB, verifier, url.Values{"client_id": {dcr, dcr}})},
		{"repeated redirect_uri", authorizeQuery(dcr, claudeCB, verifier, url.Values{"redirect_uri": {claudeCB, claudeCB}})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := e.browser().do("GET", "/authorize?"+tc.q.Encode(), nil)
			body := w.Body.String()
			if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
				t.Fatalf("status %d location %q", w.Code, w.Header().Get("Location"))
			}
			if strings.Contains(body, "oauth_request") || strings.Contains(body, "Claude") || strings.Contains(body, "wants to connect") {
				t.Fatalf("error page shows a sign-in form or a client name: %s", body)
			}
		})
	}
	if len(e.mailer.Sent()) != 0 {
		t.Fatal("mail sent")
	}
}

// Requests from a trusted client to a trusted callback get errors at the
// callback, always with iss and state.
func TestAuthorizeErrorRedirects(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name string
		over url.Values
		want string
	}{
		{"plain PKCE", url.Values{"code_challenge_method": {"plain"}}, "invalid_request"},
		{"no PKCE", url.Values{"code_challenge": nil, "code_challenge_method": nil}, "invalid_request"},
		{"challenge not S256-shaped", url.Values{"code_challenge": {"abc"}}, "invalid_request"},
		{"other resource", url.Values{"resource": {"https://elsewhere.example/mcp"}}, "invalid_target"},
		{"issuer as resource", url.Values{"resource": {testPublicURL}}, "invalid_target"},
		{"token response type", url.Values{"response_type": {"token"}}, "unsupported_response_type"},
		{"repeated scope", url.Values{"scope": {"read", "write"}}, "invalid_request"},
		{"state too long", url.Values{"state": {strings.Repeat("s", maxStateLen+1)}}, "invalid_request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := authorizeQuery(chatgptClientID, chatgptCB, verifier, tc.over)
			if tc.name == "state too long" {
				q.Set("state", tc.over.Get("state"))
			}
			cb := mustRedirect(t, e.browser().do("GET", "/authorize?"+q.Encode(), nil))
			got := cb.Query()
			if cb.Host != "chatgpt.com" || got.Get("error") != tc.want || got.Get("iss") != testPublicURL || got.Get("code") != "" {
				t.Fatalf("callback %s", cb)
			}
			if tc.name != "state too long" && got.Get("state") != "st-123" {
				t.Fatalf("state lost: %s", cb)
			}
		})
	}
}

// Complete gets the request back from a hidden form field, so it checks it
// again in full.
func TestCompleteRevalidates(t *testing.T) {
	e := newEnv(t)
	_, raw := e.browser().signInPage(authorizeQuery(chatgptClientID, chatgptCB, verifier, nil))
	var ar authRequest
	if err := json.Unmarshal([]byte(raw), &ar); err != nil {
		t.Fatal(err)
	}
	tamper := func(f func(*authRequest)) string {
		a := ar
		f(&a)
		b, _ := json.Marshal(a)
		return string(b)
	}
	complete := func(raw string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.srv.Complete(w, httptest.NewRequest("POST", testPublicURL+"/signin/code", nil), e.person, raw)
		return w
	}

	page := []string{
		tamper(func(a *authRequest) { a.RedirectURI = "https://evil.example/callback" }),
		tamper(func(a *authRequest) { a.ClientID = "https://evil.example/client.json" }),
		tamper(func(a *authRequest) { a.ClientID = "nmc_unknown" }),
		`{"client_id":"https://chatgpt.com/oauth/client.json","extra":1}`,
		`not json`,
	}
	for _, raw := range page {
		if _, err := e.srv.Describe(raw); err == nil {
			t.Errorf("Describe accepted %s", raw)
		}
		w := complete(raw)
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("Complete(%s): %d location %q", raw, w.Code, w.Header().Get("Location"))
		}
	}
	redirect := map[string]string{
		tamper(func(a *authRequest) { a.Resource = "https://elsewhere.example/mcp" }): "invalid_target",
		tamper(func(a *authRequest) { a.Challenge = "short" }):                        "invalid_request",
		tamper(func(a *authRequest) { a.Method = "plain" }):                           "invalid_request",
		tamper(func(a *authRequest) { a.ResponseType = "token" }):                     "unsupported_response_type",
	}
	for raw, want := range redirect {
		if _, err := e.srv.Describe(raw); err == nil {
			t.Errorf("Describe accepted %s", raw)
		}
		cb := mustRedirect(t, complete(raw))
		if cb.Query().Get("error") != want || cb.Query().Get("iss") != testPublicURL || cb.Query().Get("code") != "" {
			t.Errorf("Complete(%s) redirected to %s", raw, cb)
		}
	}
	if e.codesStored() != 0 {
		t.Fatal("a code was issued for a tampered request")
	}

	// A tampered request is refused before any mail goes out.
	w := e.browser().do("POST", "/signin", url.Values{"email": {"ada@example.com"}, "oauth_request": {page[0]}})
	if w.Code != http.StatusBadRequest || len(e.mailer.Sent()) != 0 {
		t.Fatalf("tampered sign-in start: %d, %d mails", w.Code, len(e.mailer.Sent()))
	}
}

// If the CIMD document cannot be fetched again when the sign-in completes,
// no code is issued and the person starts again from the app.
func TestCompleteWhenDocumentGone(t *testing.T) {
	e := newEnv(t)
	q := authorizeQuery(chatgptClientID, chatgptCB, verifier, nil)
	e.browser().signInPage(q) // fetched and cached for cimdDefaultTTL
	e.advance(cimdDefaultTTL - 2*time.Minute)
	b := e.browser()
	_, raw := b.signInPage(q) // still cached
	b.do("POST", "/signin", url.Values{"email": {"ada@example.com"}, "oauth_request": {raw}})
	m, _ := e.mailer.Last()
	e.advance(3 * time.Minute) // cache expired, sign-in still valid
	e.fetcher.mu.Lock()
	e.fetcher.err = errors.New("fetch metadata: timeout")
	e.fetcher.mu.Unlock()
	w := b.do("POST", "/signin/code", url.Values{"code": {codeRE.FindStringSubmatch(m.Text)[1]}})
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || e.codesStored() != 0 {
		t.Fatalf("complete with the document gone: %d location %q", w.Code, w.Header().Get("Location"))
	}

	// A sign-in cannot even start while the document is gone.
	w = e.browser().do("POST", "/signin", url.Values{"email": {"ada@example.com"}, "oauth_request": {raw}})
	if w.Code != http.StatusBadRequest || len(e.mailer.Sent()) != 1 {
		t.Fatalf("sign-in start with the document gone: %d, %d mails", w.Code, len(e.mailer.Sent()))
	}
}

func TestCIMDCache(t *testing.T) {
	e := newEnv(t)
	q := authorizeQuery(chatgptClientID, chatgptCB, verifier, nil)
	e.browser().signInPage(q)
	e.browser().signInPage(q)
	if e.fetcher.calls != 1 {
		t.Fatalf("fetches = %d, want 1 (cached)", e.fetcher.calls)
	}
	e.advance(cimdDefaultTTL)
	e.browser().signInPage(q)
	if e.fetcher.calls != 2 {
		t.Fatalf("fetches after the TTL = %d, want 2", e.fetcher.calls)
	}
	// A failure is not cached as a document, but the same client_id is not
	// fetched again for cimdRetryAfter.
	bad := authorizeQuery("https://missing.example/client.json", claudeCB, verifier, nil)
	for range 3 {
		if w := e.browser().do("GET", "/authorize?"+bad.Encode(), nil); w.Code != http.StatusBadRequest {
			t.Fatalf("missing document: %d", w.Code)
		}
	}
	if e.fetcher.calls != 3 {
		t.Fatalf("fetches = %d, want 3 (a failed client_id fetched once)", e.fetcher.calls)
	}
	e.advance(cimdRetryAfter)
	e.browser().do("GET", "/authorize?"+bad.Encode(), nil)
	if e.fetcher.calls != 4 {
		t.Fatalf("fetches = %d, want 4 (fetched again after cimdRetryAfter)", e.fetcher.calls)
	}
}

// A fetch cut short because the request itself ended is not held against
// the client_id.
func TestCancelledFetchNotRemembered(t *testing.T) {
	e := newEnv(t)
	q := authorizeQuery(chatgptClientID, chatgptCB, verifier, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest("GET", testPublicURL+"/authorize?"+q.Encode(), nil).WithContext(ctx))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("authorize with an ended request: %d", w.Code)
	}
	e.browser().signInPage(q) // fetched again, and works
	if e.fetcher.calls != 2 {
		t.Fatalf("fetches = %d, want 2", e.fetcher.calls)
	}
}

// The sign-in form takes the request from an unauthenticated post, so it
// never fetches: anyone could otherwise make the server fetch any URL,
// around the /authorize limit. Only what /authorize cached is accepted.
func TestDescribeNeverFetches(t *testing.T) {
	e := newEnv(t)
	raw := mustJSON(authRequest{ResponseType: "code", ClientID: chatgptClientID, RedirectURI: chatgptCB, State: "st-123",
		Challenge: challengeFor(verifier), Method: "S256", Scope: "offline_access read write", Resource: testMCPURL})
	if _, err := e.srv.Describe(raw); err == nil {
		t.Fatal("Describe accepted a client that is not cached")
	}
	w := e.browser().do("POST", "/signin", url.Values{"email": {"ada@example.com"}, "oauth_request": {raw}})
	if w.Code != http.StatusBadRequest || len(e.mailer.Sent()) != 0 {
		t.Fatalf("sign-in start for an uncached client: %d, %d mails", w.Code, len(e.mailer.Sent()))
	}
	other := mustJSON(authRequest{ResponseType: "code", ClientID: "https://any.example/x", RedirectURI: claudeCB,
		Challenge: challengeFor(verifier), Method: "S256", Scope: "read write", Resource: testMCPURL})
	if _, err := e.srv.Describe(other); err == nil {
		t.Fatal("Describe accepted an arbitrary URL client")
	}
	if e.fetcher.calls != 0 {
		t.Fatalf("Describe fetched %d times, want 0", e.fetcher.calls)
	}

	e.browser().signInPage(authorizeQuery(chatgptClientID, chatgptCB, verifier, nil)) // /authorize fetches and caches
	if name, err := e.srv.Describe(raw); err != nil || !strings.Contains(name, "ChatGPT") {
		t.Fatalf("Describe after /authorize = %q, %v", name, err)
	}
	if e.fetcher.calls != 1 {
		t.Fatalf("fetches = %d, want 1", e.fetcher.calls)
	}
}

func TestDisplayShowsVerifiedHost(t *testing.T) {
	e := newEnv(t)
	page, _ := e.browser().signInPage(authorizeQuery("https://other.example/client.json", claudeCB, verifier, nil))
	if !strings.Contains(page.Body.String(), "<strong>Claude (client: other.example, returns to: claude.ai)</strong>") {
		t.Fatalf("a self-asserted name is shown without its host: %s", page.Body)
	}
}

// With OAuth wired in, a plain web sign-in still ends in a session.
func TestWebSigninStillWorks(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.do("POST", "/signin", url.Values{"email": {"ada@example.com"}})
	m, _ := e.mailer.Last()
	w := b.do("POST", "/signin/code", url.Values{"code": {codeRE.FindStringSubmatch(m.Text)[1]}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" || b.cookies[signin.SessionCookie] == "" {
		t.Fatalf("web sign-in: %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestNoSecretsInLogs(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	_, raw := b.signInPage(authorizeQuery(chatgptClientID, chatgptCB, verifier, url.Values{"state": {"secret-state-value"}}))
	final, _ := b.signIn(raw)
	m, _ := e.mailer.Last()
	signinCode := codeRE.FindStringSubmatch(m.Text)[1]
	cb := mustRedirect(t, final)
	tok := e.exchange(chatgptClientID, chatgptCB, verifier, cb)
	_, body := e.refresh(chatgptClientID, tok.refresh)
	e.refresh(chatgptClientID, tok.refresh) // reuse, logged
	e.postToken(url.Values{"grant_type": {"authorization_code"}, "code": {cb.Query().Get("code")}, "client_id": {chatgptClientID}, "code_verifier": {verifier}})

	logs := e.logText()
	if !strings.Contains(logs, "oauth: authorize") || !strings.Contains(logs, "reused") {
		t.Fatalf("expected OAuth events in the log: %s", logs)
	}
	for name, secret := range map[string]string{
		"code": cb.Query().Get("code"), "access token": tok.access, "refresh token": tok.refresh,
		"new refresh token": body["refresh_token"].(string), "verifier": verifier, "challenge": challengeFor(verifier),
		"state": "secret-state-value", "sign-in code": signinCode,
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("log contains the %s", name)
		}
	}
	var stored int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM credentials WHERE token_hash IN (?, ?)`, tok.access, tok.refresh).Scan(&stored)
	if stored != 0 {
		t.Fatal("plain token stored")
	}
}

func TestNewChecksPublicURL(t *testing.T) {
	e := newEnv(t)
	for url, ok := range map[string]bool{
		"https://nomiso.example.com":      true,
		"https://nomiso.example.com/":     true,
		"http://localhost:8080":           true,
		"http://127.0.0.1:8080":           true,
		"http://nomiso.example.com":       false,
		"https://nomiso.example.com/base": false,
		"https://nomiso.example.com?x=1":  false,
		"nomiso.example.com":              false,
		"https://user@nomiso.example.com": false,
		"https://nomiso.example.com#frag": false,
	} {
		_, err := New(Config{Store: e.st, PublicURL: url, SignIn: e.signins})
		if (err == nil) != ok {
			t.Errorf("New(%q) error = %v, want ok=%v", url, err, ok)
		}
	}
}
