package oauth

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// The redirect URI allowlist (PRD 9.2). Callbacks from https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md
// section 2, checked 9 Dec 2026:
//   - Claude: https://claude.ai/api/mcp/auth_callback, one URI for web,
//     desktop and mobile (https://claude.com/docs/connectors/building/authentication);
//   - ChatGPT: https://chatgpt.com/connector_platform_oauth_redirect when the
//     server sends iss, otherwise https://chatgpt.com/connector/oauth/{callback_id}
//     (https://developers.openai.com/plugins/build/auth);
//   - loopback on any port, for Claude Code and the future nomiso CLI
//     (RFC 8252 section 7.3; CIMD -03 section 4.2).
//
// Components are compared after parsing, never by prefix, so
// https://claude.ai.evil.example and https://claude.ai@evil.example fail.
const (
	claudeCallback        = "/api/mcp/auth_callback"
	chatgptStableCallback = "/connector_platform_oauth_redirect"
	chatgptCallbackPrefix = "/connector/oauth/"
	maxRedirectLen        = 512
)

// RedirectSources is the CSP form-action source list that covers every
// allowlisted callback. The sign-in page needs it: after a typed code, the
// browser is redirected to the client's callback, and Chrome checks
// form-action against that redirect too ("Firefox 57 doesn't block the
// redirects whereas Chrome 63 does",
// https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Content-Security-Policy/form-action,
// checked 9 Dec 2026).
const RedirectSources = "https://claude.ai https://chatgpt.com http://localhost:* http://127.0.0.1:*"

var callbackIDRE = regexp.MustCompile(`^[A-Za-z0-9_~.-]{1,128}$`)

// AllowedRedirect reports whether raw is on the allowlist.
func AllowedRedirect(raw string) bool {
	if raw == "" || len(raw) > maxRedirectLen || strings.Contains(raw, "#") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawPath != "" {
		return false
	}
	switch u.Scheme {
	case "https":
		if u.RawQuery != "" || u.ForceQuery {
			return false
		}
		switch u.Host { // Host includes any port, so an explicit port fails here
		case "claude.ai":
			return u.Path == claudeCallback
		case "chatgpt.com":
			if u.Path == chatgptStableCallback {
				return true
			}
			id, ok := strings.CutPrefix(u.Path, chatgptCallbackPrefix)
			return ok && callbackIDRE.MatchString(id) && id != "." && id != ".."
		}
		return false
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return false
		}
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return false
			}
		} else if strings.HasSuffix(u.Host, ":") {
			return false
		}
		return u.Path == "" || strings.HasPrefix(u.Path, "/")
	}
	return false
}

func isLoopbackHost(h string) bool { return h == "localhost" || h == "127.0.0.1" }

// isLoopbackRedirect reports whether raw is an allowlisted loopback URI.
func isLoopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && isLoopbackHost(u.Hostname())
}

// redirectRegistered reports whether got matches one of the client's
// registered URIs: an exact string match, except that a loopback URI
// matches on any port (RFC 8252 section 7.3). Claude Code's document lists
// http://localhost/callback and uses a random port.
func redirectRegistered(registered []string, got string) bool {
	for _, want := range registered {
		if got == want {
			return true
		}
		w, err1 := url.Parse(want)
		g, err2 := url.Parse(got)
		if err1 != nil || err2 != nil || w.Scheme != "http" || g.Scheme != "http" {
			continue
		}
		if isLoopbackHost(w.Hostname()) && w.Hostname() == g.Hostname() &&
			w.EscapedPath() == g.EscapedPath() && w.RawQuery == g.RawQuery && w.User == nil && g.User == nil {
			return true
		}
	}
	return false
}
