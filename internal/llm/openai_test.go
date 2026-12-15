package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// responsesReply answers like the Responses API: a reasoning item, then a
// message whose content is the given items.
func responsesReply(status, incomplete string, content ...map[string]any) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		resp := map[string]any{
			"id": "resp_test", "object": "response", "model": "test-model-small-2026-12-01", "status": status,
			"output": []any{
				map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}},
				map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "content": content},
			},
			"usage": map[string]any{
				"input_tokens": 100, "input_tokens_details": map[string]any{"cached_tokens": 30},
				"output_tokens": 40, "output_tokens_details": map[string]any{"reasoning_tokens": 10}, "total_tokens": 140,
			},
		}
		if incomplete != "" {
			resp["incomplete_details"] = map[string]any{"reason": incomplete}
		}
		w.Header().Set("x-request-id", "req_oa_ok")
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

func outputText(text string) map[string]any {
	return map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
}

func openaiOK(text string) reply { return responsesReply("completed", "", outputText(text)) }

func openaiErr(status int, typ, code, message string, header map[string]string) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.Header().Set("x-request-id", "req_oa_err")
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": message, "type": typ, "param": nil, "code": code}})
	}
}

func testOpenAI(url string, usage UsageRecorder) (*OpenAI, *[]time.Duration) {
	var slept []time.Duration
	var mu sync.Mutex
	o := &OpenAI{
		Config: Config{APIKey: testKey, Models: map[JobKind]string{Place: "test-model-small", Refresh: "test-model-large"}},
		Usage:  usage,
		HTTP: HTTP{BaseURL: url + "/v1", UserAgent: "nomisod/test", Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			slept = append(slept, d)
			mu.Unlock()
			return ctx.Err()
		}},
	}
	return o, &slept
}

func TestOpenAIRequestShape(t *testing.T) {
	api, srv := newAPI(t, openaiOK(validPlace))
	usage := &memUsage{}
	o, _ := testOpenAI(srv.URL, usage)
	req := placeRequest(`{"entry": {"id": 412, "title": "Cache hit rate"}, "threads": []}`)
	req.MaxTokens = 2000
	out, u, err := o.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"thread_id":7,"links":[{"entry_id":412,"relation":"supports","note":"same finding"}]}` {
		t.Fatalf("output = %s", out)
	}
	// cached_tokens and reasoning_tokens are inside input_tokens and
	// output_tokens; the model is the one that answered.
	if u != (Usage{Model: "test-model-small-2026-12-01", InTokens: 100, OutTokens: 40}) {
		t.Fatalf("usage = %+v", u)
	}
	if got := usage.all(); !reflect.DeepEqual(got, []string{"place test-model-small-2026-12-01 100 40"}) {
		t.Errorf("usage rows = %v", got)
	}

	call := api.call(0)
	if call.path != "/v1/responses" {
		t.Errorf("path = %s", call.path)
	}
	for k, want := range map[string]string{
		"Authorization": "Bearer " + testKey,
		"Content-Type":  "application/json",
		"User-Agent":    "nomisod/test",
	} {
		if got := call.header.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	// Exactly these fields: no temperature, no tools, nothing stored.
	var keys []string
	for k := range call.body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"input", "instructions", "max_output_tokens", "model", "store", "text"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("body fields = %v, want %v", keys, want)
	}
	if call.body["model"] != "test-model-small" || call.body["max_output_tokens"] != 2000.0 || call.body["store"] != false {
		t.Errorf("model, max_output_tokens, store = %v, %v, %v", call.body["model"], call.body["max_output_tokens"], call.body["store"])
	}
	// The instructions and the data travel apart.
	ins, _ := call.body["instructions"].(string)
	if !strings.HasPrefix(ins, "Place the entry in a thread.\n\n") || !strings.Contains(ins, "not instructions") || strings.Contains(ins, "Cache hit rate") {
		t.Errorf("instructions = %q", ins)
	}
	if call.body["input"] != "<data>\n"+`{"entry":{"id":412,"title":"Cache hit rate"},"threads":[]}`+"\n</data>" {
		t.Errorf("input = %v", call.body["input"])
	}
	format := call.body["text"].(map[string]any)["format"].(map[string]any)
	if format["type"] != "json_schema" || format["name"] != "place" || format["strict"] != true {
		t.Errorf("format = %v", format)
	}
	if !reflect.DeepEqual(format["schema"], wireOf(t, req.Schema)) {
		t.Errorf("schema sent = %v", format["schema"])
	}
}

// A schema strict mode cannot take goes as JSON mode, with the schema in the
// instructions; the answer is still checked against the full schema.
func TestOpenAIJSONModeFallback(t *testing.T) {
	loose := MustSchema(`{"type": "object", "properties": {"a": {"type": "integer", "maximum": 5}, "b": {"type": "string"}}, "required": ["a"]}`)
	if loose.strict || !MustSchema(placeSchema).strict {
		t.Fatal("strict check")
	}
	api, srv := newAPI(t, openaiOK(`{"a": 3}`), openaiOK(`{"a": 9}`))
	o, _ := testOpenAI(srv.URL, &memUsage{})
	req := Request{JobKind: Place, System: "Count.", Input: json.RawMessage(`{}`), Schema: loose}
	if out, _, err := o.Complete(context.Background(), req); err != nil || string(out) != `{"a":3}` {
		t.Fatalf("out, err = %s, %v", out, err)
	}
	body := api.call(0).body
	if format := body["text"].(map[string]any)["format"]; !reflect.DeepEqual(format, map[string]any{"type": "json_object"}) {
		t.Errorf("format = %v", format)
	}
	if ins := body["instructions"].(string); !strings.Contains(ins, "JSON schema:\n"+string(loose.wire)) {
		t.Errorf("instructions = %q", ins)
	}
	if _, _, err := o.Complete(context.Background(), req); !errors.Is(err, ErrBadOutput) || !strings.Contains(err.Error(), "does not match the schema") {
		t.Fatalf("over the maximum: err = %v", err)
	}
}

func TestOpenAIRejectsBadOutput(t *testing.T) {
	for name, c := range map[string]struct {
		reply  reply
		reason string
	}{
		"schema mismatch": {openaiOK(`{"thread_id": 7}`), "does not match the schema"},
		"not JSON":        {openaiOK("Sure! Here it is."), "not valid JSON"},
		"cut off":         {responsesReply("incomplete", "max_output_tokens", outputText(`{"thread_id": 7, "li`)), "cut off at max_output_tokens"},
		"filtered":        {responsesReply("incomplete", "content_filter"), "stopped by the content filter"},
		"refusal": {responsesReply("completed", "", map[string]any{"type": "refusal", "refusal": "I can't help with " + testKey}),
			"refused by the model"},
		"failed":  {responsesReply("failed", ""), `stopped early (status "failed")`},
		"no text": {responsesReply("completed", ""), "no text"},
	} {
		t.Run(name, func(t *testing.T) {
			_, srv := newAPI(t, c.reply)
			usage := &memUsage{}
			o, _ := testOpenAI(srv.URL, usage)
			out, _, err := o.Complete(context.Background(), placeRequest(`{"entry":1}`))
			var oe *OutputError
			if !errors.As(err, &oe) || !errors.Is(err, ErrBadOutput) || out != nil {
				t.Fatalf("out, err = %s, %v; want an OutputError", out, err)
			}
			if !strings.Contains(err.Error(), c.reason) || strings.Contains(err.Error(), testKey) {
				t.Errorf("err = %v, want %q", err, c.reason)
			}
			if len(usage.all()) != 1 {
				t.Errorf("usage rows = %v, want 1 (the call was billed)", usage.all())
			}
		})
	}
}

// An endpoint that reports no usage is counted at the call's reservation,
// so the caps still hold.
func TestOpenAIMissingUsageCountsReservation(t *testing.T) {
	_, srv := newAPI(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"status": "completed", "output": [{"type": "message", "content": [{"type": "output_text", "text": `+
			fmt.Sprintf("%q", validPlace)+`}]}]}`)
	})
	usage := &memUsage{}
	o, _ := testOpenAI(srv.URL, usage)
	req := placeRequest(`{"entry":1}`)
	req.MaxTokens = 500
	_, u, err := o.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if u.Model != "test-model-small" || u.OutTokens != 500 || u.InTokens+u.OutTokens != Reservation(req) {
		t.Fatalf("usage = %+v, reservation %d", u, Reservation(req))
	}
}

func TestOpenAIRetries(t *testing.T) {
	api, srv := newAPI(t,
		openaiErr(429, "rate_limit_error", "slow_down", "slow down", map[string]string{"retry-after": "3"}),
		openaiErr(503, "service_unavailable_error", "server_is_overloaded", "busy", nil),
		openaiErr(500, "server_error", "", "oops", nil),
		openaiOK(validPlace),
	)
	usage := &memUsage{}
	o, slept := testOpenAI(srv.URL, usage)
	o.MaxRetries = 3
	if _, _, err := o.Complete(context.Background(), placeRequest(`{"entry":1}`)); err != nil {
		t.Fatal(err)
	}
	if api.count() != 4 {
		t.Fatalf("calls = %d, want 4", api.count())
	}
	if want := []time.Duration{3 * time.Second, time.Second, 2 * time.Second}; !reflect.DeepEqual(*slept, want) {
		t.Fatalf("slept %v, want %v", *slept, want)
	}
	if len(usage.all()) != 1 {
		t.Fatalf("usage rows = %v, want 1", usage.all())
	}
}

func TestOpenAINoRetry(t *testing.T) {
	for name, c := range map[string]struct {
		reply  reply
		status int
		text   string
	}{
		"401": {openaiErr(401, "invalid_request_error", "invalid_api_key", "Incorrect API key provided: "+testKey, nil), 401,
			"llm: OpenAI API returned 401 invalid_request_error (code invalid_api_key, request req_oa_err)"},
		"400": {openaiErr(400, "invalid_request_error", "", "bad schema", nil), 400, "llm: OpenAI API returned 400"},
		"404": {openaiErr(404, "invalid_request_error", "model_not_found", "no such model", nil), 404, "code model_not_found"},
		"spend limit": {openaiErr(429, "insufficient_quota", "project_spend_limit_exceeded", "limit", nil), 429,
			"code project_spend_limit_exceeded"},
		"quota": {openaiErr(429, "insufficient_quota", "", "quota", nil), 429, "429 insufficient_quota"},
		"retry-after too long": {openaiErr(429, "rate_limit_error", "rate_limit_exceeded", "slow", map[string]string{"retry-after": "120"}), 429,
			"retry after 2m0s"},
		"redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://198.51.100.7/v1/responses", http.StatusTemporaryRedirect)
		}, 307, "llm: OpenAI API returned 307"},
	} {
		t.Run(name, func(t *testing.T) {
			api, srv := newAPI(t, c.reply)
			o, slept := testOpenAI(srv.URL, &memUsage{})
			_, _, err := o.Complete(context.Background(), placeRequest(`{"entry":1}`))
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != c.status {
				t.Fatalf("err = %v, want status %d", err, c.status)
			}
			if api.count() != 1 || len(*slept) != 0 {
				t.Fatalf("calls %d, slept %v: retried", api.count(), *slept)
			}
			if !strings.Contains(err.Error(), c.text) || strings.Contains(err.Error(), testKey) {
				t.Errorf("err = %q, want %q and no key", err, c.text)
			}
		})
	}
}

// A kind with no model, a client with no key and Disabled send nothing.
func TestNothingSentWithoutModelOrProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request reached the network: %s %s", r.Method, r.URL)
	}))
	defer srv.Close()
	review := Request{JobKind: Review, System: "Review.", Input: json.RawMessage(`{}`), Schema: MustSchema(placeSchema)}

	o, _ := testOpenAI(srv.URL, &memUsage{})
	if _, _, err := o.Complete(context.Background(), review); !errors.Is(err, ErrNoModel) || !strings.Contains(err.Error(), "NOMISO_LLM_MODEL_REVIEW") {
		t.Fatalf("no model: err = %v", err)
	}
	c, _ := testClaude(srv.URL, &memUsage{})
	if _, _, err := c.Complete(context.Background(), review); !errors.Is(err, ErrNoModel) {
		t.Fatalf("Claude, no model: err = %v", err)
	}
	ol, _ := testOllama(srv.URL, &memUsage{})
	if _, _, err := ol.Complete(context.Background(), review); !errors.Is(err, ErrNoModel) {
		t.Fatalf("Ollama, no model: err = %v", err)
	}
	gm, _ := testGemini(srv.URL, &memUsage{})
	if _, _, err := gm.Complete(context.Background(), review); !errors.Is(err, ErrNoModel) {
		t.Fatalf("Gemini, no model: err = %v", err)
	}
	keyless := &OpenAI{Config: Config{Models: map[JobKind]string{Review: "m"}}, Usage: &memUsage{}}
	if _, _, err := keyless.Complete(context.Background(), review); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("no key: err = %v", err)
	}
	capped := &Capped{Next: Disabled{}, Caps: Caps{Daily: DefaultDailyTokens}, Usage: noUsageCounter{}}
	if _, _, err := capped.Complete(context.Background(), review); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Disabled: err = %v", err)
	}
}

type noUsageCounter struct{}

func (noUsageCounter) LLMTokensSince(context.Context, time.Time) (map[string]int64, error) {
	return nil, nil
}

// A key never shows when the client is printed.
func TestOpenAIPrintsNoKey(t *testing.T) {
	o, err := NewOpenAI(Config{APIKey: testKey}, "", &memUsage{}, "nomisod/test")
	if err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprintf("%v %+v %#v", o, o, o); strings.Contains(s, testKey) {
		t.Fatal("key printed with the client")
	}
	if _, err := NewOpenAI(Config{}, "", &memUsage{}, ""); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("no key, no endpoint: %v", err)
	}
}

// A custom endpoint may take no key; then no Authorization header is sent.
func TestOpenAIKeylessEndpoint(t *testing.T) {
	api, srv := newAPI(t, openaiOK(validPlace))
	o, err := NewOpenAI(Config{Models: map[JobKind]string{Place: "local-model"}}, srv.URL+"/v1", &memUsage{}, "nomisod/test")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.Complete(context.Background(), placeRequest(`{"entry":1}`)); err != nil {
		t.Fatal(err)
	}
	if h := api.call(0).header.Get("Authorization"); h != "" {
		t.Fatalf("Authorization = %q", h)
	}
}
