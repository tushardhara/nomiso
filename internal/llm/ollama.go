package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Ollama calls an Ollama server's native chat API with plain net/http, like
// Claude: one POST, our retries, usage row and schema check. The model runs
// wherever the server runs, by default on this machine, and nothing else is
// sent anywhere.
//
// The API as documented on 15 Dec 2026:
//
//   - https://github.com/ollama/ollama/blob/main/docs/api.md ("Generate a chat
//     completion") and https://docs.ollama.com/api/chat: POST /api/chat with
//     model, messages (role system, user, assistant or tool), format ("json
//     or a JSON schema"), stream (false: "a single response object"),
//     options (num_predict: "Maximum number of tokens to generate"); the
//     answer has message.content, done, done_reason ("e.g. "stop",
//     "length""), prompt_eval_count ("Number of tokens in the prompt"),
//     prompt_eval_cached_count and eval_count ("Number of tokens generated in
//     the response"). Structured outputs: "The model will generate a
//     response that matches the schema."
//   - https://docs.ollama.com/api/errors: errors are {"error": "message"},
//     or {"error": {"message", "type"}} on some paths, "Handle both formats";
//     429 may carry Retry-After in seconds; the local server returns 503 when
//     its queue is full.
//
// A cloud model through ollama.com needs a key, which this client does not
// send: point it at a server that needs none.
type Ollama struct {
	Config Config        // the model for each job kind; no key
	Usage  UsageRecorder // gets one row per response
	HTTP                 // BaseURL default DefaultOllamaURL, or NOMISO_OLLAMA_URL
}

// DefaultOllamaURL is where Ollama sends when BaseURL is empty: the server's
// default address on this machine.
const DefaultOllamaURL = "http://127.0.0.1:11434"

// NewOllama returns a client for cfg and the server at baseURL ("" for
// DefaultOllamaURL) that records usage in usage.
func NewOllama(cfg Config, baseURL string, usage UsageRecorder, userAgent string) (*Ollama, error) {
	if usage == nil {
		return nil, errors.New("llm: no usage recorder")
	}
	return &Ollama{Config: cfg, Usage: usage, HTTP: HTTP{BaseURL: baseURL, UserAgent: userAgent}}, nil
}

type ollamaRequest struct {
	Model    string          `json:"model"`
	Messages []apiMessage    `json:"messages"`
	Format   json.RawMessage `json:"format"`
	Stream   bool            `json:"stream"`
	Options  struct {
		NumPredict int `json:"num_predict"`
		NumCtx     int `json:"num_ctx"`
	} `json:"options"`
}

// Context window sizing. Without num_ctx, Ollama uses its default window,
// 2048 tokens ("num_ctx ... (Default: 2048)",
// https://docs.ollama.com/modelfile; the FAQ, https://docs.ollama.com/faq,
// says 4096 and that the API's num_ctx overrides it, checked 16 Dec 2026),
// and a longer prompt is cut without an error: on Ollama 0.5.11 every place
// call of internal/bench/placement came back with prompt_eval_count 2048
// for a prompt of about 24 KB, and no answer named the right thread.
const (
	// ollamaMinContext and ollamaMaxContext bound the num_ctx sent. Sizes
	// are powers of two, so the few sizes the jobs need rarely make the
	// server reload the model (a new num_ctx reloads it).
	ollamaMinContext = 4096
	ollamaMaxContext = 65536
	// ollamaBytesPerToken is the prompt estimate's divisor: JSON and
	// English prose run at about 3 to 4 bytes a token, so a third of a
	// token per byte errs high.
	ollamaBytesPerToken = 3
	// ollamaCutBytesPerToken: a prompt counted at more than this many bytes
	// a token was cut to the window, since no tokenizer packs so much.
	ollamaCutBytesPerToken = 10
)

// ollamaContext is the num_ctx for a prompt of n bytes and an output
// allowance of out tokens.
func ollamaContext(n, out int) int {
	need := n/ollamaBytesPerToken + out
	c := ollamaMinContext
	for c < need && c < ollamaMaxContext {
		c *= 2
	}
	return c
}

type ollamaResponse struct {
	Model   string `json:"model"`
	Message struct {
		Content string `json:"content"`
	} `json:"message"`
	Done                  bool   `json:"done"`
	DoneReason            string `json:"done_reason"`
	PromptEvalCount       *int64 `json:"prompt_eval_count"`
	PromptEvalCachedCount int64  `json:"prompt_eval_cached_count"`
	EvalCount             *int64 `json:"eval_count"`
}

var ollamaAPI = wireAPI{name: "Ollama API", apiError: ollamaError}

// Complete sends one request, retrying a retryable failure, then records the
// usage of the response and checks its output against the full schema.
func (o *Ollama) Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error) {
	if o.Usage == nil {
		return nil, Usage{}, fmt.Errorf("llm: %s: no usage recorder", req.JobKind)
	}
	canon, err := req.check()
	if err != nil {
		return nil, Usage{}, err
	}
	model, err := o.Config.Model(req.JobKind)
	if err != nil {
		return nil, Usage{}, err
	}
	r := ollamaRequest{
		Model: model,
		Messages: []apiMessage{
			{Role: "system", Content: systemPrompt(req.System)},
			{Role: "user", Content: userMessage(canon)},
		},
		Format: req.Schema.wire,
	}
	// The cap on output that the token caps reserve (Reservation).
	r.Options.NumPredict = req.maxTokens()
	promptBytes := len(r.Messages[0].Content) + len(r.Messages[1].Content) + len(r.Format)
	r.Options.NumCtx = ollamaContext(promptBytes, r.Options.NumPredict)
	body, err := json.Marshal(r)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("llm: %s: encode request: %w", req.JobKind, err)
	}

	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = DefaultOllamaURL
	}
	raw, id, err := o.HTTP.post(ctx, req.JobKind, ollamaAPI, base+"/api/chat", http.Header{}, body)
	if err != nil {
		return nil, Usage{}, err
	}
	var resp ollamaResponse
	if err := decode(req.JobKind, ollamaAPI, raw, id, &resp); err != nil {
		return nil, Usage{}, err
	}

	u := reservedUsage(req, model)
	if resp.PromptEvalCount != nil || resp.EvalCount != nil {
		u = Usage{Model: model}
		if n := resp.PromptEvalCount; n != nil {
			u.InTokens = *n
		}
		if u.InTokens == 0 {
			u.InTokens = resp.PromptEvalCachedCount // a prompt read whole from the cache
		}
		if n := resp.EvalCount; n != nil {
			u.OutTokens = *n
		}
	}
	if resp.Model != "" {
		u.Model = resp.Model
	}
	if err := record(ctx, o.Usage, req.JobKind, u); err != nil {
		return nil, u, err
	}
	read := resp.PromptEvalCachedCount
	if n := resp.PromptEvalCount; n != nil {
		read += *n
	}
	switch {
	case read > 0 && int64(promptBytes) > read*ollamaCutBytesPerToken:
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: fmt.Sprintf(
			"the prompt was cut to the model's context window (%d tokens read for %d bytes, num_ctx %d)", read, promptBytes, r.Options.NumCtx)}
	case !resp.Done:
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: "not done"}
	case resp.DoneReason == "length":
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: "cut off at num_predict"}
	case resp.DoneReason != "stop" && resp.DoneReason != "":
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: fmt.Sprintf("stopped early (done_reason %q)", token(resp.DoneReason))}
	}
	if strings.TrimSpace(resp.Message.Content) == "" {
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: "no text in the response"}
	}
	out, err := req.Schema.check(req.JobKind, resp.Message.Content)
	return out, u, err
}

// ollamaError reads either error form.
func ollamaError(hresp *http.Response, raw []byte) *APIError {
	e := &APIError{RetryAfter: retryAfter(hresp.Header)}
	var body struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return e
	}
	var obj struct{ Message, Type string }
	if json.Unmarshal(body.Error, &e.message) != nil && json.Unmarshal(body.Error, &obj) == nil {
		e.message, e.Type = obj.Message, token(obj.Type)
	}
	return e
}

func (o *Ollama) route(kind JobKind) (string, string, string) {
	return o.Config.route(ProviderOllama, kind)
}
