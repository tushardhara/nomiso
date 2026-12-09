package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrNoRecording is returned by Fake for an input it has no recording of.
var ErrNoRecording = errors.New("llm: fake: no recorded output for this input")

// Fake replays recorded model outputs, for deterministic job tests (PRD 18:
// "recorded model outputs for determinism") and for the development flag
// NOMISO_DEV_LLM_REPLAY. A recording is found by job kind and InputHash; the
// system prompt and schema are not part of the key, so editing a prompt does
// not need a new recording, but every replayed output is still checked
// against the request's schema. An input with no recording is an error that
// names the file to create, never a made-up answer.
//
// Each replay writes the recording's usage to llm_usage, as a real call does.
type Fake struct {
	Dir   string        // recordings live at <Dir>/<job kind>/<input hash>.json
	Usage UsageRecorder // gets one row per replay
}

// Recording is one recorded call, stored as JSON.
type Recording struct {
	JobKind     JobKind `json:"job_kind"`
	InputSHA256 string  `json:"input_sha256"`
	Model       string  `json:"model"`
	InTokens    int64   `json:"in_tokens"`
	OutTokens   int64   `json:"out_tokens"`
	// Output is the model's answer. Text, when set, is used instead, to
	// record an answer that is not JSON at all.
	Output json.RawMessage `json:"output,omitempty"`
	Text   string          `json:"text,omitempty"`
}

// RecordingPath is where the recording for kind and an input hash lives.
func RecordingPath(dir string, kind JobKind, hash string) string {
	return filepath.Join(dir, string(kind), hash+".json")
}

// Complete replays the recording for req.
func (f *Fake) Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error) {
	canon, err := req.check()
	if err != nil {
		return nil, Usage{}, err
	}
	if f.Dir == "" {
		return nil, Usage{}, errors.New("llm: fake: no recordings directory")
	}
	hash := hashCanonical(canon)
	path := RecordingPath(f.Dir, req.JobKind, hash)
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Usage{}, fmt.Errorf("%w: job %s, input %s (record it at %s)", ErrNoRecording, req.JobKind, hash, path)
	}
	if err != nil {
		return nil, Usage{}, fmt.Errorf("llm: fake: %w", err)
	}
	var rec Recording
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, Usage{}, fmt.Errorf("llm: fake: %s: %w", path, err)
	}
	if rec.JobKind != req.JobKind || rec.InputSHA256 != hash {
		return nil, Usage{}, fmt.Errorf("llm: fake: %s records job %s input %s, not job %s input %s",
			path, rec.JobKind, rec.InputSHA256, req.JobKind, hash)
	}
	if rec.Model == "" {
		return nil, Usage{}, fmt.Errorf("llm: fake: %s names no model", path)
	}
	text := rec.Text
	if text == "" {
		if len(rec.Output) == 0 {
			return nil, Usage{}, fmt.Errorf("llm: fake: %s has no output", path)
		}
		text = string(rec.Output)
	}
	u := Usage{Model: rec.Model, InTokens: rec.InTokens, OutTokens: rec.OutTokens}
	if err := record(ctx, f.Usage, req.JobKind, u); err != nil {
		return nil, u, err
	}
	out, err := req.Schema.check(req.JobKind, text)
	return out, u, err
}

// SaveRecording writes a recording of output for kind and input under dir,
// and returns its path. Tests use it; a live run can use it to record.
func SaveRecording(dir string, kind JobKind, input json.RawMessage, u Usage, output json.RawMessage) (string, error) {
	if !kind.Valid() {
		return "", fmt.Errorf("llm: unknown job kind %q", kind)
	}
	hash, err := InputHash(input)
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(Recording{
		JobKind: kind, InputSHA256: hash, Model: u.Model,
		InTokens: u.InTokens, OutTokens: u.OutTokens, Output: output,
	}, "", "  ")
	if err != nil {
		return "", fmt.Errorf("llm: fake: encode recording: %w", err)
	}
	path := RecordingPath(dir, kind, hash)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("llm: fake: %w", err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return "", fmt.Errorf("llm: fake: %w", err)
	}
	return path, nil
}
