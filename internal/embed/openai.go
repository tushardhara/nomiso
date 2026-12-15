package embed

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// OpenAI calls an OpenAI-compatible POST {base}/embeddings with a bearer key.
//
// Request and answer as documented at
// https://developers.openai.com/api/reference/resources/embeddings/methods/create
// (platform.openai.com/docs/api-reference/embeddings/create redirects there),
// read 15 Dec 2026: the request is {"model", "input" (a string or an array
// of at most 2,048 strings, none empty, each at most 8,192 tokens, at most
// 300,000 tokens in all), "encoding_format" ("float" by default),
// "dimensions", "user"}; the answer is {"object": "list", "data":
// [{"object": "embedding", "embedding": [...], "index"}], "model", "usage":
// {"prompt_tokens", "total_tokens"}}. Only model, input and encoding_format
// are sent. Not run against the live API (it bills per token).
type OpenAI struct {
	model string
	p     *poster
}

// NewOpenAI returns an OpenAI-compatible embedder for model at base, such
// as https://api.openai.com/v1. base is validated by Load; key must not be
// empty.
func NewOpenAI(base, model, key, userAgent string) *OpenAI {
	return &OpenAI{model: model, p: newPoster(base+"/embeddings", key, userAgent)}
}

func (o *OpenAI) Model() string { return o.model }
func (o *OpenAI) Dim() int      { return int(o.p.dim.Load()) }

// OpenAIMaxInputs is the most texts one request may carry.
const OpenAIMaxInputs = 2048

type openAIRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	EncodingFormat string   `json:"encoding_format"`
}

type openAIResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Usage struct {
		PromptTokens int64 `json:"prompt_tokens"`
	} `json:"usage"`
}

// Embed sends texts in one request and puts the answers back in input
// order by their index.
func (o *OpenAI) Embed(ctx context.Context, texts []string) ([][]float32, Usage, error) {
	if len(texts) == 0 {
		return nil, Usage{}, errNoTexts
	}
	if len(texts) > OpenAIMaxInputs {
		return nil, Usage{}, fmt.Errorf("embed: openai: %d texts in one call, at most %d", len(texts), OpenAIMaxInputs)
	}
	for i, t := range texts {
		if strings.TrimSpace(t) == "" {
			return nil, Usage{}, fmt.Errorf("embed: openai: text %d is empty", i)
		}
	}
	var out openAIResponse
	if err := o.p.post(ctx, "openai", openAIRequest{Model: o.model, Input: texts, EncodingFormat: "float"}, &out, openAIError); err != nil {
		return nil, Usage{}, err
	}
	vecs := make([][]float32, len(texts))
	if len(out.Data) != len(texts) {
		return nil, Usage{}, fmt.Errorf("%w: %d vectors for %d texts", ErrBadResponse, len(out.Data), len(texts))
	}
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(texts) || vecs[d.Index] != nil {
			return nil, Usage{}, fmt.Errorf("%w: index %d out of range or repeated", ErrBadResponse, d.Index)
		}
		vecs[d.Index] = d.Embedding
	}
	vecs, err := o.p.finish(vecs, len(texts))
	if err != nil {
		return nil, Usage{}, err
	}
	return vecs, Usage{Tokens: out.Usage.PromptTokens}, nil
}

// openAIError keeps only the error's type and code: its message can quote
// part of a wrong key ("Incorrect API key provided: sk-…").
func openAIError(body []byte) string {
	var e struct {
		Error struct {
			Type string `json:"type"`
			Code any    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	var parts []string
	if e.Error.Type != "" {
		parts = append(parts, e.Error.Type)
	}
	if c, ok := e.Error.Code.(string); ok && c != "" {
		parts = append(parts, c)
	}
	return short(strings.Join(parts, " "))
}
