// Package server builds the HTTP handler for nomisod.
//
// Routes are added milestone by milestone, see docs/PRD.md section 17.
package server

import (
	"encoding/json"
	"net/http"

	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/ui"
	"github.com/tushardhara/nomiso/internal/version"
	"github.com/tushardhara/nomiso/internal/web"
)

// Config holds the parts the router mounts. Nil parts are not mounted.
type Config struct {
	Signin http.Handler // email sign-in pages under /signin (PRD 9.1)
	OAuth  http.Handler // OAuth metadata, /authorize, /token, /register (PRD 9.2), at oauth.Paths
	// API is the CLI's REST API under /api/ (internal/api). The caller wraps
	// it in bearer auth (oauth.Server.RequireBearer); New does not.
	API http.Handler
	MCP http.Handler // the MCP endpoint (PRD sections 5 and 8), at /mcp
	// Web is the signed-in pages and About (PRD section 13, internal/web),
	// at web.Paths: My page at / and nothing else under / besides them.
	Web http.Handler
}

// New returns the root handler.
func New(cfg Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.Handle(ui.Path, ui.Handler()) // the pages' stylesheet, font and mark
	if cfg.Signin != nil {
		mux.Handle("/signin", cfg.Signin)
		mux.Handle("/signin/", cfg.Signin)
	}
	if cfg.OAuth != nil {
		for _, p := range oauth.Paths {
			mux.Handle(p, cfg.OAuth)
		}
	}
	if cfg.API != nil {
		mux.Handle("/api/", cfg.API)
	}
	if cfg.MCP != nil {
		mux.Handle("/mcp", cfg.MCP)
	}
	if cfg.Web != nil {
		for _, p := range web.Paths {
			mux.Handle(p, cfg.Web)
		}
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
