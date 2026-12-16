package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// chatReply answers like Ollama's /api/chat with stream false.
func chatReply(done bool, reason, content string) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"model": "test-model-small", "created_at": "2026-12-15T10:00:00Z",
			"message": map[string]any{"role": "assistant", "content": content},
			"done":    done, "done_reason": reason,
			"total_duration": 1, "load_duration": 1, "prompt_eval_count": 120, "prompt_eval_duration": 1,
			"eval_count": 35, "eval_duration": 1,
		})
	}
}

func ollamaErrReply(status int, body string, header map[string]string) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

func testOllama(url string, usage UsageRecorder) (*Ollama, *[]time.Duration) {
	var slept []time.Duration
	var mu sync.Mutex
	o := &Ollama{
		Config: Config{Models: map[JobKind]string{Place: "test-model-small"}},
		Usage:  usage,
		HTTP: HTTP{BaseURL: url, UserAgent: "nomisod/test", Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			slept = append(slept, d)
			mu.Unlock()
			return ctx.Err()
		}},
	}
	return o, &slept
}

func TestOllamaRequestShape(t *testing.T) {
	api, srv := newAPI(t, chatReply(true, "stop", validPlace))
	usage := &memUsage{}
	o, _ := testOllama(srv.URL, usage)
	req := placeRequest(`{"entry": {"id": 412, "title": "Cache hit rate"}, "threads": []}`)
	req.MaxTokens = 2000
	out, u, err := o.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"thread_id":7,"links":[{"entry_id":412,"relation":"supports","note":"same finding"}]}` {
		t.Fatalf("output = %s", out)
	}
	if u != (Usage{Model: "test-model-small", InTokens: 120, OutTokens: 35}) {
		t.Fatalf("usage = %+v", u)
	}
	if got := usage.all(); !reflect.DeepEqual(got, []string{"place test-model-small 120 35"}) {
		t.Errorf("usage rows = %v", got)
	}
	call := api.call(0)
	if call.path != "/api/chat" || call.header.Get("Authorization") != "" || call.header.Get("User-Agent") != "nomisod/test" {
		t.Errorf("path %s, headers %v", call.path, call.header)
	}
	var keys []string
	for k := range call.body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"format", "messages", "model", "options", "stream"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("body fields = %v, want %v", keys, want)
	}
	if call.body["model"] != "test-model-small" || call.body["stream"] != false ||
		!reflect.DeepEqual(call.body["options"], map[string]any{"num_predict": 2000.0, "num_ctx": 4096.0}) {
		t.Errorf("model, stream, options = %v, %v, %v", call.body["model"], call.body["stream"], call.body["options"])
	}
	if !reflect.DeepEqual(call.body["format"], wireOf(t, req.Schema)) {
		t.Errorf("format = %v", call.body["format"])
	}
	msgs := call.body["messages"].([]any)
	sys, user := msgs[0].(map[string]any), msgs[1].(map[string]any)
	if len(msgs) != 2 || sys["role"] != "system" || !strings.HasPrefix(sys["content"].(string), "Place the entry in a thread.\n\n") ||
		strings.Contains(sys["content"].(string), "Cache hit rate") || user["role"] != "user" ||
		user["content"] != "<data>\n"+`{"entry":{"id":412,"title":"Cache hit rate"},"threads":[]}`+"\n</data>" {
		t.Errorf("messages = %v", msgs)
	}
}

// num_ctx grows with the prompt and the output allowance, in powers of two
// from 4096 to 65536.
func TestOllamaContext(t *testing.T) {
	for _, c := range []struct{ bytes, out, want int }{
		{0, 0, 4096}, {1000, 2000, 4096}, {12_000, 0, 4096}, {12_300, 100, 8192},
		{24_000, 4000, 16384}, {56_000 + 4000, 8000, 32768}, {1 << 20, 16000, 65536},
	} {
		if got := ollamaContext(c.bytes, c.out); got != c.want {
			t.Errorf("ollamaContext(%d, %d) = %d, want %d", c.bytes, c.out, got, c.want)
		}
	}
}

// A prompt the server cut to its window is rejected, not answered from the
// half it read.
func TestOllamaCutPromptRejected(t *testing.T) {
	_, srv := newAPI(t, chatReply(true, "stop", validPlace)) // prompt_eval_count 120
	usage := &memUsage{}
	o, _ := testOllama(srv.URL, usage)
	big := `{"entry":{"id":1,"body":"` + strings.Repeat("word ", 2000) + `"}}`
	_, u, err := o.Complete(context.Background(), placeRequest(big))
	if !errors.Is(err, ErrBadOutput) || !strings.Contains(err.Error(), "cut to the model's context window") {
		t.Fatalf("err = %v", err)
	}
	if u.InTokens != 120 || len(usage.all()) != 1 {
		t.Fatalf("usage = %+v, rows %v: a cut call is still recorded", u, usage.all())
	}
}

func TestOllamaRejectsBadOutput(t *testing.T) {
	for name, c := range map[string]struct {
		reply  reply
		reason string
	}{
		"schema mismatch": {chatReply(true, "stop", `{"thread_id": 7}`), "does not match the schema"},
		"not JSON":        {chatReply(true, "stop", "Sure! Here it is."), "not valid JSON"},
		"cut off":         {chatReply(true, "length", `{"thread_id": 7, "li`), "cut off at num_predict"},
		"unloaded":        {chatReply(true, "unload", ""), `stopped early (done_reason "unload")`},
		"not done":        {chatReply(false, "", validPlace), "not done"},
		"empty":           {chatReply(true, "stop", " "), "no text"},
	} {
		t.Run(name, func(t *testing.T) {
			_, srv := newAPI(t, c.reply)
			usage := &memUsage{}
			o, _ := testOllama(srv.URL, usage)
			out, _, err := o.Complete(context.Background(), placeRequest(`{"entry":1}`))
			if !errors.Is(err, ErrBadOutput) || out != nil || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("out, err = %s, %v; want %q", out, err, c.reason)
			}
			if len(usage.all()) != 1 {
				t.Errorf("usage rows = %v, want 1", usage.all())
			}
		})
	}
}

// Both error forms; 503 (queue full) and 429 are retried, 404 (no such
// model) is not.
func TestOllamaErrors(t *testing.T) {
	api, srv := newAPI(t,
		ollamaErrReply(503, `{"error": "server busy, please try again.  maximum pending requests exceeded"}`, nil),
		ollamaErrReply(429, `{"error": {"message": "slow down", "type": "rate_limit_error"}}`, map[string]string{"Retry-After": "4"}),
		chatReply(true, "stop", validPlace),
	)
	o, slept := testOllama(srv.URL, &memUsage{})
	if _, _, err := o.Complete(context.Background(), placeRequest(`{"entry":1}`)); err != nil {
		t.Fatal(err)
	}
	if api.count() != 3 || !reflect.DeepEqual(*slept, []time.Duration{500 * time.Millisecond, 4 * time.Second}) {
		t.Fatalf("calls %d, slept %v", api.count(), *slept)
	}

	_, srv = newAPI(t, ollamaErrReply(404, `{"error": "model 'test-model-small' not found"}`, nil))
	o, slept = testOllama(srv.URL, &memUsage{})
	_, _, err := o.Complete(context.Background(), placeRequest(`{"entry":1}`))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 404 || apiErr.Message() != "model 'test-model-small' not found" || len(*slept) != 0 {
		t.Fatalf("err = %v, slept %v", err, *slept)
	}
	if err.Error() != "llm: Ollama API returned 404" {
		t.Fatalf("Error() = %q", err.Error())
	}
}

// A response with no counts is counted at its reservation.
func TestOllamaMissingCountsUseReservation(t *testing.T) {
	_, srv := newAPI(t, func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": validPlace}, "done": true, "done_reason": "stop"})
	})
	o, _ := testOllama(srv.URL, &memUsage{})
	req := placeRequest(`{"entry":1}`)
	_, u, err := o.Complete(context.Background(), req)
	if err != nil || u.InTokens+u.OutTokens != Reservation(req) {
		t.Fatalf("usage %+v, err %v, reservation %d", u, err, Reservation(req))
	}
}
