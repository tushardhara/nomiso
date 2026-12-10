//go:build darwin || linux

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary runs main itself when asked, so the tests drive the real
// nomiso process: its signals and exit.
func TestMain(m *testing.M) {
	if os.Getenv("NOMISO_TEST_MAIN") == "1" {
		os.Args = append([]string{"nomiso"}, strings.Fields(os.Getenv("NOMISO_TEST_ARGS"))...)
		main()
		return
	}
	os.Exit(m.Run())
}

// summarizer records its own pid and a child's, then waits: a summariser
// that is still working, with a process of its own.
const summarizer = `#!/bin/sh
sleep 60 &
echo $! > "$PIDS/child"
echo $$ > "$PIDS/summariser"
cat > /dev/null
wait
`

// Review finding (low): SIGTERM (from launchd, or kill) ended nomiso flush
// at once and left the summariser, which runs in its own process group,
// working. nomiso now cancels on SIGTERM, which kills that group.
func TestSIGTERMStopsTheSummariser(t *testing.T) {
	home := t.TempDir()
	pids := t.TempDir()
	repo := filepath.Join(home, "brain")
	must(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	cfg := filepath.Join(home, "config", "nomiso")
	must(t, os.MkdirAll(cfg, 0o700))
	script := filepath.Join(pids, "summarize.sh")
	must(t, os.WriteFile(script, []byte(summarizer), 0o700))
	writeJSONFile(t, filepath.Join(cfg, "repos.json"), map[string]any{"repos": []map[string]any{{"root": repo}}})
	writeJSONFile(t, filepath.Join(cfg, "config.json"), map[string]any{"summarizer_cmd": []string{script}, "summarizer_timeout_seconds": 120})
	tr := filepath.Join(home, "t.jsonl")
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "why is p95 high?"}})
	must(t, os.WriteFile(tr, append(line, '\n'), 0o600))
	env := append(os.Environ(), "NOMISO_TEST_MAIN=1", "HOME="+home, "XDG_STATE_HOME="+filepath.Join(home, "state"),
		"XDG_CONFIG_HOME="+filepath.Join(home, "config"), "NOMISO_CREDENTIALS=file", "PIDS="+pids)

	payload, _ := json.Marshal(map[string]any{"session_id": "5b1e7c2a-1111-4222-8333-944455556666", "transcript_path": tr,
		"cwd": repo, "hook_event_name": "SessionEnd", "reason": "other"})
	capture := exec.Command(os.Args[0])
	capture.Env = append(env, "NOMISO_TEST_ARGS=capture")
	capture.Stdin = strings.NewReader(string(payload))
	if out, err := capture.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("capture: %v %q", err, out)
	}

	flush := exec.Command(os.Args[0])
	flush.Env = append(env, "NOMISO_TEST_ARGS=flush --now")
	must(t, flush.Start())
	done := make(chan error, 1)
	go func() { done <- flush.Wait() }()
	summariser, child := waitPID(t, filepath.Join(pids, "summariser")), waitPID(t, filepath.Join(pids, "child"))
	must(t, flush.Process.Signal(syscall.SIGTERM))
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		flush.Process.Kill()
		t.Fatal("nomiso flush did not stop on SIGTERM")
	}
	for name, pid := range map[string]int{"the summariser": summariser, "the summariser's child": child} {
		if !gone(pid) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("%s (pid %d) outlived nomiso flush", name, pid)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	must(t, os.WriteFile(path, b, 0o600))
}

func waitPID(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return pid
			}
		}
	}
	t.Fatalf("no pid in %s", path)
	return 0
}

// gone waits up to 5 seconds for pid to disappear (an orphan is reaped by
// init once its parent is gone).
func gone(pid int) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
	}
	return false
}
