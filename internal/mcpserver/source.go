package mcpserver

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/store"
)

// claudeCodeClientID is Claude Code's CIMD client_id (docs/M1-notes.md
// section 2). Its host is claude.ai, like the Claude apps', so it is
// checked first.
const claudeCodeClientID = "https://claude.ai/oauth/claude-code-client-metadata"

// sourceOf names where a sync came from (captures.source; the digest shows
// each person's last capture per source). It goes by the OAuth client first,
// whose client_id host (CIMD) or allowlisted redirect URIs (DCR) the server
// has checked, and by the client's name and the User-Agent, which the
// client asserts, only to tell local clients apart:
//
//   - a CLI token: cli;
//   - Claude Code's client_id, or a name or User-Agent saying Claude Code: claude-code;
//   - a name or User-Agent saying Codex: codex;
//   - client_id host or a redirect URI on chatgpt.com: chatgpt;
//   - client_id host or a redirect URI on claude.ai: claude-chat;
//   - anything else, which the redirect allowlist leaves as a loopback
//     client on the person's own machine: cli.
func (t *tools) sourceOf(ctx context.Context, g oauth.Grant, userAgent string) (string, error) {
	if g.Kind == store.KindCLI {
		return "cli", nil
	}
	c, err := t.store.OAuthClientByID(ctx, g.ClientID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	return sourceFor(g.ClientID, c, userAgent), nil
}

func sourceFor(clientID string, c store.OAuthClient, userAgent string) string {
	name, ua := strings.ToLower(c.Name), strings.ToLower(userAgent)
	switch {
	case clientID == claudeCodeClientID || strings.Contains(name, "claude code") || strings.Contains(ua, "claude-code"):
		return "claude-code"
	case strings.Contains(name, "codex") || strings.Contains(ua, "codex"):
		return "codex"
	case onHost(clientID, c.RedirectURIs, "chatgpt.com"):
		return "chatgpt"
	case onHost(clientID, c.RedirectURIs, "claude.ai"):
		return "claude-chat"
	}
	return "cli"
}

// onHost reports whether the client_id or any redirect URI is an https URL
// on host.
func onHost(clientID string, redirects []string, host string) bool {
	for _, raw := range append([]string{clientID}, redirects...) {
		if u, err := url.Parse(raw); err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), host) {
			return true
		}
	}
	return false
}
