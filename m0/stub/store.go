package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Entry is one stored research entry. M0 keeps everything in memory.
type Entry struct {
	ID         int       `json:"id"`
	Author     string    `json:"author"`
	Created    time.Time `json:"created"`
	Kind       string    `json:"kind"`
	Evidence   string    `json:"evidence"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	Detail     string    `json:"detail,omitempty"`
	Status     string    `json:"status"` // shared, draft, or replaced (hidden)
	SourceRef  string    `json:"source_ref,omitempty"`
	ConvKey    string    `json:"conversation_key,omitempty"`
	ThreadHint string    `json:"thread_hint,omitempty"`
	Proposed   bool      `json:"proposed_decision,omitempty"`
	idemKey    string
}

// NewEntry is one entry as submitted through sync_research.
type NewEntry struct {
	Kind       string     `json:"kind" jsonschema:"one of: finding, hypothesis, experiment, decision, question"`
	Evidence   string     `json:"evidence" jsonschema:"one of: ai_suggestion, external_claim, observation, tested"`
	Title      string     `json:"title" jsonschema:"short title, max 140 characters"`
	Body       string     `json:"body" jsonschema:"the claim and why it matters, max 1500 characters"`
	Detail     string     `json:"detail,omitempty" jsonschema:"method, numbers, links, quotes, max 8000 characters"`
	ThreadHint string     `json:"thread_hint,omitempty" jsonschema:"optional thread id or title"`
	RelatesTo  []Relation `json:"relates_to,omitempty" jsonschema:"optional links to existing entries"`
}

// Relation links a new entry to an existing one.
type Relation struct {
	EntryID  int    `json:"entry_id"`
	Relation string `json:"relation" jsonschema:"one of: supports, contradicts, duplicates, supersedes, related"`
}

var (
	validKinds     = set("finding", "hypothesis", "experiment", "decision", "question")
	validEvidence  = set("ai_suggestion", "external_claim", "observation", "tested")
	validRelations = set("supports", "contradicts", "duplicates", "supersedes", "related")
	validShare     = set("now", "draft")
	// PRD section 10.3, as regexes: a bare "sk-" substring also matches
	// ordinary words such as "risk-free".
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		regexp.MustCompile(`(?i)\bpassword\s*[=:]\s*\S+`),
		regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
	}
)

func set(vs ...string) map[string]bool {
	m := make(map[string]bool, len(vs))
	for _, v := range vs {
		m[v] = true
	}
	return m
}

// Store is a concurrency-safe in-memory entry store.
type Store struct {
	mu      sync.Mutex
	entries []Entry
	byKey   map[string]int // idempotency key -> entry id
	nextID  int
	now     func() time.Time
}

// NewStore returns an empty store using now for timestamps.
func NewStore(now func() time.Time) *Store {
	return &Store{byKey: map[string]int{}, nextID: 1, now: now}
}

// ErrValidation marks input the caller can fix.
var ErrValidation = errors.New("invalid input")

// Entry statuses. A replaced draft stays in the slice, so ids keep indexing
// it and its idempotency key still finds it, but search never returns it.
const (
	statusShared   = "shared"
	statusDraft    = "draft"
	statusReplaced = "replaced"
)

// Sync validates and stores entries for author. All or nothing.
// share is "now" or "draft". Returns the stored entries in input order.
//
// With a conversation key (docs/prompts/M0-no-typing.md), a draft call
// replaces the author's earlier drafts from that conversation, so a long chat
// does not pile up copies, and a now call shares them. Content resent
// unchanged brings its replaced entry back rather than adding a copy.
func (s *Store) Sync(author, share, sourceRef, convKey string, in []NewEntry) ([]Entry, error) {
	if !validShare[share] {
		return nil, fmt.Errorf("%w: share must be \"now\" or \"draft\"", ErrValidation)
	}
	if len(in) < 1 || len(in) > 10 {
		return nil, fmt.Errorf("%w: send 1 to 10 entries, got %d", ErrValidation, len(in))
	}
	for i, e := range in {
		if err := validate(e); err != nil {
			return nil, fmt.Errorf("%w: entry %d: %s", ErrValidation, i+1, err)
		}
	}
	status := statusShared
	if share == "draft" {
		status = statusDraft
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if convKey != "" {
		for i := range s.entries {
			if e := &s.entries[i]; e.Author == author && e.ConvKey == convKey && e.Status == statusDraft {
				if status == statusDraft {
					e.Status = statusReplaced
				} else {
					e.Status = statusShared
				}
			}
		}
	}
	out := make([]Entry, 0, len(in))
	for _, e := range in {
		key := idemKey(author, sourceRef, convKey, e)
		if id, ok := s.byKey[key]; ok {
			old := &s.entries[id-1]
			// Resent after a replace: bring it back. Resent with "now": share it.
			if old.Status == statusReplaced || (old.Status == statusDraft && status == statusShared) {
				old.Status = status
			}
			out = append(out, *old)
			continue
		}
		stored := Entry{
			ID:         s.nextID,
			Author:     author,
			Created:    s.now().UTC(),
			Kind:       e.Kind,
			Evidence:   e.Evidence,
			Title:      strings.TrimSpace(e.Title),
			Body:       strings.TrimSpace(e.Body),
			Detail:     strings.TrimSpace(e.Detail),
			Status:     status,
			SourceRef:  sourceRef,
			ConvKey:    convKey,
			ThreadHint: e.ThreadHint,
			Proposed:   e.Kind == "decision", // PRD 8: decisions are always proposed
			idemKey:    key,
		}
		s.entries = append(s.entries, stored)
		s.byKey[key] = stored.ID
		s.nextID++
		out = append(out, stored)
	}
	return out, nil
}

func validate(e NewEntry) error {
	switch {
	case !validKinds[e.Kind]:
		return fmt.Errorf("kind %q is not one of finding, hypothesis, experiment, decision, question", e.Kind)
	case !validEvidence[e.Evidence]:
		return fmt.Errorf("evidence %q is not one of ai_suggestion, external_claim, observation, tested", e.Evidence)
	case strings.TrimSpace(e.Title) == "":
		return errors.New("title is empty")
	case strings.TrimSpace(e.Body) == "":
		return errors.New("body is empty")
	case utf8.RuneCountInString(e.Title) > 140:
		return errors.New("title is longer than 140 characters")
	case utf8.RuneCountInString(e.Body) > 1500:
		return errors.New("body is longer than 1500 characters")
	case utf8.RuneCountInString(e.Detail) > 8000:
		return errors.New("detail is longer than 8000 characters")
	}
	for _, r := range e.RelatesTo {
		if !validRelations[r.Relation] {
			return fmt.Errorf("relation %q is not one of supports, contradicts, duplicates, supersedes, related", r.Relation)
		}
	}
	text := e.Title + "\n" + e.Body + "\n" + e.Detail
	for _, p := range secretPatterns {
		if p.MatchString(text) {
			return errors.New("text looks like it contains a credential; remove it and retry")
		}
	}
	return nil
}

func idemKey(author, sourceRef, convKey string, e NewEntry) string {
	h := sha256.New()
	for _, part := range []string{author, sourceRef, convKey, e.Kind, e.Evidence, e.Title, e.Body, e.Detail} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SearchQuery holds search_brain filters.
type SearchQuery struct {
	Query  string
	Kind   string
	Author string
	Limit  int
}

// Search returns shared entries plus the caller's own drafts that match every
// query term (case-insensitive substring), best match first.
func (s *Store) Search(caller string, q SearchQuery) []Entry {
	limit := q.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 25 {
		limit = 25
	}
	terms := strings.Fields(strings.ToLower(q.Query))

	s.mu.Lock()
	defer s.mu.Unlock()
	type hit struct {
		e     Entry
		score int
	}
	var hits []hit
	for _, e := range s.entries {
		if e.Status == statusReplaced || (e.Status == statusDraft && e.Author != caller) {
			continue
		}
		if q.Kind != "" && e.Kind != q.Kind {
			continue
		}
		if q.Author != "" && !strings.EqualFold(e.Author, q.Author) {
			continue
		}
		text := strings.ToLower(e.Title + " " + e.Body + " " + e.Detail)
		score := 0
		matched := true
		for _, t := range terms {
			n := strings.Count(text, t)
			if n == 0 {
				matched = false
				break
			}
			score += n
		}
		if !matched {
			continue
		}
		hits = append(hits, hit{e, score})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].e.Created.After(hits[j].e.Created)
	})
	out := make([]Entry, 0, min(limit, len(hits)))
	for i := 0; i < len(hits) && i < limit; i++ {
		out = append(out, hits[i].e)
	}
	return out
}

// Seed loads about 15 dummy entries from three fictional authors.
// Dummy data only: AGENTS.md rule 4.
func (s *Store) Seed() {
	seed := []struct {
		author string
		e      NewEntry
	}{
		{"fictional-ada", NewEntry{Kind: "finding", Evidence: "observation", Title: "Onboarding drop-off at pricing step", Body: "In the dummy funnel, most test users leave on the pricing screen before choosing a plan."}},
		{"fictional-ada", NewEntry{Kind: "hypothesis", Evidence: "ai_suggestion", Title: "Annual discount may reduce pricing drop-off", Body: "Showing the annual discount first could make the pricing step feel cheaper."}},
		{"fictional-ada", NewEntry{Kind: "experiment", Evidence: "tested", Title: "Pricing page A/B on dummy cohort", Body: "Variant B (annual first) converted better on a made-up cohort of 40.", Detail: "Hypothesis: annual-first helps.\nMethod: split dummy cohort.\nResult: B ahead, small sample."}},
		{"fictional-ada", NewEntry{Kind: "question", Evidence: "observation", Title: "Do teams prefer seat or usage pricing?", Body: "Unclear whether small teams want per-seat or per-usage billing."}},
		{"fictional-ada", NewEntry{Kind: "decision", Evidence: "observation", Title: "Keep a free tier for the sandbox", Body: "Proposed: keep a limited free tier so people can try the sandbox."}},
		{"fictional-bo", NewEntry{Kind: "finding", Evidence: "tested", Title: "Cache cuts p95 latency below 300 ms", Body: "Adding a read cache in the toy service brought p95 latency under 300 ms."}},
		{"fictional-bo", NewEntry{Kind: "finding", Evidence: "external_claim", Title: "Vendor claims cold starts under 50 ms", Body: "A vendor blog claims cold starts below 50 ms; not verified by us."}},
		{"fictional-bo", NewEntry{Kind: "hypothesis", Evidence: "ai_suggestion", Title: "Batching writes could halve DB load", Body: "Grouping writes into batches of 50 might halve database load in the toy service."}},
		{"fictional-bo", NewEntry{Kind: "question", Evidence: "observation", Title: "Is SQLite enough for three users?", Body: "Need to confirm a single SQLite file handles the expected write rate."}},
		{"fictional-bo", NewEntry{Kind: "experiment", Evidence: "tested", Title: "Load test of toy API at 50 rps", Body: "Toy API held 50 requests per second with no errors for ten minutes.", Detail: "Method: synthetic load.\nResult: 0 errors, p99 410 ms."}},
		{"fictional-cy", NewEntry{Kind: "finding", Evidence: "observation", Title: "Interviewees want a weekly summary", Body: "Three made-up interviewees asked for a weekly summary instead of daily."}},
		{"fictional-cy", NewEntry{Kind: "finding", Evidence: "observation", Title: "Pricing confusion mentioned in interviews", Body: "Two dummy interviewees found the pricing page confusing, matching the funnel drop-off."}},
		{"fictional-cy", NewEntry{Kind: "hypothesis", Evidence: "ai_suggestion", Title: "Slack delivery beats email for digests", Body: "Teams may read a Slack digest more often than an email one."}},
		{"fictional-cy", NewEntry{Kind: "question", Evidence: "observation", Title: "What time should the digest arrive?", Body: "Open question whether the digest should arrive in the evening or the morning."}},
		{"fictional-cy", NewEntry{Kind: "decision", Evidence: "observation", Title: "Run interviews in two-week batches", Body: "Proposed: batch user interviews every two weeks to compare notes."}},
	}
	for i, x := range seed {
		if _, err := s.Sync(x.author, "now", fmt.Sprintf("seed chat %d", i+1), "", []NewEntry{x.e}); err != nil {
			panic(fmt.Sprintf("seed entry %d invalid: %v", i+1, err)) // programmer error
		}
	}
}
