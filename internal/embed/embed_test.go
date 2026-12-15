package embed

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoad(t *testing.T) {
	for name, tc := range map[string]struct {
		env     map[string]string
		want    Config
		wantErr string
	}{
		"default is disabled": {env: nil, want: Config{Provider: Disabled, Retrieval: RetrievalFTS}},
		"ollama default url": {env: map[string]string{EnvProvider: "ollama", EnvModel: "nomic-embed-text", EnvRetrieval: "hybrid"},
			want: Config{Provider: ProviderOll, Model: "nomic-embed-text", URL: DefaultOllamaURL, Retrieval: RetrievalHybrid}},
		"loopback http": {env: map[string]string{EnvProvider: "ollama", EnvModel: "m", EnvURL: "http://localhost:9999/"},
			want: Config{Provider: ProviderOll, Model: "m", URL: "http://localhost:9999", Retrieval: RetrievalFTS}},
		"remote https": {env: map[string]string{EnvProvider: "openai", EnvModel: "m", EnvOpenAIKey: "k", EnvURL: "https://embed.example.com/v1"},
			want: Config{Provider: ProviderOpen, Model: "m", URL: "https://embed.example.com/v1", Retrieval: RetrievalFTS, key: "k"}},
		"remote http":      {env: map[string]string{EnvProvider: "ollama", EnvModel: "m", EnvURL: "http://10.0.0.5:11434"}, wantErr: "loopback"},
		"url with user":    {env: map[string]string{EnvProvider: "ollama", EnvModel: "m", EnvURL: "https://u:p@example.com"}, wantErr: EnvURL},
		"hosted forbids":   {env: map[string]string{EnvProvider: "ollama", EnvModel: "m", EnvURL: "http://127.0.0.1:1", EnvHosted: "1"}, wantErr: "not allowed"},
		"hosted bad":       {env: map[string]string{EnvHosted: "yes"}, wantErr: EnvHosted},
		"unknown provider": {env: map[string]string{EnvProvider: "cohere"}, wantErr: "want disabled"},
		"no model":         {env: map[string]string{EnvProvider: "ollama"}, wantErr: EnvModel},
		"openai no key":    {env: map[string]string{EnvProvider: "openai", EnvModel: "m"}, wantErr: EnvOpenAIKey},
		"hybrid needs one": {env: map[string]string{EnvRetrieval: "hybrid"}, wantErr: "needs " + EnvProvider},
		"bad retrieval":    {env: map[string]string{EnvRetrieval: "vector"}, wantErr: EnvRetrieval},
	} {
		got, err := Load(env(tc.env))
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: err = %v, want %q", name, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", name, got, err, tc.want)
		}
	}
}

func TestDescribeNeverShowsKey(t *testing.T) {
	c, err := Load(env(map[string]string{EnvProvider: "openai", EnvModel: "m", EnvOpenAIKey: "sk-secret-123", EnvRetrieval: "hybrid"}))
	if err != nil {
		t.Fatal(err)
	}
	if d := c.Describe(); strings.Contains(d, "sk-secret") || !strings.Contains(d, "api.openai.com") || !strings.Contains(d, "query text") {
		t.Fatal(d)
	}
	if !c.Hybrid() || c.New("ua") == nil {
		t.Fatal("hybrid openai should give an embedder")
	}
	off, _ := Load(env(nil))
	if off.New("ua") != nil || off.Hybrid() {
		t.Fatal("disabled must give no embedder")
	}
}

func TestOllama(t *testing.T) {
	var got ollamaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/embed" || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Authorization") != "" {
			t.Errorf("request %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &got); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"model":"m","embeddings":[[3,4],[0,2]],"total_duration":1,"load_duration":1,"prompt_eval_count":7}`)
	}))
	defer srv.Close()
	o := NewOllama(srv.URL, "m", "nomisod/test")
	vecs, u, err := o.Embed(context.Background(), []string{"one", "two"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "m" || len(got.Input) != 2 || got.Input[0] != "one" || !got.Truncate {
		t.Fatalf("sent %+v", got)
	}
	if u.Tokens != 7 || o.Dim() != 2 || o.Model() != "m" {
		t.Fatalf("usage %v dim %d", u, o.Dim())
	}
	if !near(vecs[0][0], 0.6) || !near(vecs[0][1], 0.8) || !near(vecs[1][1], 1) {
		t.Fatalf("not unit length: %v", vecs)
	}
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-6 }

func TestOllamaErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"unknown model": {404, `{"error":"model \"m\" not found, try pulling it first"}`, `HTTP 404: model "m" not found`},
		"short answer":  {200, `{"embeddings":[[1,0]]}`, "1 vectors for 2 texts"},
		"mixed lengths": {200, `{"embeddings":[[1,0],[1,0,0]]}`, "dimensions"},
		"zero vector":   {200, `{"embeddings":[[1,0],[0,0]]}`, "zero"},
		"not json":      {200, `<html>`, "unusable"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		}))
		_, _, err := NewOllama(srv.URL, "m", "").Embed(context.Background(), []string{"secret text one", "secret text two"})
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret text") {
			t.Errorf("%s: err = %v, want %q and no input text", name, err, tc.want)
		}
	}
}

func TestDimensionChangeIsAnError(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			io.WriteString(w, `{"embeddings":[[1,0]]}`)
			return
		}
		io.WriteString(w, `{"embeddings":[[1,0,0]]}`)
	}))
	defer srv.Close()
	o := NewOllama(srv.URL, "m", "")
	if _, _, err := o.Embed(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.Embed(context.Background(), []string{"a"}); err == nil || !errors.Is(err, ErrBadResponse) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenAI(t *testing.T) {
	var got openAIRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("request %s %v", r.URL.Path, r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		// Out of order on purpose: the index says where each belongs.
		io.WriteString(w, `{"object":"list","data":[{"object":"embedding","index":1,"embedding":[0,5]},
			{"object":"embedding","index":0,"embedding":[2,0]}],"model":"m","usage":{"prompt_tokens":9,"total_tokens":9}}`)
	}))
	defer srv.Close()
	o := NewOpenAI(srv.URL+"/v1", "m", "sk-test", "")
	vecs, u, err := o.Embed(context.Background(), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "m" || got.EncodingFormat != "float" || len(got.Input) != 2 {
		t.Fatalf("sent %+v", got)
	}
	if u.Tokens != 9 || !near(vecs[0][0], 1) || !near(vecs[1][1], 1) {
		t.Fatalf("got %v %v", vecs, u)
	}
	if _, _, err := o.Embed(context.Background(), []string{"a", " "}); err == nil {
		t.Fatal("an empty text must be refused before sending")
	}
}

func TestOpenAIErrorHidesKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"Incorrect API key provided: sk-live-abcdef. You can find your API key at ...","type":"invalid_request_error","code":"invalid_api_key"}}`)
	}))
	defer srv.Close()
	_, _, err := NewOpenAI(srv.URL, "m", "sk-live-abcdef", "").Embed(context.Background(), []string{"private words"})
	if err == nil || strings.Contains(err.Error(), "sk-live") || strings.Contains(err.Error(), "private words") ||
		!strings.Contains(err.Error(), "HTTP 401: invalid_request_error invalid_api_key") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenAIBadIndex(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"index":0,"embedding":[1]},{"index":0,"embedding":[1]}]}`)
	}))
	defer srv.Close()
	if _, _, err := NewOpenAI(srv.URL, "m", "k", "").Embed(context.Background(), []string{"a", "b"}); !errors.Is(err, ErrBadResponse) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoRedirect(t *testing.T) {
	hit := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if _, _, err := NewOpenAI(srv.URL, "m", "k", "").Embed(context.Background(), []string{"a"}); err == nil || hit {
		t.Fatalf("err = %v, followed = %v", err, hit)
	}
}

func TestFake(t *testing.T) {
	f := &Fake{Dimension: 64}
	a, _, err := f.Embed(context.Background(), []string{"Checkout pricing page", "checkout pricing pages", "warehouse robot battery"})
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := f.Embed(context.Background(), []string{"Checkout pricing page"})
	if dot(a[0], b[0]) < 0.9999 {
		t.Fatal("not deterministic")
	}
	if dot(a[0], a[1]) <= dot(a[0], a[2]) {
		t.Fatalf("shared words should be nearer: %v vs %v", dot(a[0], a[1]), dot(a[0], a[2]))
	}
	if f.Calls.Load() != 2 {
		t.Fatal(f.Calls.Load())
	}
}

func dot(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// Disabled, or a provider with retrieval fts, gives nomisod no embedder, so
// nothing reaches the endpoint, even one that is set.
func TestDisabledSendsNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request to the embedding endpoint: %s", r.URL.Path)
	}))
	defer srv.Close()
	for _, m := range []map[string]string{
		{EnvURL: srv.URL},
		{EnvProvider: "disabled", EnvURL: srv.URL},
		{EnvProvider: "ollama", EnvModel: "m", EnvURL: srv.URL, EnvRetrieval: "fts"},
	} {
		c, err := Load(env(m))
		if err != nil {
			t.Fatal(err)
		}
		if c.Hybrid() {
			t.Fatalf("%v: hybrid", m)
		}
		if !strings.Contains(c.Describe(), "FTS5 only") {
			t.Fatal(c.Describe())
		}
	}
}
