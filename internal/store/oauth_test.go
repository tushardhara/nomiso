package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func oauthFixture(t *testing.T) (*Store, Person) {
	t.Helper()
	s, p, _ := clockedOAuthFixture(t)
	return s, p
}

// clockedOAuthFixture is a store with one person and one DCR client, whose
// clock starts at testNow and moves only with advance.
func clockedOAuthFixture(t *testing.T) (*Store, Person, func(time.Duration)) {
	t.Helper()
	var mu sync.Mutex
	now := testNow
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "nomiso.db"),
		WithClock(func() time.Time { mu.Lock(); defer mu.Unlock(); return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	p, err := s.AddPerson(context.Background(), "ada", "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOAuthClient(context.Background(), OAuthClient{ID: "nmc_1", Name: "Claude", RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}}); err != nil {
		t.Fatal(err)
	}
	return s, p, advance
}

func countAudit(t *testing.T, s *Store, action string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action = ?`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOAuthClients(t *testing.T) {
	s, _ := oauthFixture(t)
	ctx := context.Background()
	c, err := s.OAuthClientByID(ctx, "nmc_1")
	if err != nil || c.Name != "Claude" || len(c.RedirectURIs) != 1 {
		t.Fatalf("client = %+v, %v", c, err)
	}
	if _, err := s.OAuthClientByID(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown client: %v", err)
	}
	if countAudit(t, s, "oauth.client.register") != 1 {
		t.Fatal("registration not audited")
	}
	cimd := OAuthClient{ID: "https://chatgpt.com/oauth/client.json", Name: "ChatGPT", RedirectURIs: []string{"https://chatgpt.com/connector_platform_oauth_redirect"}}
	for range 2 {
		if err := s.SaveCIMDClient(ctx, cimd); err != nil {
			t.Fatal(err)
		}
	}
	cimd.Name = "ChatGPT 2"
	if err := s.SaveCIMDClient(ctx, cimd); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.OAuthClientByID(ctx, cimd.ID); got.Name != "ChatGPT 2" {
		t.Fatalf("CIMD client not updated: %+v", got)
	}
	if n := countAudit(t, s, "oauth.client.cimd"); n != 1 {
		t.Fatalf("CIMD client audited %d times, want once", n)
	}
}

func TestOAuthCodeSingleUse(t *testing.T) {
	s, p := oauthFixture(t)
	ctx := context.Background()
	code := NewOAuthCode{CodeHash: "h1", ClientID: "nmc_1", PersonID: p.ID, Challenge: "c", RedirectURI: "r", Scope: "read", Resource: "https://x.example.com/mcp", TTL: time.Minute}
	if err := s.CreateOAuthCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeOAuthCode(ctx, "h1", "f1")
	if err != nil || got.Expired || got.PersonID != p.ID || got.Resource != code.Resource {
		t.Fatalf("take = %+v, %v", got, err)
	}
	if _, err := s.TakeOAuthCode(ctx, "h1", "f2"); !errors.Is(err, ErrCodeReused) {
		t.Fatalf("second take: %v", err)
	}
	if _, err := s.TakeOAuthCode(ctx, "nope", "f3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown code: %v", err)
	}
	code.CodeHash, code.TTL = "h2", 0
	if err := s.CreateOAuthCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	if got, err := s.TakeOAuthCode(ctx, "h2", "f4"); err != nil || !got.Expired {
		t.Fatalf("expired code = %+v, %v", got, err)
	}
	if countAudit(t, s, "oauth.code") != 2 {
		t.Fatal("codes not audited")
	}
}

// A second use of a code revokes the tokens issued from it, once, and a
// second use that lands between the first one's take and its issue leaves
// no live tokens either.
func TestOAuthCodeReuseRevokesTokens(t *testing.T) {
	s, p := oauthFixture(t)
	ctx := context.Background()
	newCode := func(h string) {
		if err := s.CreateOAuthCode(ctx, NewOAuthCode{CodeHash: h, ClientID: "nmc_1", PersonID: p.ID, Challenge: "c",
			RedirectURI: "r", Scope: "read", Resource: "https://x.example.com/mcp", TTL: time.Minute}); err != nil {
			t.Fatal(err)
		}
	}
	issueFrom := func(code, family, access, refresh string) error {
		return s.IssueOAuthTokens(ctx, NewOAuthTokens{PersonID: p.ID, ClientID: "nmc_1", Scope: "read", Resource: "https://x.example.com/mcp",
			Family: family, AccessHash: access, RefreshHash: refresh, AccessTTL: time.Hour, RefreshTTL: time.Hour, CodeHash: code})
	}

	newCode("h1")
	if _, err := s.TakeOAuthCode(ctx, "h1", "f1"); err != nil {
		t.Fatal(err)
	}
	if err := issueFrom("h1", "f1", "a1", "r1"); err != nil {
		t.Fatal(err)
	}
	issue(t, s, p, "other", "a9", "r9") // another connection
	for range 2 {
		if _, err := s.TakeOAuthCode(ctx, "h1", "f2"); !errors.Is(err, ErrCodeReused) {
			t.Fatalf("reused code: %v", err)
		}
	}
	if _, err := s.LookupBearer(ctx, "a1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("token from a reused code still live: %v", err)
	}
	if _, err := s.LookupBearer(ctx, "a9"); err != nil {
		t.Fatalf("another connection revoked: %v", err)
	}
	if n := countAudit(t, s, "oauth.code.reuse"); n != 1 {
		t.Fatalf("reuse audited %d times, want 1", n)
	}

	// The second use arrives before the first one's tokens are stored.
	newCode("h2")
	if _, err := s.TakeOAuthCode(ctx, "h2", "f3"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOAuthCode(ctx, "h2", "f4"); !errors.Is(err, ErrCodeReused) {
		t.Fatalf("reused code: %v", err)
	}
	if err := issueFrom("h2", "f3", "a3", "r3"); !errors.Is(err, ErrCodeReused) {
		t.Fatalf("issue after a reuse: %v", err)
	}
	if _, err := s.LookupBearer(ctx, "a3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("token issued from a reused code: %v", err)
	}
	// Nor can tokens be issued under a family other than the take's.
	newCode("h3")
	if _, err := s.TakeOAuthCode(ctx, "h3", "f5"); err != nil {
		t.Fatal(err)
	}
	if err := issueFrom("h3", "f6", "a6", "r6"); !errors.Is(err, ErrCodeReused) {
		t.Fatalf("issue under another family: %v", err)
	}
}

// A used code outlives its expiry, so a late second use is still caught,
// until retention removes it.
func TestUsedOAuthCodeKeptUntilRetention(t *testing.T) {
	s, p, advance := clockedOAuthFixture(t)
	ctx := context.Background()
	code := NewOAuthCode{CodeHash: "h1", ClientID: "nmc_1", PersonID: p.ID, Challenge: "c", RedirectURI: "r", Scope: "read",
		Resource: "https://x.example.com/mcp", TTL: time.Minute}
	if err := s.CreateOAuthCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOAuthCode(ctx, "h1", "f1"); err != nil {
		t.Fatal(err)
	}
	code.CodeHash = "unused"
	if err := s.CreateOAuthCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	advance(2 * time.Minute)
	code.CodeHash = "h2" // creating a code clears expired unused ones only
	if err := s.CreateOAuthCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOAuthCode(ctx, "unused", "f2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired unused code: %v", err)
	}
	if _, err := s.TakeOAuthCode(ctx, "h1", "f3"); !errors.Is(err, ErrCodeReused) {
		t.Fatalf("expired used code presented again: %v", err)
	}
	n, err := s.PurgeOAuthCodes(ctx, testNow.Add(2*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("purge = %d, %v; want the used code removed", n, err)
	}
	if _, err := s.TakeOAuthCode(ctx, "h1", "f4"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("purged code: %v", err)
	}
}

func issue(t *testing.T, s *Store, p Person, family, access, refresh string) {
	t.Helper()
	if err := s.IssueOAuthTokens(context.Background(), NewOAuthTokens{
		PersonID: p.ID, ClientID: "nmc_1", Scope: "read write", Resource: "https://x.example.com/mcp", Family: family,
		AccessHash: access, RefreshHash: refresh, AccessTTL: time.Hour, RefreshTTL: 24 * time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
}

const testGrace = time.Minute

// rotate presents a refresh token as client nmc_1, the client issue uses.
func rotate(s *Store, old, access, refresh string, check func(RefreshGrant) error) (RefreshGrant, error) {
	return rotateAs(s, "nmc_1", old, access, refresh, check)
}

func rotateAs(s *Store, client, old, access, refresh string, check func(RefreshGrant) error) (RefreshGrant, error) {
	return s.RotateRefresh(context.Background(), Rotation{OldHash: old, ClientID: client, Grace: testGrace, Check: check,
		AccessHash: access, RefreshHash: refresh, AccessTTL: time.Hour, RefreshTTL: 24 * time.Hour})
}

func TestRotateRefreshReuseRevokesFamily(t *testing.T) {
	s, p, advance := clockedOAuthFixture(t)
	ctx := context.Background()
	issue(t, s, p, "fam", "a1", "r1")
	issue(t, s, p, "other", "a9", "r9") // another connection of the same person

	g, err := rotate(s, "r1", "a2", "r2", nil)
	if err != nil || g.Person.ID != p.ID || g.Family != "fam" || g.Scope != "read write" {
		t.Fatalf("rotate = %+v, %v", g, err)
	}
	advance(testGrace + time.Second) // past the grace for a retry
	if _, err := rotate(s, "r1", "a3", "r3", nil); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("reuse: %v", err)
	}
	for _, h := range []string{"a1", "a2", "a3"} {
		if _, err := s.LookupBearer(ctx, h); !errors.Is(err, ErrNotFound) {
			t.Fatalf("access %s still live after reuse: %v", h, err)
		}
	}
	if _, err := rotate(s, "r2", "a4", "r4", nil); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("newest refresh token after reuse: %v", err)
	}
	if _, err := s.LookupBearer(ctx, "a9"); err != nil {
		t.Fatalf("other family revoked too: %v", err)
	}
	if n := countAudit(t, s, "oauth.refresh.reuse"); n != 1 {
		t.Fatalf("reuse audited %d times, want 1", n)
	}
}

// The same client presenting a token it just rotated is a retry, not a
// theft: refused, and the pair it was rotated into stays valid.
func TestRotateRefreshRetryWithinGrace(t *testing.T) {
	s, p, advance := clockedOAuthFixture(t)
	ctx := context.Background()
	issue(t, s, p, "fam", "a1", "r1")
	if _, err := rotate(s, "r1", "a2", "r2", nil); err != nil {
		t.Fatal(err)
	}
	advance(testGrace - time.Second)
	if _, err := rotate(s, "r1", "a3", "r3", nil); !errors.Is(err, ErrRefreshRotated) {
		t.Fatalf("retry within the grace: %v", err)
	}
	if _, err := s.LookupBearer(ctx, "a2"); err != nil {
		t.Fatalf("the rotated pair was revoked by a retry: %v", err)
	}
	if _, err := s.LookupBearer(ctx, "a3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a retry issued tokens: %v", err)
	}
	if _, err := rotate(s, "r2", "a4", "r4", nil); err != nil {
		t.Fatalf("the newest refresh token after a retry: %v", err)
	}
	if n := countAudit(t, s, "oauth.refresh.reuse"); n != 0 {
		t.Fatalf("a retry audited as reuse %d times", n)
	}
}

// Another client presenting a rotated token is a reuse, grace or not.
func TestRotateRefreshReuseByOtherClient(t *testing.T) {
	s, p := oauthFixture(t)
	ctx := context.Background()
	issue(t, s, p, "fam", "a1", "r1")
	if _, err := rotate(s, "r1", "a2", "r2", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := rotateAs(s, "nmc_2", "r1", "a3", "r3", nil); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("another client within the grace: %v", err)
	}
	if _, err := s.LookupBearer(ctx, "a2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("family still live after another client's reuse: %v", err)
	}
	if n := countAudit(t, s, "oauth.refresh.reuse"); n != 1 {
		t.Fatalf("reuse audited %d times, want 1", n)
	}
}

func TestRotateRefreshCheckLeavesTokenLive(t *testing.T) {
	s, p := oauthFixture(t)
	issue(t, s, p, "fam", "a1", "r1")
	refuse := errors.New("wrong client")
	if _, err := rotate(s, "r1", "a2", "r2", func(RefreshGrant) error { return refuse }); !errors.Is(err, refuse) {
		t.Fatalf("check error = %v", err)
	}
	if _, err := rotate(s, "r1", "a2", "r2", nil); err != nil {
		t.Fatalf("token died after a refused check: %v", err)
	}
	if _, err := rotate(s, "unknown", "a3", "r3", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token: %v", err)
	}
}

func TestDisabledPersonGetsNoTokens(t *testing.T) {
	s, p := oauthFixture(t)
	issue(t, s, p, "fam", "a1", "r1")
	if _, err := s.DisablePerson(context.Background(), "ada"); err != nil {
		t.Fatal(err)
	}
	err := s.IssueOAuthTokens(context.Background(), NewOAuthTokens{PersonID: p.ID, ClientID: "nmc_1", Scope: "read",
		Family: "f2", AccessHash: "a5", RefreshHash: "r5", AccessTTL: time.Hour, RefreshTTL: time.Hour})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("issue to disabled person: %v", err)
	}
	if _, err := s.LookupBearer(context.Background(), "a1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled person's token: %v", err)
	}
}

func TestLookupBearerKinds(t *testing.T) {
	s, p := oauthFixture(t)
	ctx := context.Background()
	issue(t, s, p, "fam", "a1", "r1")
	if _, err := s.CreateCredential(ctx, NewCredential{PersonID: p.ID, Kind: KindCLI, TokenHash: "c1", Scope: "read write", TTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCredential(ctx, NewCredential{PersonID: p.ID, Kind: "web_session", TokenHash: "w1", Scope: "read write", TTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	for hash, want := range map[string]bool{"a1": true, "c1": true, "r1": false, "w1": false} {
		c, err := s.LookupBearer(ctx, hash)
		if (err == nil) != want {
			t.Errorf("LookupBearer(%s) = %+v, %v; want found=%v", hash, c, err, want)
		}
		if want && c.Expires == "" {
			t.Errorf("%s: no expiry returned", hash)
		}
	}
}
