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

// candidateReply answers like generateContent: a thought part, then the
// answer, and usage with thoughts counted apart from the candidates.
func candidateReply(finish, text string) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{
					map[string]any{"text": "Let me think.", "thought": true},
					map[string]any{"text": text},
				}},
				"finishReason": finish, "index": 0,
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 100, "cachedContentTokenCount": 30,
				"candidatesTokenCount": 40, "thoughtsTokenCount": 15, "totalTokenCount": 155},
			"modelVersion": "test-model-small-001", "responseId": "resp_g",
		})
	}
}

func googleErr(status int, code, message string) reply {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": status, "message": message, "status": code}})
	}
}

func testGemini(url string, usage UsageRecorder) (*Gemini, *[]time.Duration) {
	var slept []time.Duration
	var mu sync.Mutex
	g := &Gemini{
		Config: Config{APIKey: testKey, Models: map[JobKind]string{Place: "test-model-small"}},
		Usage:  usage,
		HTTP: HTTP{BaseURL: url + "/v1beta", UserAgent: "nomisod/test", Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			slept = append(slept, d)
			mu.Unlock()
			return ctx.Err()
		}},
	}
	return g, &slept
}

func TestGeminiRequestShape(t *testing.T) {
	var rawQuery string
	api, srv := newAPI(t, func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		candidateReply("STOP", validPlace)(w, r)
	})
	usage := &memUsage{}
	g, _ := testGemini(srv.URL, usage)
	req := placeRequest(`{"entry": {"id": 412, "title": "Cache hit rate"}, "threads": []}`)
	req.MaxTokens = 2000
	out, u, err := g.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"thread_id":7,"links":[{"entry_id":412,"relation":"supports","note":"same finding"}]}` {
		t.Fatalf("output = %s", out)
	}
	// Thoughts are output tokens; cached content is inside the prompt count.
	if u != (Usage{Model: "test-model-small-001", InTokens: 100, OutTokens: 55}) {
		t.Fatalf("usage = %+v", u)
	}
	if got := usage.all(); !reflect.DeepEqual(got, []string{"place test-model-small-001 100 55"}) {
		t.Errorf("usage rows = %v", got)
	}
	call := api.call(0)
	if call.path != "/v1beta/models/test-model-small:generateContent" || rawQuery != "" {
		t.Errorf("path %s, query %q: the key must not be in the URL", call.path, rawQuery)
	}
	if call.header.Get("X-Goog-Api-Key") != testKey || call.header.Get("Authorization") != "" {
		t.Errorf("headers = %v", call.header)
	}
	var keys []string
	for k := range call.body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"contents", "generationConfig", "systemInstruction"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("body fields = %v, want %v", keys, want)
	}
	gc := call.body["generationConfig"].(map[string]any)
	if gc["maxOutputTokens"] != 2000.0 || len(gc) != 2 || !reflect.DeepEqual(gc["responseFormat"], map[string]any{
		"text": map[string]any{"mimeType": "APPLICATION_JSON", "schema": wireOf(t, req.Schema)}}) {
		t.Errorf("generationConfig = %v", gc)
	}
	sys := call.body["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.HasPrefix(sys, "Place the entry in a thread.\n\n") || strings.Contains(sys, "Cache hit rate") {
		t.Errorf("system = %q", sys)
	}
	content := call.body["contents"].([]any)[0].(map[string]any)
	if content["role"] != "user" || !reflect.DeepEqual(content["parts"], []any{map[string]any{
		"text": "<data>\n" + `{"entry":{"id":412,"title":"Cache hit rate"},"threads":[]}` + "\n</data>"}}) {
		t.Errorf("contents = %v", content)
	}
}

func TestGeminiRejectsBadOutput(t *testing.T) {
	blocked := func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"promptFeedback": {"blockReason": "SAFETY"}, "usageMetadata": {"promptTokenCount": 90}}`)
	}
	for name, c := range map[string]struct {
		reply  reply
		reason string
	}{
		"schema mismatch": {candidateReply("STOP", `{"thread_id": 7}`), "does not match the schema"},
		"not JSON":        {candidateReply("STOP", "Sure! Here it is."), "not valid JSON"},
		"cut off":         {candidateReply("MAX_TOKENS", `{"thread_id": 7, "li`), "cut off at maxOutputTokens"},
		"safety":          {candidateReply("SAFETY", ""), `refused by the model (finishReason "SAFETY")`},
		"other":           {candidateReply("MALFORMED_RESPONSE", validPlace), `stopped early (finishReason "MALFORMED_RESPONSE")`},
		"prompt blocked":  {blocked, `prompt blocked by the provider (blockReason "SAFETY")`},
		"only thoughts":   {candidateReply("STOP", ""), "no text"},
	} {
		t.Run(name, func(t *testing.T) {
			_, srv := newAPI(t, c.reply)
			usage := &memUsage{}
			g, _ := testGemini(srv.URL, usage)
			out, _, err := g.Complete(context.Background(), placeRequest(`{"entry":1}`))
			if !errors.Is(err, ErrBadOutput) || out != nil || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("out, err = %s, %v; want %q", out, err, c.reason)
			}
			if len(usage.all()) != 1 {
				t.Errorf("usage rows = %v, want 1", usage.all())
			}
		})
	}
}

func TestGeminiErrors(t *testing.T) {
	api, srv := newAPI(t,
		googleErr(429, "RESOURCE_EXHAUSTED", "quota"),
		googleErr(503, "UNAVAILABLE", "overloaded"),
		candidateReply("STOP", validPlace),
	)
	g, slept := testGemini(srv.URL, &memUsage{})
	if _, _, err := g.Complete(context.Background(), placeRequest(`{"entry":1}`)); err != nil {
		t.Fatal(err)
	}
	if api.count() != 3 || !reflect.DeepEqual(*slept, []time.Duration{500 * time.Millisecond, time.Second}) {
		t.Fatalf("calls %d, slept %v", api.count(), *slept)
	}

	for _, status := range []int{400, 403} {
		api, srv := newAPI(t, googleErr(status, "PERMISSION_DENIED", "API key "+testKey+" not valid"))
		g, slept := testGemini(srv.URL, &memUsage{})
		_, _, err := g.Complete(context.Background(), placeRequest(`{"entry":1}`))
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != status || api.count() != 1 || len(*slept) != 0 {
			t.Fatalf("%d: err = %v, calls %d", status, err, api.count())
		}
		if want := fmt.Sprintf("llm: Gemini API returned %d PERMISSION_DENIED", status); err.Error() != want || strings.Contains(err.Error(), testKey) {
			t.Fatalf("Error() = %q, want %q", err.Error(), want)
		}
	}
}

func TestGeminiNeedsKey(t *testing.T) {
	if _, err := NewGemini(Config{}, &memUsage{}, ""); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
	g, err := NewGemini(Config{APIKey: testKey}, &memUsage{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprintf("%v %+v %#v", g, g, g); strings.Contains(s, testKey) {
		t.Fatal("key printed with the client")
	}
	if _, _, err := g.Complete(context.Background(), placeRequest(`{"entry":1}`)); !errors.Is(err, ErrNoModel) {
		t.Fatalf("no model: err = %v", err)
	}
}
