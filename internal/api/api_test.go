package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/store"
)

func TestMe(t *testing.T) {
	g := oauth.Grant{Person: store.Person{ID: 7, Name: "ada", Email: "ada@example.com"}, Kind: "oauth_access", Scopes: []string{"read", "write"}}
	r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	r = r.WithContext(oauth.WithGrant(r.Context(), g))
	w := httptest.NewRecorder()
	New(Config{}).ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
	}
	var got struct {
		Name, Email string
		Scopes      []string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "ada" || got.Email != "ada@example.com" || len(got.Scopes) != 2 {
		t.Fatalf("got %+v", got)
	}
}

// Without RequireBearer in front there is no grant, and nothing is served.
func TestMeWithoutGrant(t *testing.T) {
	w := httptest.NewRecorder()
	New(Config{}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", w.Code)
	}
}

func TestMeMethod(t *testing.T) {
	w := httptest.NewRecorder()
	New(Config{}).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/me", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}
}
