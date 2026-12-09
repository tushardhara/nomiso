package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EnvInternal is set by `nomiso flush` for the summariser it runs. `claude -p`
// runs the person's user-level hooks too, and `nomiso capture` must not
// capture the summariser's own session (PRD 11.3, recursion).
const EnvInternal = "NOMISO_INTERNAL"

// Time budget of one capture. Claude Code gives SessionEnd hooks 1.5 s in
// all (code.claude.com/docs/en/hooks, checked 10 Dec 2026) and Codex gives
// SessionEnd 1 s by default, 3 s at most (learn.chatgpt.com/docs/hooks,
// checked 10 Dec 2026). capture gives up after captureBudget, leaving the
// checkpoint where it was; cmd/nomiso also exits at 900 ms whatever happens.
const (
	captureBudget = 800 * time.Millisecond
	maxPayload    = 8 << 20  // stdin; last_assistant_message can be long
	maxChunk      = 16 << 20 // transcript bytes per capture; the rest waits for the next event
	maxFallbacks  = 50       // last_assistant_message hashes kept per session
)

// hookPayload holds the fields nomiso uses from the JSON a hook gets on
// stdin. Field names from m0-results/hooks.md (Claude Code 2.1.332 and Codex
// 0.171.0, 9 Dec 2026) and the hooks pages above.
type hookPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	// LastAssistantMessage is the final reply, in both tools' Stop payload.
	LastAssistantMessage string `json:"last_assistant_message"`
	Reason               string `json:"reason"`  // SessionEnd
	TurnID               string `json:"turn_id"` // Codex only
	Model                string `json:"model"`   // Codex only
}

// chunkHeader is the first line of a spool chunk; the transcript bytes
// follow it unchanged (or, for a fallback chunk, last_assistant_message).
type chunkHeader struct {
	V          int       `json:"v"`
	Source     string    `json:"source"`  // claude-code or codex
	Session    string    `json:"session"` // the hook's session_id
	Event      string    `json:"event"`   // Stop or SessionEnd
	Reason     string    `json:"reason,omitempty"`
	RepoRoot   string    `json:"repo_root"`
	Transcript string    `json:"transcript,omitempty"`
	Gen        int       `json:"gen"` // checkpoint generation (bumped when a transcript shrinks)
	Start      int64     `json:"start"`
	End        int64     `json:"end"`
	Lines      int       `json:"lines"`
	Captured   time.Time `json:"captured"`
	// LastMessage is Stop's last_assistant_message, the fallback if the
	// final reply is not in the transcript yet (PRD 11.2).
	LastMessage string `json:"last_message,omitempty"`
	// Fallback: the transcript was missing, and the body is LastMessage.
	Fallback     bool   `json:"fallback,omitempty"`
	FallbackHash string `json:"fallback_hash,omitempty"`
}

// checkpoint is how far a session's transcript has been captured: the byte
// offset just after the last complete line copied to the spool (PRD 11.2).
type checkpoint struct {
	Transcript string    `json:"transcript"`
	Gen        int       `json:"gen"`
	Offset     int64     `json:"offset"`
	Fallbacks  []string  `json:"fallbacks,omitempty"`
	Updated    time.Time `json:"updated"`
}

// runCapture is `nomiso capture`, run by a Claude Code or Codex hook with
// the hook's JSON on stdin. It copies the transcript lines added since the
// session's checkpoint into the spool and moves the checkpoint; `nomiso
// flush` does everything slow later. It never fails the person's session:
// it always exits 0, writes nothing to stdout (Codex reads a Stop hook's
// stdout as JSON, and exit 2 would keep a session going), and reports
// problems only to the local log.
func runCapture(env Env, args []string) (code int) {
	code = 0
	log := &localLog{now: env.Now}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("capture: internal error: %v", r)
			code = 0
		}
	}()
	if env.Getenv(EnvInternal) != "" {
		return 0 // the summariser's own session
	}
	deadline := time.Now().Add(captureBudget) // wall clock, whatever env.Now says
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return 0
	}
	log.path = paths.logFile()
	raw, err := readStdin(env.Stdin, deadline)
	if err != nil {
		log.Printf("capture: reading the hook payload: %v", err)
		return 0
	}
	if err := capture(env, paths, log, args, raw, deadline); err != nil {
		log.Printf("capture: %v", err)
	}
	return 0
}

// readStdin reads the payload, giving up at the deadline.
func readStdin(r io.Reader, deadline time.Time) ([]byte, error) {
	type result struct {
		b   []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(io.LimitReader(r, maxPayload+1))
		ch <- result{b, err}
	}()
	select {
	case res := <-ch:
		if res.err == nil && len(res.b) > maxPayload {
			return nil, fmt.Errorf("payload larger than %d bytes", maxPayload)
		}
		return res.b, res.err
	case <-time.After(time.Until(deadline)):
		return nil, errors.New("no payload on stdin in time")
	}
}

var errLate = errors.New("out of time; the next event will catch up")

func capture(env Env, paths localPaths, log *localLog, args []string, raw []byte, deadline time.Time) error {
	var p hookPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return errors.New("the hook payload is not JSON")
	}
	switch p.HookEventName {
	case "Stop", "SessionEnd":
	default:
		return nil // other events carry nothing new to capture
	}
	session, ok := safeID(p.SessionID)
	if !ok {
		return errors.New("the payload has no usable session_id")
	}
	source := sourceFlag(args)
	if source == "" {
		source = detectSource(p)
	}
	// Standing consent is per repo (PRD 10.1): outside an opted-in repo
	// nothing is read or copied.
	if p.Cwd == "" || !filepath.IsAbs(p.Cwd) {
		return nil
	}
	root, err := repoRoot(p.Cwd)
	if err != nil {
		return nil
	}
	repos, err := loadOptIn(paths)
	if err != nil {
		return fmt.Errorf("reading the opted-in repos: %w", err)
	}
	if _, ok := repos.find(root); !ok {
		return nil
	}

	key := source + "_" + session
	unlock, err := lockUntil(filepath.Join(paths.locks(), key+".lock"), deadline)
	if err != nil {
		return err
	}
	defer unlock()

	cpPath := filepath.Join(paths.checkpoints(), key+".json")
	var cp checkpoint
	if err := readJSON(cpPath, &cp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("capture %s: unreadable checkpoint, starting over: %v", key, err)
		cp = checkpoint{}
	}
	h := chunkHeader{V: 1, Source: source, Session: session, Event: p.HookEventName, Reason: p.Reason,
		RepoRoot: root, Transcript: p.TranscriptPath, Captured: env.Now().UTC()}
	if p.HookEventName == "Stop" {
		h.LastMessage = p.LastAssistantMessage
	}
	save := func() error {
		cp.Transcript, cp.Updated = p.TranscriptPath, env.Now().UTC()
		if err := writeJSON(cpPath, cp); err != nil {
			return fmt.Errorf("saving the checkpoint: %w", err)
		}
		return nil
	}

	// Paused (PRD 10.2): what is written now is never captured, so the
	// checkpoint moves past it, and nothing is spooled.
	if paused, _ := isPaused(paths, env.Now()); paused {
		if err := skipToEnd(p.TranscriptPath, &cp, log, key); err != nil {
			return nil // no transcript: nothing to skip
		}
		return save()
	}

	body, skipped, err := readNew(p.TranscriptPath, &cp, log, key)
	if err != nil {
		// Transcript missing or unreadable (PRD 11.3): fall back to the final
		// reply, once per distinct reply.
		log.Printf("capture %s: transcript unreadable (%v)", key, errClass(err))
		return captureFallback(paths, cpPath, &cp, h, p.LastAssistantMessage, env.Now())
	}
	if time.Now().After(deadline) {
		return errLate
	}
	if skipped > 0 {
		cp.Offset += skipped
		return save()
	}
	h.Gen, h.Start, h.End = cp.Gen, cp.Offset, cp.Offset+int64(len(body))
	h.Lines = bytes.Count(body, []byte{'\n'})
	if len(body) == 0 && p.HookEventName != "SessionEnd" {
		return nil // nothing new; a SessionEnd still marks the session ended
	}
	name := fmt.Sprintf("%s_g%d_%d-%d.chunk", key, h.Gen, h.Start, h.End)
	if err := writeChunk(filepath.Join(paths.spool(), name), h, body); err != nil {
		return fmt.Errorf("writing the spool: %w", err)
	}
	// The chunk is on disk before the checkpoint moves, so a crash in
	// between rewrites the same chunk (same name, same bytes) next time.
	cp.Offset = h.End
	return save()
}

// openTranscript opens a session's transcript. A transcript shorter than
// the checkpoint, or a different file, starts a new generation from 0.
func openTranscript(path string, cp *checkpoint, log *localLog, key string) (*os.File, int64, error) {
	if path == "" {
		return nil, 0, errors.New("no transcript_path")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = errors.New("transcript is not a regular file")
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	if (cp.Transcript != "" && cp.Transcript != path) || fi.Size() < cp.Offset {
		log.Printf("capture %s: transcript replaced or shorter than the checkpoint; starting it again from 0", key)
		cp.Gen++
		cp.Offset = 0
	}
	return f, fi.Size(), nil
}

// readNew returns the transcript bytes after the checkpoint, up to and
// including the last complete line; a partial last line waits for the next
// event (PRD 11.2). A window of maxChunk bytes with no newline at all is
// one enormous line (an embedded file, say): it is skipped, not spooled,
// and skipped says by how much the checkpoint moves. The rest of that line
// comes with the next chunk, where it is not JSON and rendering leaves it
// out.
func readNew(path string, cp *checkpoint, log *localLog, key string) (body []byte, skipped int64, err error) {
	f, size, err := openTranscript(path, cp, log, key)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	n := min(size-cp.Offset, maxChunk)
	if n <= 0 {
		return nil, 0, nil
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, cp.Offset); err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	last := bytes.LastIndexByte(buf, '\n')
	if last < 0 && n == maxChunk {
		log.Printf("capture %s: a transcript line longer than %d bytes was left out", key, maxChunk)
		return nil, n, nil
	}
	return buf[:last+1], 0, nil
}

// skipToEnd moves the checkpoint to the end of the transcript's last
// complete line without copying anything, reading backwards from the end.
func skipToEnd(path string, cp *checkpoint, log *localLog, key string) error {
	f, size, err := openTranscript(path, cp, log, key)
	if err != nil {
		return err
	}
	defer f.Close()
	const window = 64 << 10
	for end := size; end > cp.Offset; {
		start := max(cp.Offset, end-window)
		buf := make([]byte, end-start)
		if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			cp.Offset = start + int64(i) + 1
			return nil
		}
		end = start
	}
	return nil
}

func captureFallback(paths localPaths, cpPath string, cp *checkpoint, h chunkHeader, msg string, now time.Time) error {
	if strings.TrimSpace(msg) == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(msg))
	hash := hex.EncodeToString(sum[:8])
	for _, f := range cp.Fallbacks {
		if f == hash {
			return nil // already captured
		}
	}
	h.Fallback, h.FallbackHash, h.LastMessage = true, hash, ""
	h.Lines = 1
	name := fmt.Sprintf("%s_%s_fb-%s.chunk", h.Source, h.Session, hash)
	if err := writeChunk(filepath.Join(paths.spool(), name), h, []byte(msg)); err != nil {
		return fmt.Errorf("writing the spool: %w", err)
	}
	cp.Fallbacks = append(cp.Fallbacks, hash)
	if len(cp.Fallbacks) > maxFallbacks {
		cp.Fallbacks = cp.Fallbacks[len(cp.Fallbacks)-maxFallbacks:]
	}
	cp.Updated = now.UTC()
	return writeJSON(cpPath, cp)
}

func writeChunk(path string, h chunkHeader, body []byte) error {
	head, err := json.Marshal(h)
	if err != nil {
		return err
	}
	data := make([]byte, 0, len(head)+1+len(body))
	data = append(append(append(data, head...), '\n'), body...)
	return writeFileAtomic(path, data)
}

// readChunk reads a spool chunk.
func readChunk(path string) (chunkHeader, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return chunkHeader{}, nil, err
	}
	head, body, ok := bytes.Cut(raw, []byte{'\n'})
	var h chunkHeader
	if !ok || json.Unmarshal(head, &h) != nil || h.V != 1 {
		return chunkHeader{}, nil, fmt.Errorf("%s: not a spool chunk", filepath.Base(path))
	}
	return h, body, nil
}

// lockUntil takes the session's lock, waiting at most until the deadline:
// Stop and SessionEnd can arrive in the same second (m0-results/hooks.md).
func lockUntil(path string, deadline time.Time) (func(), error) {
	for {
		unlock, ok, err := tryLockFile(path)
		if err != nil {
			return nil, err
		}
		if ok {
			return unlock, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("the session is locked by another capture; the next event will catch up")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// safeID accepts a session id usable in a file name: a UUID in both tools.
func safeID(s string) (string, bool) {
	if s == "" || len(s) > 100 {
		return "", false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return "", false
		}
	}
	return s, true
}

// sourceFlag reads --source claude-code|codex from the hook's command line.
func sourceFlag(args []string) string {
	for i, a := range args {
		v, ok := strings.CutPrefix(a, "--source=")
		if !ok && a == "--source" && i+1 < len(args) {
			v, ok = args[i+1], true
		}
		if ok && (v == "claude-code" || v == "codex") {
			return v
		}
	}
	return ""
}

// detectSource tells the tools apart when the hook did not say: only Codex
// sends turn_id and model, and keeps transcripts under ~/.codex/.
func detectSource(p hookPayload) string {
	if p.TurnID != "" || p.Model != "" || strings.Contains(filepath.ToSlash(p.TranscriptPath), "/.codex/") {
		return "codex"
	}
	return "claude-code"
}

// errClass names an error without its text, which may hold a path.
func errClass(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "not found"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	}
	return "unreadable"
}

// pauseState is the paused file (nomiso pause, PRD 10.2).
type pauseState struct {
	Until time.Time `json:"until,omitzero"` // zero: until nomiso resume
}

func isPaused(p localPaths, now time.Time) (bool, time.Time) {
	var s pauseState
	if err := readJSON(p.pausedFile(), &s); err != nil {
		return false, time.Time{}
	}
	if !s.Until.IsZero() && !now.Before(s.Until) {
		return false, time.Time{}
	}
	return true, s.Until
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
	s := pauseState{}
	if d > 0 {
		s.Until = env.Now().Add(d).UTC().Truncate(time.Second)
	}
	if err := writeJSON(paths.pausedFile(), s); err != nil {
		return err
	}
	if s.Until.IsZero() {
		fmt.Fprintln(env.Stdout, "Capture paused on this computer until `nomiso resume`.")
	} else {
		fmt.Fprintf(env.Stdout, "Capture paused on this computer until %s.\n", s.Until.Local().Format("2 Jan 15:04"))
	}
	return nil
}

func runResume(env Env) error {
	paths, err := pathsFor(env.Getenv)
	if err != nil {
		return err
	}
	if err := os.Remove(paths.pausedFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fmt.Fprintln(env.Stdout, "Capture is on.")
	return nil
}
