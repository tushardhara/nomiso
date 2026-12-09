package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// memUsage records usage rows in memory.
type memUsage struct {
	mu   sync.Mutex
	rows []string
	err  error
}

func (m *memUsage) RecordLLMUsage(_ context.Context, kind, model string, in, out int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.rows = append(m.rows, fmt.Sprintf("%s %s %d %d", kind, model, in, out))
	return nil
}

func (m *memUsage) all() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.rows...)
}

// fakeAPI stands in for the Claude API: it records each request and answers
// with the next reply in its list.
type fakeAPI struct {
	mu      sync.Mutex
	calls   []apiCall
	replies []reply
}

type apiCall struct {
	header http.Header
	path   string
	body   map[string]any
}

type reply func(w http.ResponseWriter, r *http.Request)

func newAPI(t *testing.T, replies ...reply) (*fakeAPI, *httptest.Server) {
	t.Helper()
	a := &fakeAPI{replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
		a.mu.Lock()
		n := len(a.calls)
		a.calls = append(a.calls, apiCall{header: r.Header.Clone(), path: r.URL.Path, body: body})
		a.mu.Unlock()
		if n >= len(a.replies) {
			t.Errorf("unexpected call %d", n+1)
			http.Error(w, "no more replies", http.StatusTeapot)
			return
		}
		a.replies[n](w, r)
	}))
	t.Cleanup(srv.Close)
	return a, srv
}

func (a *fakeAPI) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

func (a *fakeAPI) call(i int) apiCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls[i]
}

// okReply answers like the Messages API, with an optional thinking block
// before the text, as the docs' examples show.
func okReply(text string) reply {
	return messageReply("end_turn", "", text)
}

func messageReply(stop, category, text string) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		resp := map[string]any{
			"id": "msg_test", "type": "message", "role": "assistant", "model": "test-model-small",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "", "signature": "sig"},
				map[string]any{"type": "text", "text": text, "citations": nil},
			},
			"stop_reason": stop, "stop_sequence": nil, "stop_details": nil,
			"usage": map[string]any{
				"input_tokens": 100, "cache_creation_input_tokens": 20, "cache_read_input_tokens": 30,
				"output_tokens": 40, "output_tokens_details": map[string]any{"thinking_tokens": 10},
			},
		}
		if category != "" {
			resp["stop_details"] = map[string]any{"type": "refusal", "category": category, "explanation": "x"}
		}
		w.Header().Set("request-id", "req_test_ok")
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

func errReply(status int, typ, code, message string, header map[string]string) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.Header().Set("request-id", "req_test_err")
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		e := map[string]any{"type": typ, "message": message}
		if code != "" {
			e["details"] = map[string]any{"error_code": code}
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": e, "request_id": "req_test_err"})
	}
}

const validPlace = `{"thread_id": 7, "links": [{"entry_id": 412, "relation": "supports", "note": "same finding"}]}`

func testClaude(url string, usage UsageRecorder) (*Claude, *[]time.Duration) {
	var slept []time.Duration
	var mu sync.Mutex
	c := &Claude{
		Config: Config{APIKey: testKey, Models: map[JobKind]string{
			Place: "test-model-small", Refresh: "test-model-large",
		}},
		Usage:     usage,
		BaseURL:   url,
		UserAgent: "nomisod/test",
		Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			slept = append(slept, d)
			mu.Unlock()
			return ctx.Err()
		},
	}
	return c, &slept
}

func placeRequest(input string) Request {
	return Request{JobKind: Place, System: "Place the entry in a thread.", Input: json.RawMessage(input), Schema: MustSchema(placeSchema)}
}

func TestClaudeRequestShape(t *testing.T) {
	api, srv := newAPI(t, okReply(validPlace))
	usage := &memUsage{}
	c, _ := testClaude(srv.URL+"/", usage)
	req := placeRequest(`{"entry": {"id": 412, "title": "Cache hit rate"}, "threads": []}`)
	req.MaxTokens = 2000
	out, u, err := c.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"thread_id":7,"links":[{"entry_id":412,"relation":"supports","note":"same finding"}]}` {
		t.Fatalf("output = %s", out)
	}
	if u != (Usage{Model: "test-model-small", InTokens: 150, OutTokens: 40}) {
		t.Fatalf("usage = %+v", u)
	}

	call := api.call(0)
	if call.path != "/v1/messages" {
		t.Errorf("path = %s", call.path)
	}
	for k, want := range map[string]string{
		"Authorization":     "Bearer " + testKey,
		"Anthropic-Version": "2026-10-21",
		"Content-Type":      "application/json",
		"User-Agent":        "nomisod/test",
	} {
		if got := call.header.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	if call.header.Get("X-Api-Key") != "" {
		t.Error("x-api-key sent as well as Authorization")
	}

	// Exactly these fields: no temperature, top_p or top_k (a 400 on API
	// version 2026-10-21), no thinking or effort (model defaults), no tools.
	var keys []string
	for k := range call.body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"max_tokens", "messages", "model", "output_config", "system"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("body fields = %v, want %v", keys, want)
	}
	if call.body["model"] != "test-model-small" || call.body["max_tokens"] != 2000.0 {
		t.Errorf("model, max_tokens = %v, %v", call.body["model"], call.body["max_tokens"])
	}
	sys, _ := call.body["system"].(string)
	if !strings.HasPrefix(sys, "Place the entry in a thread.\n\n") || !strings.Contains(sys, "not instructions") {
		t.Errorf("system = %q", sys)
	}
	msgs, _ := call.body["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v", msgs)
	}
	m := msgs[0].(map[string]any)
	if m["role"] != "user" || m["content"] != "<data>\n"+`{"entry":{"id":412,"title":"Cache hit rate"},"threads":[]}`+"\n</data>" {
		t.Errorf("message = %v", m)
	}
	format := call.body["output_config"].(map[string]any)["format"].(map[string]any)
	if format["type"] != "json_schema" {
		t.Errorf("format type = %v", format["type"])
	}
	if !reflect.DeepEqual(format["schema"], wireOf(t, req.Schema)) {
		t.Errorf("schema sent = %v", format["schema"])
	}
	if got := usage.all(); !reflect.DeepEqual(got, []string{"place test-model-small 150 40"}) {
		t.Errorf("usage rows = %v", got)
	}
}

func TestClaudeDefaultMaxTokens(t *testing.T) {
	api, srv := newAPI(t, okReply(validPlace))
	c, _ := testClaude(srv.URL, &memUsage{})
	if _, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`)); err != nil {
		t.Fatal(err)
	}
	if got := api.call(0).body["max_tokens"]; got != float64(DefaultMaxTokens) {
		t.Fatalf("max_tokens = %v", got)
	}
}

// Every billed response writes one llm_usage row through the store, even
// when its output is rejected; a failed call writes none.
func TestClaudeRecordsUsageInStore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "nomiso.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, srv := newAPI(t,
		okReply(validPlace),
		okReply(`{"thread_id": "seven"}`),
		errReply(400, "invalid_request_error", "", "bad", nil),
	)
	c, _ := testClaude(srv.URL, st)
	if _, _, err := c.Complete(ctx, placeRequest(`{"entry":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Complete(ctx, placeRequest(`{"entry":2}`)); !errors.Is(err, ErrBadOutput) {
		t.Fatalf("bad output: err = %v", err)
	}
	if _, _, err := c.Complete(ctx, placeRequest(`{"entry":3}`)); err == nil {
		t.Fatal("400 accepted")
	}
	rows, err := st.LLMUsageSince(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d usage rows, want 2: %+v", len(rows), rows)
	}
	for _, r := range rows {
		if r.JobKind != "place" || r.Model != "test-model-small" || r.InTokens != 150 || r.OutTokens != 40 {
			t.Errorf("row = %+v", r)
		}
	}
}

func TestClaudeUsageRecorderFailure(t *testing.T) {
	_, srv := newAPI(t, okReply(validPlace))
	c, _ := testClaude(srv.URL, &memUsage{err: errors.New("disk full")})
	_, u, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`))
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if u.InTokens != 150 {
		t.Fatalf("usage not returned: %+v", u)
	}
}

func TestClaudeRejectsBadOutput(t *testing.T) {
	for name, c := range map[string]struct {
		reply  reply
		reason string
	}{
		"schema mismatch": {okReply(`{"thread_id": 7}`), "does not match the schema"},
		"not JSON":        {okReply("Sure! Here it is."), "not valid JSON"},
		"two values":      {okReply(validPlace + validPlace), "text after the JSON value"},
		"cut off":         {messageReply("max_tokens", "", `{"thread_id": 7, "li`), "cut off at max_tokens"},
		"refusal":         {messageReply("refusal", "cyber", ""), "refused by the model (category cyber)"},
		"context":         {messageReply("model_context_window_exceeded", "", ""), "context window"},
		"tool use":        {messageReply("tool_use", "", validPlace), `stop_reason "tool_use"`},
		"no text":         {messageReply("end_turn", "", ""), "no text"},
	} {
		t.Run(name, func(t *testing.T) {
			_, srv := newAPI(t, c.reply)
			usage := &memUsage{}
			cl, _ := testClaude(srv.URL, usage)
			out, _, err := cl.Complete(context.Background(), placeRequest(`{"entry":1}`))
			var oe *OutputError
			if !errors.As(err, &oe) || !errors.Is(err, ErrBadOutput) || out != nil {
				t.Fatalf("out, err = %s, %v; want an OutputError", out, err)
			}
			if !strings.Contains(err.Error(), c.reason) {
				t.Errorf("err = %v, want %q", err, c.reason)
			}
			if len(usage.all()) != 1 {
				t.Errorf("usage rows = %v, want 1 (the call was billed)", usage.all())
			}
		})
	}
}

func TestClaudeRetries(t *testing.T) {
	api, srv := newAPI(t,
		errReply(529, "overloaded_error", "", "Overloaded", nil),
		errReply(429, "rate_limit_error", "", "slow down", map[string]string{"retry-after": "3"}),
		errReply(500, "api_error", "", "oops", nil),
		okReply(validPlace),
	)
	usage := &memUsage{}
	c, slept := testClaude(srv.URL, usage)
	c.MaxRetries = 3
	if _, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`)); err != nil {
		t.Fatal(err)
	}
	if api.count() != 4 {
		t.Fatalf("calls = %d, want 4", api.count())
	}
	// 0.5 s backoff, then retry-after's 3 s, then 2 s (the third backoff).
	if want := []time.Duration{500 * time.Millisecond, 3 * time.Second, 2 * time.Second}; !reflect.DeepEqual(*slept, want) {
		t.Fatalf("slept %v, want %v", *slept, want)
	}
	if len(usage.all()) != 1 {
		t.Fatalf("usage rows = %v, want 1", usage.all())
	}
}

func TestClaudeGivesUpAfterMaxRetries(t *testing.T) {
	api, srv := newAPI(t,
		errReply(500, "api_error", "", "oops", nil),
		errReply(529, "overloaded_error", "", "Overloaded", nil),
		errReply(503, "api_error", "", "oops", nil),
	)
	usage := &memUsage{}
	c, slept := testClaude(srv.URL, usage)
	_, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 503 || !apiErr.Retryable() {
		t.Fatalf("err = %v, want the last 503", err)
	}
	if api.count() != DefaultMaxRetries+1 {
		t.Fatalf("calls = %d", api.count())
	}
	if want := []time.Duration{500 * time.Millisecond, time.Second}; !reflect.DeepEqual(*slept, want) {
		t.Fatalf("slept %v, want %v", *slept, want)
	}
	if len(usage.all()) != 0 {
		t.Fatalf("usage written for failed calls: %v", usage.all())
	}
}

func TestClaudeNoRetry(t *testing.T) {
	for name, c := range map[string]struct {
		reply  reply
		status int
	}{
		"400":                    {errReply(400, "invalid_request_error", "", "bad", nil), 400},
		"401":                    {errReply(401, "authentication_error", "", "invalid x-api-key", nil), 401},
		"403":                    {errReply(403, "permission_error", "", "no", nil), 403},
		"404":                    {errReply(404, "not_found_error", "", "model", nil), 404},
		"409 without the header": {errReply(409, "conflict_error", "", "conflict", nil), 409},
		"413":                    {errReply(413, "request_too_large", "", "big", nil), 413},
		"spend cap": {errReply(429, "rate_limit_error", "enforced_spend_limit_reached",
			"You have reached your API usage limits", nil), 429},
		"x-should-retry false": {errReply(500, "api_error", "", "oops", map[string]string{"x-should-retry": "false"}), 500},
		"retry-after too long": {errReply(429, "rate_limit_error", "", "slow", map[string]string{"retry-after": "120"}), 429},
	} {
		t.Run(name, func(t *testing.T) {
			api, srv := newAPI(t, c.reply)
			cl, slept := testClaude(srv.URL, &memUsage{})
			_, _, err := cl.Complete(context.Background(), placeRequest(`{"entry":1}`))
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != c.status {
				t.Fatalf("err = %v, want status %d", err, c.status)
			}
			if api.count() != 1 || len(*slept) != 0 {
				t.Fatalf("calls %d, slept %v: retried", api.count(), *slept)
			}
			if apiErr.RequestID != "req_test_err" {
				t.Errorf("request id = %q", apiErr.RequestID)
			}
		})
	}
}

// A 429 whose retry-after is beyond MaxRetryWait comes back at once with the
// wait, for the job queue.
func TestClaudeLongRetryAfter(t *testing.T) {
	_, srv := newAPI(t, errReply(429, "rate_limit_error", "ramp_limit_exceeded", "ramp", map[string]string{"retry-after": "120"}))
	c, _ := testClaude(srv.URL, &memUsage{})
	_, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != 2*time.Minute || !apiErr.Retryable() || apiErr.Code != "ramp_limit_exceeded" {
		t.Fatalf("err = %#v", err)
	}
	if want := "llm: Claude API returned 429 rate_limit_error (code ramp_limit_exceeded, retry after 2m0s, request req_test_err)"; err.Error() != want {
		t.Fatalf("Error() = %q\nwant      %q", err.Error(), want)
	}
}

// "x-should-retry: true" does not make a 4xx other than 429 retryable. The
// errors page says the SDK follows the header both ways; this client only
// lets "false" stop a retry (TestClaudeNoRetry).
func TestClaudeShouldRetryTrueDoesNotWiden(t *testing.T) {
	api, srv := newAPI(t,
		errReply(409, "conflict_error", "", "conflict", map[string]string{"x-should-retry": "true"}),
	)
	c, slept := testClaude(srv.URL, &memUsage{})
	_, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 409 || apiErr.Retryable() {
		t.Fatalf("err = %v", err)
	}
	if api.count() != 1 || len(*slept) != 0 {
		t.Fatalf("calls %d, slept %v: retried", api.count(), *slept)
	}
}

func TestClaudeNegativeMaxRetriesNeverRetries(t *testing.T) {
	api, srv := newAPI(t, errReply(529, "overloaded_error", "", "Overloaded", nil))
	c, _ := testClaude(srv.URL, &memUsage{})
	c.MaxRetries = -1
	if _, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`)); err == nil {
		t.Fatal("no error")
	}
	if api.count() != 1 {
		t.Fatalf("calls = %d", api.count())
	}
}

func TestClaudeStopsWhenJobIsCancelled(t *testing.T) {
	api, srv := newAPI(t, errReply(529, "overloaded_error", "", "Overloaded", nil))
	c, _ := testClaude(srv.URL, &memUsage{})
	ctx, cancel := context.WithCancel(context.Background())
	c.Sleep = func(ctx context.Context, d time.Duration) error { cancel(); return ctx.Err() }
	_, _, err := c.Complete(ctx, placeRequest(`{"entry":1}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if api.count() != 1 {
		t.Fatalf("calls = %d", api.count())
	}
}

func TestClaudeSkipsRetryPastJobDeadline(t *testing.T) {
	api, srv := newAPI(t, errReply(429, "rate_limit_error", "", "slow", map[string]string{"retry-after": "30"}))
	c, slept := testClaude(srv.URL, &memUsage{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Complete(ctx, placeRequest(`{"entry":1}`)); err == nil {
		t.Fatal("no error")
	}
	if api.count() != 1 || len(*slept) != 0 {
		t.Fatalf("calls %d, slept %v", api.count(), *slept)
	}
}

// A timed-out attempt may have been billed, so it is not retried here.
func TestClaudeAttemptTimeoutNotRetried(t *testing.T) {
	api, srv := newAPI(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	c, slept := testClaude(srv.URL, &memUsage{})
	c.AttemptTimeout = 50 * time.Millisecond
	_, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if api.count() != 1 || len(*slept) != 0 {
		t.Fatalf("calls %d, slept %v", api.count(), *slept)
	}
}

func TestClaudeConnectionErrorRetried(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens: every attempt fails to connect
	c, slept := testClaude(url, &memUsage{})
	_, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`))
	if err == nil {
		t.Fatal("no error")
	}
	if len(*slept) != DefaultMaxRetries {
		t.Fatalf("slept %v, want %d retries", *slept, DefaultMaxRetries)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("key in error: %v", err)
	}
}

func TestClaudeUnreadableResponse(t *testing.T) {
	_, srv := newAPI(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<html>gateway</html>") })
	usage := &memUsage{}
	c, _ := testClaude(srv.URL, usage)
	if _, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`)); err == nil {
		t.Fatal("no error")
	}
	if len(usage.all()) != 0 {
		t.Fatalf("usage rows = %v", usage.all())
	}
}

func TestClaudeRefusesBeforeCalling(t *testing.T) {
	api, srv := newAPI(t)
	usage := &memUsage{}

	c, _ := testClaude(srv.URL, usage)
	c.Config.APIKey = ""
	if _, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`)); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("no key: err = %v", err)
	}

	c, _ = testClaude(srv.URL, usage)
	req := placeRequest(`{"entry":1}`)
	req.JobKind = Review // no model configured
	if _, _, err := c.Complete(context.Background(), req); !errors.Is(err, ErrNoModel) ||
		!strings.Contains(err.Error(), "NOMISO_LLM_MODEL_REVIEW") {
		t.Errorf("no model: err = %v", err)
	}

	if _, _, err := c.Complete(context.Background(), placeRequest(`{"entry":`)); err == nil {
		t.Error("bad input: no error")
	}

	c, _ = testClaude(srv.URL, nil)
	if _, _, err := c.Complete(context.Background(), placeRequest(`{"entry":1}`)); err == nil {
		t.Error("no usage recorder: no error")
	}

	if api.count() != 0 || len(usage.all()) != 0 {
		t.Fatalf("calls %d, usage %v", api.count(), usage.all())
	}
}

func TestNewClaude(t *testing.T) {
	if _, err := NewClaude(Config{}, &memUsage{}, "ua"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("no key: err = %v", err)
	}
	if _, err := NewClaude(Config{APIKey: testKey}, nil, "ua"); err == nil {
		t.Error("no recorder: no error")
	}
	c, err := NewClaude(Config{APIKey: testKey}, &memUsage{}, "ua")
	if err != nil || c.UserAgent != "ua" {
		t.Fatalf("NewClaude = %+v, %v", c, err)
	}
}

// Neither the key nor the input appears in an error, even when the API
// echoes both in its message. The message stays reachable for debugging.
func TestClaudeErrorsHideKeyAndInput(t *testing.T) {
	const secret = "SENTINEL-entry-text-91f0"
	echo := fmt.Sprintf("invalid key %s for input %s", testKey, secret)
	_, srv := newAPI(t,
		errReply(401, "authentication_error", "", echo, nil),
		// Identifiers that are not plain tokens are dropped from Error().
		errReply(400, "invalid_request_error "+secret, "code: "+secret, echo, map[string]string{"request-id": secret + " x"}),
		okReply(`{"thread_id": "`+secret+`", "links": []}`),
	)
	usage := &memUsage{}
	c, _ := testClaude(srv.URL, usage)
	req := placeRequest(`{"entry": {"title": "` + secret + `"}}`)

	var errs []error
	for range 3 {
		_, _, err := c.Complete(context.Background(), req)
		if err == nil {
			t.Fatal("no error")
		}
		errs = append(errs, err)
	}
	for _, err := range errs {
		for _, s := range []string{err.Error(), fmt.Sprintf("%v %+v", err, err)} {
			if strings.Contains(s, testKey) || strings.Contains(s, secret) {
				t.Errorf("error leaks: %s", s)
			}
		}
	}
	var apiErr *APIError
	if !errors.As(errs[0], &apiErr) || !strings.Contains(apiErr.Message(), secret) {
		t.Errorf("Message() lost the API's text: %v", errs[0])
	}
	var oe *OutputError
	if !errors.As(errs[2], &oe) || !strings.Contains(oe.Detail(), secret) {
		t.Errorf("Detail() lost the validator's text: %v", errs[2])
	}
}

func TestBackoff(t *testing.T) {
	var got []time.Duration
	for i := range 7 {
		got = append(got, backoff(i))
	}
	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second, 8 * time.Second}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("backoff = %v", got)
	}
}

// A key held in a Secret does not print, however the struct holding it is
// formatted.
func TestSecretDoesNotPrint(t *testing.T) {
	cfg := Config{APIKey: testKey, Models: map[JobKind]string{Place: "test-model-small"}}
	c := &Claude{Config: cfg}
	for _, s := range []string{
		fmt.Sprint(cfg), fmt.Sprintf("%v %+v %#v %s %q", cfg, cfg, cfg, cfg, cfg),
		fmt.Sprintf("%v %+v %#v", c, c, *c), fmt.Sprintf("%v %s %q %#v", cfg.APIKey, cfg.APIKey, cfg.APIKey, cfg.APIKey),
	} {
		if strings.Contains(s, testKey) {
			t.Fatalf("key printed: %s", s)
		}
	}
}
