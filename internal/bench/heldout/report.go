package heldout

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"

	"github.com/tushardhara/nomiso/internal/bench"
	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/seed"
	"github.com/tushardhara/nomiso/internal/store"
)

// Report runs everything with e, in scratch databases under dir, and
// writes: the M2 benchmark under each method; the dev teams, with the
// thresholds tuned on them; and the held-out teams, scored once with the
// thresholds frozen for e's model in thresholds.json. With none frozen the
// held-out teams are not scored: freeze first (docs/retrieval-benchmark.md).
func Report(ctx context.Context, w io.Writer, dir string, e embed.Embedder, withTimes bool) error {
	if err := M2(ctx, w, filepath.Join(dir, "m2.db"), e); err != nil {
		return err
	}
	teams, err := Teams()
	if err != nil {
		return err
	}
	r, err := Run(ctx, dir, teams, e)
	if err != nil {
		return err
	}
	dev := r.Split(Dev)
	tuned := Calibrate(r.Model, dev.Places)
	b, err := json.Marshal(tuned)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "## Dev teams (thresholds tuned here)\n\nTuned on dev: %s\n\n", b)
	dev.Write(w, tuned, withTimes)
	frozen, ok, err := Frozen(r.Model)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintf(w, "\n## Held-out teams\n\nNot scored: no thresholds are frozen for model %s in internal/bench/heldout/thresholds.json.\n", r.Model)
		return nil
	}
	fmt.Fprintf(w, "\n## Held-out teams (frozen thresholds)\n\n")
	r.Split(Heldout).Write(w, frozen, withTimes)
	return nil
}

// M2 runs the M2 retrieval benchmark (docs/M2-benchmark.md) on the seeded
// dataset under each method and writes each summary.
func M2(ctx context.Context, w io.Writer, dbPath string, e embed.Embedder) error {
	ds, err := seed.Get("m2")
	if err != nil {
		return err
	}
	set, err := bench.Get("m2")
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	res, err := seed.Load(ctx, st, ds, seed.Options{})
	if err != nil {
		return err
	}
	if _, _, err := (&jobs.Embedder{Store: st, Embed: e}).Sweep(ctx, jobs.EmbedRunLimit); err != nil {
		return fmt.Errorf("heldout: m2: %w", err)
	}
	query := func(ctx context.Context, text string) (store.QueryVector, error) {
		v, _, err := e.Embed(ctx, []string{text})
		if err != nil {
			return store.QueryVector{}, err
		}
		return store.QueryVector{Model: e.Model(), Version: embed.Version, Vec: v[0]}, nil
	}
	fmt.Fprintf(w, "## M2 retrieval benchmark (seeded dataset, %d paraphrase and keyword questions), model %s\n\n", len(set.Queries), e.Model())
	for _, mode := range Modes {
		search := bench.SearchFunc(st.Search)
		if mode != FTS {
			search = func(ctx context.Context, q store.SearchQuery) ([]store.Hit, error) {
				qv, err := query(ctx, q.Text)
				if err != nil {
					return nil, err
				}
				if mode == Vector {
					return st.SearchVector(ctx, q, qv)
				}
				return st.SearchHybrid(ctx, q, qv)
			}
		}
		r, err := bench.RunWith(ctx, st, set, ds, res.Entries, search)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "### %s\n\n", mode)
		r.WriteSummary(w)
	}
	return nil
}
