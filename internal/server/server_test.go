package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	New(Config{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("status field = %q, want ok", body["status"])
	}
}

func TestUnknownRoute(t *testing.T) {
	rec := httptest.NewRecorder()
	New(Config{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestSigninMounted(t *testing.T) {
	var hit []string
	h := New(Config{Signin: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = append(hit, r.URL.Path) })})
	for _, p := range []string{"/signin", "/signin/code", "/signin/link"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if len(hit) != 3 {
		t.Fatalf("sign-in handler saw %v", hit)
	}
}

func TestAPIMounted(t *testing.T) {
	var hit []string
	h := New(Config{API: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = append(hit, r.URL.Path) })})
	for _, p := range []string{"/api/me", "/api/other"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if len(hit) != 2 {
		t.Fatalf("API handler saw %v", hit)
	}
	rec := httptest.NewRecorder()
	New(Config{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/api/me without an API: %d", rec.Code)
	}
}

func TestOAuthMounted(t *testing.T) {
	var hit []string
	h := New(Config{OAuth: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = append(hit, r.URL.Path) })})
	for _, p := range []string{
		"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration",
		"/authorize", "/token", "/register",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if len(hit) != 7 {
		t.Fatalf("OAuth handler saw %v", hit)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/other", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other well-known path: %d", rec.Code)
	}
}

func TestMCPMounted(t *testing.T) {
	var hit []string
	h := New(Config{MCP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = append(hit, r.Method+" "+r.URL.Path) })})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/mcp", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/mcp", nil))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp/other", nil))
	if len(hit) != 2 || rec.Code != http.StatusNotFound {
		t.Fatalf("MCP handler saw %v; /mcp/other: %d", hit, rec.Code)
	}
}

func TestWebMounted(t *testing.T) {
	var hit []string
	h := New(Config{
		Web:    http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = append(hit, r.Method+" "+r.URL.Path) }),
		Signin: http.NotFoundHandler(),
	})
	for _, p := range []string{"/", "/about", "/paste", "/paste/share", "/entries/3/withdraw", "/signout"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if len(hit) != 6 {
		t.Fatalf("web handler saw %v", hit)
	}
	// "/" is My page only: other paths stay 404, and /healthz and /signin
	// keep their own handlers.
	for _, p := range []string{"/nope", "/healthz", "/signin"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if len(hit) != 6 {
		t.Fatalf("web handler saw %v", hit)
	}
}
