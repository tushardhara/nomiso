package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	BaseURL   string // default https://api.anthropic.com; tests override it
	UserAgent string // e.g. "nomisod/1.2.3"
	Client    *http.Client

	// AttemptTimeout bounds one HTTP attempt; default 5 minutes. A timed-out
	// attempt is not retried here: it may have been billed, and the job
	// queue retries the job later.
	AttemptTimeout time.Duration
	// MaxRetries is how many times a retryable failure is retried;
	// 0 means DefaultMaxRetries, a negative value means never.
	MaxRetries int
	// MaxRetryWait is the longest retry-after this client sleeps through;
	// default 60 seconds. A longer one returns the error at once and leaves
	// the retry to the job queue, whose backoff starts at a minute.
	MaxRetryWait time.Duration
	// Sleep waits d or until ctx ends; tests replace it with a fake clock.
	Sleep func(ctx context.Context, d time.Duration) error
}

// APIVersion is the anthropic-version header value.
const APIVersion = "2026-10-21"

// Defaults for Claude.
const (
	DefaultBaseURL        = "https://api.anthropic.com"
	DefaultAttemptTimeout = 5 * time.Minute
	DefaultMaxRetries     = 2
	DefaultMaxRetryWait   = 60 * time.Second
	maxResponseBytes      = 8 << 20
)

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

// APIError is a non-2xx answer from the Claude API. Error() holds the
// status, the error type and code and the request id, never the API's
// message, which can echo the request.
type APIError struct {
	Status     int
	Type       string        // error.type, e.g. "rate_limit_error"
	Code       string        // error.details.error_code, if any
	RequestID  string        // request-id header, for support
	RetryAfter time.Duration // from the retry-after header; 0 if none
	// ShouldRetry is the x-should-retry header: nil when absent.
	ShouldRetry *bool
	message     string
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "llm: Claude API returned %d", e.Status)
	if e.Type != "" {
		b.WriteString(" " + e.Type)
	}
	var extra []string
	if e.Code != "" {
		extra = append(extra, "code "+e.Code)
	}
	if e.RetryAfter > 0 {
		extra = append(extra, "retry after "+e.RetryAfter.String())
	}
	if e.RequestID != "" {
		extra = append(extra, "request "+e.RequestID)
	}
	if len(extra) > 0 {
		b.WriteString(" (" + strings.Join(extra, ", ") + ")")
	}
	return b.String()
}

// Message is the API's error.message, for debugging. It can echo the
// request: never log or store it.
func (e *APIError) Message() string { return e.message }

// spendCodes are 429 codes that retrying cannot fix before an operator acts.
var spendCodes = map[string]bool{"enforced_spend_limit_reached": true, "contract_spend_limit_reached": true}

// Retryable reports whether trying again may succeed: 429 (but not a spend
// limit) and 5xx, 529 included. No other 4xx is retried. "x-should-retry:
// false" stops any retry; "true" does not widen the rule, although the
// errors page says to follow the header both ways.
func (e *APIError) Retryable() bool {
	if e.ShouldRetry != nil && !*e.ShouldRetry {
		return false
	}
	switch {
	case e.Status == http.StatusTooManyRequests:
		return !spendCodes[e.Code]
	case e.Status >= 500:
		return true
	}
	return false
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

	resp, err := c.sendWithRetries(ctx, req.JobKind, body)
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

func (c *Claude) sendWithRetries(ctx context.Context, kind JobKind, body []byte) (*apiResponse, error) {
	maxRetries := c.MaxRetries
	if maxRetries == 0 {
		maxRetries = DefaultMaxRetries
	}
	maxWait := c.MaxRetryWait
	if maxWait <= 0 {
		maxWait = DefaultMaxRetryWait
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	for attempt := 0; ; attempt++ {
		resp, err := c.send(ctx, kind, body)
		if err == nil {
			return resp, nil
		}
		wait, retry := retryWait(err, attempt, maxRetries, maxWait)
		if !retry || ctx.Err() != nil {
			return nil, err
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait {
			return nil, err // the job's time runs out before the retry could start
		}
		if serr := sleep(ctx, wait); serr != nil {
			return nil, errors.Join(err, serr)
		}
	}
}

// retryWait decides whether attempt (0 for the first) is retried, and after
// how long: retry-after when the API sent it, else 0.5 s doubling to 8 s.
func retryWait(err error, attempt, maxRetries int, maxWait time.Duration) (time.Duration, bool) {
	if maxRetries < 0 || attempt >= maxRetries {
		return 0, false
	}
	var transport *transportError
	if errors.As(err, &transport) {
		return backoff(attempt), transport.retryable
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.Retryable() {
		return 0, false
	}
	if apiErr.RetryAfter > 0 {
		if apiErr.RetryAfter > maxWait {
			return 0, false
		}
		return apiErr.RetryAfter, true
	}
	return backoff(attempt), true
}

func backoff(attempt int) time.Duration {
	d := 500 * time.Millisecond
	for i := 0; i < attempt && d < 8*time.Second; i++ {
		d *= 2
	}
	return min(d, 8*time.Second)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// transportError is a failure before any HTTP response. Its text comes from
// net/http, which names the URL but never the headers or the body.
type transportError struct {
	kind      JobKind
	err       error
	retryable bool
}

func (e *transportError) Error() string { return fmt.Sprintf("llm: %s: Claude API: %v", e.kind, e.err) }
func (e *transportError) Unwrap() error { return e.err }

// send makes one attempt.
func (c *Claude) send(ctx context.Context, kind JobKind, body []byte) (*apiResponse, error) {
	timeout := c.AttemptTimeout
	if timeout <= 0 {
		timeout = DefaultAttemptTimeout
	}
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	hreq, err := http.NewRequestWithContext(actx, http.MethodPost, base+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("llm: %s: request: %w", kind, err)
	}
	ua := c.UserAgent
	if ua == "" {
		ua = "nomisod"
	}
	hreq.Header.Set("Authorization", "Bearer "+string(c.Config.APIKey))
	hreq.Header.Set("anthropic-version", APIVersion)
	hreq.Header.Set("content-type", "application/json")
	hreq.Header.Set("User-Agent", ua)

	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	hresp, err := client.Do(hreq)
	if err != nil {
		// Retry a failed connection, but not a timed-out attempt (it may
		// have been billed) or a cancelled job.
		retryable := ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded)
		return nil, &transportError{kind: kind, err: err, retryable: retryable}
	}
	defer hresp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(hresp.Body, maxResponseBytes+1))
	if err != nil {
		// The response had started, so the call may have been billed.
		return nil, &transportError{kind: kind, err: fmt.Errorf("read response: %w", err), retryable: false}
	}
	if len(raw) > maxResponseBytes {
		return nil, fmt.Errorf("llm: %s: Claude API response larger than %d bytes", kind, maxResponseBytes)
	}

	if hresp.StatusCode/100 != 2 {
		return nil, apiError(hresp, raw)
	}
	var resp apiResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("llm: %s: Claude API returned %d with an unreadable body (request %s)",
			kind, hresp.StatusCode, token(hresp.Header.Get("request-id")))
	}
	return &resp, nil
}

func apiError(hresp *http.Response, raw []byte) *APIError {
	var body apiErrorBody
	_ = json.Unmarshal(raw, &body) // a body that is not JSON leaves the fields empty
	e := &APIError{
		Status:    hresp.StatusCode,
		Type:      token(body.Error.Type),
		Code:      token(body.Error.Details.ErrorCode),
		RequestID: token(hresp.Header.Get("request-id")),
		message:   body.Error.Message,
	}
	if e.RequestID == "" {
		e.RequestID = token(body.RequestID)
	}
	if s := hresp.Header.Get("retry-after"); s != "" {
		if secs, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && secs > 0 && secs < 1e6 {
			e.RetryAfter = time.Duration(secs * float64(time.Second))
		}
	}
	if s := hresp.Header.Get("x-should-retry"); s != "" {
		if b, err := strconv.ParseBool(s); err == nil {
			e.ShouldRetry = &b
		}
	}
	return e
}

// token keeps an identifier from the API (error type, code, request id) only
// if it looks like one, so Error() never carries free text.
func token(s string) string {
	if len(s) > 100 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return ""
		}
	}
	return s
}
