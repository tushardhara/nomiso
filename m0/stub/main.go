// Command stub is the M0 capture-feasibility server: an MCP endpoint with
// sync_research and search_brain over dummy in-memory data, and a minimal
// OAuth 2.1 authorization server in front of it.
//
// M0 throwaway: never imported by cmd/ or internal/. See docs/M0-notes.md
// and docs/prompts/M0.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("m0stub: %v", err)
	}
}

func run() error {
	listen := flag.String("listen", "127.0.0.1:8080", "address to listen on")
	publicURL := flag.String("public-url", "http://localhost:8080", "public HTTPS base URL (the tunnel URL); sets the OAuth issuer and the MCP resource <public-url>/mcp")
	results := flag.String("results", "m0-results/raw", "directory for calls.jsonl, oauth.jsonl and http.jsonl")
	instr := flag.String("instructions", "asked", "instruction text and tool descriptions: "+strings.Join(variantNames(), ", ")+" (docs/prompts/M0-no-typing.md)")
	flag.Parse()

	pub, err := checkPublicURL(*publicURL)
	if err != nil {
		return err
	}
	variant, err := lookupVariant(*instr)
	if err != nil {
		return err
	}
	users, disabled := LoadUsers(os.Getenv)
	if len(users) == 0 {
		return errors.New("no test users enabled: set NOMISO_M0_PASS_TUSHAR, NOMISO_M0_PASS_AKSHAY and NOMISO_M0_PASS_AKHIL (12+ characters each)")
	}
	for _, name := range disabled {
		log.Printf("user %s disabled: NOMISO_M0_PASS_%s unset or shorter than 12 characters", name, strings.ToUpper(name))
	}

	now := time.Now
	logs := map[string]*JSONL{}
	for _, name := range []string{"calls", "oauth", "http"} {
		l, err := OpenJSONL(filepath.Join(*results, name+".jsonl"), now)
		if err != nil {
			return err
		}
		defer l.Close()
		logs[name] = l
	}

	rev := revision()
	// The start record says which text every later call in the log ran under.
	logs["calls"].Write(map[string]any{"event": "start", "variant": variant.Name, "revision": rev})

	store := NewStore(now)
	store.Seed()
	authSrv := NewAuthServer(pub, users, now, logs["oauth"])
	mcpSrv, err := NewMCPServer(&Tools{store: store, calls: logs["calls"], now: now, variant: variant})
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	authSrv.Register(mux)
	mux.Handle("/mcp", MCPHandler(mcpSrv, authSrv, logs["calls"]))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	srv := &http.Server{
		Addr:              *listen,
		Handler:           accessLog(mux, logs["http"]),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	names := make([]string, 0, len(users))
	for n := range users {
		names = append(names, n)
	}
	sort.Strings(names)
	log.Printf("m0stub %s listening on %s, public URL %s, MCP URL %s/mcp, users %v, instructions %s, logs in %s", rev, *listen, pub, pub, names, variant.Name, *results)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listen: %w", err)
	}
	return nil
}

// buildRevision is set at build time with
// -ldflags "-X main.buildRevision=<commit>" (deploy/vps/README.md, step 2),
// for builds where Go does not stamp VCS details, such as git worktrees.
var buildRevision string

// revision is the git commit the binary was built from, with "+dirty" for
// uncommitted changes, or "unknown" (go run does not stamp it).
func revision() string {
	if buildRevision != "" {
		return buildRevision
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	rev, dirty := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "unknown"
	}
	if dirty {
		rev += "+dirty"
	}
	return rev
}

func checkPublicURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("-public-url %q must be an absolute http(s) URL with no query", raw)
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return "", fmt.Errorf("-public-url %q must use https unless it is localhost", raw)
	}
	if u.Scheme == "http" {
		log.Printf("warning: -public-url is http; Claude and ChatGPT need the https tunnel URL")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// accessLog records every request (path, status, query parameter names only)
// so a failed OAuth handshake can be diagnosed, including 404s on
// /.well-known paths. Query values are never logged: they can hold codes.
func accessLog(next http.Handler, l *JSONL) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		params := make([]string, 0, len(r.URL.Query()))
		for k := range r.URL.Query() {
			params = append(params, k)
		}
		sort.Strings(params)
		l.Write(map[string]any{
			"method": r.Method, "path": r.URL.Path, "query_params": params,
			"status": sw.status, "ms": time.Since(start).Milliseconds(),
			"user_agent": r.UserAgent(), "has_bearer": strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "),
			"mcp_protocol_version": r.Header.Get("Mcp-Protocol-Version"),
		})
	})
}
