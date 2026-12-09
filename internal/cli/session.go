package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrLoginRequired means the stored sign-in can no longer be refreshed.
var ErrLoginRequired = errors.New("your sign-in has expired or was revoked; run `nomiso login` again")

// refreshMargin refreshes an access token this long before it expires.
const refreshMargin = time.Minute

// Session makes authenticated requests to the server the credentials name,
// refreshing the access token when it is about to expire or a request gets
// 401.
//
// Refresh tokens rotate on every use (PRD 9.2), so two nomiso processes (the
// launchd flush and a command typed by hand) must not both spend the same
// one. A refresh therefore runs under the store's lock and first re-reads the
// store: if another process refreshed in the meantime, its tokens are used.
type Session struct {
	Store CredStore
	HTTP  *http.Client
	Now   func() time.Time

	mu     sync.Mutex
	creds  Credentials
	loaded bool
}

func (s *Session) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Session) fresh(c Credentials) bool {
	return c.AccessToken != "" && s.now().Add(refreshMargin).Before(c.Expiry)
}

// Credentials loads (once) and returns the stored credentials.
func (s *Session) Credentials(ctx context.Context) (Credentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(ctx); err != nil {
		return Credentials{}, err
	}
	return s.creds, nil
}

func (s *Session) loadLocked(ctx context.Context) error {
	if s.loaded {
		return nil
	}
	c, err := s.Store.Load(ctx)
	if err != nil {
		return err
	}
	s.creds, s.loaded = c, true
	return nil
}

// Token returns an access token that is valid for at least another minute.
func (s *Session) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(ctx); err != nil {
		return "", err
	}
	if s.fresh(s.creds) {
		return s.creds.AccessToken, nil
	}
	return s.refreshLocked(ctx, "")
}

// refreshLocked gets a new access token. rejected is a token the server
// just refused, which must not be handed out again even if it looks fresh.
func (s *Session) refreshLocked(ctx context.Context, rejected string) (string, error) {
	unlock, err := s.Store.Lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	c, err := s.Store.Load(ctx)
	if err != nil {
		return "", err
	}
	if c.AccessToken != rejected && s.fresh(c) {
		s.creds = c // another process refreshed first
		return c.AccessToken, nil
	}
	t, err := postToken(ctx, s.HTTP, c.TokenEndpoint, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {c.RefreshToken},
		"client_id":     {c.ClientID},
		"resource":      {c.Resource},
	})
	var oe *oauthError
	if errors.As(err, &oe) && (oe.Code == "invalid_grant" || oe.Code == "invalid_client" ||
		oe.Code == "invalid_target" || oe.Code == "unauthorized_client") {
		// The stored tokens stay: login replaces them, logout removes them.
		return "", fmt.Errorf("%w (server said %s)", ErrLoginRequired, oe.Code)
	}
	if err != nil {
		return "", fmt.Errorf("refreshing the sign-in: %w", err)
	}
	nc := t.apply(c, s.now())
	if err := s.Store.Save(ctx, nc); err != nil {
		// The server has rotated the refresh token; the old one is spent.
		return "", fmt.Errorf("saving the refreshed sign-in failed, so it is lost; run `nomiso login` again: %w", err)
	}
	s.creds = nc
	return nc.AccessToken, nil
}

// Do sends method path (such as "/api/me") with body to the signed-in
// server with the bearer token. On a 401 it refreshes once and retries once.
// The token only ever goes to the server the credentials name.
func (s *Session) Do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, fmt.Errorf("session: path %q must start with a single /", path)
	}
	tok, err := s.Token(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := s.send(ctx, method, path, body, tok)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponse))
	resp.Body.Close()
	s.mu.Lock()
	tok, err = s.refreshLocked(ctx, tok)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.send(ctx, method, path, body, tok)
}

func (s *Session) send(ctx context.Context, method, path string, body []byte, token string) (*http.Response, error) {
	s.mu.Lock()
	server := s.creds.Server
	s.mu.Unlock()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, server+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	return resp, nil
}
