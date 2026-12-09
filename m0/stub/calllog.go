package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// JSONL appends one JSON object per line to a file. Safe for concurrent use.
// Callers must never pass tokens, codes, verifiers or passphrases.
type JSONL struct {
	mu   sync.Mutex
	f    *os.File
	now  func() time.Time
	path string
}

// OpenJSONL opens path for appending, creating parent directories.
func OpenJSONL(path string, now func() time.Time) (*JSONL, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create log dir for %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &JSONL{f: f, now: now, path: path}, nil
}

// Write appends rec with a "time" field set to now in UTC.
func (l *JSONL) Write(rec map[string]any) {
	if l == nil {
		return
	}
	rec["time"] = l.now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(rec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "m0stub: marshal log record for %s: %v\n", l.path, err)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		fmt.Fprintf(os.Stderr, "m0stub: write %s: %v\n", l.path, err)
	}
}

// Close closes the file.
func (l *JSONL) Close() error {
	if l == nil {
		return nil
	}
	return l.f.Close()
}
