package bench

// Cutoffs.
const (
	// Top is the PRD 12 cutoff: "the right entry or its thread in the top
	// 5".
	Top = 5
	// Limit is how many results each question asks for: search_brain's
	// default. Recall at 10 and the reciprocal rank read this far.
	Limit = 10
)

// Doc is one search result as the metrics see it.
type Doc struct {
	ID     int64
	Thread int64 // 0: in no thread
}

// Outcome is how one question's results scored. Relevant entries are the
// ones the question lists as its answer.
type Outcome struct {
	Query    Query
	Results  []Doc // in rank order, at most Limit
	Relevant int
	// Threads are the threads of the relevant entries.
	Threads map[int64]bool
	// Rank is the 1-based rank of the first relevant entry among Results;
	// 0 if none is there (a miss scores 0 in the reciprocal rank).
	Rank int
	// Found5 and Found10 count relevant entries in the top 5 and top 10.
	Found5, Found10 int
	// ThreadHit: one of the top 5 is in the thread of a relevant entry.
	// A relevant entry in a thread counts too.
	ThreadHit bool
	// Chance is the probability that 5 entries drawn at random from those
	// the reader can see would pass (Pass), and EntryChance that they would
	// include a relevant entry (EntryHit), for comparison.
	Chance, EntryChance float64
	// Shared are the question's words that the relevant entries have
	// (Shared); none for a paraphrase.
	Shared []string
}

// Judge scores ranked results against the relevant entries and their
// threads.
func Judge(ranked []Doc, relevant map[int64]bool, threads map[int64]bool) Outcome {
	o := Outcome{Results: ranked, Relevant: len(relevant), Threads: threads}
	for i, d := range ranked {
		if i == Limit {
			break
		}
		if relevant[d.ID] {
			if o.Rank == 0 {
				o.Rank = i + 1
			}
			o.Found10++
			if i < Top {
				o.Found5++
			}
		}
		if i < Top && d.Thread != 0 && threads[d.Thread] {
			o.ThreadHit = true
		}
	}
	return o
}

// EntryHit: a relevant entry is in the top 5.
func (o Outcome) EntryHit() bool { return o.Rank >= 1 && o.Rank <= Top }

// Pass is the PRD 12 test for one question: the right entry or its thread
// in the top 5.
func (o Outcome) Pass() bool { return o.EntryHit() || o.ThreadHit }

// Recall5 is the share of the relevant entries in the top 5.
func (o Outcome) Recall5() float64 { return ratio(o.Found5, o.Relevant) }

// Recall10 is the share of the relevant entries in the top 10.
func (o Outcome) Recall10() float64 { return ratio(o.Found10, o.Relevant) }

// ReciprocalRank is 1/Rank, or 0 when no relevant entry is in the top 10.
func (o Outcome) ReciprocalRank() float64 {
	if o.Rank == 0 {
		return 0
	}
	return 1 / float64(o.Rank)
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

// ChanceAny is the probability that k items drawn at random without
// replacement from n include at least one of m marked items:
// 1 - C(n-m, k) / C(n, k).
func ChanceAny(n, m, k int) float64 {
	if m <= 0 || n <= 0 || k <= 0 {
		return 0
	}
	if k > n {
		k = n
	}
	none := 1.0
	for i := 0; i < k; i++ {
		if n-m-i <= 0 {
			return 1
		}
		none *= float64(n-m-i) / float64(n-i)
	}
	return 1 - none
}

// Summary is the mean of a group of outcomes.
type Summary struct {
	N        int
	Pass     int // PRD 12: right entry or its thread in the top 5
	EntryHit int // a relevant entry in the top 5
	// Chance and EntryChance are the mean chance of Pass and EntryHit for
	// 5 entries drawn at random.
	Chance, EntryChance float64
	Recall5             float64
	Recall10            float64
	MRR                 float64
	NoResults           int // questions that matched nothing at all
}

// Summarize averages outcomes. Every question weighs the same.
func Summarize(os []Outcome) Summary {
	s := Summary{N: len(os)}
	if s.N == 0 {
		return s
	}
	for _, o := range os {
		if o.Pass() {
			s.Pass++
		}
		if o.EntryHit() {
			s.EntryHit++
		}
		if len(o.Results) == 0 {
			s.NoResults++
		}
		s.Chance += o.Chance
		s.EntryChance += o.EntryChance
		s.Recall5 += o.Recall5()
		s.Recall10 += o.Recall10()
		s.MRR += o.ReciprocalRank()
	}
	n := float64(s.N)
	s.Chance /= n
	s.EntryChance /= n
	s.Recall5 /= n
	s.Recall10 /= n
	s.MRR /= n
	return s
}

// PassRate is Pass as a share of N.
func (s Summary) PassRate() float64 { return ratio(s.Pass, s.N) }

// EntryRate is EntryHit as a share of N.
func (s Summary) EntryRate() float64 { return ratio(s.EntryHit, s.N) }

// PassMark is the PRD 12 pass mark: at least 80% of the questions.
const PassMark = 0.80

// Passes reports whether the group meets the PRD 12 pass mark.
func (s Summary) Passes() bool { return s.N > 0 && s.PassRate() >= PassMark }
