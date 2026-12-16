package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/store"
)

// Grant is what a valid bearer token allows: who, with which scopes.
type Grant struct {
	Person   store.Person
	Kind     string // oauth_access or cli
	ClientID string
	Scopes   []string
	Expires  time.Time // zero if it never expires
}

// Has reports whether the grant includes scope.
func (g Grant) Has(scope string) bool { return slices.Contains(g.Scopes, scope) }

// CanWrite reports whether the grant allows write tools (PRD 9.2: every
// write tool checks it).
func (g Grant) CanWrite() bool { return g.Has("write") }

// ErrInvalidToken is any token that is unknown, expired, revoked, of the
// wrong kind, owned by a disabled person, or issued for another audience.
var ErrInvalidToken = errors.New("invalid or expired token")

// Verify maps a bearer token to its grant. The token must be a live OAuth
// access token or CLI token whose audience is this server's MCP URL. A CLI
// token stored without a resource is refused too. `nomiso login` gets
// ordinary OAuth access tokens for the MCP URL (PRD 9), so no CLI token is
// issued yet.
func (s *Server) Verify(ctx context.Context, token string) (Grant, error) {
	if token == "" {
		return Grant{}, ErrInvalidToken
	}
	c, err := s.store.LookupBearer(ctx, hashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return Grant{}, ErrInvalidToken
	}
	if err != nil {
		return Grant{}, fmt.Errorf("oauth: verify: %w", err)
	}
	if c.Resource != s.resource {
		return Grant{}, ErrInvalidToken
	}
	g := Grant{Person: c.Person, Kind: c.Kind, ClientID: c.ClientID, Scopes: strings.Fields(c.Scope)}
	if c.Expires != "" {
		if g.Expires, err = time.Parse(store.TimeLayout, c.Expires); err != nil {
			return Grant{}, fmt.Errorf("oauth: verify: expiry: %w", err)
		}
	}
	return g, nil
}

type grantKey struct{}

// GrantFromContext returns the grant RequireBearer stored.
func GrantFromContext(ctx context.Context) (Grant, bool) {
	g, ok := ctx.Value(grantKey{}).(Grant)
	return g, ok
}

// WithGrant returns ctx carrying g. For tests of handlers behind
// RequireBearer.
func WithGrant(ctx context.Context, g Grant) context.Context {
	return context.WithValue(ctx, grantKey{}, g)
}

// RequireBearer lets a request through only with a valid bearer token, and
// at most PersonPerMinute requests a minute per person. Otherwise it
// answers 401 with WWW-Authenticate pointing at the protected-resource
// metadata, which is how Claude and ChatGPT discover the authorization
// server (Claude ignores the header on a 200; https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/archive/M0-notes.md section 2).
func (s *Server) RequireBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			s.unauthorized(w, "")
			return
		}
		g, err := s.Verify(r.Context(), token)
		if errors.Is(err, ErrInvalidToken) {
			s.unauthorized(w, "invalid_token")
			return
		}
		if err != nil {
			s.logf("%v", err)
			http.Error(w, "something went wrong", http.StatusInternalServerError)
			return
		}
		if ok, retry := s.perPerson.allow("person:"+strconv.FormatInt(g.Person.ID, 10), s.now()); !ok {
			w.Header().Set("Retry-After", retryAfter(retry))
			http.Error(w, "too many requests; at most 60 a minute", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithGrant(r.Context(), g)))
	})
}

// unauthorized writes 401 with an RFC 6750 challenge. A request with no
// token gets no error code (RFC 6750 section 3.1).
func (s *Server) unauthorized(w http.ResponseWriter, code string) {
	params := []string{}
	if code != "" {
		params = append(params, `error="`+code+`"`)
	}
	params = append(params, `resource_metadata="`+s.ResourceMetadataURL()+`"`)
	w.Header().Set("WWW-Authenticate", "Bearer "+strings.Join(params, ", "))
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "sign in required", http.StatusUnauthorized)
}

// bearerToken reads "Authorization: Bearer <token>". Tokens in URLs are
// not accepted (PRD 9.2).
func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t") {
		return "", false
	}
	return token, true
}
