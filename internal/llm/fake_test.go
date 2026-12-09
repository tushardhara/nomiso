package llm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// committedInput is the input of testdata/recordings/place/df6f…f727.json,
// laid out differently from its canonical form on purpose.
const committedInput = `{
  "threads": [{"title": "CDN costs", "id": 7}],
  "entry": {"title": "Cache hit rate rose after the CDN change", "id": 412}
}`

func TestFakeReplaysCommittedRecording(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "nomiso.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := &Fake{Dir: "testdata/recordings", Usage: st}
	out, u, err := f.Complete(ctx, placeRequest(committedInput))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"thread_id":7,"links":[{"entry_id":398,"relation":"supports","note":"Same CDN change, measured a day earlier."}]}` {
		t.Fatalf("output = %s", out)
	}
	if u != (Usage{Model: "test-model-small", InTokens: 812, OutTokens: 64}) {
		t.Fatalf("usage = %+v", u)
	}
	rows, err := st.LLMUsageSince(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].JobKind != "place" || rows[0].Model != "test-model-small" || rows[0].InTokens != 812 || rows[0].OutTokens != 64 {
		t.Fatalf("usage rows = %+v", rows)
	}
	// The same input under another kind has no recording.
	req := placeRequest(committedInput)
	req.JobKind = Refresh
	if _, _, err := f.Complete(ctx, req); !errors.Is(err, ErrNoRecording) {
		t.Fatalf("other kind: err = %v", err)
	}
}

// An unknown input fails loudly with the kind, the hash and where to put the
// recording, never the input itself, and writes no usage.
func TestFakeUnknownInput(t *testing.T) {
	const secret = "SENTINEL-entry-text-0d2e"
	usage := &memUsage{}
	f := &Fake{Dir: t.TempDir(), Usage: usage}
	input := `{"entry": {"title": "` + secret + `"}}`
	_, _, err := f.Complete(context.Background(), placeRequest(input))
	if !errors.Is(err, ErrNoRecording) {
		t.Fatalf("err = %v", err)
	}
	hash, _ := InputHash(json.RawMessage(input))
	for _, want := range []string{"place", hash, RecordingPath(f.Dir, Place, hash)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error quotes the input: %v", err)
	}
	if len(usage.all()) != 0 {
		t.Errorf("usage written: %v", usage.all())
	}
}

func TestFakeSaveAndReplay(t *testing.T) {
	dir := t.TempDir()
	usage := &memUsage{}
	f := &Fake{Dir: dir, Usage: usage}
	input := json.RawMessage(`{"entry": 1, "threads": []}`)
	path, err := SaveRecording(dir, Place, input, Usage{Model: "test-model-small", InTokens: 10, OutTokens: 5},
		json.RawMessage(`{"thread_id": 3, "links": []}`))
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := InputHash(input)
	if path != RecordingPath(dir, Place, hash) {
		t.Fatalf("saved at %s", path)
	}
	out, _, err := f.Complete(context.Background(), placeRequest(`{"threads":[],"entry":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"thread_id":3,"links":[]}` {
		t.Fatalf("output = %s", out)
	}
	if !reflect.DeepEqual(usage.all(), []string{"place test-model-small 10 5"}) {
		t.Fatalf("usage = %v", usage.all())
	}
}

// A recorded output is checked like a live one: a bad one is rejected after
// its usage is written.
func TestFakeChecksRecordedOutput(t *testing.T) {
	dir := t.TempDir()
	usage := &memUsage{}
	f := &Fake{Dir: dir, Usage: usage}
	input := json.RawMessage(`{"entry": 2}`)
	if _, err := SaveRecording(dir, Place, input, Usage{Model: "test-model-small"}, json.RawMessage(`{"thread_id": 3}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Complete(context.Background(), placeRequest(string(input))); !errors.Is(err, ErrBadOutput) {
		t.Fatalf("schema mismatch: err = %v", err)
	}

	// A recorded reply that is not JSON at all.
	input = json.RawMessage(`{"entry": 3}`)
	hash, _ := InputHash(input)
	writeRecording(t, dir, Recording{JobKind: Place, InputSHA256: hash, Model: "test-model-small", Text: "I could not place this."})
	if _, _, err := f.Complete(context.Background(), placeRequest(string(input))); !errors.Is(err, ErrBadOutput) {
		t.Fatalf("not JSON: err = %v", err)
	}
	if len(usage.all()) != 2 {
		t.Fatalf("usage rows = %v, want 2", usage.all())
	}
}

func TestFakeRefusesBrokenRecordings(t *testing.T) {
	dir := t.TempDir()
	f := &Fake{Dir: dir, Usage: &memUsage{}}
	input := json.RawMessage(`{"entry": 4}`)
	hash, _ := InputHash(input)
	for name, rec := range map[string]Recording{
		"other input": {JobKind: Place, InputSHA256: strings.Repeat("0", 64), Model: "m", Output: json.RawMessage(`{}`)},
		"other kind":  {JobKind: Refresh, InputSHA256: hash, Model: "m", Output: json.RawMessage(`{}`)},
		"no model":    {JobKind: Place, InputSHA256: hash, Output: json.RawMessage(`{"thread_id":1,"links":[]}`)},
		"no output":   {JobKind: Place, InputSHA256: hash, Model: "m"},
	} {
		writeRecording(t, dir, rec, hash)
		_, _, err := f.Complete(context.Background(), placeRequest(string(input)))
		if err == nil || errors.Is(err, ErrNoRecording) || errors.Is(err, ErrBadOutput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := os.WriteFile(RecordingPath(dir, Place, hash), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Complete(context.Background(), placeRequest(string(input))); err == nil {
		t.Error("unreadable recording: no error")
	}
	if _, _, err := (&Fake{Usage: &memUsage{}}).Complete(context.Background(), placeRequest(string(input))); err == nil {
		t.Error("no directory: no error")
	}
}

// writeRecording stores rec under its own hash, or under fileHash if given.
func writeRecording(t *testing.T, dir string, rec Recording, fileHash ...string) {
	t.Helper()
	hash := rec.InputSHA256
	if len(fileHash) > 0 {
		hash = fileHash[0]
	}
	path := RecordingPath(dir, Place, hash)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
