// Package embed turns text into vectors for hybrid retrieval (open-source
// PRD section 5, "Provider interfaces", second bullet). It is separate from
// the generative models of internal/llm: an embedding provider only maps text
// to numbers, and search and job place compare the numbers in Go
// (internal/store, entry_embeddings).
//
// Embeddings are off by default (NOMISO_EMBED_PROVIDER unset or "disabled"):
// nothing is sent anywhere and retrieval is FTS5 only. When a provider is
// set, every shared entry's title and body go to it in the background (job
// embed), never a draft; with NOMISO_RETRIEVAL=hybrid each search_brain query
// text goes to it too. docs/retrieval-benchmark.md has the measurements and
// the data disclosure.
package embed

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// Version is the scheme of what is embedded and stored: the entry text
// (store.EmbedText), no task prefix, vectors scaled to unit length. A vector
// stored under another version is embedded again (job embed).
const Version = 1

// Usage is what one call was billed for, as the provider reports it: input
// tokens, 0 when it reports none.
type Usage struct {
	Tokens int64
}

// Embedder maps texts to vectors, one per text, in order. Every vector it
// returns has unit length, so a dot product is the cosine. Errors never
// carry the texts or a key.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, Usage, error)
	// Model names the model, as stored beside each vector.
	Model() string
	// Dim is the vector length, 0 until the first call has returned.
	Dim() int
}

// ErrBadResponse is a provider answer that does not hold one usable vector
// per text.
var ErrBadResponse = errors.New("embed: provider returned unusable vectors")

// normalize checks the provider's vectors (one per text, the same length
// everywhere, the length seen before if any, finite and not all zero) and
// scales each to unit length in place.
func normalize(vecs [][]float32, n, want int) (int, error) {
	if len(vecs) != n {
		return 0, fmt.Errorf("%w: %d vectors for %d texts", ErrBadResponse, len(vecs), n)
	}
	dim := want
	for i, v := range vecs {
		if dim == 0 {
			dim = len(v)
		}
		if len(v) == 0 || len(v) != dim {
			return 0, fmt.Errorf("%w: vector %d has %d dimensions, want %d", ErrBadResponse, i, len(v), dim)
		}
		var sum float64
		for _, x := range v {
			if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
				return 0, fmt.Errorf("%w: vector %d is not finite", ErrBadResponse, i)
			}
			sum += float64(x) * float64(x)
		}
		if sum == 0 {
			return 0, fmt.Errorf("%w: vector %d is zero", ErrBadResponse, i)
		}
		inv := float32(1 / math.Sqrt(sum))
		for j := range v {
			v[j] *= inv
		}
	}
	return dim, nil
}
