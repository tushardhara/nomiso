package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/tushardhara/nomiso/internal/llm"
	dataset "github.com/tushardhara/nomiso/internal/seed"
)

// Exports for the end-to-end eval (eval_seed_test.go, package jobs_test,
// which imports internal/eval, which imports this package).

// Update is the -update flag, which rewrites recordings and golden files.
var Update = update

// EvalOracle answers the eval's refresh and review calls from the answer
// key and records each answer under dir, as the seeded harnesses of each
// job do: refresh by refreshOracle and review by reviewOracle (unchanged).
// Each answer is then replayed through llm.Fake, so the schema check and
// the usage row are a recording's. It never answers job place: the eval
// replays TestPlaceSeededDataset's recordings for that, with their four
// misses. None of this is a model; it is what a careful model would say.
func EvalOracle(t *testing.T, dir string, usage llm.UsageRecorder, ds dataset.Dataset, ids map[string]int64) llm.LLM {
	return &evalOracle{
		t:       t,
		dir:     dir,
		usage:   usage,
		refresh: &scriptedRefresh{t: t, dir: dir, usage: usage, answer: refreshOracle(t, ds, ids)},
		review:  &scriptedReview{t: t, dir: dir, usage: usage, answer: reviewOracle(t, ds)},
	}
}

type evalOracle struct {
	t       *testing.T
	dir     string
	usage   llm.UsageRecorder
	refresh *scriptedRefresh
	review  *scriptedReview
}

func (o *evalOracle) Complete(ctx context.Context, req llm.Request) (json.RawMessage, llm.Usage, error) {
	switch req.JobKind {
	case llm.Refresh:
		return o.refresh.Complete(ctx, req)
	case llm.Review:
		return o.review.Complete(ctx, req)
	}
	return nil, llm.Usage{}, fmt.Errorf("eval oracle: no answer for job %s: job place replays TestPlaceSeededDataset's recordings", req.JobKind)
}
