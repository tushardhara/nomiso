package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// Timeout bounds one call to a provider. A local model that is not loaded
// yet can take seconds to answer the first call (nomic-embed-text on Ollama
// 0.5.11 took 13.6 s to load, observed 15 Dec 2026); callers on a request
// path pass a shorter context.
const Timeout = 60 * time.Second

// maxResponse bounds a provider's answer: 64 texts of 3,072 dimensions as
// JSON are about 4 MB.
const maxResponse = 32 << 20

// poster sends one JSON request and decodes the JSON answer. It never puts
// the request body or the key in an error.
type poster struct {
	url       string // the endpoint
	key       string // bearer token, "" for none
	userAgent string
	client    *http.Client
	dim       atomic.Int64 // vector length seen, 0 before the first answer
}

func newPoster(endpoint, key, userAgent string) *poster {
	return &poster{url: endpoint, key: key, userAgent: userAgent, client: &http.Client{Timeout: Timeout,
		// A redirect would carry the texts (and the key) somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// post sends in and decodes the answer into out. errMsg reads a provider's
// error body into a short reason that must not echo the key.
func (p *poster) post(ctx context.Context, provider string, in, out any, errMsg func([]byte) string) error {
	b, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("embed: %s: encode request: %w", provider, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("embed: %s: %w", provider, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if p.userAgent != "" {
		req.Header.Set("User-Agent", p.userAgent)
	}
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		// url.Error names the endpoint, which holds no secret.
		return fmt.Errorf("embed: %s: %w", provider, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return fmt.Errorf("embed: %s: read response: %w", provider, err)
	}
	if resp.StatusCode != http.StatusOK {
		reason := errMsg(body)
		if p.key != "" {
			reason = strings.ReplaceAll(reason, p.key, "[key]")
		}
		if reason != "" {
			reason = ": " + reason
		}
		return fmt.Errorf("embed: %s: HTTP %d%s", provider, resp.StatusCode, reason)
	}
	if len(body) > maxResponse {
		return fmt.Errorf("embed: %s: response larger than %d bytes", provider, maxResponse)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrBadResponse, provider, err)
	}
	return nil
}

// finish normalizes vecs and remembers their length: a model that changes
// length between calls is an error, as stored vectors would not compare.
func (p *poster) finish(vecs [][]float32, n int) ([][]float32, error) {
	dim, err := normalize(vecs, n, int(p.dim.Load()))
	if err != nil {
		return nil, err
	}
	p.dim.Store(int64(dim))
	return vecs, nil
}

// short cuts a provider's error text to one line of at most 200 bytes.
func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

var errNoTexts = errors.New("embed: no texts")
