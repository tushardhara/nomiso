// Package ui is the look nomisod's pages share: one stylesheet, the Outfit
// font and the Nōmiso mark, served at /assets/ to signed-in and signed-out
// pages alike. The pages run no script.
package ui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed assets
var files embed.FS

// CSP is the Content-Security-Policy source list the pages need for these
// assets, to put after "default-src 'none'; " in their own header.
const CSP = "style-src 'self'; img-src 'self'; font-src 'self'"

// Path is where Handler is mounted.
const Path = "/assets/"

// styleURL is the stylesheet's address with its content hash: a new
// stylesheet gets a new URL, so no cache in between (Cloudflare rewrites
// no-cache to a 4-hour browser cache, Nōmiso #355) can serve an old one.
// Handler ignores the query.
var styleURL = func() string {
	b, err := files.ReadFile("assets/app.css")
	if err != nil {
		panic(err) // compiled in; a failure here is a build fault
	}
	sum := sha256.Sum256(b)
	return Path + "app.css?v=" + hex.EncodeToString(sum[:6])
}()

// StyleURL returns the stylesheet's versioned address, for the pages'
// templates.
func StyleURL() string { return styleURL }

var types = map[string]string{
	".css":   "text/css; charset=utf-8",
	".svg":   "image/svg+xml",
	".webp":  "image/webp",
	".woff2": "font/woff2",
	".txt":   "text/plain; charset=utf-8",
}

type asset struct {
	body []byte
	etag string
}

// Handler serves the embedded assets, each with an ETag. The stylesheet is
// no-cache, so browsers revalidate it and never keep an older version's after
// an upgrade. The font and pictures rarely change and are cached for a week,
// so the page does not flash in a fallback font while they revalidate.
func Handler() http.Handler {
	assets := map[string]asset{}
	err := fs.WalkDir(files, "assets", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		assets[strings.TrimPrefix(p, "assets/")] = asset{b, `"` + hex.EncodeToString(sum[:8]) + `"`}
		return nil
	})
	if err != nil {
		panic(err) // the files are compiled in; a failure here is a build fault
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, Path)
		a, ok := assets[name]
		ctype := types[path.Ext(name)]
		if !ok || ctype == "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", ctype)
		h.Set("Content-Security-Policy", "default-src 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		if path.Ext(name) == ".css" {
			h.Set("Cache-Control", "no-cache")
		} else {
			h.Set("Cache-Control", "public, max-age=604800")
		}
		h.Set("Etag", a.etag)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(a.body))
	})
}
