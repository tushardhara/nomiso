// Package api is nomisod's small REST API under /api/, for the nomiso CLI:
// GET /api/me says who a token belongs to (`nomiso login`, `nomiso whoami`),
// and POST /api/captures receives the entries `nomiso flush` summarised from
// a coding session (PRD 5 route C, 11.3).
package api

import (
	"encoding/json"
	"net/http"

	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/store"
)

// Config is what the API needs.
type Config struct {
	Store *store.Store // nil: POST /api/captures answers 503
	Logf  func(format string, args ...any)
}

// New returns the /api/ handler. It must sit behind oauth.Server.RequireBearer,
// which checks the token and puts its grant in the request context.
func New(cfg Config) http.Handler {
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	a := &api{cfg: cfg}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", me)
	mux.HandleFunc("POST /api/captures", a.captures)
	return mux
}

type api struct{ cfg Config }

// me answers with the token's person and scopes: the person's own name and
// address, nothing about anyone else.
func me(w http.ResponseWriter, r *http.Request) {
	g, ok := oauth.GrantFromContext(r.Context())
	if !ok {
		// Mounted without RequireBearer: refuse rather than guess.
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return
	}
	scopes := g.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":   g.Person.Name,
		"email":  g.Person.Email,
		"scopes": scopes,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError answers {"error": msg}.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
