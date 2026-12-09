// Package api is nomisod's small REST API under /api/, for the nomiso CLI.
// So far it only says who a token belongs to (GET /api/me), which
// `nomiso login` and `nomiso whoami` show.
package api

import (
	"encoding/json"
	"net/http"

	"github.com/tushardhara/nomiso/internal/oauth"
)

// New returns the /api/ handler. It must sit behind oauth.Server.RequireBearer,
// which checks the token and puts its grant in the request context.
func New() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", me)
	return mux
}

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
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":   g.Person.Name,
		"email":  g.Person.Email,
		"scopes": scopes,
	})
}
