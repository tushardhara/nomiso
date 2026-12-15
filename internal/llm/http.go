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

// HTTP is what the adapters that reach a model over HTTP share: where they
// send, how long one attempt may take and how they retry. Claude has the same
// fields of its own (it predates HTTP); they mean the same.
type HTTP struct {
	BaseURL   string // "" is the provider's default; tests and NOMISO_LLM_BASE_URL override it
	UserAgent string // e.g. "nomisod/1.2.3"
	// Client is nil outside tests: a client that never follows a redirect
	// (see noRedirects).
	Client *http.Client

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

// Defaults for every HTTP adapter.
const (
	DefaultAttemptTimeout = 5 * time.Minute
	DefaultMaxRetries     = 2
	DefaultMaxRetryWait   = 60 * time.Second
	maxResponseBytes      = 8 << 20
)

// noRedirects is the client every adapter uses unless a test sets one. A
// model endpoint has no reason to redirect, and following one would send the
// request, research text included, somewhere nobody configured: a 307 or 308
// repeats the body, and net/http keeps the Authorization header when the
// target is the same domain or a subdomain. A 3xx is an APIError instead.
var noRedirects = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// wireAPI is one provider's HTTP specifics.
type wireAPI struct {
	name      string // e.g. "Claude API", for errors
	requestID string // the response header that carries the request id, if any
	// apiError reads a non-2xx answer.
	apiError func(hresp *http.Response, raw []byte) *APIError
}

// APIError is a non-2xx answer from a model API. Error() holds the API's
// name, the status, the error type and code and the request id, never the
// API's message, which can echo the request.
type APIError struct {
	API        string // e.g. "Claude API"
	Status     int
	Type       string        // e.g. "rate_limit_error"
	Code       string        // a finer error code, if any
	RequestID  string        // for support
	RetryAfter time.Duration // from the retry-after header; 0 if none
	// ShouldRetry is the x-should-retry header (Claude API): nil when absent.
	ShouldRetry *bool
	message     string
}

func (e *APIError) Error() string {
	var b strings.Builder
	api := e.API
	if api == "" {
		api = "model API"
	}
	fmt.Fprintf(&b, "llm: %s returned %d", api, e.Status)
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

// Message is the API's error message, for debugging. It can echo the
// request: never log or store it.
func (e *APIError) Message() string { return e.message }

// spendCodes are 429 codes that retrying cannot fix before an operator acts:
// the Claude API's (errors page) and the OpenAI API's
// (https://developers.openai.com/api/docs/guides/error-codes, checked 15 Dec
// 2026), whose error type for them can also be insufficient_quota.
var spendCodes = map[string]bool{
	"enforced_spend_limit_reached": true, "contract_spend_limit_reached": true,
	"credit_balance_exhausted": true, "organization_spend_limit_exceeded": true, "project_spend_limit_exceeded": true,
	"api_key_spend_limit_exceeded": true, "organization_usage_limit_exceeded": true, "insufficient_quota": true,
}

// Retryable reports whether trying again may succeed: 429 (but not a spend
// or quota limit) and 5xx. No other status is retried. "x-should-retry:
// false" stops any retry; "true" does not widen the rule, although the
// Claude errors page says to follow the header both ways.
func (e *APIError) Retryable() bool {
	if e.ShouldRetry != nil && !*e.ShouldRetry {
		return false
	}
	switch {
	case e.Status == http.StatusTooManyRequests:
		return !spendCodes[e.Code] && !spendCodes[e.Type]
	case e.Status >= 500:
		return true
	}
	return false
}

// retryAfter reads a retry-after header in seconds, the form the Claude and
// OpenAI APIs document; 0 when absent or not a number.
func retryAfter(h http.Header) time.Duration {
	if s := h.Get("retry-after"); s != "" {
		if secs, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && secs > 0 && secs < 1e6 {
			return time.Duration(secs * float64(time.Second))
		}
	}
	return 0
}

// post sends body to url with header, retrying a retryable failure, and
// returns the body of the 2xx answer and its request id.
func (h HTTP) post(ctx context.Context, kind JobKind, api wireAPI, url string, header http.Header, body []byte) ([]byte, string, error) {
	maxRetries := h.MaxRetries
	if maxRetries == 0 {
		maxRetries = DefaultMaxRetries
	}
	maxWait := h.MaxRetryWait
	if maxWait <= 0 {
		maxWait = DefaultMaxRetryWait
	}
	sleep := h.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	for attempt := 0; ; attempt++ {
		raw, id, err := h.attempt(ctx, kind, api, url, header, body)
		if err == nil {
			return raw, id, nil
		}
		wait, retry := retryWait(err, attempt, maxRetries, maxWait)
		if !retry || ctx.Err() != nil {
			return nil, "", err
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait {
			return nil, "", err // the job's time runs out before the retry could start
		}
		if serr := sleep(ctx, wait); serr != nil {
			return nil, "", errors.Join(err, serr)
		}
	}
}

// attempt makes one attempt.
func (h HTTP) attempt(ctx context.Context, kind JobKind, api wireAPI, url string, header http.Header, body []byte) ([]byte, string, error) {
	timeout := h.AttemptTimeout
	if timeout <= 0 {
		timeout = DefaultAttemptTimeout
	}
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	hreq, err := http.NewRequestWithContext(actx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, "", fmt.Errorf("llm: %s: request: %w", kind, err)
	}
	for k, vs := range header {
		hreq.Header[k] = vs
	}
	hreq.Header.Set("content-type", "application/json")
	ua := h.UserAgent
	if ua == "" {
		ua = "nomisod"
	}
	hreq.Header.Set("User-Agent", ua)

	client := h.Client
	if client == nil {
		client = noRedirects
	}
	hresp, err := client.Do(hreq)
	if err != nil {
		// Retry a failed connection, but not a timed-out attempt (it may
		// have been billed) or a cancelled job.
		retryable := ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded)
		return nil, "", &transportError{kind: kind, api: api.name, err: err, retryable: retryable}
	}
	defer hresp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(hresp.Body, maxResponseBytes+1))
	if err != nil {
		// The response had started, so the call may have been billed.
		return nil, "", &transportError{kind: kind, api: api.name, err: fmt.Errorf("read response: %w", err), retryable: false}
	}
	if len(raw) > maxResponseBytes {
		return nil, "", fmt.Errorf("llm: %s: %s response larger than %d bytes", kind, api.name, maxResponseBytes)
	}
	if hresp.StatusCode/100 != 2 {
		e := api.apiError(hresp, raw)
		e.API, e.Status = api.name, hresp.StatusCode
		if e.RequestID == "" && api.requestID != "" {
			e.RequestID = token(hresp.Header.Get(api.requestID))
		}
		return nil, "", e
	}
	var id string
	if api.requestID != "" {
		id = token(hresp.Header.Get(api.requestID))
	}
	return raw, id, nil
}

// decode reads a 2xx body into v.
func decode(kind JobKind, api wireAPI, raw []byte, requestID string, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("llm: %s: %s returned an unreadable body (request %s)", kind, api.name, requestID)
	}
	return nil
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
	api       string
	err       error
	retryable bool
}

func (e *transportError) Error() string {
	return fmt.Sprintf("llm: %s: %s: %v", e.kind, e.api, e.err)
}
func (e *transportError) Unwrap() error { return e.err }

// token keeps an identifier from an API (error type, code, request id) only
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
