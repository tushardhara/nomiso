package mail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResendRequest(t *testing.T) {
	var got struct {
		method, auth, ua, ctype, idem string
		body                          resendRequest
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.auth, got.ua = r.Method, r.Header.Get("Authorization"), r.Header.Get("User-Agent")
		got.ctype, got.idem = r.Header.Get("Content-Type"), r.Header.Get("Idempotency-Key")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got.body)
		w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()

	r := &Resend{APIKey: "re_test", From: "Nomiso <signin@example.com>", UserAgent: "nomisod/test", Endpoint: srv.URL}
	err := r.Send(context.Background(), Message{To: "ada@example.com", Subject: "Sign in", Text: "code 123456", IdempotencyKey: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.method != "POST" || got.auth != "Bearer re_test" || got.ua != "nomisod/test" || got.ctype != "application/json" || got.idem != "k1" {
		t.Fatalf("headers: %+v", got)
	}
	if got.body.From != "Nomiso <signin@example.com>" || len(got.body.To) != 1 || got.body.To[0] != "ada@example.com" ||
		got.body.Subject != "Sign in" || got.body.Text != "code 123456" {
		t.Fatalf("body: %+v", got.body)
	}
}

func TestResendDefaultUserAgent(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ua = r.Header.Get("User-Agent") }))
	defer srv.Close()
	r := &Resend{APIKey: "k", From: "f@example.com", Endpoint: srv.URL}
	if err := r.Send(context.Background(), Message{To: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	if ua != "nomisod" {
		t.Fatalf("User-Agent = %q", ua)
	}
}

func TestResendErrorHidesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"name":"daily_quota_exceeded","message":"quota"}`))
	}))
	defer srv.Close()
	r := &Resend{APIKey: "k", From: "f@example.com", Endpoint: srv.URL}
	err := r.Send(context.Background(), Message{To: "a@example.com", Text: "secret-code-987654"})
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "daily_quota_exceeded") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "987654") {
		t.Fatal("error text contains the message body")
	}
}

func TestResendNotConfigured(t *testing.T) {
	for _, r := range []*Resend{{From: "f@example.com"}, {APIKey: "k"}} {
		if err := r.Send(context.Background(), Message{To: "a@example.com"}); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("err = %v", err)
		}
	}
	if err := (Disabled{}).Send(context.Background(), Message{}); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Disabled: %v", err)
	}
}

func TestFake(t *testing.T) {
	f := &Fake{}
	if _, ok := f.Last(); ok {
		t.Fatal("Last on empty fake")
	}
	f.Send(context.Background(), Message{To: "a@example.com"})
	f.Send(context.Background(), Message{To: "b@example.com"})
	if m, _ := f.Last(); m.To != "b@example.com" || len(f.Sent()) != 2 {
		t.Fatalf("fake = %+v", f.Sent())
	}
	f.Err = errors.New("down")
	if err := f.Send(context.Background(), Message{}); err == nil {
		t.Fatal("Err ignored")
	}
}

func TestDir(t *testing.T) {
	d := &Dir{Path: t.TempDir() + "/mail"}
	if err := d.Send(context.Background(), Message{To: "a@example.com", Subject: "s", Text: "code 123456"}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(d.Path + "/*.txt")
	if len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
	info, _ := os.Stat(files[0])
	b, _ := os.ReadFile(files[0])
	if info.Mode().Perm() != 0o600 || !strings.Contains(string(b), "code 123456") {
		t.Fatalf("mode %v content %q", info.Mode().Perm(), b)
	}
}
