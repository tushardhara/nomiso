package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"
)

// pauseState is the paused file (nomiso pause, PRD 10.2). It keeps the
// current pause and the pauses that ended, because a pause must hold even
// if no hook ran during it: lines written then are captured by the first
// hook after it unless they are recognised as the pause's.
type pauseState struct {
	Paused bool      `json:"paused"`
	Since  time.Time `json:"since,omitzero"` // the current pause's start
	Until  time.Time `json:"until,omitzero"` // its end with --for; zero: until nomiso resume
	// Past are pauses that ended, newest last.
	Past []pauseWindow `json:"past,omitempty"`
	// broken: the file exists but cannot be read. That counts as paused
	// from the beginning of time, until nomiso resume (fail closed).
	broken bool
}

type pauseWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

const maxPauseWindows = 50

// loadPause reads the paused file. No file: not paused.
func loadPause(p localPaths) pauseState {
	raw, err := os.ReadFile(p.pausedFile())
	if errors.Is(err, fs.ErrNotExist) {
		return pauseState{}
	}
	var s pauseState
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return pauseState{Paused: true, broken: true}
	}
	return s
}

// paused reports whether capture is paused now.
func (s pauseState) paused(now time.Time) bool {
	return s.Paused && (s.Until.IsZero() || now.Before(s.Until))
}

// windows returns every pause that has ended by now, the current one
// included if it ran out.
func (s pauseState) windows(now time.Time) []pauseWindow {
	out := append([]pauseWindow(nil), s.Past...)
	if s.Paused && !s.Until.IsZero() && !now.Before(s.Until) {
		out = append(out, pauseWindow{Start: s.Since, End: s.Until})
	}
	return out
}

// endedAfter reports whether a pause ended after t (zero t: ever).
func (s pauseState) endedAfter(now, t time.Time) bool {
	for _, w := range s.windows(now) {
		if w.End.After(t) {
			return true
		}
	}
	return false
}

// blankPaused replaces with spaces, in place, every line whose timestamp
// falls inside a pause, so the chunk keeps its byte offsets and rendering
// skips the line. Both tools write a top-level "timestamp" on their lines
// (observed locally, not a documented interface). It reports whether any
// line had a timestamp it could read.
func blankPaused(body []byte, wins []pauseWindow) (timed bool) {
	for pos := 0; pos < len(body); {
		end := bytes.IndexByte(body[pos:], '\n')
		if end < 0 {
			end = len(body)
		} else {
			end += pos
		}
		var l struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(body[pos:end], &l) == nil && l.Timestamp != "" {
			if at, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
				timed = true
				for _, w := range wins {
					if !at.Before(w.Start) && !at.After(w.End) {
						for i := pos; i < end; i++ {
							body[i] = ' '
						}
						break
					}
				}
			}
		}
		pos = end + 1
	}
	return timed
}

// runPause is `nomiso pause [--for 2h]`: hook capture on this Mac stops
// until `nomiso resume`, or for the given time. Already spooled captures
// are still flushed.
func runPause(env Env, args []string) error {
	var d time.Duration
	for i := 0; i < len(args); i++ {
		v, ok := strings.CutPrefix(args[i], "--for=")
		if !ok && args[i] == "--for" && i+1 < len(args) {
			i++
			v, ok = args[i], true
		}
		if !ok {
			return fmt.Errorf("usage: nomiso pause [--for 2h]")
		}
		var err error
		if d, err = time.ParseDuration(v); err != nil || d <= 0 {
			return fmt.Errorf("--for takes a duration such as 2h or 30m")
		}
	}
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return err
	}
	now := env.Now().UTC()
	s := loadPause(paths)
	if s.broken {
		s = pauseState{Paused: true, Since: time.Time{}} // unknown start: from the beginning
	}
	if !s.paused(now) {
		s.Past = s.windows(now)
		s.Paused, s.Since = true, now
	}
	s.Until = time.Time{}
	if d > 0 {
		s.Until = now.Add(d).Truncate(time.Second)
	}
	if err := savePause(paths, s, now); err != nil {
		return err
	}
	if s.Until.IsZero() {
		fmt.Fprintln(env.Stdout, "Capture paused on this computer until `nomiso resume`.")
	} else {
		fmt.Fprintf(env.Stdout, "Capture paused on this computer until %s.\n", s.Until.Local().Format("2 Jan 15:04"))
	}
	return nil
}

// runResume is `nomiso resume`. The pause is kept as a past window, so the
// first capture of each session leaves out what was written during it.
func runResume(env Env) error {
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return err
	}
	now := env.Now().UTC()
	s := loadPause(paths)
	switch {
	case s.broken:
		s = pauseState{Past: []pauseWindow{{End: now}}} // unknown start: from the beginning
	case s.paused(now):
		s.Past = append(s.Past, pauseWindow{Start: s.Since, End: now})
		s = pauseState{Past: s.Past}
	default:
		s = pauseState{Past: s.windows(now)}
	}
	if len(s.Past) > 0 {
		if err := savePause(paths, s, now); err != nil {
			return err
		}
	}
	fmt.Fprintln(env.Stdout, "Capture is on.")
	return nil
}

// savePause writes the state, keeping past pauses of the last 90 days.
func savePause(p localPaths, s pauseState, now time.Time) error {
	keep := s.Past[:0:0]
	for _, w := range s.Past {
		if now.Sub(w.End) < keepState {
			keep = append(keep, w)
		}
	}
	if len(keep) > maxPauseWindows {
		keep = keep[len(keep)-maxPauseWindows:]
	}
	s.Past = keep
	return writeJSON(p.pausedFile(), s)
}
