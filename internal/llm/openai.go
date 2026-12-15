package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// OpenAI calls the OpenAI Responses API with plain net/http, like Claude: one
// POST, our retries, usage row and schema check, and errors that never carry
// the API's message.
//
// The API as documented on 15 Dec 2026:
//
//   - https://developers.openai.com/api/docs/guides/migrate-to-responses:
//     "While Chat Completions remains supported, Responses is recommended for
//     all new projects."
//   - https://developers.openai.com/api/reference/overview: "Authorization:
//     Bearer <key>"; responses carry x-request-id.
//   - https://developers.openai.com/api/reference/resources/responses/methods/create:
//     POST /responses; instructions is "a system (or developer) message";
//     input as a string is "equivalent to a text input with the user role";
//     max_output_tokens counts visible and reasoning tokens; store defaults to
//     true ("store the generated model response for later retrieval"), so
//     this client sends false; text.format is {"type": "json_schema", "name",
//     "schema", "strict"} or the older {"type": "json_object"}; status is
//     completed, failed, in_progress, cancelled, queued or incomplete, and
//     incomplete_details.reason max_output_tokens, content_filter or others;
//     output items of type "message" hold "output_text" and "refusal"
//     content; output_text at the top level is "SDK-only"; usage has
//     input_tokens and output_tokens, with cached_tokens and
//     reasoning_tokens as breakdowns of them.
//   - https://developers.openai.com/api/docs/guides/structured-outputs: strict
//     mode needs every property required and additionalProperties false, and
//     the root an object (Schema.strict); JSON mode guarantees valid JSON but
//     not the schema, and "the API will throw an error if the string "JSON"
//     does not appear somewhere in the context".
//   - https://developers.openai.com/api/docs/guides/error-codes and
//     .../rate-limits: errors are {"error": {"message", "type", "param",
//     "code"}}; 429 rate limits and 503 server_is_overloaded may carry
//     Retry-After, "the minimum number of seconds to wait"; 429 spend, credit
//     and quota codes need a person (spendCodes).
//   - https://developers.openai.com/api/docs/guides/your-data: API data is not
//     used for training by default; abuse monitoring logs are kept up to 30
//     days (docs/models.md).
//
// BaseURL may point at another server that serves the Responses API
// (NOMISO_LLM_BASE_URL); many "OpenAI-compatible" servers serve only Chat
// Completions, which this client does not speak.
type OpenAI struct {
	Config Config        // the API key (OPENAI_API_KEY) and the model for each job kind
	Usage  UsageRecorder // gets one row per billed response
	HTTP                 // BaseURL default DefaultOpenAIBaseURL
}

// DefaultOpenAIBaseURL is where OpenAI sends when BaseURL is empty; requests
// go to its /responses.
const DefaultOpenAIBaseURL = "https://api.openai.com/v1"

// NewOpenAI returns a client for cfg that records usage in usage. It needs a
// key unless baseURL names another endpoint, which may take none.
func NewOpenAI(cfg Config, baseURL string, usage UsageRecorder, userAgent string) (*OpenAI, error) {
	if cfg.APIKey == "" && baseURL == "" {
		return nil, ErrNotConfigured
	}
	if usage == nil {
		return nil, errors.New("llm: no usage recorder")
	}
	return &OpenAI{Config: cfg, Usage: usage, HTTP: HTTP{BaseURL: baseURL, UserAgent: userAgent}}, nil
}

type openaiRequest struct {
	Model           string     `json:"model"`
	Instructions    string     `json:"instructions"`
	Input           string     `json:"input"`
	MaxOutputTokens int        `json:"max_output_tokens"`
	Store           bool       `json:"store"`
	Text            openaiText `json:"text"`
}

type openaiText struct {
	Format openaiFormat `json:"format"`
}

type openaiFormat struct {
	Type   string          `json:"type"`
	Name   string          `json:"name,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
	Strict bool            `json:"strict,omitempty"`
}

type openaiResponse struct {
	Model             string `json:"model"`
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
	Output []struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	Usage *struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage"`
}

// schemaRule tells the model the schema when the API cannot enforce it (JSON
// mode). It also puts "JSON" in the instructions, which JSON mode requires.
const schemaRule = "Answer with one JSON object that matches this JSON schema:\n"

var openaiAPI = wireAPI{name: "OpenAI API", requestID: "x-request-id", apiError: openaiError}

// Complete sends one request, retrying a retryable failure, then records the
// usage of the response and checks its output against the full schema.
func (o *OpenAI) Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error) {
	if o.Config.APIKey == "" && o.BaseURL == "" {
		return nil, Usage{}, ErrNotConfigured
	}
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
	instructions := systemPrompt(req.System)
	format := openaiFormat{Type: "json_schema", Name: string(req.JobKind), Schema: req.Schema.wire, Strict: true}
	if !req.Schema.strict {
		format = openaiFormat{Type: "json_object"}
		instructions += "\n\n" + schemaRule + string(req.Schema.wire)
	}
	body, err := json.Marshal(openaiRequest{
		Model:           model,
		Instructions:    instructions,
		Input:           userMessage(canon),
		MaxOutputTokens: req.maxTokens(),
		Store:           false,
		Text:            openaiText{Format: format},
	})
	if err != nil {
		return nil, Usage{}, fmt.Errorf("llm: %s: encode request: %w", req.JobKind, err)
	}

	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = DefaultOpenAIBaseURL
	}
	header := http.Header{}
	if o.Config.APIKey != "" {
		header.Set("Authorization", "Bearer "+string(o.Config.APIKey))
	}
	raw, id, err := o.HTTP.post(ctx, req.JobKind, openaiAPI, base+"/responses", header, body)
	if err != nil {
		return nil, Usage{}, err
	}
	var resp openaiResponse
	if err := decode(req.JobKind, openaiAPI, raw, id, &resp); err != nil {
		return nil, Usage{}, err
	}

	u := reservedUsage(req, model)
	if resp.Usage != nil {
		u = Usage{Model: model, InTokens: resp.Usage.InputTokens, OutTokens: resp.Usage.OutputTokens}
	}
	if resp.Model != "" {
		u.Model = resp.Model
	}
	// The response was billed whatever its status or output.
	if err := record(ctx, o.Usage, req.JobKind, u); err != nil {
		return nil, u, err
	}
	switch resp.Status {
	case "completed", "": // "": a compatible server that leaves it out
	case "incomplete":
		reason := ""
		if d := resp.IncompleteDetails; d != nil {
			reason = d.Reason
		}
		switch reason {
		case "max_output_tokens":
			return nil, u, &OutputError{JobKind: req.JobKind, Reason: "cut off at max_output_tokens"}
		case "content_filter":
			return nil, u, &OutputError{JobKind: req.JobKind, Reason: "stopped by the content filter"}
		}
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: fmt.Sprintf("incomplete (reason %q)", token(reason))}
	default:
		reason := fmt.Sprintf("stopped early (status %q", token(resp.Status))
		if resp.Error != nil && token(resp.Error.Code) != "" {
			reason += ", code " + resp.Error.Code
		}
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: reason + ")"}
	}
	var text strings.Builder
	for _, item := range resp.Output {
		if item.Type != "message" {
			continue // reasoning and the like
		}
		for _, c := range item.Content {
			switch c.Type {
			case "output_text":
				text.WriteString(c.Text)
			case "refusal":
				return nil, u, &OutputError{JobKind: req.JobKind, Reason: "refused by the model"}
			}
		}
	}
	if text.Len() == 0 {
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: "no text in the response"}
	}
	out, err := req.Schema.check(req.JobKind, text.String())
	return out, u, err
}

// reservedUsage is what a call counts when the endpoint reports no usage: its
// reservation (Reservation), the most the caps let it use. Counting nothing
// would let an endpoint that never reports usage run past every cap.
func reservedUsage(req Request, model string) Usage {
	out := int64(req.maxTokens())
	return Usage{Model: model, InTokens: Reservation(req) - out, OutTokens: out}
}

// openaiError reads the OpenAI API's error body. Compatible servers may send
// a code that is not a string; it is left out.
func openaiError(hresp *http.Response, raw []byte) *APIError {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    any    `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &body) // a body that is not JSON leaves the fields empty
	str := func(v any) string { s, _ := v.(string); return token(s) }
	return &APIError{
		Type:       str(body.Error.Type),
		Code:       str(body.Error.Code),
		RetryAfter: retryAfter(hresp.Header),
		message:    body.Error.Message,
	}
}

// route says where kind goes, for Capabilities.
func (o *OpenAI) route(kind JobKind) (string, string, string) {
	return o.Config.route(ProviderOpenAI, kind)
}
