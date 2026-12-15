package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"path/filepath"
	"testing"
)

// BenchmarkVectorScan times the exact scan end to end through SQLite at
// nomic-embed-text's 768 dimensions, with random unit vectors:
//
//	go test ./internal/store -run '^$' -bench VectorScan -benchtime 20x
//
// Results are in docs/retrieval-benchmark.md.
func BenchmarkVectorScan(b *testing.B) {
	const dim = 768
	for _, n := range []int{1000, 10000, 50000} {
		b.Run(fmt.Sprintf("entries=%d", n), func(b *testing.B) {
			ctx := context.Background()
			s, err := Open(ctx, filepath.Join(b.TempDir(), "n.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			reader := fillVectors(b, s, n, dim)
			q := SearchQuery{ReaderID: reader, Text: "battery swap schedule", Limit: 10}
			qv := QueryVector{Model: testModel, Version: 1, Vec: randomUnit(rand.New(rand.NewPCG(1, 2)), dim)}
			b.Run("vector", func(b *testing.B) {
				for b.Loop() {
					if _, err := s.SearchVector(ctx, q, qv); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("hybrid", func(b *testing.B) {
				for b.Loop() {
					if _, err := s.SearchHybrid(ctx, q, qv); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

// fillVectors writes n shared entries with vectors in one transaction and
// returns the author's id.
func fillVectors(b *testing.B, s *Store, n, dim int) int64 {
	b.Helper()
	ctx := context.Background()
	p, err := s.AddPerson(ctx, "ada", "ada@example.com")
	if err != nil {
		b.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(3, 4))
	words := []string{"battery", "swap", "schedule", "pricing", "dock", "rider", "theft", "mechanic", "onboarding", "pass"}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO captures (person_id, source, consent, idempotency_key, created)
			VALUES (?, 'cli', 'explicit', 'bench', ?)`, p.ID, s.Now())
		if err != nil {
			return err
		}
		capture, _ := res.LastInsertId()
		for i := range n {
			title := fmt.Sprintf("%s %s note %d", words[rng.IntN(len(words))], words[rng.IntN(len(words))], i)
			res, err := tx.ExecContext(ctx, `INSERT INTO entries (capture_id, author_id, kind, evidence, title, body, status, created, shared_at)
				VALUES (?, ?, 'finding', 'observation', ?, 'A short body about the fleet.', 'shared', ?, ?)`, capture, p.ID, title, s.Now(), s.Now())
			if err != nil {
				return err
			}
			id, _ := res.LastInsertId()
			if _, err := tx.ExecContext(ctx, `INSERT INTO entry_embeddings (entry_id, model, dim, version, fingerprint, vec, created)
				VALUES (?, ?, ?, 1, ?, ?, ?)`, id, testModel, dim, Fingerprint(title), encodeVec(randomUnit(rng, dim)), s.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	return p.ID
}

func randomUnit(rng *rand.Rand, dim int) []float32 {
	v := make([]float32, dim)
	var sum float64
	for i := range v {
		x := rng.NormFloat64()
		v[i] = float32(x)
		sum += x * x
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(sum))
	}
	return v
}
