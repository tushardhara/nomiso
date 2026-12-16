package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Token caps (PRD 7.3 and 15). Capped wraps the LLM every job uses and
// refuses a call before it is sent when the call could take the day's usage
// over a cap. There is always a daily cap across all job kinds; each kind
// may have its own daily cap as well. A day is a day in the team's zone
// (jobs.TeamZone), from midnight to midnight, counted from llm_usage.
const (
	// EnvDailyTokens is the daily cap across all job kinds, in tokens
	// (input and output together). Unset: DefaultDailyTokens.
	EnvDailyTokens = "NOMISO_LLM_DAILY_TOKENS"
	// EnvMonthlyTokens caps all job kinds together per calendar month in
	// the team's zone. Unset: no monthly cap; the daily cap still bounds a
	// month at about 31 days of it.
	EnvMonthlyTokens = "NOMISO_LLM_MONTHLY_TOKENS"
)

// EnvKindTokens is the variable that sets a job kind's own daily cap, such as
// NOMISO_LLM_DAILY_TOKENS_REFRESH. Unset: the kind has no cap of its own and
// only the daily cap across all kinds applies.
func EnvKindTokens(k JobKind) string {
	return "NOMISO_LLM_DAILY_TOKENS_" + strings.ToUpper(string(k))
}

// EmbedUsageKind is the job_kind of embedding calls in llm_usage
// (embed.UsageKind). The caps here do not count them: embedding tokens cost
// a small fraction of generated ones and have their own daily cap
// (embed.Metered), so a day of searches never stops placement.
const EmbedUsageKind = "embed"

// DefaultDailyTokens is the daily cap when EnvDailyTokens is unset. It is the
// PRD 15 daily estimate (about 250,000 input and 26,000 output tokens)
// rounded up, so the planned volume fits and a runaway job does not. It is
// provisional: the cap values are the user's call (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/prompts/M1-M3.md,
// PR 20), and PRD 15 records what it costs.
const DefaultDailyTokens int64 = 300_000

// RequestOverhead is what a reservation adds to the input estimate for what
// the API puts around a request: roles, the data-block rule and the
// structured-output machinery. The pricing page lists 286 tokens of system
// prompt for tool use on the small and mid tier models
// (https://platform.claude.com/docs/en/about-claude/pricing, "Tool use
// pricing", checked 10 Dec 2026). The page does not mention structured
// outputs, and the size of their addition is not checked, so this allows
// several times the tool-use figure.
const RequestOverhead = 1000

// ErrCapReached is matched by every CapError.
var ErrCapReached = errors.New("llm: token cap reached")

// CapError is returned, before anything is sent, for a call that could take
// a cap over its limit. It carries numbers only: it is stored in
// jobs.last_error.
type CapError struct {
	JobKind JobKind
	// Kind is true when the kind's own cap was reached, false for the cap
	// across all kinds.
	Kind bool
	// Monthly is true when the monthly cap was reached; Limit, Used and
	// Reset are then the month's.
	Monthly bool
	Limit   int64     // the cap, in tokens per day
	Used    int64     // tokens used today, plus those reserved by calls in flight
	Need    int64     // what this call reserves (Reservation)
	Reset   time.Time // when the day ends and the cap resets, in the caps' zone
}

func (e *CapError) Error() string {
	scope := "daily token cap"
	switch {
	case e.Monthly:
		scope = "monthly token cap"
	case e.Kind:
		scope = "daily token cap for " + string(e.JobKind)
	}
	return fmt.Sprintf("llm: %s: %s reached (%d of %d used, this call may need %d); resets %s",
		e.JobKind, scope, e.Used, e.Limit, e.Need, e.Reset.Format("2006-01-02 15:04 MST"))
}

// Is makes errors.Is(err, ErrCapReached) true.
func (e *CapError) Is(target error) bool { return target == ErrCapReached }

// Caps are the configured token caps.
type Caps struct {
	// Daily caps all job kinds together, in tokens per day. It is never
	// unlimited: a Capped whose Daily is not above 0 refuses every call.
	Daily int64
	// DailyDefault is true when Daily is DefaultDailyTokens because
	// EnvDailyTokens is unset.
	DailyDefault bool
	// Kind holds the kinds with a daily cap of their own.
	Kind map[JobKind]int64
	// Monthly caps all job kinds together per calendar month; 0: none.
	Monthly int64
	// Zone is where a day starts: the team's zone. Nil means UTC.
	Zone *time.Location
}

// CapsFromEnv reads EnvDailyTokens and EnvKindTokens for each kind. An unset
// or empty variable takes its default; anything else must be a whole number
// above 0, or it is an error, so a typo never turns a cap off.
func CapsFromEnv(getenv func(string) string, zone *time.Location) (Caps, error) {
	c := Caps{Daily: DefaultDailyTokens, DailyDefault: true, Kind: map[JobKind]int64{}, Zone: zone}
	if v := strings.TrimSpace(getenv(EnvDailyTokens)); v != "" {
		n, err := parseTokens(EnvDailyTokens, v)
		if err != nil {
			return Caps{}, err
		}
		c.Daily, c.DailyDefault = n, false
	}
	if v := strings.TrimSpace(getenv(EnvMonthlyTokens)); v != "" {
		n, err := parseTokens(EnvMonthlyTokens, v)
		if err != nil {
			return Caps{}, err
		}
		c.Monthly = n
	}
	for _, k := range JobKinds {
		name := EnvKindTokens(k)
		if v := strings.TrimSpace(getenv(name)); v != "" {
			n, err := parseTokens(name, v)
			if err != nil {
				return Caps{}, err
			}
			c.Kind[k] = n
		}
	}
	return c, nil
}

func parseTokens(name, v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("llm: %s=%q: want a whole number of tokens above 0", name, v)
	}
	return n, nil
}

func (c Caps) zone() *time.Location {
	if c.Zone == nil {
		return time.UTC
	}
	return c.Zone
}

// Day returns the start and end of the day t falls in, in the caps' zone.
func (c Caps) Day(t time.Time) (start, end time.Time) {
	loc := c.zone()
	l := t.In(loc)
	start = time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
	return start, time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc)
}

// Month returns the start and end of the calendar month t falls in, in the
// caps' zone.
func (c Caps) Month(t time.Time) (start, end time.Time) {
	loc := c.zone()
	l := t.In(loc)
	start = time.Date(l.Year(), l.Month(), 1, 0, 0, 0, 0, loc)
	return start, start.AddDate(0, 1, 0)
}

// Describe says what the caps are, for the start-up log.
func (c Caps) Describe() string {
	var b strings.Builder
	fmt.Fprintf(&b, "daily token cap %d", c.Daily)
	if c.DailyDefault {
		fmt.Fprintf(&b, " (the default; set %s)", EnvDailyTokens)
	}
	fmt.Fprintf(&b, ", per %s day", c.zone())
	var kinds []string
	for _, k := range JobKinds {
		if n, ok := c.Kind[k]; ok {
			kinds = append(kinds, fmt.Sprintf("%s %d", k, n))
		}
	}
	if len(kinds) > 0 {
		b.WriteString("; per kind: " + strings.Join(kinds, ", "))
	} else {
		b.WriteString("; no per-kind caps")
	}
	if c.Monthly > 0 {
		fmt.Fprintf(&b, "; monthly token cap %d", c.Monthly)
	}
	return b.String()
}

// Warnings lists caps too small for one call at the default output allowance
// (DefaultMaxTokens plus RequestOverhead): such a kind runs only if its job
// sets a smaller MaxTokens.
func (c Caps) Warnings() []string {
	floor := int64(DefaultMaxTokens + RequestOverhead)
	var out []string
	if c.Daily < floor {
		out = append(out, fmt.Sprintf("the daily token cap %d is below one call's default allowance (%d); most calls will be refused", c.Daily, floor))
	}
	for _, k := range JobKinds {
		if n, ok := c.Kind[k]; ok && n < floor {
			out = append(out, fmt.Sprintf("the %s token cap %d is below one call's default allowance (%d); %s calls will be refused unless the job sets a smaller max_tokens", k, n, floor, k))
		}
	}
	return out
}

// UsageCounter reports the tokens billed since a time, input and output
// together, by job kind. *store.Store implements it.
type UsageCounter interface {
	LLMTokensSince(ctx context.Context, since time.Time) (map[string]int64, error)
}

// Reservation is what a call holds against the caps while it runs: an
// estimate of its input (half a token per byte of system prompt, data and
// wire schema, plus RequestOverhead) and its whole output allowance
// (MaxTokens, or DefaultMaxTokens), which the API does not exceed, thinking
// included. Prose and JSON run at about three bytes per token or more, so
// the input estimate is meant to be high; it is still an estimate.
func Reservation(req Request) int64 {
	canon, err := canonicalJSON(req.Input)
	if err != nil {
		canon = req.Input
	}
	n := len(systemPrompt(req.System)) + len(userMessage(canon))
	if req.Schema != nil {
		n += len(req.Schema.wire)
	}
	out := req.MaxTokens
	if out <= 0 {
		out = DefaultMaxTokens
	}
	return int64(n+1)/2 + RequestOverhead + int64(out)
}

// Capped checks the caps before each call to Next.
//
// Reserve, then record. Under a mutex it reads today's usage from llm_usage,
// adds the reservations of calls still in flight, and admits the call only
// if that plus the call's own Reservation stays within the daily cap and the
// kind's cap. The reservation is held until Next returns; by then Next has
// written the call's llm_usage row, so for a moment both count, which errs
// on the safe side. The bound:
//
//   - output never exceeds a call's MaxTokens, which is reserved in full;
//   - input is estimated from the request's size, so a day can go over a cap
//     only by the sum, over the calls in flight together, of what each one's
//     estimate fell short of its real input. With the queue's one worker as
//     the only caller that is one call; callers outside the queue (paste
//     extraction, prepare_meeting) add one call each while they overlap;
//   - a call that timed out after the API billed it writes no llm_usage row
//     (see Claude.AttemptTimeout), so the cap cannot count it.
//
// The price of the bound: once the day's usage is within one reservation of
// a cap, calls are refused even if they would have fitted. Jobs that know
// their output is short should set MaxTokens.
type Capped struct {
	Next  LLM
	Caps  Caps
	Usage UsageCounter
	Now   func() time.Time // default time.Now

	mu      sync.Mutex
	pending map[JobKind]int64
}

// Complete refuses req with a *CapError if it could take a cap over its
// limit, and otherwise passes it to Next.
func (c *Capped) Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error) {
	if _, err := req.check(); err != nil {
		return nil, Usage{}, err
	}
	need := Reservation(req)
	if err := c.reserve(ctx, req.JobKind, need); err != nil {
		return nil, Usage{}, err
	}
	defer c.release(req.JobKind, need)
	return c.Next.Complete(ctx, req)
}

func (c *Capped) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Capped) reserve(ctx context.Context, kind JobKind, need int64) error {
	if c.Next == nil || c.Usage == nil {
		return fmt.Errorf("llm: %s: caps need an LLM and a usage counter", kind)
	}
	start, end := c.Caps.Day(c.now())
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Caps.Daily <= 0 {
		return &CapError{JobKind: kind, Limit: c.Caps.Daily, Need: need, Reset: end}
	}
	used, err := c.Usage.LLMTokensSince(ctx, start)
	if err != nil {
		return fmt.Errorf("llm: %s: read today's usage: %w", kind, err)
	}
	var total int64
	for k, n := range used {
		if k != EmbedUsageKind {
			total += n
		}
	}
	for _, n := range c.pending {
		total += n
	}
	if total+need > c.Caps.Daily {
		return &CapError{JobKind: kind, Limit: c.Caps.Daily, Used: total, Need: need, Reset: end}
	}
	if limit, ok := c.Caps.Kind[kind]; ok {
		mine := used[string(kind)] + c.pending[kind]
		if mine+need > limit {
			return &CapError{JobKind: kind, Kind: true, Limit: limit, Used: mine, Need: need, Reset: end}
		}
	}
	if c.Caps.Monthly > 0 {
		mstart, mend := c.Caps.Month(c.now())
		month, err := c.Usage.LLMTokensSince(ctx, mstart)
		if err != nil {
			return fmt.Errorf("llm: %s: read this month's usage: %w", kind, err)
		}
		var mtotal int64
		for k, n := range month {
			if k != EmbedUsageKind {
				mtotal += n
			}
		}
		for _, n := range c.pending {
			mtotal += n
		}
		if mtotal+need > c.Caps.Monthly {
			return &CapError{JobKind: kind, Monthly: true, Limit: c.Caps.Monthly, Used: mtotal, Need: need, Reset: mend}
		}
	}
	if c.pending == nil {
		c.pending = map[JobKind]int64{}
	}
	c.pending[kind] += need
	return nil
}

func (c *Capped) release(kind JobKind, need int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending[kind] -= need
	if c.pending[kind] == 0 {
		delete(c.pending, kind)
	}
}

// Pending returns the tokens reserved by calls in flight, by kind, for tests
// and diagnostics.
func (c *Capped) Pending() map[JobKind]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[JobKind]int64, len(c.pending))
	for k, n := range c.pending {
		out[k] = n
	}
	return out
}
