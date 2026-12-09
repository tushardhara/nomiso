package oauth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestParseCIMDURL(t *testing.T) {
	cases := map[string]bool{
		"https://chatgpt.com/oauth/client.json":               true,
		"https://claude.ai/oauth/claude-code-client-metadata": true,
		"https://example.com:8443/client.json":                true,
		"http://example.com/client.json":                      false,
		"https://example.com":                                 false,
		"https://example.com/":                                false,
		"https://example.com/a/../client.json":                false,
		"https://example.com/./client.json":                   false,
		"https://example.com/%2e%2e/client.json":              false,
		"https://example.com/client.json#x":                   false,
		"https://example.com/client.json?x=1":                 false,
		"https://example.com/client.json?":                    false,
		"https://user:pw@example.com/client.json":             false,
		"https:///client.json":                                false,
		"https://example.com/" + strings.Repeat("a", 1100):    false,
		// Hosts must be plain ASCII: no IDN, no homographs.
		"https://127.0.0.1:8443/client.json":                           true,
		"https://[2001:db8::1]/client.json":                            true,
		"https://Example.COM/client.json":                              true,
		"https://exämple.com/client.json":                              false,
		"https://ex%C3%A4mple.com/client.json":                         false, // url.Parse decodes it to exämple.com
		"https://chatgpt.c" + string(rune(0x043E)) + "m/client.json":   false, // Cyrillic o
		"https://xn--exmple-cua.com/client.json":                       false,
		"https://a.XN--p1ai/client.json":                               false,
		"https://ex_ample.com/client.json":                             false,
		"https://[fe80::1%25eth0]/client.json":                         false, // zoned IPv6
		"https://[fe80::1%25" + string(rune(0x0430)) + "]/client.json": false, // zone in Cyrillic
	}
	for raw, ok := range cases {
		if _, err := ParseCIMDURL(raw); (err == nil) != ok {
			t.Errorf("ParseCIMDURL(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
}

func TestPublicAddr(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":               true,
		"1.1.1.1":               true,
		"2606:4700:4700::1111":  true,
		"127.0.0.1":             false,
		"10.1.2.3":              false,
		"172.16.0.1":            false,
		"192.168.1.1":           false,
		"169.254.169.254":       false, // cloud metadata
		"100.64.0.1":            false, // CGNAT
		"0.0.0.0":               false,
		"192.0.0.8":             false,
		"192.0.2.1":             false,
		"198.18.0.1":            false,
		"198.51.100.1":          false,
		"203.0.113.1":           false,
		"224.0.0.1":             false,
		"240.0.0.1":             false,
		"255.255.255.255":       false,
		"::":                    false,
		"::1":                   false,
		"fe80::1":               false,
		"fc00::1":               false,
		"fd12:3456::1":          false,
		"ff02::1":               false,
		"2001:db8::1":           false,
		"::ffff:10.0.0.1":       false, // v4-mapped private
		"::ffff:8.8.8.8":        true,  // v4-mapped public
		"64:ff9b::a00:1":        false, // NAT64 of 10.0.0.1
		"2002:a00:1::1":         false, // 6to4 of 10.0.0.1
		"2001:0:4136:e378::1":   false, // Teredo
		"fe80::1%eth0":          false,
		"100::1":                false,
		"3fff::1":               false,
		"::127.0.0.1":           false, // IPv4-compatible, deprecated
		"::10.0.0.1":            false,
		"::8.8.8.8":             false,
		"4000::1":               false, // outside 2000::/3
		"2a00:1450:4001:80b::e": true,
	}
	for s, want := range cases {
		if got := PublicAddr(netip.MustParseAddr(s)); got != want {
			t.Errorf("PublicAddr(%s) = %v, want %v", s, got, want)
		}
	}
}

func TestCacheTTL(t *testing.T) {
	cases := map[string]time.Duration{
		"":                       cimdDefaultTTL,
		"max-age=1800":           30 * time.Minute,
		"public, max-age=60":     cimdMinTTL,
		"max-age=0":              cimdMinTTL,
		"no-store":               cimdMinTTL,
		"max-age=86400":          cimdMaxTTL,
		`max-age="900"`:          15 * time.Minute,
		"max-age=junk":           cimdDefaultTTL,
		"MAX-AGE=1200, no-cache": cimdMinTTL,
	}
	for cc, want := range cases {
		if got := cacheTTL(cc); got != want {
			t.Errorf("cacheTTL(%q) = %v, want %v", cc, got, want)
		}
	}
}

// The failure list is bounded and, when full, still takes a new entry.
func TestFailedClientsBounded(t *testing.T) {
	var f failedClients
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for i := range cimdFailedMax {
		f.add(fmt.Sprintf("https://x%d.example/c.json", i), now.Add(time.Duration(i)*time.Millisecond))
	}
	f.add("https://new.example/c.json", now.Add(time.Second))
	if len(f.m) != cimdFailedMax || !f.recent("https://new.example/c.json", now.Add(time.Second)) {
		t.Fatalf("%d entries, new one recorded: %v", len(f.m), f.recent("https://new.example/c.json", now.Add(time.Second)))
	}
	if f.recent("https://x0.example/c.json", now.Add(time.Second)) {
		t.Fatal("the entry due soonest was not the one dropped")
	}
	if f.recent("https://new.example/c.json", now.Add(time.Second+cimdRetryAfter)) {
		t.Fatal("still held back after cimdRetryAfter")
	}
}

// docServer serves metadata documents over TLS on loopback. Documents name
// their own URL, so they are built per request.
func docServer(t *testing.T) (*httptest.Server, *tls.Config) {
	t.Helper()
	mux := http.NewServeMux()
	doc := func(r *http.Request, extra string) string {
		return fmt.Sprintf(`{"client_id":"https://%s%s","client_name":"Test","redirect_uris":["https://claude.ai/api/mcp/auth_callback"]%s}`, r.Host, r.URL.Path, extra)
	}
	mux.HandleFunc("/good.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=1800")
		fmt.Fprint(w, doc(r, ""))
	})
	mux.HandleFunc("/mismatch.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"client_id":"https://chatgpt.com/oauth/client.json","client_name":"ChatGPT","redirect_uris":["https://chatgpt.com/connector_platform_oauth_redirect"]}`)
	})
	mux.HandleFunc("/redirect.json", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/good.json", http.StatusFound)
	})
	mux.HandleFunc("/missing.json", http.NotFound)
	mux.HandleFunc("/accepted.json", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, doc(r, ""))
	})
	mux.HandleFunc("/big.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, doc(r, `,"padding":"`+strings.Repeat("x", cimdMaxBytes)+`"`))
	})
	mux.HandleFunc("/chunked.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"padding":"`)
		for range 10 {
			fmt.Fprint(w, strings.Repeat("x", 1024))
			w.(http.Flusher).Flush() // no Content-Length
		}
		fmt.Fprint(w, `"}`)
	})
	mux.HandleFunc("/secret.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, doc(r, `,"client_secret":"s3cret"`))
	})
	mux.HandleFunc("/noname.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"client_id":"https://%s%s","redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`, r.Host, r.URL.Path)
	})
	mux.HandleFunc("/noredirects.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"client_id":"https://%s%s","client_name":"Test","redirect_uris":[]}`, r.Host, r.URL.Path)
	})
	mux.HandleFunc("/array.json", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[1,2]`) })
	mux.HandleFunc("/slow.json", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
		fmt.Fprint(w, doc(r, ""))
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, &tls.Config{RootCAs: pool}
}

// testFetcher may reach loopback, which production never may.
func testFetcher(tlsConf *tls.Config) *Fetcher {
	return NewFetcher(FetcherOptions{
		AllowAddr: func(a netip.Addr) bool { return a.IsLoopback() || PublicAddr(a) },
		TLSConfig: tlsConf, Timeout: 500 * time.Millisecond,
	})
}

func TestFetcher(t *testing.T) {
	srv, tlsConf := docServer(t)
	f := testFetcher(tlsConf)
	ctx := context.Background()

	m, ttl, err := f.Fetch(ctx, srv.URL+"/good.json")
	if err != nil || m.ClientID != srv.URL+"/good.json" || m.ClientName != "Test" || len(m.RedirectURIs) != 1 || ttl != 30*time.Minute {
		t.Fatalf("good document: %+v ttl %v err %v", m, ttl, err)
	}

	refusals := map[string]string{
		"/mismatch.json":    "does not match",
		"/redirect.json":    "HTTP 302",
		"/missing.json":     "HTTP 404",
		"/accepted.json":    "HTTP 202",
		"/big.json":         "larger than",
		"/chunked.json":     "larger than",
		"/secret.json":      "client_secret",
		"/noname.json":      "client_name",
		"/noredirects.json": "redirect_uris",
		"/array.json":       "JSON object",
		"/slow.json":        "fetch metadata",
	}
	for path, want := range refusals {
		t.Run(path, func(t *testing.T) {
			_, _, err := f.Fetch(ctx, srv.URL+path)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want it to mention %q", err, want)
			}
		})
	}
}

// The production fetcher refuses loopback, whether the URL names the
// address or a name that resolves to it. The check runs on the address
// being dialled, after resolution, so rebinding cannot get around it.
func TestFetcherRefusesPrivateAddresses(t *testing.T) {
	srv, tlsConf := docServer(t)
	f := NewFetcher(FetcherOptions{TLSConfig: tlsConf})
	u, _ := url.Parse(srv.URL)
	for _, id := range []string{
		srv.URL + "/good.json",
		"https://localhost:" + u.Port() + "/good.json",
	} {
		_, _, err := f.Fetch(context.Background(), id)
		if !errors.Is(err, ErrBlockedAddress) {
			t.Errorf("%s: err = %v, want ErrBlockedAddress", id, err)
		}
	}
}

// The fetcher wired into a Server, end to end over TLS: authorize fetches
// the document and shows the sign-in page.
func TestFetcherInServer(t *testing.T) {
	srv, tlsConf := docServer(t)
	e := newEnv(t)
	s, err := New(Config{Store: e.st, PublicURL: testPublicURL, SignIn: e.signins, Fetcher: testFetcher(tlsConf), Now: e.srv.now, Logf: e.srv.logf})
	if err != nil {
		t.Fatal(err)
	}
	q := authorizeQuery(srv.URL+"/good.json", claudeCB, verifier, nil)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", testPublicURL+"/authorize?"+q.Encode(), nil))
	u, _ := url.Parse(srv.URL)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Test (client: "+u.Hostname()+", returns to: claude.ai)") {
		t.Fatalf("authorize with a fetched document: %d %s", w.Code, w.Body)
	}
	q = authorizeQuery(srv.URL+"/mismatch.json", claudeCB, verifier, nil)
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", testPublicURL+"/authorize?"+q.Encode(), nil))
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Fatalf("mismatched document: %d %q", w.Code, w.Header().Get("Location"))
	}
}

// Why a fetch failed goes to the log, never to the page.
func TestFetchErrorNotShown(t *testing.T) {
	e := newEnv(t)
	e.fetcher.err = errors.New("dial tcp 10.0.0.5:443: address not allowed: 10.0.0.5")
	w := e.browser().do("GET", "/authorize?"+authorizeQuery("https://internal.example/c.json", claudeCB, verifier, nil).Encode(), nil)
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "10.0.0.5") || !strings.Contains(e.logText(), "10.0.0.5") {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
}
