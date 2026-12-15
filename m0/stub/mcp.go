package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// instructions is PRD appendix A, sent to clients on initialize.
const instructions = `You have a Nōmiso connector for the Playable founding team. This is an M0 test server with dummy data. ` +
	`Before starting research on a Playable topic, call search_brain to check what the team already knows, and mention anything relevant. ` +
	`When the user types "nomiso sync" or asks you to log something, call sync_research once with the findings, hypotheses, experiment results, proposed decisions and open questions from this conversation, with share set to "now". ` +
	`At the natural end of a conversation about Playable work, you may offer once to sync it. Do not sync without being asked. If you do save something unasked, use share set to "draft". ` +
	`Never include personal topics such as travel, health, money or family, and never include credentials. ` +
	`Mark evidence honestly: "ai_suggestion" for your own ideas, "tested" only if the user ran or measured it.`

// SyncInput is the sync_research argument object (PRD section 8). There is
// deliberately no author field: the author is the signed-in user.
type SyncInput struct {
	Share     string     `json:"share" jsonschema:"now if the user asked for this sync in this conversation, otherwise draft"`
	SourceRef string     `json:"source_ref,omitempty" jsonschema:"title of this chat"`
	Entries   []NewEntry `json:"entries" jsonschema:"1 to 10 entries from this conversation"`
}

// SyncedEntry is one row of the sync_research result.
type SyncedEntry struct {
	ID       int    `json:"id"`
	Status   string `json:"status"`
	Author   string `json:"author"`
	Title    string `json:"title"`
	Proposed bool   `json:"proposed_decision,omitempty"`
}

// SyncOutput is the sync_research result.
type SyncOutput struct {
	Entries []SyncedEntry `json:"entries"`
	Related []Entry       `json:"related_from_others"`
	Note    string        `json:"note"`
}

// SearchInput is the search_brain argument object. M0 supports a subset of
// the PRD filters.
type SearchInput struct {
	Query  string `json:"query" jsonschema:"words to search for"`
	Kind   string `json:"kind,omitempty" jsonschema:"optional: finding, hypothesis, experiment, decision or question"`
	Author string `json:"author,omitempty" jsonschema:"optional: only entries by this person"`
	Limit  int    `json:"limit,omitempty" jsonschema:"max results, default 10, max 25"`
}

// SearchOutput is the search_brain result.
type SearchOutput struct {
	Results []Entry `json:"results"`
	Note    string  `json:"note,omitempty"`
}

func boolPtr(b bool) *bool { return &b }

// syncSchema is the inferred schema with enums added and additional
// properties allowed, so an assistant that passes "author" is ignored rather
// than refused (the M0 prompt asks for exactly that).
func syncSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[SyncInput](nil)
	if err != nil {
		return nil, fmt.Errorf("infer sync_research schema: %w", err)
	}
	s.AdditionalProperties = nil
	s.Properties["share"].Enum = []any{"now", "draft"}
	entries := s.Properties["entries"]
	entries.MinItems, entries.MaxItems = intPtr(1), intPtr(10)
	item := entries.Items
	item.AdditionalProperties = nil
	item.Properties["kind"].Enum = []any{"finding", "hypothesis", "experiment", "decision", "question"}
	item.Properties["evidence"].Enum = []any{"ai_suggestion", "external_claim", "observation", "tested"}
	item.Properties["title"].MaxLength = intPtr(140)
	item.Properties["body"].MaxLength = intPtr(1500)
	item.Properties["detail"].MaxLength = intPtr(8000)
	return s, nil
}

func intPtr(i int) *int { return &i }

// oauthScheme declares per-tool OAuth for ChatGPT, which says to "stick to
// per-tool declarations even if the entire server uses the same policy"
// (developers.openai.com/plugins/build/auth). The Go SDK has no top-level
// securitySchemes field, so it goes in _meta. The whole server already
// answers 401 with resource_metadata without a token.
func oauthScheme(scopes ...string) mcp.Meta {
	return mcp.Meta{"securitySchemes": []map[string]any{{"type": "oauth2", "scopes": scopes}}}
}

// Tools wires the two M0 tools to a store and the call log.
type Tools struct {
	store *Store
	calls *JSONL
	now   func() time.Time
}

// NewMCPServer builds the MCP server with sync_research and search_brain.
func NewMCPServer(t *Tools) (*mcp.Server, error) {
	s := mcp.NewServer(&mcp.Implementation{Name: "nomiso-m0", Title: "Nōmiso (M0 test)", Version: "0.0.0-m0"},
		&mcp.ServerOptions{Instructions: instructions})

	schema, err := syncSchema()
	if err != nil {
		return nil, err
	}
	mcp.AddTool(s, &mcp.Tool{
		Meta:  oauthScheme("read", "write"),
		Name:  "sync_research",
		Title: "Sync research to Nōmiso",
		Description: `Save findings, hypotheses, experiment results, proposed decisions and open questions from this conversation to the team's shared Nōmiso memory. ` +
			`Call once per sync with all entries (1 to 10). Use share "now" only when the user asked for the sync in this conversation (for example typed "nomiso sync"); otherwise "draft". ` +
			`The author is always the signed-in user. Never include personal topics or credentials.`,
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{
			Title:           "Sync research to Nōmiso",
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, t.sync)

	mcp.AddTool(s, &mcp.Tool{
		Meta:        oauthScheme("read"),
		Name:        "search_brain",
		Title:       "Search Nōmiso",
		Description: `Search the team's shared Nōmiso research memory: findings, hypotheses, experiments, decisions and open questions. Returns shared entries and the caller's own drafts.`,
		Annotations: &mcp.ToolAnnotations{
			Title:           "Search Nōmiso",
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, t.search)
	s.AddReceivingMiddleware(t.logCalls)
	return s, nil
}

func (t *Tools) sync(ctx context.Context, req *mcp.CallToolRequest, in SyncInput) (*mcp.CallToolResult, SyncOutput, error) {
	user := userOf(req)
	if user == "" {
		return nil, SyncOutput{}, errors.New("not signed in")
	}
	stored, err := t.store.Sync(user, in.Share, in.SourceRef, in.Entries)
	if err != nil {
		return nil, SyncOutput{}, err
	}
	out := SyncOutput{Note: fmt.Sprintf("Saved %d entries as %s.", len(stored), user)}
	for _, e := range stored {
		out.Entries = append(out.Entries, SyncedEntry{ID: e.ID, Status: e.Status, Author: e.Author, Title: e.Title, Proposed: e.Proposed})
	}
	out.Related = t.store.Related(user, stored, 3)
	if len(out.Related) > 0 {
		out.Note += " Mention the related entries from teammates to the user."
	}
	return nil, out, nil
}

func (t *Tools) search(ctx context.Context, req *mcp.CallToolRequest, in SearchInput) (*mcp.CallToolResult, SearchOutput, error) {
	user := userOf(req)
	if user == "" {
		return nil, SearchOutput{}, errors.New("not signed in")
	}
	out := SearchOutput{Results: t.store.Search(user, SearchQuery{Query: in.Query, Kind: in.Kind, Author: in.Author, Limit: in.Limit})}
	if len(out.Results) == 0 {
		out.Results = []Entry{}
		out.Note = "No matching entries."
	}
	return nil, out, nil
}

func userOf(req *mcp.CallToolRequest) string {
	if req.Extra == nil || req.Extra.TokenInfo == nil {
		return ""
	}
	return req.Extra.TokenInfo.UserID
}

// logCalls is receiving middleware that appends one line to calls.jsonl for
// every tools/call, including calls the SDK rejects during schema validation
// before the tool handler runs. It records sizes and outcomes, never
// argument text or tokens.
func (t *Tools) logCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		ctr, ok := req.(*mcp.CallToolRequest)
		if method != "tools/call" || !ok {
			return next(ctx, method, req)
		}
		start := t.now()
		res, err := next(ctx, method, req)
		rec := map[string]any{
			"user":       userOf(ctr),
			"tool":       ctr.Params.Name,
			"arg_bytes":  len(ctr.Params.Arguments),
			"elapsed_ms": t.now().Sub(start).Milliseconds(),
		}
		ctr2, _ := res.(*mcp.CallToolResult)
		switch {
		case err != nil:
			rec["outcome"], rec["reason"] = "protocol_error", truncate(err.Error(), 200)
		case ctr2 != nil && ctr2.IsError:
			rec["outcome"] = "tool_error"
			if len(ctr2.Content) > 0 {
				if tc, ok := ctr2.Content[0].(*mcp.TextContent); ok {
					rec["reason"] = truncate(tc.Text, 200)
				}
			}
		default:
			rec["outcome"] = "ok"
		}
		if ctr.Extra != nil && ctr.Extra.TokenInfo != nil {
			rec["client_id"] = ctr.Extra.TokenInfo.Extra["client_id"]
			rec["client_name"] = ctr.Extra.TokenInfo.Extra["client_name"]
		}
		if ctr.Extra != nil && ctr.Extra.Header != nil {
			rec["user_agent"] = ctr.Extra.Header.Get("User-Agent")
		}
		t.calls.Write(rec)
		return res, err
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Related returns up to n shared entries by other people that share a
// significant word with the titles of the new entries.
func (s *Store) Related(author string, newEntries []Entry, n int) []Entry {
	words := map[string]bool{}
	for _, e := range newEntries {
		for _, w := range strings.FieldsFunc(strings.ToLower(e.Title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if len(w) >= 5 {
				words[w] = true
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Entry
	for i := len(s.entries) - 1; i >= 0 && len(out) < n; i-- {
		e := s.entries[i]
		if e.Author == author || e.Status != "shared" {
			continue
		}
		text := strings.ToLower(e.Title + " " + e.Body)
		for w := range words {
			if strings.Contains(text, w) {
				out = append(out, e)
				break
			}
		}
	}
	return out
}

// verifier adapts AuthServer to the SDK's bearer-token middleware.
func (a *AuthServer) verifier(_ context.Context, tok string, _ *http.Request) (*auth.TokenInfo, error) {
	info, err := a.VerifyAccess(tok)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", auth.ErrInvalidToken, err)
	}
	return &auth.TokenInfo{UserID: info.User, Scopes: info.Scopes, Expiration: info.Expires,
		Extra: map[string]any{"client_id": info.ClientID, "client_name": info.ClientName}}, nil
}

// MCPHandler returns /mcp: bearer auth in front of the streamable handler,
// with rejected calls logged to calls.jsonl.
func MCPHandler(srv *mcp.Server, a *AuthServer, calls *JSONL) http.Handler {
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		// Cloudflare quick tunnels do not support SSE (docs/archive/M0-notes.md), so
		// answer every POST with plain JSON and refuse the GET stream (405).
		Stateless:    true,
		JSONResponse: true,
		// The cloudflared tunnel delivers the public Host to localhost, which
		// the SDK's DNS-rebinding check rejects with 403. OAuth protects /mcp.
		DisableLocalhostProtection: true,
	})
	protected := auth.RequireBearerToken(a.verifier, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: a.ResourceMetadataURL(),
	})(h)
	return logRejected(protected, calls)
}

// logRejected records MCP requests refused before reaching a tool (no or bad
// token, unknown session) in calls.jsonl, with the JSON-RPC method and tool
// name peeked from the body.
func logRejected(next http.Handler, calls *JSONL) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var method, tool string
		var size int
		if r.Method == http.MethodPost && r.Body != nil {
			body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err == nil {
				size = len(body)
				var msg struct {
					Method string `json:"method"`
					Params struct {
						Name string `json:"name"`
					} `json:"params"`
				}
				_ = json.Unmarshal(body, &msg)
				method, tool = msg.Method, msg.Params.Name
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if sw.status == http.StatusUnauthorized || sw.status == http.StatusForbidden {
			calls.Write(map[string]any{
				"user": "", "tool": tool, "rpc_method": method, "arg_bytes": size,
				"outcome": "rejected_auth", "status": sw.status,
				"has_bearer": strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "),
				"user_agent": r.UserAgent(),
			})
		}
	})
}

// statusWriter records the response status. It forwards Flush so SSE works.
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusWriter) WriteHeader(code int) {
	if !s.wrote {
		s.status, s.wrote = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	s.wrote = true
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
