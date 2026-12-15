package embed

import (
	"context"
	"encoding/json"
)

// Ollama calls a local Ollama server's POST /api/embed.
//
// Request and answer as documented at https://docs.ollama.com/api/embed and
// https://github.com/ollama/ollama/blob/main/docs/api.md ("Generate
// Embeddings"), both read 15 Dec 2026: the request is {"model", "input"
// (a string or a list of strings), "truncate" (default true), ...}; the
// answer is {"model", "embeddings": [[...], ...], "total_duration",
// "load_duration", "prompt_eval_count"}. Only model, input as a list and
// truncate are sent. Checked against Ollama 0.5.11 the same day: 768
// dimensions for nomic-embed-text, already unit length; an unknown model is
// HTTP 404 with {"error": "model \"…\" not found, try pulling it first"}.
type Ollama struct {
	model string
	p     *poster
}

// NewOllama returns an Ollama embedder for model at base, such as
// http://127.0.0.1:11434. base is validated by Load.
func NewOllama(base, model, userAgent string) *Ollama {
	return &Ollama{model: model, p: newPoster(base+"/api/embed", "", userAgent)}
}

func (o *Ollama) Model() string { return o.model }
func (o *Ollama) Dim() int      { return int(o.p.dim.Load()) }

type ollamaRequest struct {
	Model    string   `json:"model"`
	Input    []string `json:"input"`
	Truncate bool     `json:"truncate"`
}

type ollamaResponse struct {
	Embeddings      [][]float32 `json:"embeddings"`
	PromptEvalCount int64       `json:"prompt_eval_count"`
}

// Embed sends texts in one request. Ollama truncates a text longer than the
// model's context; entries are at most 140 + 1,500 characters.
func (o *Ollama) Embed(ctx context.Context, texts []string) ([][]float32, Usage, error) {
	if len(texts) == 0 {
		return nil, Usage{}, errNoTexts
	}
	var out ollamaResponse
	if err := o.p.post(ctx, "ollama", ollamaRequest{Model: o.model, Input: texts, Truncate: true}, &out, ollamaError); err != nil {
		return nil, Usage{}, err
	}
	vecs, err := o.p.finish(out.Embeddings, len(texts))
	if err != nil {
		return nil, Usage{}, err
	}
	return vecs, Usage{Tokens: out.PromptEvalCount}, nil
}

// ollamaError reads {"error": "..."}.
func ollamaError(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	return short(e.Error)
}
