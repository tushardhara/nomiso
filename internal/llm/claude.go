package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Claude calls the Claude Messages API with plain net/http. The official Go
// SDK (github.com/anthropics/anthropic-sdk-go/v2, v2.20.0 of 9 Dec 2026)
// would do one POST for us, but its module requires the AWS and Google Cloud
// SDKs, OpenTelemetry and more, and its error text includes the API's message
// and raw body, which this package must keep out of job errors. Retries,
// usage rows and the schema check are ours either way.
//
// The Messages API as documented on 10 Dec 2026:
//
//   - https://platform.claude.com/docs/en/api/overview: POST
//     https://api.anthropic.com/v1/messages; headers "Authorization: Bearer
//     <key>" (x-api-key is a "legacy fallback"), "anthropic-version" and
//     "content-type: application/json", all required; responses carry a
//     request-id header.
//   - https://platform.claude.com/docs/en/api/versioning: the latest version
//     is 2026-10-21, which "Anthropic recommends"; on it, temperature, top_p
//     and top_k are removed and sending any of them is a 400.
//   - https://platform.claude.com/docs/en/api/messages/create: max_tokens,
//     messages and model are required; system is a string; output_config
//     .format carries the JSON schema; content blocks have a type, and only
//     "text" blocks hold the answer (thinking blocks come first when the
//     model thinks); stop_reason is end_turn, max_tokens, stop_sequence,
//     tool_use, pause_turn, refusal or model_context_window_exceeded; "Total
//     input tokens in a request is the summation of input_tokens,
//     cache_creation_input_tokens, and cache_read_input_tokens".
//   - https://platform.claude.com/docs/en/api/errors: errors are {"type":
//     "error", "error": {"type", "message", "details": {"error_code"}},
//     "request_id"}; 429 rate_limit_error, 500 api_error, 504 timeout_error,
//     529 overloaded_error; follow x-should-retry and retry-after, with
//     backoff and a retry limit (here x-should-retry may stop a retry but
//     never adds one); a 429 with error_code
//     enforced_spend_limit_reached has no retry-after and keeps failing.
//   - https://platform.claude.com/docs/en/api/rate-limits: retry-after is
//     "the number of seconds to wait until you can retry the request".
type Claude struct {
	Config Config        // the API key and the model for each job kind
	Usage  UsageRecorder // gets one row per billed response

	// The fields of HTTP, which this type predates; BaseURL defaults to
	// https://api.anthropic.com.
	BaseURL        string
	UserAgent      string
	Client         *http.Client
	AttemptTimeout time.Duration
	MaxRetries     int
	MaxRetryWait   time.Duration
	Sleep          func(ctx context.Context, d time.Duration) error
}

// APIVersion is the anthropic-version header value.
const APIVersion = "2026-10-21"

// DefaultBaseURL is where Claude sends when BaseURL is empty.
const DefaultBaseURL = "https://api.anthropic.com"

// NewClaude returns a client for cfg that records usage in usage. It fails
// without a key; a job kind without a model fails when it is called.
func NewClaude(cfg Config, usage UsageRecorder, userAgent string) (*Claude, error) {
	if cfg.APIKey == "" {
		return nil, ErrNotConfigured
	}
	if usage == nil {
		return nil, errors.New("llm: no usage recorder")
	}
	return &Claude{Config: cfg, Usage: usage, UserAgent: userAgent}, nil
}

type apiRequest struct {
	Model        string          `json:"model"`
	MaxTokens    int             `json:"max_tokens"`
	System       string          `json:"system"`
	Messages     []apiMessage    `json:"messages"`
	OutputConfig apiOutputConfig `json:"output_config"`
}

type apiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type apiOutputConfig struct {
	Format apiFormat `json:"format"`
}

type apiFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
}

type apiResponse struct {
	Model   string `json:"model"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason  string `json:"stop_reason"`
	StopDetails *struct {
		Category string `json:"category"`
	} `json:"stop_details"`
	Usage struct {
		InputTokens              int64  `json:"input_tokens"`
		CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
		OutputTokens             int64  `json:"output_tokens"`
	} `json:"usage"`
}

type apiErrorBody struct {
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Details struct {
			ErrorCode string `json:"error_code"`
		} `json:"details"`
	} `json:"error"`
	RequestID string `json:"request_id"`
}

// Complete sends one request, retrying a retryable failure, then records the
// usage of the response and checks its output.
func (c *Claude) Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error) {
	if c.Config.APIKey == "" {
		return nil, Usage{}, ErrNotConfigured
	}
	if c.Usage == nil {
		return nil, Usage{}, fmt.Errorf("llm: %s: no usage recorder", req.JobKind)
	}
	canon, err := req.check()
	if err != nil {
		return nil, Usage{}, err
	}
	model, err := c.Config.Model(req.JobKind)
	if err != nil {
		return nil, Usage{}, err
	}
	body, err := json.Marshal(apiRequest{
		Model:     model,
		MaxTokens: req.maxTokens(),
		System:    systemPrompt(req.System),
		Messages:  []apiMessage{{Role: "user", Content: userMessage(canon)}},
		OutputConfig: apiOutputConfig{Format: apiFormat{
			Type:   "json_schema",
			Schema: req.Schema.wire,
		}},
	})
	if err != nil {
		return nil, Usage{}, fmt.Errorf("llm: %s: encode request: %w", req.JobKind, err)
	}

	resp, err := c.send(ctx, req.JobKind, body)
	if err != nil {
		return nil, Usage{}, err
	}

	u := Usage{Model: resp.Model, InTokens: resp.Usage.InputTokens, OutTokens: resp.Usage.OutputTokens}
	if u.Model == "" {
		u.Model = model
	}
	if n := resp.Usage.CacheCreationInputTokens; n != nil {
		u.InTokens += *n
	}
	if n := resp.Usage.CacheReadInputTokens; n != nil {
		u.InTokens += *n
	}
	// The response was billed whatever its stop reason or output.
	if err := record(ctx, c.Usage, req.JobKind, u); err != nil {
		return nil, u, err
	}
	if err := stopError(req.JobKind, resp); err != nil {
		return nil, u, err
	}
	var text strings.Builder
	for _, b := range resp.Content {
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	if text.Len() == 0 {
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: "no text in the response"}
	}
	out, err := req.Schema.check(req.JobKind, text.String())
	return out, u, err
}

// stopError rejects a response that did not finish normally. Structured
// outputs are guaranteed only when it did: a refusal or a cut-off answer
// "might not match your schema" (structured-outputs page, "Invalid outputs").
func stopError(kind JobKind, resp *apiResponse) error {
	switch resp.StopReason {
	case "end_turn":
		return nil
	case "max_tokens":
		return &OutputError{JobKind: kind, Reason: "cut off at max_tokens"}
	case "refusal":
		reason := "refused by the model"
		if d := resp.StopDetails; d != nil && token(d.Category) != "" {
			reason += " (category " + d.Category + ")"
		}
		return &OutputError{JobKind: kind, Reason: reason}
	case "model_context_window_exceeded":
		return &OutputError{JobKind: kind, Reason: "input exceeds the model's context window"}
	default:
		return &OutputError{JobKind: kind, Reason: fmt.Sprintf("stopped early (stop_reason %q)", token(resp.StopReason))}
	}
}

var claudeAPI = wireAPI{name: "Claude API", requestID: "request-id", apiError: claudeError}

func (c *Claude) httpOptions() HTTP {
	return HTTP{BaseURL: c.BaseURL, UserAgent: c.UserAgent, Client: c.Client, AttemptTimeout: c.AttemptTimeout,
		MaxRetries: c.MaxRetries, MaxRetryWait: c.MaxRetryWait, Sleep: c.Sleep}
}

// send sends one request, retrying a retryable failure.
func (c *Claude) send(ctx context.Context, kind JobKind, body []byte) (*apiResponse, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+string(c.Config.APIKey))
	header.Set("anthropic-version", APIVersion)
	raw, id, err := c.httpOptions().post(ctx, kind, claudeAPI, base+"/v1/messages", header, body)
	if err != nil {
		return nil, err
	}
	var resp apiResponse
	if err := decode(kind, claudeAPI, raw, id, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// claudeError reads the Claude API's error body.
func claudeError(hresp *http.Response, raw []byte) *APIError {
	var body apiErrorBody
	_ = json.Unmarshal(raw, &body) // a body that is not JSON leaves the fields empty
	e := &APIError{
		Type:       token(body.Error.Type),
		Code:       token(body.Error.Details.ErrorCode),
		RequestID:  token(hresp.Header.Get("request-id")),
		RetryAfter: retryAfter(hresp.Header),
		message:    body.Error.Message,
	}
	if e.RequestID == "" {
		e.RequestID = token(body.RequestID)
	}
	if s := hresp.Header.Get("x-should-retry"); s != "" {
		if b, err := strconv.ParseBool(s); err == nil {
			e.ShouldRetry = &b
		}
	}
	return e
}
