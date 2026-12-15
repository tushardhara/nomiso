package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Gemini calls the Gemini API's generateContent with plain net/http, like
// Claude: one POST, our retries, usage row and schema check.
//
// The API as documented on 15 Dec 2026:
//
//   - https://ai.google.dev/api/generate-content (now served from
//     aistudio.google.com/api-reference/generate-content): POST
//     /v1beta/models/{model}:generateContent; systemInstruction and contents
//     hold Content ({role, parts: [{text}]}); generationConfig has
//     maxOutputTokens and responseFormat.text {mimeType: APPLICATION_JSON,
//     schema: "The JSON schema that the output should conform to"}. The
//     page's only generationConfig responseJsonSchema entry reads "An
//     internal detail", so this client sends responseFormat, as the
//     structured-output guide's REST example does (its SDK examples still
//     set responseMimeType and responseJsonSchema). The answer has
//     candidates[].content.parts
//     (a part with thought true is the model's thinking), finishReason (STOP,
//     MAX_TOKENS, SAFETY, RECITATION and more), promptFeedback.blockReason
//     when the prompt was blocked and "no candidates are returned", and
//     usageMetadata: promptTokenCount ("includes the number of tokens in the
//     cached content"), candidatesTokenCount and thoughtsTokenCount, which
//     totalTokenCount adds up separately, so output is the two together.
//   - https://ai.google.dev/gemini-api/docs/api-key: the examples send the
//     key in the x-goog-api-key header. This client never puts it in the
//     URL, where proxies, logs and net/http's errors would show it.
//   - https://ai.google.dev/gemini-api/docs/structured-output: a subset of
//     JSON Schema, additionalProperties included; minLength, maxLength and
//     some others "are not enforced" and stripped, so validating here is
//     still needed.
//   - https://ai.google.dev/gemini-api/docs/thinking: the output limit
//     "sets the maximum number of tokens a response can generate, including
//     thought tokens" (written for the Interactions API's
//     max_output_tokens; assumed to hold for maxOutputTokens here, which
//     keeps a call within its Reservation).
//   - https://ai.google.dev/gemini-api/docs/troubleshooting: retry 429 and
//     5xx with backoff, never 400, 402 or 403.
//   - https://ai.google.dev/gemini-api/docs/interactions: the Interactions
//     API is "the recommended interface for all new projects" and
//     generateContent is "legacy" but "remains fully supported".
//     generateContent is used here because it keeps nothing server-side;
//     Interactions stores each one by default (55 days paid, 1 day free).
//   - https://aistudio.google.com/docs/terms (effective 23 Mar 2026): on
//     unpaid use Google may use prompts and answers to improve its products
//     and "human reviewers may read" them; see docs/models.md.
type Gemini struct {
	Config Config        // the API key (GEMINI_API_KEY) and the model for each job kind
	Usage  UsageRecorder // gets one row per billed response
	HTTP                 // BaseURL default DefaultGeminiBaseURL
}

// DefaultGeminiBaseURL is where Gemini sends when BaseURL is empty.
const DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// NewGemini returns a client for cfg that records usage in usage.
func NewGemini(cfg Config, usage UsageRecorder, userAgent string) (*Gemini, error) {
	if cfg.APIKey == "" {
		return nil, ErrNotConfigured
	}
	if usage == nil {
		return nil, errors.New("llm: no usage recorder")
	}
	return &Gemini{Config: cfg, Usage: usage, HTTP: HTTP{UserAgent: userAgent}}, nil
}

type geminiPart struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiRequest struct {
	SystemInstruction geminiContent   `json:"systemInstruction"`
	Contents          []geminiContent `json:"contents"`
	GenerationConfig  struct {
		MaxOutputTokens int `json:"maxOutputTokens"`
		ResponseFormat  struct {
			Text struct {
				MimeType string          `json:"mimeType"`
				Schema   json.RawMessage `json:"schema"`
			} `json:"text"`
		} `json:"responseFormat"`
	} `json:"generationConfig"`
}

type geminiResponse struct {
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata *struct {
		PromptTokenCount        int64 `json:"promptTokenCount"`
		ToolUsePromptTokenCount int64 `json:"toolUsePromptTokenCount"`
		CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
		ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
	ModelVersion string `json:"modelVersion"`
}

var geminiAPI = wireAPI{name: "Gemini API", apiError: geminiError}

// Complete sends one request, retrying a retryable failure, then records the
// usage of the response and checks its output against the full schema.
func (g *Gemini) Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error) {
	if g.Config.APIKey == "" {
		return nil, Usage{}, ErrNotConfigured
	}
	if g.Usage == nil {
		return nil, Usage{}, fmt.Errorf("llm: %s: no usage recorder", req.JobKind)
	}
	canon, err := req.check()
	if err != nil {
		return nil, Usage{}, err
	}
	model, err := g.Config.Model(req.JobKind)
	if err != nil {
		return nil, Usage{}, err
	}
	var r geminiRequest
	r.SystemInstruction = geminiContent{Parts: []geminiPart{{Text: systemPrompt(req.System)}}}
	r.Contents = []geminiContent{{Role: "user", Parts: []geminiPart{{Text: userMessage(canon)}}}}
	r.GenerationConfig.MaxOutputTokens = req.maxTokens()
	r.GenerationConfig.ResponseFormat.Text.MimeType = "APPLICATION_JSON"
	r.GenerationConfig.ResponseFormat.Text.Schema = req.Schema.wire
	body, err := json.Marshal(r)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("llm: %s: encode request: %w", req.JobKind, err)
	}

	base := strings.TrimRight(g.BaseURL, "/")
	if base == "" {
		base = DefaultGeminiBaseURL
	}
	header := http.Header{}
	header.Set("x-goog-api-key", string(g.Config.APIKey))
	endpoint := base + "/models/" + url.PathEscape(strings.TrimPrefix(model, "models/")) + ":generateContent"
	raw, id, err := g.HTTP.post(ctx, req.JobKind, geminiAPI, endpoint, header, body)
	if err != nil {
		return nil, Usage{}, err
	}
	var resp geminiResponse
	if err := decode(req.JobKind, geminiAPI, raw, id, &resp); err != nil {
		return nil, Usage{}, err
	}

	u := reservedUsage(req, model)
	if m := resp.UsageMetadata; m != nil {
		u = Usage{Model: model, InTokens: m.PromptTokenCount + m.ToolUsePromptTokenCount, OutTokens: m.CandidatesTokenCount + m.ThoughtsTokenCount}
	}
	if resp.ModelVersion != "" {
		u.Model = resp.ModelVersion
	}
	if err := record(ctx, g.Usage, req.JobKind, u); err != nil {
		return nil, u, err
	}
	if len(resp.Candidates) == 0 {
		reason := "no candidates in the response"
		if f := resp.PromptFeedback; f != nil && f.BlockReason != "" {
			reason = fmt.Sprintf("prompt blocked by the provider (blockReason %q)", token(f.BlockReason))
		}
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: reason}
	}
	c := resp.Candidates[0]
	switch c.FinishReason {
	case "STOP":
	case "MAX_TOKENS":
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: "cut off at maxOutputTokens"}
	case "SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: fmt.Sprintf("refused by the model (finishReason %q)", c.FinishReason)}
	default:
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: fmt.Sprintf("stopped early (finishReason %q)", token(c.FinishReason))}
	}
	var text strings.Builder
	for _, p := range c.Content.Parts {
		if !p.Thought {
			text.WriteString(p.Text)
		}
	}
	if text.Len() == 0 {
		return nil, u, &OutputError{JobKind: req.JobKind, Reason: "no text in the response"}
	}
	out, err := req.Schema.check(req.JobKind, text.String())
	return out, u, err
}

// geminiError reads the Google API error body, {"error": {"code",
// "message", "status"}}; status, such as RESOURCE_EXHAUSTED, is the type.
func geminiError(hresp *http.Response, raw []byte) *APIError {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &body) // a body that is not JSON leaves the fields empty
	return &APIError{Type: token(body.Error.Status), RetryAfter: retryAfter(hresp.Header), message: body.Error.Message}
}

func (g *Gemini) route(kind JobKind) (string, string, string) {
	return g.Config.route(ProviderGemini, kind)
}
