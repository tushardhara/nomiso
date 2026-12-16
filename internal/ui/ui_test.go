package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	h := Handler()
	get := func(method, target, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for target, ctype := range map[string]string{"/assets/app.css": "text/css; charset=utf-8",
		"/assets/outfit.woff2": "font/woff2", "/assets/mark.svg": "image/svg+xml", "/assets/island.webp": "image/webp"} {
		w := get("GET", target, "")
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != ctype || w.Body.Len() == 0 {
			t.Fatalf("%s: %d %q, %d bytes", target, w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}
		cache := "public, max-age=604800"
		if strings.HasSuffix(target, ".css") {
			cache = "no-cache"
		}
		if w.Header().Get("Cache-Control") != cache || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers %v", target, w.Header())
		}
		// A browser revalidating an unchanged file gets no body.
		if again := get("GET", target, w.Header().Get("Etag")); again.Code != http.StatusNotModified {
			t.Errorf("%s with its ETag: %d", target, again.Code)
		}
	}
	if w := get("GET", "/assets/app.css", ""); !strings.Contains(w.Body.String(), "url(/assets/outfit.woff2)") {
		t.Error("the stylesheet does not load the font from /assets/")
	}
	for _, target := range []string{"/assets/nope.css", "/assets/", "/assets/../ui.go"} {
		if w := get("GET", target, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
	if w := get("POST", "/assets/app.css", ""); w.Code != http.StatusNotFound {
		t.Errorf("POST: %d", w.Code)
	}
}

// The stylesheet's address changes with its content, and the handler
// serves it whatever the version in the query.
func TestStyleURLVersioned(t *testing.T) {
	b, err := files.ReadFile("assets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if want := "/assets/app.css?v=" + hex.EncodeToString(sum[:6]); StyleURL() != want {
		t.Fatalf("StyleURL() = %q, want %q", StyleURL(), want)
	}
	for _, u := range []string{StyleURL(), "/assets/app.css?v=old"} {
		w := httptest.NewRecorder()
		Handler().ServeHTTP(w, httptest.NewRequest("GET", u, nil))
		if w.Code != 200 || w.Body.Len() != len(b) {
			t.Fatalf("%s: %d, %d bytes", u, w.Code, w.Body.Len())
		}
	}
}
