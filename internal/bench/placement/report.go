package placement

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/tushardhara/nomiso/internal/bench/heldout"
)

// Summary is one split under one policy.
type Summary struct {
	Split, Policy string
	Items         int
	DataBytes     [2]int   // mean and 95th percentile
	Reserve       [2]int64 // mean and 95th percentile
	Offered       float64  // mean threads offered
	GoldOffered   heldout.Count
	// With a model:
	Asked                 bool
	Right, Known, New     heldout.Count // all items, known-thread items, new topics
	Rejected, Failed      int
	In, Out               float64 // mean tokens a call, as the provider counted them
	TookP50, TookP95      time.Duration
	BytesPerInToken       float64        // data block bytes per input token, over answered calls
	Reasons               map[string]int // rejected answers by reason
}

// Summarize groups outcomes by split and policy, in the order they first
// appear.
func Summarize(os []Outcome) []Summary {
	type key struct{ split, policy string }
	var order []key
	groups := map[key][]Outcome{}
	for _, o := range os {
		k := key{o.Split, o.Policy}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], o)
	}
	var out []Summary
	for _, k := range order {
		g := groups[k]
		s := Summary{Split: k.split, Policy: k.policy, Items: len(g)}
		var bytes []int
		var res []int64
		var took []time.Duration
		var offered, inSum, outSum, inBytes, inTok float64
		for _, o := range g {
			bytes, res = append(bytes, o.DataBytes), append(res, o.Reserve)
			offered += float64(o.Offered)
			if o.Gold != 0 {
				s.GoldOffered.N++
				if o.GoldOffered {
					s.GoldOffered.K++
				}
			}
			if !o.Asked {
				continue
			}
			s.Asked = true
			took = append(took, o.Took)
			inSum, outSum = inSum+float64(o.In), outSum+float64(o.Out)
			if o.In > 0 {
				inBytes, inTok = inBytes+float64(o.DataBytes), inTok+float64(o.In)
			}
			s.Rejected += b2i(o.Rejected)
			if o.Rejected {
				if s.Reasons == nil {
					s.Reasons = map[string]int{}
				}
				s.Reasons[o.Reason]++
			}
			s.Failed += b2i(o.Failed)
			s.Right.N++
			s.Right.K += b2i(o.Right())
			c := &s.Known
			if o.Gold == 0 {
				c = &s.New
			}
			c.N++
			c.K += b2i(o.Right())
		}
		n := float64(len(g))
		s.Offered = offered / n
		s.DataBytes = [2]int{int(mean(bytes)), pct(bytes, 95)}
		s.Reserve = [2]int64{int64(mean(res)), pct(res, 95)}
		if s.Asked {
			s.In, s.Out = inSum/n, outSum/n
			s.TookP50, s.TookP95 = pct(took, 50), pct(took, 95)
			if inTok > 0 {
				s.BytesPerInToken = inBytes / inTok
			}
		}
		out = append(out, s)
	}
	return out
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func mean[T int | int64](xs []T) float64 {
	if len(xs) == 0 {
		return 0
	}
	var t float64
	for _, x := range xs {
		t += float64(x)
	}
	return t / float64(len(xs))
}

// pct is the nearest-rank percentile.
func pct[T int | int64 | time.Duration](xs []T, p int) T {
	if len(xs) == 0 {
		var zero T
		return zero
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	i := (p*len(s)+99)/100 - 1
	return s[max(i, 0)]
}

// Write prints the summaries as two tables: the input each policy sends,
// and, if a model answered, what it answered.
func Write(w io.Writer, model string, sums []Summary) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "split\tpolicy\titems\tdata bytes mean/p95\tcap input estimate mean/p95\tthreads offered\tright thread offered (known)")
	for _, s := range sums {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d / %d\t%d / %d\t%.1f\t%s\n", s.Split, s.Policy, s.Items, s.DataBytes[0], s.DataBytes[1],
			s.Reserve[0], s.Reserve[1], s.Offered, s.GoldOffered)
	}
	tw.Flush()
	if !slices.ContainsFunc(sums, func(s Summary) bool { return s.Asked }) {
		fmt.Fprintln(w, "\nNo model asked (dry run).")
		return
	}
	fmt.Fprintf(w, "\nAnswers from %s (not applied):\n", model)
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "split\tpolicy\tright\tknown thread\tnew topic\trejected\tfailed\tin tokens\tout tokens\tdata bytes/in token\tp50/p95 s")
	for _, s := range sums {
		if !s.Asked {
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%.0f\t%.0f\t%.2f\t%.1f / %.1f\n", s.Split, s.Policy, s.Right, s.Known, s.New,
			s.Rejected, s.Failed, s.In, s.Out, s.BytesPerInToken, s.TookP50.Seconds(), s.TookP95.Seconds())
	}
	tw.Flush()
	for _, s := range sums {
		reasons := slices.Sorted(maps.Keys(s.Reasons))
		for _, r := range reasons {
			fmt.Fprintf(w, "rejected, %s %s: %d x %s\n", s.Split, s.Policy, s.Reasons[r], r)
		}
	}
	fmt.Fprintln(w, "\nPercentages with 95% Wilson intervals. \"right\" counts the gold thread for a known topic and \"new\" for a new one.")
}
