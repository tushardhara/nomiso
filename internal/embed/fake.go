package embed

import (
	"context"
	"hash/fnv"
	"strings"
	"sync/atomic"
	"unicode"
)

// Fake is a deterministic offline embedder for tests and the offline
// benchmark: each lower-cased word, and its first four letters as a crude
// stem, is hashed to a signed bucket ("feature hashing"). It sends nothing
// anywhere. It is lexical, like FTS5, so it knows no synonyms: its scores
// test the plumbing, never the quality of semantic retrieval.
type Fake struct {
	// Dimension is the vector length; 0 means 256.
	Dimension int
	// Err, if set, is returned by every call, for fallback tests.
	Err error
	// Calls counts calls to Embed.
	Calls atomic.Int64
}

// FakeModel is the model name Fake reports.
const FakeModel = "fake-hash-v1"

func (f *Fake) Model() string { return FakeModel }

func (f *Fake) Dim() int {
	if f.Dimension > 0 {
		return f.Dimension
	}
	return 256
}

func (f *Fake) Embed(_ context.Context, texts []string) ([][]float32, Usage, error) {
	f.Calls.Add(1)
	if f.Err != nil {
		return nil, Usage{}, f.Err
	}
	if len(texts) == 0 {
		return nil, Usage{}, errNoTexts
	}
	dim := f.Dim()
	out := make([][]float32, len(texts))
	var tokens int64
	for i, t := range texts {
		v := make([]float32, dim)
		words := strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		for _, w := range words {
			add(v, w, 1)
			if r := []rune(w); len(r) > 4 {
				add(v, string(r[:4])+"~", 0.5)
			}
		}
		tokens += int64(len(words))
		v[0] += 1e-3 // never all zero, even for a text with no words
		out[i] = v
	}
	if _, err := normalize(out, len(texts), dim); err != nil {
		return nil, Usage{}, err
	}
	return out, Usage{Tokens: tokens}, nil
}

func add(v []float32, feature string, weight float32) {
	h := fnv.New64a()
	h.Write([]byte(feature))
	x := h.Sum64()
	if x&1 == 1 {
		weight = -weight
	}
	v[(x>>1)%uint64(len(v))] += weight
}
