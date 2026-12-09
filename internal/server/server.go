// Package server builds the HTTP handler for nomisod.
//
// Only the liveness endpoint exists so far. MCP, REST and web routes are added
// milestone by milestone, see docs/PRD.md section 17.
package server

import (
	"encoding/json"
	"net/http"

	"github.com/tushardhara/nomiso/internal/version"
)

// New returns the root handler.
func New() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	return mux
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  "ok",
		"version": version.Version,
	})
}
