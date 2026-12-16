package oauth

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Client ID Metadata Documents (CIMD). A client_id that is an https URL
// names a JSON document the server fetches. Rules from the MCP spec
// 2026-07-28 (client-registration and security-considerations pages) and
// draft-ietf-oauth-client-id-metadata-document -00 and -03, all checked
// 9 Dec 2026 and summarised in https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/M1-notes.md section 1:
//   - the document's client_id must equal the URL exactly;
//   - client_id, client_name and redirect_uris are required;
//   - only 200 counts, redirects are not followed, at most 5 KB is read;
//   - special-use addresses (RFC 6890) must not be fetched;
//   - no client_secret;
//   - cache within bounds, never cache errors (see failedClients for how a
//     failure delays the next fetch without being cached as a document).
//
// https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/client-registration
// https://www.ietf.org/archive/id/draft-ietf-oauth-client-id-metadata-document-03.txt
const (
	cimdMaxBytes   = 5 << 10
	cimdTimeout    = 5 * time.Second
	cimdMaxURL     = 1024
	cimdCacheMax   = 64
	cimdDefaultTTL = 15 * time.Minute
	// cimdMinTTL is at least the sign-in TTL, so the document fetched at
	// /authorize is normally still cached when the sign-in completes.
	cimdMinTTL = 10 * time.Minute
	cimdMaxTTL = time.Hour
	// cimdRetryAfter is how long a client_id whose document could not be
	// fetched or was invalid is not fetched again (failedClients).
	cimdRetryAfter = time.Minute
	cimdFailedMax  = 256
)

// ClientMetadata is the part of a client metadata document nomisod uses.
type ClientMetadata struct {
	ClientID     string   `json:"client_id"`
	ClientName   string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
}

// ClientFetcher fetches and validates a client metadata document. It returns
// how long the result may be cached.
type ClientFetcher interface {
	Fetch(ctx context.Context, clientID string) (ClientMetadata, time.Duration, error)
}

// ErrBlockedAddress is returned when a metadata URL resolves to an address
// the fetcher may not connect to.
var ErrBlockedAddress = errors.New("address not allowed")

// IsCIMDClientID reports whether a client_id names a metadata document.
// Anything starting with https:// is treated as one, and must then pass
// ParseCIMDURL; DCR ids never start with it.
func IsCIMDClientID(id string) bool { return strings.HasPrefix(id, "https://") }

// ParseCIMDURL checks a CIMD client_id: https, a host, a path other than
// "/", no dot segments, no fragment, no user info (-00 section 3), and no
// query (a SHOULD NOT there; refused here). The host must also be plain
// ASCII (plainHost), since the sign-in page shows it as the app's identity.
func ParseCIMDURL(raw string) (*url.URL, error) {
	if len(raw) > cimdMaxURL {
		return nil, errors.New("client_id URL too long")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("client_id is not a URL: %w", err)
	}
	switch {
	case u.Scheme != "https":
		return nil, errors.New("client_id URL must be https")
	case u.Host == "" || u.Hostname() == "":
		return nil, errors.New("client_id URL has no host")
	case !plainHost(u.Hostname()):
		return nil, errors.New("client_id URL host must be plain ASCII letters, digits, hyphens and dots, with no IDN label")
	case u.User != nil:
		return nil, errors.New("client_id URL must not contain user info")
	case u.Fragment != "" || strings.Contains(raw, "#"):
		return nil, errors.New("client_id URL must not contain a fragment")
	case u.RawQuery != "" || u.ForceQuery:
		return nil, errors.New("client_id URL must not contain a query")
	case u.Path == "" || u.Path == "/":
		return nil, errors.New("client_id URL must have a path")
	}
	for _, seg := range strings.Split(u.EscapedPath(), "/") {
		if s, err := url.PathUnescape(seg); err != nil || s == "." || s == ".." {
			return nil, errors.New("client_id URL must not contain dot segments")
		}
	}
	return u, nil
}

// plainHost reports whether h (a URL's Hostname, so already %-decoded) is an
// IP address without a zone, or a DNS name made only of ASCII letters, digits, hyphens and
// dots with no "xn--" (IDN) label. Anything else could be a homograph of
// another host on the sign-in page, such as Cyrillic U+0430 in place of Latin "a".
func plainHost(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == "" // a zone is free text and names no public host
	}
	for label := range strings.SplitSeq(h, ".") {
		if len(label) >= 4 && strings.EqualFold(label[:4], "xn--") {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	return true
}

// ValidateDocument checks a fetched metadata document against the URL it
// came from.
func ValidateDocument(clientID string, body []byte) (ClientMetadata, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return ClientMetadata{}, fmt.Errorf("metadata document is not a JSON object: %w", err)
	}
	// Shared secrets are not allowed in a CIMD document (-03 section 4.1).
	// Other auth methods are fine: ChatGPT's document declares
	// private_key_jwt and lists none as well, and every client is public here.
	for _, k := range []string{"client_secret", "client_secret_expires_at"} {
		if _, ok := fields[k]; ok {
			return ClientMetadata{}, fmt.Errorf("metadata document must not contain %s", k)
		}
	}
	var m ClientMetadata
	if err := json.Unmarshal(body, &m); err != nil {
		return ClientMetadata{}, fmt.Errorf("metadata document: %w", err)
	}
	switch {
	case m.ClientID != clientID:
		return ClientMetadata{}, errors.New("metadata document client_id does not match its URL")
	case strings.TrimSpace(m.ClientName) == "":
		return ClientMetadata{}, errors.New("metadata document has no client_name")
	case len(m.RedirectURIs) == 0:
		return ClientMetadata{}, errors.New("metadata document has no redirect_uris")
	}
	return m, nil
}

// FetcherOptions configures NewFetcher. The zero value is the production
// setting.
type FetcherOptions struct {
	// AllowAddr decides which IP addresses may be dialled. Nil means
	// PublicAddr. Tests widen it to reach an httptest server on loopback.
	AllowAddr func(netip.Addr) bool
	// TLSConfig is for tests that trust an httptest certificate.
	TLSConfig *tls.Config
	// Timeout bounds the whole fetch. Zero means 5 seconds.
	Timeout time.Duration
}

// Fetcher fetches metadata documents over HTTPS with the precautions above.
type Fetcher struct {
	client *http.Client
}

// NewFetcher builds a Fetcher.
//
// The address check runs in the dialer's Control hook, after DNS
// resolution and before connect, on the exact address being dialled. So a
// name that resolves to a private address is refused, and so is DNS
// rebinding (a name that resolves publicly once and privately the next
// time): there is no separate lookup whose answer could go stale.
// Environment proxies are ignored, since a proxy would make the dialled
// address the proxy's.
func NewFetcher(o FetcherOptions) *Fetcher {
	allow := o.AllowAddr
	if allow == nil {
		allow = PublicAddr
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = cimdTimeout
	}
	dialer := &net.Dialer{
		Timeout: timeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
			}
			a, err := netip.ParseAddr(host)
			if err != nil || !allow(a) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
			}
			return nil
		},
	}
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		TLSClientConfig:        o.TLSConfig,
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 16 << 10,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           4,
		IdleConnTimeout:        30 * time.Second,
	}
	return &Fetcher{client: &http.Client{
		Transport: tr,
		Timeout:   timeout,
		// Never follow a redirect: a 3xx is returned as is and refused.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Fetch gets and validates the document at clientID.
func (f *Fetcher) Fetch(ctx context.Context, clientID string) (ClientMetadata, time.Duration, error) {
	if _, err := ParseCIMDURL(clientID); err != nil {
		return ClientMetadata{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return ClientMetadata{}, 0, fmt.Errorf("metadata request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "nomisod-cimd")
	resp, err := f.client.Do(req)
	if err != nil {
		return ClientMetadata{}, 0, fmt.Errorf("fetch metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ClientMetadata{}, 0, fmt.Errorf("metadata document: HTTP %d, only 200 is accepted", resp.StatusCode)
	}
	if resp.ContentLength > cimdMaxBytes {
		return ClientMetadata{}, 0, fmt.Errorf("metadata document larger than %d bytes", cimdMaxBytes)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cimdMaxBytes+1))
	if err != nil {
		return ClientMetadata{}, 0, fmt.Errorf("read metadata: %w", err)
	}
	if len(body) > cimdMaxBytes {
		return ClientMetadata{}, 0, fmt.Errorf("metadata document larger than %d bytes", cimdMaxBytes)
	}
	m, err := ValidateDocument(clientID, body)
	if err != nil {
		return ClientMetadata{}, 0, err
	}
	return m, cacheTTL(resp.Header.Get("Cache-Control")), nil
}

// cacheTTL reads max-age from Cache-Control and clamps it to
// [cimdMinTTL, cimdMaxTTL]; without one it is cimdDefaultTTL. -00 section
// 4.4 allows the server its own bounds; -03 section 6.2 asks for a maximum
// and a minimum.
func cacheTTL(cc string) time.Duration {
	ttl := cimdDefaultTTL
	for d := range strings.SplitSeq(cc, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(d), "=")
		switch strings.ToLower(k) {
		case "max-age":
			if n, err := strconv.Atoi(strings.Trim(v, `"`)); err == nil && n >= 0 {
				ttl = time.Duration(n) * time.Second
			}
		case "no-store", "no-cache":
			ttl = 0
		}
	}
	return min(max(ttl, cimdMinTTL), cimdMaxTTL)
}

// specialUse lists special-purpose ranges (RFC 6890 and the IANA IPv4 and
// IPv6 special-purpose address registries) that netip's predicates do not
// already cover. NAT64, 6to4 and Teredo are refused because they can embed
// a private IPv4 address.
var specialUse = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24",
		"192.52.193.0/24", "192.88.99.0/24", "192.175.48.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::ffff:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23",
		"2001:db8::/32", "2002::/16", "3fff::/20", "fc00::/7",
	} {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

// globalUnicast6 is the only IPv6 block allocated for global unicast
// (RFC 4291 section 2.4). Anything outside it, such as the deprecated
// IPv4-compatible ::a.b.c.d, is refused.
var globalUnicast6 = netip.MustParsePrefix("2000::/3")

// PublicAddr reports whether a is a globally routable unicast address that
// is not special-use: the only addresses a metadata fetch may dial.
func PublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	if a.Is6() && !globalUnicast6.Contains(a) {
		return false
	}
	for _, p := range specialUse {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// clientCache holds validated metadata documents for a bounded time. Errors
// are never cached.
type clientCache struct {
	mu sync.Mutex
	m  map[string]cachedClient
}

type cachedClient struct {
	meta    ClientMetadata
	expires time.Time
}

func (c *clientCache) get(id string, now time.Time) (ClientMetadata, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[id]
	if !ok || !now.Before(e.expires) {
		return ClientMetadata{}, false
	}
	return e.meta, true
}

func (c *clientCache) put(id string, meta ClientMetadata, expires, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]cachedClient{}
	}
	if len(c.m) >= cimdCacheMax {
		for k, e := range c.m {
			if !now.Before(e.expires) {
				delete(c.m, k)
			}
		}
	}
	if len(c.m) >= cimdCacheMax {
		for k := range c.m { // still full: drop any one
			delete(c.m, k)
			break
		}
	}
	c.m[id] = cachedClient{meta: meta, expires: expires}
}

// failedClients remembers, for cimdRetryAfter, the client_ids whose document
// could not be fetched or was invalid, so that repeated /authorize requests
// for one bad URL do not make the server fetch it again and again.
//
// This is a refetch throttle, not a cache of the error: it holds no
// response, and a failure is never served as a document. -00 section 4.4
// says the server "MUST NOT cache error responses"; read as caching the
// response for later use, this does not. It is kept short so that an app
// whose fetch failed by chance works again a minute later.
type failedClients struct {
	mu sync.Mutex
	m  map[string]time.Time // client_id: when it may be fetched again
}

func (f *failedClients) recent(id string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	until, ok := f.m[id]
	return ok && now.Before(until)
}

// add records a failure. A full table drops expired entries, then the one
// due soonest; it never refuses one.
func (f *failedClients) add(id string, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string]time.Time{}
	}
	if _, ok := f.m[id]; !ok && len(f.m) >= cimdFailedMax {
		soonest, found := "", false
		var soonestUntil time.Time
		for k, until := range f.m {
			if !now.Before(until) {
				delete(f.m, k)
			} else if !found || until.Before(soonestUntil) {
				soonest, soonestUntil, found = k, until, true
			}
		}
		if len(f.m) >= cimdFailedMax && found {
			delete(f.m, soonest)
		}
	}
	f.m[id] = now.Add(cimdRetryAfter)
}
