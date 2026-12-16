package oauth

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Rate limits. They live in memory: they reset when nomisod restarts and
// are per process, which is fine for one server and three people.
const (
	// PersonPerMinute is the limit on token-authenticated requests per
	// person (PRD 9.2).
	PersonPerMinute = 60
	// Per client IP, on the unauthenticated OAuth endpoints.
	authorizePerMinute = 30
	tokenPerMinute     = 60
	registerPerMinute  = 10
	// registerPerHour caps DCR registrations server-wide, so rotating IPs
	// cannot grow oauth_clients without bound.
	registerPerHour = 100
	// SigninPerHour is the limit per client IP on sign-in form posts (an
	// email address or a typed code), so one address cannot use up the
	// server-wide sign-in limit (signin.MaxSigninsPerHour) and lock everyone
	// out. It leaves room for a team behind one office address.
	SigninPerHour = 30

	limiterMaxKeys = 10000
)

// limiter allows n events per key in each fixed window.
type limiter struct {
	n      int
	window time.Duration

	mu sync.Mutex
	m  map[string]*window
}

type window struct {
	start time.Time
	count int
}

func newLimiter(n int, w time.Duration) *limiter {
	return &limiter{n: n, window: w, m: map[string]*window{}}
}

// allow counts one event for key and reports whether it is within the
// limit, and if not, how long until the window resets.
//
// A full table never refuses a new key. It drops the expired windows and,
// if every window is still live, the oldest one. A shared overflow bucket
// was the alternative, but then whoever filled the table would also use up
// every newcomer's allowance, which is the lockout this avoids. Eviction
// only resets a counter: someone holding 10,000 live keys already has
// 10,000 allowances, so resetting the oldest gives them little more.
func (l *limiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.m[key]
	if w == nil || now.Sub(w.start) >= l.window {
		if w == nil && len(l.m) >= limiterMaxKeys {
			l.evict(now)
		}
		l.m[key] = &window{start: now, count: 1}
		return true, 0
	}
	if w.count >= l.n {
		return false, w.start.Add(l.window).Sub(now)
	}
	w.count++
	return true, 0
}

// evict makes room for one key: it drops every expired window and, if none
// was expired, the oldest live one.
func (l *limiter) evict(now time.Time) {
	oldest, found := "", false
	var oldestStart time.Time
	for k, w := range l.m {
		if now.Sub(w.start) >= l.window {
			delete(l.m, k)
			continue
		}
		if !found || w.start.Before(oldestStart) {
			oldest, oldestStart, found = k, w.start, true
		}
	}
	if len(l.m) >= limiterMaxKeys && found {
		delete(l.m, oldest)
	}
}

// ipKey is the rate-limit key for a client address: an IPv4 address as is
// (after unmapping ::ffff:a.b.c.d), an IPv6 address by its /64, since one
// host or home network is usually handed a whole /64 and could otherwise
// take a fresh key for every request. Anything that does not parse is used
// as it is.
func ipKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	return netip.PrefixFrom(a, 64).Masked().String()
}

// AllowSignin counts one sign-in form post from r's client address and
// reports whether it is within SigninPerHour, and if not, how long until
// it is. signin.Handler calls it (AllowIP).
//
// A loopback or private client address is not counted: behind a proxy
// without NOMISO_CLIENT_IP_HEADER every request has the proxy's address,
// and 30 an hour for everyone would lock the team out sooner than the
// server-wide limit this protects. Teammates on one LAN are not limited
// against each other either.
func (s *Server) AllowSignin(r *http.Request) (bool, time.Duration) {
	ip := s.clientIP(r)
	if a, err := netip.ParseAddr(ip); err == nil && (a.Unmap().IsLoopback() || a.Unmap().IsPrivate()) {
		return true, 0
	}
	return s.signinIP.allow(ipKey(ip), s.now())
}

// limitIP counts one request from r's client address against l.
func (s *Server) limitIP(l *limiter, r *http.Request, now time.Time) (bool, time.Duration) {
	return l.allow(ipKey(s.clientIP(r)), now)
}

// RemoteIP is the default client address: the TCP peer. Behind a reverse
// proxy every request then shares the proxy's address, and the per-IP
// limits act as one server-wide limit (still far above what three people
// need). HeaderClientIP reads a forwarded address instead.
func RemoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// HeaderClientIP returns a ClientIP function that trusts header (for
// example X-Forwarded-For or CF-Connecting-IP) but only when the TCP peer
// is a loopback or private address, that is, the local reverse proxy. The
// last address in the header is used: the one the proxy itself added.
func HeaderClientIP(header string) func(*http.Request) string {
	return func(r *http.Request) string {
		peer := RemoteIP(r)
		a, err := netip.ParseAddr(peer)
		if err != nil || !(a.IsLoopback() || a.IsPrivate()) {
			return peer
		}
		v := r.Header.Values(header)
		if len(v) == 0 {
			return peer
		}
		parts := strings.Split(v[len(v)-1], ",")
		ip := strings.TrimSpace(parts[len(parts)-1])
		if _, err := netip.ParseAddr(ip); err != nil {
			return peer
		}
		return ip
	}
}
