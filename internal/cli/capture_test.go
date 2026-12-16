package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Hook payloads are built from the field tables in https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/m0-results/hooks.md
// (Claude Code 2.1.332, Codex 0.171.0); the raw M0 payloads hold private
// paths and are not used. Transcript lines are made up, in the shapes
// transcript.go describes.

// fakeKey is a GitHub-token-shaped string assembled at run time, so no
// complete key shape sits in the source.
var fakeKey = "gh" + "p_" + strings.Repeat("aB3dE6", 6)

type capEnv struct {
	t      *testing.T
	home   string
	repo   string // main checkout, opted in
	getenv map[string]string
	clock  *clock
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	paths  localPaths
}

func newCapEnv(t *testing.T) *capEnv {
	t.Helper()
	home := t.TempDir()
	c := &capEnv{t: t, home: home, repo: filepath.Join(home, "code", "brain"),
		clock:  &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)},
		stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	c.getenv = map[string]string{
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		EnvCredentials:    "file",
	}
	c.paths = localPaths{state: filepath.Join(home, "state", "nomiso"), config: filepath.Join(home, "config", "nomiso")}
	if err := os.MkdirAll(filepath.Join(c.repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.optIn(optInRepo{Root: c.repo})
	return c
}

func (c *capEnv) optIn(repos ...optInRepo) {
	c.t.Helper()
	if err := writeJSON(c.paths.reposFile(), optIn{Repos: repos}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *capEnv) env(stdin io.Reader) Env {
	return Env{Stdin: stdin, Stdout: c.stdout, Stderr: c.stderr, Now: c.clock.now,
		Getenv: func(k string) string { return c.getenv[k] }}
}

// run runs nomiso with args and the payload on stdin.
func (c *capEnv) run(payload map[string]any, args ...string) int {
	c.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		c.t.Fatal(err)
	}
	return Run(c.t.Context(), args, c.env(bytes.NewReader(raw)))
}

// transcript writes lines (each gets a newline) to a new transcript file.
func (c *capEnv) transcript(name string, lines ...string) string {
	c.t.Helper()
	p := filepath.Join(c.home, "transcripts", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		c.t.Fatal(err)
	}
	return p
}

func appendFile(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

// claudeStop is a Claude Code Stop payload (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/m0-results/hooks.md).
func claudeStop(session, transcript, cwd, last string) map[string]any {
	return map[string]any{
		"session_id": session, "transcript_path": transcript, "cwd": cwd, "scratchpad_dir": "/tmp/x",
		"prompt_id": "6f1c2a9e-0000-4000-8000-000000000001", "permission_mode": "default",
		"effort": map[string]any{"level": "medium"}, "hook_event_name": "Stop", "stop_hook_active": false,
		"last_assistant_message": last, "background_tasks": []any{}, "session_crons": []any{},
	}
}

func claudeEnd(session, transcript, cwd, reason string) map[string]any {
	return map[string]any{
		"session_id": session, "transcript_path": transcript, "cwd": cwd,
		"prompt_id": "6f1c2a9e-0000-4000-8000-000000000001", "hook_event_name": "SessionEnd", "reason": reason,
	}
}

// codexStop is a Codex Stop payload (https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/m0-results/hooks.md).
func codexStop(session, transcript, cwd, last string) map[string]any {
	return map[string]any{
		"session_id": session, "turn_id": "01a25bc7-0000-7000-8000-000000000002", "transcript_path": transcript,
		"cwd": cwd, "hook_event_name": "Stop", "model": "a-model", "permission_mode": "default",
		"stop_hook_active": false, "last_assistant_message": last,
	}
}

func ccUser(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "isSidechain": false,
		"message": map[string]any{"role": "user", "content": text}})
	return string(b)
}

func ccAssistant(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "isSidechain": false,
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
	return string(b)
}

func ccTool(name, input, result string) []string {
	use, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
		"content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": name, "input": map[string]any{"command": input}}}}})
	res, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": result}}}})
	return []string{string(use), string(res)}
}

const ccBookkeeping = `{"type":"last-prompt","lastPrompt":"x","sessionId":"s"}`

func codexMessage(role, text string) string {
	typ := "input_text"
	if role == "assistant" {
		typ = "output_text"
	}
	b, _ := json.Marshal(map[string]any{"timestamp": "2026-12-10T12:00:00Z", "type": "response_item",
		"payload": map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": typ, "text": text}}}})
	return string(b)
}

func (c *capEnv) spoolFiles(suffix string) []string {
	c.t.Helper()
	des, _ := os.ReadDir(c.paths.spool())
	var out []string
	for _, de := range des {
		if strings.HasSuffix(de.Name(), suffix) {
			out = append(out, de.Name())
		}
	}
	return out
}

func (c *capEnv) chunk(name string) (chunkHeader, string) {
	c.t.Helper()
	h, body, err := readChunk(filepath.Join(c.paths.spool(), name))
	if err != nil {
		c.t.Fatal(err)
	}
	return h, string(body)
}

func (c *capEnv) checkpoint(key string) checkpoint {
	c.t.Helper()
	var cp checkpoint
	if err := readJSON(filepath.Join(c.paths.checkpoints(), key+".json"), &cp); err != nil {
		c.t.Fatal(err)
	}
	return cp
}

func (c *capEnv) logText() string {
	b, _ := os.ReadFile(c.paths.logFile())
	return string(b)
}

func (c *capEnv) quiet() {
	c.t.Helper()
	if c.stdout.Len() != 0 {
		c.t.Fatalf("capture wrote to stdout: %q", c.stdout)
	}
}

const sess = "5b1e7c2a-1111-4222-8333-944455556666"

// The second capture of a session copies only the lines added since the
// first; a partial last line waits; SessionEnd marks the end.
func TestCaptureCheckpoints(t *testing.T) {
	c := newCapEnv(t)
	lines := []string{ccUser("Why is p95 high?"), ccAssistant("The cache is cold."), ccBookkeeping}
	tr := c.transcript("a.jsonl", lines...)
	if code := c.run(claudeStop(sess, tr, c.repo, "The cache is cold."), "capture"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	c.quiet()
	chunks := c.spoolFiles(".chunk")
	if len(chunks) != 1 {
		t.Fatalf("chunks %v", chunks)
	}
	h, body := c.chunk(chunks[0])
	size := int64(len(strings.Join(lines, "\n")) + 1)
	if h.Source != "claude-code" || h.Session != sess || h.Event != "Stop" || h.Start != 0 || h.End != size || h.Lines != 3 ||
		h.LastMessage != "The cache is cold." || body != strings.Join(lines, "\n")+"\n" || !h.Captured.Equal(c.clock.now()) {
		t.Fatalf("header %+v body %q", h, body)
	}
	if realPath(h.RepoRoot) != realPath(c.repo) {
		t.Fatalf("repo root %s", h.RepoRoot)
	}
	if cp := c.checkpoint("claude-code_" + sess); cp.Offset != size || cp.Transcript != tr {
		t.Fatalf("checkpoint %+v", cp)
	}

	// Two more lines and half of a third.
	more := ccUser("Warm it at start?") + "\n" + ccAssistant("Yes, warming took p95 to 120 ms.") + "\n"
	appendFile(t, tr, more+`{"type":"user","mess`)
	c.run(claudeStop(sess, tr, c.repo, "Yes, warming took p95 to 120 ms."), "capture")
	chunks = c.spoolFiles(".chunk")
	if len(chunks) != 2 {
		t.Fatalf("chunks %v", chunks)
	}
	name2 := fmt.Sprintf("claude-code_%s_g0_%d-%d.chunk", sess, size, size+int64(len(more)))
	h2, body2 := c.chunk(name2)
	if body2 != more || h2.Start != size || h2.Lines != 2 {
		t.Fatalf("second chunk %+v %q", h2, body2)
	}

	// The partial line completes; SessionEnd takes it.
	appendFile(t, tr, `age":{"role":"user","content":"thanks"}}`+"\n")
	c.run(claudeEnd(sess, tr, c.repo, "prompt_input_exit"), "capture")
	chunks = c.spoolFiles(".chunk")
	if len(chunks) != 3 {
		t.Fatalf("chunks %v", chunks)
	}
	h3, body3 := c.chunk(chunks[len(chunks)-1])
	if h3.Event != "SessionEnd" || h3.Reason != "prompt_input_exit" || !strings.Contains(body3, `"thanks"`) || h3.LastMessage != "" {
		t.Fatalf("third chunk %+v %q", h3, body3)
	}

	// A SessionEnd with nothing new still marks the end, with an empty chunk.
	c.run(claudeEnd(sess, tr, c.repo, "other"), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 4 {
		t.Fatalf("%d chunks after a bare SessionEnd", n)
	}
	// A Stop with nothing new writes nothing.
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 4 {
		t.Fatalf("%d chunks after an empty Stop", n)
	}
	c.quiet()
	assertPrivate(t, c.paths.state)
}

// assertPrivate checks every directory is 0700 and every file 0600.
func assertPrivate(t *testing.T, root string) {
	t.Helper()
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, _ := d.Info()
		want := os.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s: mode %04o, want %04o", p, fi.Mode().Perm(), want)
		}
		return nil
	})
}

func TestCaptureCodex(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("rollout.jsonl", codexMessage("user", "Is the pool too small?"), codexMessage("assistant", "20 is enough."))
	c.run(codexStop(sess, tr, filepath.Join(c.repo, "sub"), "20 is enough."), "capture")
	chunks := c.spoolFiles(".chunk")
	if len(chunks) != 1 || !strings.HasPrefix(chunks[0], "codex_"+sess+"_g0_0-") {
		t.Fatalf("chunks %v", chunks)
	}
	// --source wins over detection.
	tr2 := c.transcript("b.jsonl", codexMessage("user", "hi"))
	c.run(claudeStop("7c2a5b1e-1111-4222-8333-944455556666", tr2, c.repo, ""), "capture", "--source", "codex")
	found := false
	for _, n := range c.spoolFiles(".chunk") {
		found = found || strings.HasPrefix(n, "codex_7c2a5b1e-")
	}
	if !found {
		t.Fatalf("chunks %v", c.spoolFiles(".chunk"))
	}
	c.quiet()
}

// Without a transcript, Stop's last_assistant_message is captured once.
func TestCaptureFallsBackToLastMessage(t *testing.T) {
	c := newCapEnv(t)
	missing := filepath.Join(c.home, "gone.jsonl")
	c.run(claudeStop(sess, missing, c.repo, "Warming fixed p95."), "capture")
	c.run(claudeStop(sess, missing, c.repo, "Warming fixed p95."), "capture") // the same reply again
	chunks := c.spoolFiles(".chunk")
	if len(chunks) != 1 || !strings.Contains(chunks[0], "_fb-") {
		t.Fatalf("chunks %v", chunks)
	}
	h, body := c.chunk(chunks[0])
	if !h.Fallback || body != "Warming fixed p95." || h.FallbackHash == "" {
		t.Fatalf("fallback chunk %+v %q", h, body)
	}
	c.run(claudeStop(sess, missing, c.repo, "And the pool is fine."), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 2 {
		t.Fatalf("%d chunks after a new reply", n)
	}
	// No transcript and no reply: nothing.
	c.run(claudeEnd(sess, missing, c.repo, "other"), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 2 {
		t.Fatalf("%d chunks after SessionEnd", n)
	}
	if log := c.logText(); !strings.Contains(log, "transcript unreadable (not found)") || strings.Contains(log, "Warming") || strings.Contains(log, missing) {
		t.Fatalf("log: %q", log)
	}
	c.quiet()
}

// Outside an opted-in repo nothing is read or written.
func TestCaptureOnlyInOptedInRepos(t *testing.T) {
	c := newCapEnv(t)
	other := filepath.Join(c.home, "code", "personal")
	if err := os.MkdirAll(filepath.Join(other, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	tr := c.transcript("a.jsonl", ccUser("my travel plans"))
	for _, cwd := range []string{other, filepath.Join(c.home, "code"), "relative/path", ""} {
		c.run(claudeStop(sess, tr, cwd, "x"), "capture")
	}
	if _, err := os.Stat(c.paths.spool()); !os.IsNotExist(err) {
		t.Fatalf("spool exists: %v", err)
	}
	// The checkpoint moved past the lines (finding 5), and holds offsets only.
	if cp := c.checkpoint("claude-code_" + sess); cp.Offset == 0 {
		t.Fatalf("checkpoint %+v", cp)
	}
	_ = filepath.WalkDir(c.paths.state, func(p string, d os.DirEntry, err error) error {
		if b, _ := os.ReadFile(p); err == nil && !d.IsDir() && strings.Contains(string(b), "travel") {
			t.Errorf("%s holds transcript text", p)
		}
		return nil
	})
	// No repos.json at all: nothing either.
	os.Remove(c.paths.reposFile())
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if _, err := os.Stat(c.paths.spool()); !os.IsNotExist(err) {
		t.Fatalf("spool exists without repos.json: %v", err)
	}
	c.quiet()
}

// noOverlap checks that a session's chunks cover the transcript once.
func (c *capEnv) noOverlap(tr string) {
	c.t.Helper()
	type span struct{ start, end int64 }
	var spans []span
	total := int64(0)
	for _, n := range c.spoolFiles(".chunk") {
		h, body := c.chunk(n)
		if int64(len(body)) != h.End-h.Start {
			c.t.Fatalf("%s: %d bytes for %d-%d", n, len(body), h.Start, h.End)
		}
		for _, s := range spans {
			if h.Start < s.end && s.start < h.End {
				c.t.Fatalf("%s overlaps %d-%d", n, s.start, s.end)
			}
		}
		spans = append(spans, span{h.Start, h.End})
		total += h.End - h.Start
	}
	if fi, _ := os.Stat(tr); total != fi.Size() {
		c.t.Fatalf("chunks hold %d bytes, transcript %d", total, fi.Size())
	}
}

// Review finding (low): a crash after the chunk was written but before the
// checkpoint was saved made the next capture copy the same lines again.
// The chunk already in the spool now moves the checkpoint on.
func TestCaptureAfterCrashBeforeCheckpoint(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUser("one"), ccUser("two"))
	cpPath := filepath.Join(c.paths.checkpoints(), "claude-code_"+sess+".json")
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	// The crash: the checkpoint as it was before that capture (none).
	if err := os.Remove(cpPath); err != nil {
		t.Fatal(err)
	}
	appendFile(t, tr, ccUser("three")+"\n")
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	c.noOverlap(tr)
	if n := len(c.spoolFiles(".chunk")); n != 2 {
		t.Fatalf("%d chunks", n)
	}
}

// A checkpoint that cannot be read resumes after the session's chunks in
// the spool, or, with none there (already uploaded), at the end of the
// transcript: never again from the start.
func TestCaptureCorruptCheckpoint(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUser("one"))
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	cpPath := filepath.Join(c.paths.checkpoints(), "claude-code_"+sess+".json")
	os.WriteFile(cpPath, []byte("{garbage"), 0o600)
	appendFile(t, tr, ccUser("two")+"\n")
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	c.noOverlap(tr)

	// The spool emptied by an upload, then a corrupt checkpoint.
	for _, n := range c.spoolFiles(".chunk") {
		os.Remove(filepath.Join(c.paths.spool(), n))
	}
	os.WriteFile(cpPath, []byte("{garbage"), 0o600)
	appendFile(t, tr, ccUser("three")+"\n")
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	if got := c.newChunkBodies(nil); strings.Contains(got, `"one"`) || strings.Contains(got, `"two"`) {
		t.Fatalf("captured again: %q", got)
	}
	appendFile(t, tr, ccUser("four")+"\n")
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	if got := c.newChunkBodies(nil); !strings.Contains(got, `"four"`) {
		t.Fatalf("after recovery: %q", got)
	}
}

// Review finding: opt-in followed the hook's cwd, but the copy started at
// the checkpoint, so turns from a repo that is not opted in were copied by
// the next hook in one that is. A hook outside an opted-in repo now moves
// the checkpoint past what is there, reading nothing of it.
func TestCaptureOutsideOptInMovesCheckpoint(t *testing.T) {
	c := newCapEnv(t)
	personal := filepath.Join(c.home, "code", "personal")
	if err := os.MkdirAll(filepath.Join(personal, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	tr := c.transcript("a.jsonl", ccUser("cache work"))
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	appendFile(t, tr, ccUser("my tax return")+"\n")
	c.run(claudeStop(sess, tr, personal, ""), "capture") // cd'd into a repo not opted in
	appendFile(t, tr, ccUser("back to the cache")+"\n")
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	got := c.newChunkBodies(nil)
	if strings.Contains(got, "tax return") || !strings.Contains(got, "back to the cache") || !strings.Contains(got, "cache work") {
		t.Fatalf("chunks: %q", got)
	}
}

// A linked worktree belongs to its main checkout's opt-in, and paths are
// compared after symlinks (macOS temporary directories are symlinks).
func TestCaptureLinkedWorktree(t *testing.T) {
	c := newCapEnv(t)
	gitdir := filepath.Join(c.repo, ".git", "worktrees", "wt")
	if err := os.MkdirAll(gitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(c.home, "worktrees", "wt")
	if err := os.MkdirAll(filepath.Join(wt, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if root, err := repoRoot(filepath.Join(wt, "pkg")); err != nil || root != realPath(c.repo) {
		t.Fatalf("repoRoot = %q, %v; want %q", root, err, realPath(c.repo))
	}
	// Opt in by the real path; the hook reports the symlinked one, and the
	// other way round.
	c.optIn(optInRepo{Root: realPath(c.repo)})
	tr := c.transcript("a.jsonl", ccUser("hi"))
	c.run(claudeStop(sess, tr, filepath.Join(wt, "pkg"), "x"), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 1 {
		t.Fatalf("%d chunks from the worktree", n)
	}
	// A submodule-style .git file without commondir is its own root.
	sub := filepath.Join(c.home, "sub")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: ../code/brain/.git/modules/sub\n"), 0o644)
	if root, err := repoRoot(sub); err != nil || root != realPath(sub) {
		t.Fatalf("submodule root %q, %v", root, err)
	}
	if _, err := repoRoot(t.TempDir()); err == nil {
		t.Fatal("a directory outside any repo has a root")
	}
}

// The summariser's own claude -p session runs the person's hooks too; with
// NOMISO_INTERNAL set, capture does nothing.
func TestCaptureRecursionGuard(t *testing.T) {
	c := newCapEnv(t)
	c.getenv[EnvInternal] = "1"
	tr := c.transcript("a.jsonl", ccUser("summarise this"))
	c.run(claudeStop(sess, tr, c.repo, "[]"), "capture")
	if _, err := os.Stat(c.paths.state); !os.IsNotExist(err) {
		t.Fatalf("state written: %v", err)
	}
}

// Lines written while capture is paused are never captured, not even after
// resume: the checkpoint moves past them (PRD 10.2).
func TestPauseAndResume(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUser("before the pause"))
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if code := Run(t.Context(), []string{"pause", "--for", "2h"}, c.env(nil)); code != 0 {
		t.Fatalf("pause: exit %d, %s", code, c.stderr)
	}
	if !strings.Contains(c.stdout.String(), "paused") {
		t.Fatalf("pause said %q", c.stdout)
	}
	c.stdout.Reset()
	appendFile(t, tr, ccUser("my medical appointment")+"\n")
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 1 {
		t.Fatalf("%d chunks while paused", n)
	}
	c.clock.advance(2*time.Hour + time.Second) // the pause ran out
	appendFile(t, tr, ccUserAt("after the pause", c.clock.now())+"\n")
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	chunks := c.spoolFiles(".chunk")
	if len(chunks) != 2 {
		t.Fatalf("%d chunks after the pause ended", len(chunks))
	}
	var after string
	for _, n := range chunks {
		if _, body := c.chunk(n); !strings.Contains(body, "before the pause") {
			after = body
		}
	}
	if strings.Contains(after, "medical") || !strings.Contains(after, "after the pause") {
		t.Fatalf("chunk after the pause: %q", after)
	}

	Run(t.Context(), []string{"pause"}, c.env(nil))
	appendFile(t, tr, ccUser("during the second pause")+"\n")
	c.clock.advance(1000 * time.Hour)
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 2 {
		t.Fatalf("%d chunks while paused indefinitely", n)
	}
	Run(t.Context(), []string{"resume"}, c.env(nil))
	c.clock.advance(time.Second)
	appendFile(t, tr, ccUserAt("after resume", c.clock.now())+"\n")
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	chunks = c.spoolFiles(".chunk")
	if len(chunks) != 3 {
		t.Fatalf("%d chunks after resume", len(chunks))
	}
	for _, n := range chunks {
		if _, body := c.chunk(n); strings.Contains(body, "during the second pause") {
			t.Fatalf("paused line captured in %s", n)
		}
	}
	if code := Run(t.Context(), []string{"pause", "--for", "soon"}, c.env(nil)); code == 0 {
		t.Fatal("pause --for soon accepted")
	}
}

// ccUserAt and codexMessageAt carry the timestamp both tools write on
// their transcript lines.
func ccUserAt(text string, at time.Time) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "timestamp": at.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"role": "user", "content": text}})
	return string(b)
}

func codexMessageAt(role, text string, at time.Time) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(codexMessage(role, text)), &m)
	m["timestamp"] = at.UTC().Format(time.RFC3339Nano)
	b, _ := json.Marshal(m)
	return string(b)
}

// newChunkBodies returns the bodies of chunks not in before.
func (c *capEnv) newChunkBodies(before []string) string {
	c.t.Helper()
	var out []string
	for _, n := range c.spoolFiles(".chunk") {
		if !slices.Contains(before, n) {
			_, body := c.chunk(n)
			out = append(out, body)
		}
	}
	return strings.Join(out, "")
}

// Review finding: a pause held only if a hook ran during it. Lines written
// during a pause are left out when the next hook runs after it, whether
// the pause was ended by resume or ran out.
func TestPauseHoldsWithoutAHookDuringIt(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUserAt("before the pause", c.clock.now()))
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	c.clock.advance(time.Minute)
	Run(t.Context(), []string{"pause"}, c.env(nil))
	c.clock.advance(time.Minute)
	appendFile(t, tr, ccUserAt("my medical appointment", c.clock.now())+"\n") // no hook runs
	c.clock.advance(time.Minute)
	Run(t.Context(), []string{"resume"}, c.env(nil))
	c.clock.advance(time.Minute)
	appendFile(t, tr, ccUserAt("back to the cache work", c.clock.now())+"\n")
	before := c.spoolFiles(".chunk")
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	got := c.newChunkBodies(before)
	if strings.Contains(got, "medical") || !strings.Contains(got, "back to the cache work") {
		t.Fatalf("after resume: %q", got)
	}

	// A pause that ran out (--for), in a Codex session.
	d := newCapEnv(t)
	tr2 := d.transcript("r.jsonl", codexMessageAt("user", "before", d.clock.now()))
	d.run(codexStop(sess, tr2, d.repo, "x"), "capture")
	Run(t.Context(), []string{"pause", "--for", "1h"}, d.env(nil))
	d.clock.advance(10 * time.Minute)
	appendFile(t, tr2, codexMessageAt("user", "my travel plans", d.clock.now())+"\n")
	d.clock.advance(2 * time.Hour)
	appendFile(t, tr2, codexMessageAt("user", "pool size question", d.clock.now())+"\n")
	before = d.spoolFiles(".chunk")
	d.run(codexStop(sess, tr2, d.repo, "x"), "capture")
	got = d.newChunkBodies(before)
	if strings.Contains(got, "travel") || !strings.Contains(got, "pool size question") {
		t.Fatalf("after the pause ran out: %q", got)
	}
}

// Lines with no timestamp cannot be placed before or after a pause: when a
// pause ended since the last capture, they are skipped, not captured.
func TestPauseSkipsUntimedLines(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUser("before"))
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	Run(t.Context(), []string{"pause"}, c.env(nil))
	appendFile(t, tr, ccUser("during, no timestamp")+"\n")
	c.clock.advance(time.Minute)
	Run(t.Context(), []string{"resume"}, c.env(nil))
	before := c.spoolFiles(".chunk")
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if got := c.newChunkBodies(before); strings.Contains(got, "during") {
		t.Fatalf("untimed line from the pause captured: %q", got)
	}
	c.clock.advance(time.Minute)
	appendFile(t, tr, ccUser("later, no timestamp")+"\n")
	before = c.spoolFiles(".chunk")
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if got := c.newChunkBodies(before); !strings.Contains(got, "later, no timestamp") {
		t.Fatalf("a line after the next capture was lost: %q", got)
	}
}

// A session that starts after a pause is captured whole.
func TestPauseLeavesLaterSessionsAlone(t *testing.T) {
	c := newCapEnv(t)
	Run(t.Context(), []string{"pause"}, c.env(nil))
	c.clock.advance(time.Minute)
	Run(t.Context(), []string{"resume"}, c.env(nil))
	c.clock.advance(time.Hour)
	tr := c.transcript("new.jsonl", ccUserAt("first question", c.clock.now()), ccBookkeeping, ccUserAt("second question", c.clock.now()))
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	got := c.newChunkBodies(nil)
	if !strings.Contains(got, "first question") || !strings.Contains(got, "second question") || !strings.Contains(got, "last-prompt") {
		t.Fatalf("new session: %q", got)
	}
}

// Review finding: a paused file that cannot be read failed open. It now
// counts as paused, until nomiso resume.
func TestPauseFailsClosed(t *testing.T) {
	c := newCapEnv(t)
	if err := os.MkdirAll(c.paths.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.paths.pausedFile(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := c.transcript("a.jsonl", ccUserAt("while the pause file is broken", c.clock.now()))
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if n := len(c.spoolFiles(".chunk")); n != 0 {
		t.Fatalf("%d chunks with a corrupt pause file", n)
	}
	if code := Run(t.Context(), []string{"resume"}, c.env(nil)); code != 0 {
		t.Fatalf("resume: exit %d, %s", code, c.stderr)
	}
	c.clock.advance(time.Minute)
	appendFile(t, tr, ccUserAt("after resume", c.clock.now())+"\n")
	c.run(claudeStop(sess, tr, c.repo, "x"), "capture")
	if got := c.newChunkBodies(nil); strings.Contains(got, "broken") || !strings.Contains(got, "after resume") {
		t.Fatalf("after resume: %q", got)
	}
	if os.Getuid() == 0 {
		return // root reads any file
	}
	d := newCapEnv(t)
	os.MkdirAll(d.paths.state, 0o700)
	if err := os.WriteFile(d.paths.pausedFile(), []byte(`{"paused":true}`), 0o000); err != nil {
		t.Fatal(err)
	}
	tr = d.transcript("a.jsonl", ccUserAt("unreadable pause file", d.clock.now()))
	d.run(claudeStop(sess, tr, d.repo, "x"), "capture")
	if n := len(d.spoolFiles(".chunk")); n != 0 {
		t.Fatalf("%d chunks with an unreadable pause file", n)
	}
}

// One line longer than the capture window (an embedded file, say) is left
// out instead of stalling the session.
func TestCaptureSkipsHugeLine(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUser("short"))
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	appendFile(t, tr, `{"type":"user","blob":"`+strings.Repeat("z", maxChunk+10)+`"}`+"\n"+ccUser("after the blob")+"\n")
	c.run(claudeStop(sess, tr, c.repo, ""), "capture") // skips one window
	c.run(claudeStop(sess, tr, c.repo, ""), "capture") // the blob's tail and the next line
	chunks := c.spoolFiles(".chunk")
	if len(chunks) != 2 {
		t.Fatalf("chunks %v", chunks)
	}
	_, body := c.chunk(chunks[1])
	if !strings.Contains(body, "after the blob") || len(body) > 1000 {
		t.Fatalf("second chunk is %d bytes", len(body))
	}
	recs, skipped := renderTranscript([]byte(body))
	if len(recs) != 1 || recs[0] != "User: after the blob" || skipped != 1 {
		t.Fatalf("records %q, skipped %d", recs, skipped)
	}
	if !strings.Contains(c.logText(), "longer than") {
		t.Fatalf("log %s", c.logText())
	}
}

type blockingReader struct{ done chan struct{} }

func (b blockingReader) Read([]byte) (int, error) { <-b.done; return 0, io.EOF }

// Whatever arrives on stdin, capture exits 0 at once, prints nothing, and
// logs no payload text.
func TestCaptureNeverFails(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUser("hi"))
	for name, in := range map[string]string{
		"empty":       "",
		"not json":    "Secret plan: " + fakeKey,
		"array":       "[1,2]",
		"other event": `{"session_id":"` + sess + `","hook_event_name":"UserPromptSubmit","cwd":"` + c.repo + `","transcript_path":"` + tr + `"}`,
		"bad session": `{"session_id":"../../etc","hook_event_name":"Stop","cwd":"` + c.repo + `","transcript_path":"` + tr + `"}`,
		"no session":  `{"hook_event_name":"Stop","cwd":"` + c.repo + `"}`,
	} {
		if code := Run(t.Context(), []string{"capture", "--bogus-flag"}, c.env(strings.NewReader(in))); code != 0 {
			t.Fatalf("%s: exit %d", name, code)
		}
	}
	// A hook runner that never closes stdin.
	br := blockingReader{done: make(chan struct{})}
	defer close(br.done)
	start := time.Now()
	if code := Run(t.Context(), []string{"capture"}, c.env(br)); code != 0 {
		t.Fatalf("blocked stdin: exit %d", code)
	}
	if d := time.Since(start); d > captureBudget+200*time.Millisecond {
		t.Fatalf("blocked stdin took %s", d)
	}
	if n := len(c.spoolFiles(".chunk")); n != 0 {
		t.Fatalf("%d chunks", n)
	}
	c.quiet()
	if c.stderr.Len() != 0 {
		t.Fatalf("stderr: %q", c.stderr)
	}
	if log := c.logText(); strings.Contains(log, fakeKey) || strings.Contains(log, "Secret plan") || !strings.Contains(log, "not JSON") {
		t.Fatalf("log: %q", log)
	}
}

// A transcript shorter than the checkpoint (replaced) starts again from 0,
// in a new generation, so no chunk name or key repeats.
func TestCaptureShrunkTranscript(t *testing.T) {
	c := newCapEnv(t)
	tr := c.transcript("a.jsonl", ccUser("one"), ccUser("two"), ccUser("three"))
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	tr = c.transcript("a.jsonl", ccUser("new"))
	c.run(claudeStop(sess, tr, c.repo, ""), "capture")
	chunks := c.spoolFiles(".chunk")
	if len(chunks) != 2 || !strings.Contains(chunks[1], "_g1_0-") {
		t.Fatalf("chunks %v", chunks)
	}
}

// Concurrent hooks for one session (Stop and SessionEnd can land in the
// same second) never copy a line twice, and each returns fast.
func TestCaptureConcurrent(t *testing.T) {
	c := newCapEnv(t)
	var lines []string
	for i := range 500 {
		lines = append(lines, ccAssistant(fmt.Sprintf("line %d %s", i, strings.Repeat("x", 200))))
	}
	tr := c.transcript("a.jsonl", lines...)
	raw, _ := json.Marshal(claudeStop(sess, tr, c.repo, "x"))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var slowest time.Duration
	for range 8 {
		wg.Go(func() {
			start := time.Now()
			out := &bytes.Buffer{}
			env := c.env(bytes.NewReader(raw))
			env.Stdout = out
			if code := Run(t.Context(), []string{"capture"}, env); code != 0 || out.Len() != 0 {
				t.Errorf("exit %d, stdout %q", code, out)
			}
			mu.Lock()
			slowest = max(slowest, time.Since(start))
			mu.Unlock()
		})
	}
	wg.Wait()
	total := 0
	for _, n := range c.spoolFiles(".chunk") {
		h, body := c.chunk(n)
		if int64(len(body)) != h.End-h.Start {
			t.Fatalf("%s: body %d bytes, range %d-%d", n, len(body), h.Start, h.End)
		}
		total += len(body)
	}
	if fi, _ := os.Stat(tr); int64(total) != fi.Size() {
		t.Fatalf("chunks hold %d bytes, transcript %d", total, fi.Size())
	}
	t.Logf("slowest of 8 concurrent captures of a %d-line transcript: %s", len(lines), slowest)
	if slowest > captureBudget {
		t.Fatalf("slowest capture took %s", slowest)
	}
}
