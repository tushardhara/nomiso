package oauth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// protected is a handler behind RequireBearer that reports the grant.
func (e *env) protected() http.Handler {
	return e.srv.RequireBearer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g, ok := GrantFromContext(r.Context())
		if !ok {
			http.Error(w, "no grant", http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, "%s write=%v", g.Person.Name, g.CanWrite())
	}))
}

func (e *env) callMCP(h http.Handler, auth, ip string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", testMCPURL, strings.NewReader("{}"))
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	if ip != "" {
		r.RemoteAddr = ip + ":1234"
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func (e *env) credential(kind, token, scope, resource string) {
	e.t.Helper()
	if _, err := e.st.CreateCredential(context.Background(), store.NewCredential{
		PersonID: e.person.ID, Kind: kind, TokenHash: hashToken(token), Scope: scope, Resource: resource, TTL: time.Hour,
	}); err != nil {
		e.t.Fatal(err)
	}
}

func TestRequireBearer(t *testing.T) {
	e := newEnv(t)
	h := e.protected()
	tok := e.exchange(chatgptClientID, chatgptCB, verifier, e.connect(chatgptClientID, chatgptCB, verifier))
	e.credential(store.KindOAuthAccess, "other-audience", "read write", "https://elsewhere.example/mcp")
	e.credential(store.KindCLI, "cli-no-resource", "read write", "")
	e.credential(store.KindCLI, "cli-mcp", "read write", testMCPURL)
	e.credential(store.KindOAuthAccess, "read-only", "read", testMCPURL)
	e.credential("web_session", "session", "read write", testMCPURL)

	meta := `resource_metadata="` + testPublicURL + `/.well-known/oauth-protected-resource/mcp"`
	cases := []struct {
		name, auth string
		status     int
		challenge  string
		body       string
	}{
		{"no token", "", 401, "Bearer " + meta, ""},
		{"not bearer", "Basic YTpi", 401, "Bearer " + meta, ""},
		{"empty bearer", "Bearer ", 401, "Bearer " + meta, ""},
		{"unknown token", "Bearer nope", 401, `Bearer error="invalid_token", ` + meta, ""},
		{"refresh token", "Bearer " + tok.refresh, 401, `Bearer error="invalid_token", ` + meta, ""},
		{"web session", "Bearer session", 401, `Bearer error="invalid_token", ` + meta, ""},
		{"other audience", "Bearer other-audience", 401, `Bearer error="invalid_token", ` + meta, ""},
		{"CLI token without resource", "Bearer cli-no-resource", 401, `Bearer error="invalid_token", ` + meta, ""},
		{"CLI token", "Bearer cli-mcp", 200, "", "ada write=true"},
		{"read-only token", "Bearer read-only", 200, "", "ada write=false"},
		{"access token", "Bearer " + tok.access, 200, "", "ada write=true"},
		{"lower-case scheme", "bearer " + tok.access, 200, "", "ada write=true"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := e.callMCP(h, tc.auth, "")
			if w.Code != tc.status || w.Header().Get("WWW-Authenticate") != tc.challenge {
				t.Fatalf("status %d challenge %q", w.Code, w.Header().Get("WWW-Authenticate"))
			}
			if tc.body != "" && w.Body.String() != tc.body {
				t.Fatalf("body %q", w.Body)
			}
		})
	}

	// A disabled person's token stops working at once.
	if _, err := e.st.DisablePerson(context.Background(), "ada"); err != nil {
		t.Fatal(err)
	}
	if w := e.callMCP(h, "Bearer "+tok.access, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled person: %d", w.Code)
	}
}

func TestPersonRateLimit(t *testing.T) {
	e := newEnv(t)
	h := e.protected()
	if _, err := e.st.AddPerson(context.Background(), "bo", "bo@example.com"); err != nil {
		t.Fatal(err)
	}
	e.credential(store.KindOAuthAccess, "ada-1", "read write", testMCPURL)
	e.credential(store.KindOAuthAccess, "ada-2", "read write", testMCPURL) // a second connector, same person
	for i := range PersonPerMinute {
		tok := []string{"ada-1", "ada-2"}[i%2]
		if w := e.callMCP(h, "Bearer "+tok, ""); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i+1, w.Code)
		}
	}
	w := e.callMCP(h, "Bearer ada-1", "")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("request 61: %d retry %q", w.Code, w.Header().Get("Retry-After"))
	}
	// Someone else is not affected.
	bo, _ := e.st.PersonByEmail(context.Background(), "bo@example.com")
	if _, err := e.st.CreateCredential(context.Background(), store.NewCredential{PersonID: bo.ID, Kind: store.KindOAuthAccess,
		TokenHash: hashToken("bo-1"), Scope: "read", Resource: testMCPURL, TTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if w := e.callMCP(h, "Bearer bo-1", ""); w.Code != http.StatusOK {
		t.Fatalf("another person limited: %d", w.Code)
	}
	e.advance(time.Minute)
	if w := e.callMCP(h, "Bearer ada-1", ""); w.Code != http.StatusOK {
		t.Fatalf("a minute later: %d", w.Code)
	}
}

func TestIPRateLimits(t *testing.T) {
	e := newEnv(t)
	from := func(ip string, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, testPublicURL+path, strings.NewReader(body))
		r.RemoteAddr = ip + ":5555"
		if method == "POST" && path == "/token" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		return w
	}
	cases := []struct {
		method, path, body string
		limit              int
	}{
		{"POST", "/token", "grant_type=refresh_token&client_id=x&refresh_token=y", tokenPerMinute},
		{"GET", "/authorize?client_id=nmc_x", "", authorizePerMinute},
		{"POST", "/register", `{"redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`, registerPerMinute},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			for i := range tc.limit {
				if w := from("192.0.2.7", tc.method, tc.path, tc.body); w.Code == http.StatusTooManyRequests {
					t.Fatalf("request %d limited", i+1)
				}
			}
			w := from("192.0.2.7", tc.method, tc.path, tc.body)
			if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
				t.Fatalf("over the limit: %d", w.Code)
			}
			// /authorize shows a page: the client is not checked yet, so
			// it cannot be redirected to. The JSON endpoints use an
			// RFC 6749 error code.
			if tc.method == "POST" && !strings.Contains(w.Body.String(), `"error":"invalid_request"`) {
				t.Fatalf("over the limit: body %s", w.Body)
			}
			if tc.method == "GET" && w.Header().Get("Location") != "" {
				t.Fatalf("over the limit: redirected to %s", w.Header().Get("Location"))
			}
			// The same address written as 4in6 shares the limit.
			if w := from("[::ffff:192.0.2.7]", tc.method, tc.path, tc.body); w.Code != http.StatusTooManyRequests {
				t.Fatalf("4in6 form of a limited address: %d", w.Code)
			}
			if w := from("198.51.100.9", tc.method, tc.path, tc.body); w.Code == http.StatusTooManyRequests {
				t.Fatal("another address limited")
			}
		})
	}
}

func TestRegisterServerWideCap(t *testing.T) {
	e := newEnv(t)
	body := `{"redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`
	for i := range registerPerHour {
		r := httptest.NewRequest("POST", testPublicURL+"/register", strings.NewReader(body))
		r.RemoteAddr = fmt.Sprintf("203.0.113.%d:1", i%250)
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("registration %d: %d", i+1, w.Code)
		}
	}
	r := httptest.NewRequest("POST", testPublicURL+"/register", strings.NewReader(body))
	r.RemoteAddr = "198.51.100.200:1"
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("registration over the hourly cap: %d", w.Code)
	}
}

func TestHeaderClientIP(t *testing.T) {
	get := HeaderClientIP("X-Forwarded-For")
	cases := []struct {
		peer, header, want string
	}{
		{"172.18.0.3:5000", "198.51.100.1", "198.51.100.1"},             // from the local proxy
		{"127.0.0.1:5000", "203.0.113.5, 198.51.100.1", "198.51.100.1"}, // last hop is the proxy's
		{"198.51.100.77:5000", "203.0.113.5", "198.51.100.77"},          // public peer: header ignored
		{"172.18.0.3:5000", "", "172.18.0.3"},                           // no header
		{"172.18.0.3:5000", "not-an-ip", "172.18.0.3"},                  // junk
		{"[::1]:5000", "2001:db8::1", "2001:db8::1"},                    // v6 proxy
	}
	for _, tc := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.peer
		if tc.header != "" {
			r.Header.Set("X-Forwarded-For", tc.header)
		}
		if got := get(r); got != tc.want {
			t.Errorf("peer %s header %q: %s, want %s", tc.peer, tc.header, got, tc.want)
		}
	}
}

// Refused registrations do not use up the server-wide budget.
func TestRegisterJunkDoesNotSpendBudget(t *testing.T) {
	e := newEnv(t)
	for i := range registerPerHour + 10 {
		r := httptest.NewRequest("POST", testPublicURL+"/register", strings.NewReader(`{"redirect_uris":["https://evil.example/cb"]}`))
		r.RemoteAddr = fmt.Sprintf("203.0.113.%d:1", i%250)
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("junk registration %d: %d", i+1, w.Code)
		}
	}
	e.register(claudeCB)
}

// Sign-in form posts are limited per client IP, so one address cannot use
// up the server-wide sign-in limit and lock everyone out.
func TestSigninIPLimit(t *testing.T) {
	e := newEnv(t)
	post := func(ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", testPublicURL+"/signin", strings.NewReader("email=nobody%40example.com"))
		r.RemoteAddr = ip + ":5555"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", testPublicURL)
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		e.signins.Wait()
		return w
	}
	for i := range SigninPerHour {
		if w := post("192.0.2.9"); w.Code != http.StatusOK {
			t.Fatalf("post %d: %d", i+1, w.Code)
		}
	}
	w := post("192.0.2.9")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "Try again later") {
		t.Fatalf("over the limit: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	if w := post("192.0.2.10"); w.Code != http.StatusOK {
		t.Fatalf("another address: %d", w.Code)
	}
	// A private address (a proxy with no client-IP header, or the LAN) is
	// never counted, so it cannot become one bucket for the whole team.
	for i := range SigninPerHour + 5 {
		if w := post("10.0.0.5"); w.Code != http.StatusOK {
			t.Fatalf("private address, post %d: %d", i+1, w.Code)
		}
	}
}
