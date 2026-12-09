package main

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tushardhara/nomiso/internal/llm"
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

type noUsage struct{}

func (noUsage) RecordLLMUsage(context.Context, string, string, int64, int64) error { return nil }

// The key decides; the replaying fake only on its explicit flag; otherwise
// nothing is sent. The log says which, and never shows the key.
func TestChooseLLM(t *testing.T) {
	const key = "nomiso-test-api-key-8d27"
	for name, c := range map[string]struct {
		env  map[string]string
		want string // type of the result
		log  string
	}{
		"key": {map[string]string{"ANTHROPIC_API_KEY": key, "NOMISO_LLM_MODEL_PLACE": "test-model-small",
			"NOMISO_DEV_LLM_REPLAY": "/tmp/recordings"}, "*llm.Claude",
			"llm: Claude API configured; models place=test-model-small; no model for extract, refresh, review, digest"},
		"dev flag": {map[string]string{"NOMISO_DEV_LLM_REPLAY": "/tmp/recordings"}, "*llm.Fake",
			"llm: development mode, replaying recorded outputs from /tmp/recordings"},
		"nothing": {map[string]string{"NOMISO_LLM_MODEL_PLACE": "test-model-small"}, "llm.Disabled",
			"llm: ANTHROPIC_API_KEY not set"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs []string
			logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
			got := chooseLLM(func(k string) string { return c.env[k] }, noUsage{}, logf)
			if typ := fmt.Sprintf("%T", got); typ != c.want {
				t.Fatalf("chose %s, want %s", typ, c.want)
			}
			if len(logs) != 1 || !strings.HasPrefix(logs[0], c.log) {
				t.Fatalf("log = %q, want it to start %q", logs, c.log)
			}
			for _, l := range logs {
				if strings.Contains(l, key) {
					t.Fatalf("key logged: %s", l)
				}
			}
			if strings.Contains(fmt.Sprintf("%v %+v %#v", got, got, got), key) {
				t.Fatal("key printed with the client")
			}
		})
	}

	// Disabled sends nothing.
	d := chooseLLM(func(string) string { return "" }, noUsage{}, func(string, ...any) {})
	if _, _, err := d.Complete(context.Background(), llm.Request{}); !errors.Is(err, llm.ErrNotConfigured) {
		t.Fatalf("Disabled: err = %v", err)
	}
}
