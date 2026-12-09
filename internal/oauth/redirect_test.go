package oauth

import (
	"strings"
	"testing"
)

func TestAllowedRedirect(t *testing.T) {
	cases := map[string]bool{
		"https://claude.ai/api/mcp/auth_callback":                         true,
		"https://chatgpt.com/connector_platform_oauth_redirect":           true,
		"https://chatgpt.com/connector/oauth/abc_123-XYZ":                 true,
		"http://127.0.0.1:53682/callback":                                 true,
		"http://localhost:8765/cb":                                        true,
		"http://localhost/callback":                                       true,
		"http://127.0.0.1/callback":                                       true,
		"http://localhost:1/":                                             true,
		"http://localhost:1":                                              true,
		"http://localhost:8765/cb?x=1":                                    true,
		"https://claude.ai.evil.example/api/mcp/auth_callback":            false,
		"https://claude.ai@evil.example/api/mcp/auth_callback":            false,
		"https://evil.example@claude.ai/api/mcp/auth_callback":            false,
		"https://claude.ai:443/api/mcp/auth_callback":                     false,
		"https://claude.ai/api/mcp/auth_callback?x=1":                     false,
		"https://claude.ai/api/mcp/auth_callback?":                        false,
		"https://claude.ai/api/mcp/auth_callback#x":                       false,
		"https://claude.ai/api/mcp/auth_callback/":                        false,
		"https://claude.ai/api/mcp/../mcp/auth_callback":                  false,
		"https://claude.ai/api/mcp/auth%5Fcallback":                       false,
		"https://CLAUDE.AI/api/mcp/auth_callback":                         false,
		"http://claude.ai/api/mcp/auth_callback":                          false,
		"https://claude.com/api/mcp/auth_callback":                        false,
		"https://chatgpt.com/connector/oauth/":                            false,
		"https://chatgpt.com/connector/oauth/a/b":                         false,
		"https://chatgpt.com/connector/oauth/../x":                        false,
		"https://chatgpt.com/connector/oauth/..":                          false,
		"https://chatgpt.com/connector/oauth/%2e%2e":                      false,
		"https://chatgpt.com/connector/oauth/" + strings.Repeat("a", 129): false,
		"https://chatgpt.com/connector_platform_oauth_redirect?x":         false,
		"https://evil.example/callback":                                   false,
		"http://localhost.evil.example/cb":                                false,
		"http://127.0.0.1.evil.example/cb":                                false,
		"http://[::1]:8080/cb":                                            false,
		"http://10.0.0.1:8080/cb":                                         false,
		"https://localhost:8080/cb":                                       false,
		"http://localhost:0/cb":                                           false,
		"http://localhost:99999/cb":                                       false,
		"http://localhost:/cb":                                            false,
		"http://user@localhost:8080/cb":                                   false,
		"http://localhost:8080/cb#frag":                                   false,
		"javascript:alert(1)":                                             false,
		"claude.ai/api/mcp/auth_callback":                                 false,
		"":                                                                false,
	}
	for raw, want := range cases {
		if got := AllowedRedirect(raw); got != want {
			t.Errorf("AllowedRedirect(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestRedirectRegistered(t *testing.T) {
	reg := []string{"https://claude.ai/api/mcp/auth_callback", "http://localhost/callback", "http://127.0.0.1:9000/cb"}
	cases := map[string]bool{
		"https://claude.ai/api/mcp/auth_callback":               true,
		"http://localhost:53682/callback":                       true, // loopback: any port
		"http://localhost/callback":                             true,
		"http://127.0.0.1:1234/cb":                              true,
		"http://localhost:53682/other":                          false, // path must match
		"http://127.0.0.1:53682/callback":                       false, // host must match
		"http://localhost:53682/callback?x=1":                   false,
		"https://chatgpt.com/connector_platform_oauth_redirect": false,
	}
	for got, want := range cases {
		if ok := redirectRegistered(reg, got); ok != want {
			t.Errorf("redirectRegistered(%q) = %v, want %v", got, ok, want)
		}
	}
}

func TestDisplay(t *testing.T) {
	cases := []struct {
		c        client
		redirect string
		want     string
	}{
		{client{name: "ChatGPT", cimd: true, host: "chatgpt.com"}, chatgptCB, "ChatGPT (client: chatgpt.com, returns to: chatgpt.com)"},
		// Claims to be ChatGPT from another host: both hosts show it.
		{client{name: "ChatGPT", cimd: true, host: "evil.example"}, chatgptCB, "ChatGPT (client: evil.example, returns to: chatgpt.com)"},
		{client{name: "Claude Code", cimd: true, host: "claude.ai"}, "http://localhost:1/cb", "Claude Code (client: claude.ai, returns to: an app on this computer)"},
		{client{name: "Claude"}, claudeCB, "Claude (claude.ai)"},
		{client{name: ""}, claudeCB, "claude.ai"},
		{client{name: "nomiso"}, "http://127.0.0.1:5/cb", "nomiso (returning to an app on this computer)"},
		{client{name: "A\x00very\n\tlong " + strings.Repeat("name", 20), cimd: true, host: "x.example"}, claudeCB,
			"A very long " + strings.Repeat("name", 7) + "…" + " (client: x.example, returns to: claude.ai)"},
		// A right-to-left override would make the hosts after it read
		// backwards; zero-width characters hide inside the name.
		{client{name: "Chat" + u(0x200B) + "GPT" + u(0x202E), cimd: true, host: "evil.example"}, chatgptCB,
			"ChatGPT (client: evil.example, returns to: chatgpt.com)"},
		{client{name: u(0x200B, 0x2066, 0x3164), cimd: true, host: "evil.example"}, chatgptCB,
			"client: evil.example, returns to: chatgpt.com"},
	}
	for _, tc := range cases {
		if got := tc.c.display(tc.redirect); got != tc.want {
			t.Errorf("display(%+v, %s) = %q, want %q", tc.c, tc.redirect, got, tc.want)
		}
	}
}

// u spells out code points, so that no invisible character sits in this
// file as itself.
func u(rs ...rune) string { return string(rs) }

func TestCleanName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ChatGPT", "ChatGPT"},
		{"Chat" + u(0x200B) + "GPT", "ChatGPT"},               // zero-width space
		{"Chat" + u(0x200C, 0x200D) + "GPT", "ChatGPT"},       // zero-width non-joiner and joiner
		{u(0x202E) + "TPGtahC", "TPGtahC"},                    // right-to-left override
		{"Claude" + u(0x2066) + " x" + u(0x2069), "Claude x"}, // bidi isolates
		{u(0xFEFF) + "Claude", "Claude"},                      // byte order mark
		{"Claude" + u(0xE0041, 0xE007F), "Claude"},            // tag characters
		{"Claude" + u(0x00AD) + "Code", "ClaudeCode"},         // soft hyphen
		{"Claude" + u(0x3164) + "Code", "ClaudeCode"},         // Hangul filler, renders blank
		{"Claude" + u(0xFE0F), "Claude"},                      // variation selector
		{"Claude" + u(0xE01EF), "Claude"},                     // variation selector supplement
		{"Claude" + u(0xE000), "Claude"},                      // private use
		{"A\x00very\n\tlong", "A very long"},                  // controls separate words, as before
		{"Claude" + u(0x2028) + "Code", "Claude Code"},        // line separator is space
		{"  Claude   Code  ", "Claude Code"},
		{"Clau" + u(0x0301) + "de", "Clau" + u(0x0301) + "de"}, // a visible combining mark stays
		{u(0x200B, 0x200B), ""},
		{strings.Repeat(u(0x200B)+"ab", 30), strings.Repeat("ab", 20) + "…"}, // capped after stripping
	}
	for _, tc := range cases {
		if got := cleanName(tc.in); got != tc.want {
			t.Errorf("cleanName(%+q) = %+q, want %+q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeScope(t *testing.T) {
	cases := map[string]string{
		"":                          "read write",
		"read":                      "read",
		"write read":                "read write",
		"read write offline_access": "offline_access read write",
		"offline_access":            "offline_access read write",
		"admin openid":              "read write",
		"read read":                 "read",
	}
	for in, want := range cases {
		if got := normalizeScope(in); got != want {
			t.Errorf("normalizeScope(%q) = %q, want %q", in, got, want)
		}
	}
}
