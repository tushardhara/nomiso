package oauth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIPKey(t *testing.T) {
	cases := map[string]string{
		"192.0.2.7":                        "192.0.2.7",
		"::ffff:192.0.2.7":                 "192.0.2.7", // 4in6 counts as the IPv4 address
		"2001:db8:1:2::a":                  "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:ffff:ffff:ffff": "2001:db8:1:2::/64",
		"2001:db8:1:3::a":                  "2001:db8:1:3::/64",
		"fe80::1%eth0":                     "fe80::/64",
		"not-an-ip":                        "not-an-ip",
	}
	for ip, want := range cases {
		if got := ipKey(ip); got != want {
			t.Errorf("ipKey(%s) = %s, want %s", ip, got, want)
		}
	}
}

// One IPv6 host usually holds a whole /64, so a fresh address per request
// must not mean a fresh allowance.
func TestIPv6ClientsLimitedPer64(t *testing.T) {
	e := newEnv(t)
	token := func(ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", testPublicURL+"/token", strings.NewReader("grant_type=refresh_token&client_id=x&refresh_token=y"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "[" + ip + "]:5555"
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		return w
	}
	for i := range tokenPerMinute {
		if w := token(fmt.Sprintf("2001:db8:1:2::%x", i+1)); w.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d limited", i+1)
		}
	}
	if w := token("2001:db8:1:2:aaaa::1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a new address in the same /64: %d, want 429", w.Code)
	}
	if w := token("2001:db8:1:3::1"); w.Code == http.StatusTooManyRequests {
		t.Fatal("another /64 limited")
	}
}

// A table full of live keys still admits a newcomer: the oldest window
// goes. Expired windows go first.
func TestLimiterFullTableAdmitsNewKeys(t *testing.T) {
	l := newLimiter(1, time.Minute)
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for i := range limiterMaxKeys {
		if ok, _ := l.allow(fmt.Sprintf("k%d", i), start.Add(time.Duration(i)*time.Microsecond)); !ok {
			t.Fatalf("key %d refused", i)
		}
	}
	now := start.Add(time.Second)
	if ok, _ := l.allow("new", now); !ok {
		t.Fatal("a new key was refused while the table is full")
	}
	if len(l.m) != limiterMaxKeys {
		t.Fatalf("table has %d keys, want %d", len(l.m), limiterMaxKeys)
	}
	if _, ok := l.m["k0"]; ok {
		t.Fatal("the oldest window was not the one dropped")
	}
	if ok, _ := l.allow("new", now); ok {
		t.Fatal("the newcomer is not limited")
	}
	if ok, _ := l.allow("k1", now); ok {
		t.Fatal("a live key lost its count")
	}

	later := start.Add(time.Minute + 10*time.Millisecond) // every k window has ended, not "new"'s
	if ok, _ := l.allow("newer", later); !ok {
		t.Fatal("a new key was refused after the windows ended")
	}
	if len(l.m) != 2 { // "new" and "newer"
		t.Fatalf("expired windows kept: %d keys", len(l.m))
	}
}

// Over the limit, /token and /register answer 429 with Retry-After and an
// RFC 6749 error code (slow_down is a device-flow code).
func TestTooManyIsValidOAuthError(t *testing.T) {
	w := httptest.NewRecorder()
	tooMany(w, 30*time.Second)
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "31" ||
		body["error"] != "invalid_request" || !strings.Contains(body["error_description"], "too many requests") {
		t.Fatalf("%d retry %q body %v", w.Code, w.Header().Get("Retry-After"), body)
	}
}
