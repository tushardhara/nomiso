package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

// Without NOMISO_CLIENT_IP_HEADER, the per-IP limits key on the TCP peer,
// which behind the reverse proxy is the proxy for everyone: say so once.
func TestChooseClientIP(t *testing.T) {
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }

	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.3:5000"
	r.Header.Set("X-Forwarded-For", "198.51.100.1")

	if got := chooseClientIP("", logf)(r); got != "172.18.0.3" {
		t.Fatalf("no header configured: client %s, want the peer", got)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "NOMISO_CLIENT_IP_HEADER") || !strings.Contains(logs[0], "server-wide") {
		t.Fatalf("startup warning = %q", logs)
	}

	logs = nil
	if got := chooseClientIP("X-Forwarded-For", logf)(r); got != "198.51.100.1" {
		t.Fatalf("header configured: client %s, want the forwarded address", got)
	}
	if len(logs) != 0 {
		t.Fatalf("warned with the header set: %q", logs)
	}
}
