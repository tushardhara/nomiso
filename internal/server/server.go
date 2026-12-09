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

// Config holds the parts the router mounts. Nil parts are not mounted.
type Config struct {
	Signin http.Handler // email sign-in pages under /signin (PRD 9.1)
}

// New returns the root handler.
func New(cfg Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	if cfg.Signin != nil {
		mux.Handle("/signin", cfg.Signin)
		mux.Handle("/signin/", cfg.Signin)
	}
	return mux
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  "ok",
		"version": version.Version,
	})
}
