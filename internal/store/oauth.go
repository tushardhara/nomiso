package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// OAuth credential kinds.
const (
	KindOAuthAccess  = "oauth_access"
	KindOAuthRefresh = "oauth_refresh"
	KindCLI          = "cli"
)

// OAuthClient is an OAuth client: one registered by DCR, or a CIMD client
// whose metadata document was fetched (its client_id is the document URL).
type OAuthClient struct {
	ID           string
	Name         string
	RedirectURIs []string // allowlisted URIs only (PRD 9.2)
	Created      string
}

// CreateOAuthClient stores a client registered by DCR (RFC 7591).
func (s *Store) CreateOAuthClient(ctx context.Context, c OAuthClient) error {
	uris, err := json.Marshal(c.RedirectURIs)
	if err != nil {
		return fmt.Errorf("store: create oauth client: %w", err)
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris, created) VALUES (?, ?, ?, ?)`,
			c.ID, c.Name, string(uris), s.Now()); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), nil, "mcp", "oauth.client.register", c.ID)
	})
	if err != nil {
		return fmt.Errorf("store: create oauth client: %w", err)
	}
	return nil
}

// SaveCIMDClient records a CIMD client from its fetched metadata document,
// or updates its name and redirect URIs if the document changed. oauth_codes
// refers to oauth_clients, so this runs before a code is issued. The first
// sighting of a client is audited.
func (s *Store) SaveCIMDClient(ctx context.Context, c OAuthClient) error {
	uris, err := json.Marshal(c.RedirectURIs)
	if err != nil {
		return fmt.Errorf("store: save cimd client: %w", err)
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_clients WHERE client_id = ?`, c.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			_, err := tx.ExecContext(ctx, `UPDATE oauth_clients SET name = ?, redirect_uris = ? WHERE client_id = ?`,
				c.Name, string(uris), c.ID)
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris, created) VALUES (?, ?, ?, ?)`,
			c.ID, c.Name, string(uris), s.Now()); err != nil {
			return err
		}
		return audit(ctx, tx, s.Now(), nil, "web", "oauth.client.cimd", c.ID)
	})
	if err != nil {
		return fmt.Errorf("store: save cimd client: %w", err)
	}
	return nil
}

// OAuthClientByID returns a stored client, or ErrNotFound.
func (s *Store) OAuthClientByID(ctx context.Context, id string) (OAuthClient, error) {
	var c OAuthClient
	var uris string
	err := s.DB.QueryRowContext(ctx, `SELECT client_id, COALESCE(name, ''), redirect_uris, created FROM oauth_clients WHERE client_id = ?`, id).
		Scan(&c.ID, &c.Name, &uris, &c.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthClient{}, ErrNotFound
	}
	if err != nil {
		return OAuthClient{}, fmt.Errorf("store: oauth client: %w", err)
	}
	if err := json.Unmarshal([]byte(uris), &c.RedirectURIs); err != nil {
		return OAuthClient{}, fmt.Errorf("store: oauth client %s: redirect_uris: %w", id, err)
	}
	return c, nil
}

// NewOAuthCode is an authorization code about to be stored. Only its hash is
// kept.
type NewOAuthCode struct {
	CodeHash    string
	ClientID    string
	PersonID    int64
	Challenge   string // PKCE S256 code_challenge
	RedirectURI string
	Scope       string
	Resource    string
	TTL         time.Duration
}

// CreateOAuthCode stores an authorization code and audits it. Expired codes
// that were never used are deleted on the way. Used ones stay until
// retention removes them (PurgeOAuthCodes), so that a second use is still
// recognised in the meantime.
func (s *Store) CreateOAuthCode(ctx context.Context, c NewOAuthCode) error {
	now := s.now().UTC()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes WHERE expires <= ? AND used_at IS NULL`, now.Format(TimeLayout)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO oauth_codes (code_hash, client_id, person_id, code_challenge, redirect_uri, scope, resource, expires)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, c.CodeHash, c.ClientID, c.PersonID, c.Challenge, c.RedirectURI, c.Scope, c.Resource,
			now.Add(c.TTL).Format(TimeLayout)); err != nil {
			return err
		}
		return audit(ctx, tx, now.Format(TimeLayout), &c.PersonID, "web", "oauth.code", c.ClientID)
	})
	if err != nil {
		return fmt.Errorf("store: create oauth code: %w", err)
	}
	return nil
}

// OAuthCode is a stored authorization code.
type OAuthCode struct {
	ClientID    string
	PersonID    int64
	Challenge   string
	RedirectURI string
	Scope       string
	Resource    string
	Expired     bool
}

// ErrCodeReused means an authorization code was presented after it had
// already been used. Every token issued from it has been revoked.
var ErrCodeReused = errors.New("authorization code reused")

// TakeOAuthCode marks the code with this hash used and returns it: a code
// works once, whatever the outcome of the exchange. family is the
// credentials.family the exchange will issue tokens under (IssueOAuthTokens
// with CodeHash set). An unknown code is ErrNotFound; an expired one comes
// back with Expired set.
//
// A code that was already used is a reuse (RFC 6749 4.1.2): the tokens issued
// from it are revoked, the code is flagged so none can be issued from it
// later, the first reuse is audited, and ErrCodeReused is returned.
func (s *Store) TakeOAuthCode(ctx context.Context, codeHash, family string) (OAuthCode, error) {
	now := s.now().UTC()
	var c OAuthCode
	reused := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var expires, usedAt, usedFamily string
		var alreadyReused bool
		err := tx.QueryRowContext(ctx, `SELECT client_id, person_id, code_challenge, redirect_uri, scope, resource, expires,
				COALESCE(used_at, ''), COALESCE(family, ''), reused
			FROM oauth_codes WHERE code_hash = ?`, codeHash).
			Scan(&c.ClientID, &c.PersonID, &c.Challenge, &c.RedirectURI, &c.Scope, &c.Resource, &expires,
				&usedAt, &usedFamily, &alreadyReused)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if usedAt == "" {
			c.Expired = now.Format(TimeLayout) >= expires
			_, err := tx.ExecContext(ctx, `UPDATE oauth_codes SET used_at = ?, family = ? WHERE code_hash = ?`,
				now.Format(TimeLayout), nullIfEmpty(family), codeHash)
			return err
		}
		reused = true
		if alreadyReused {
			return nil // revoked and audited the first time
		}
		if _, err := tx.ExecContext(ctx, `UPDATE oauth_codes SET reused = 1 WHERE code_hash = ?`, codeHash); err != nil {
			return err
		}
		// An exchange that failed issued nothing, and CLI and web
		// credentials have no family: never revoke on an empty one.
		if usedFamily != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE credentials SET revoked = 1 WHERE family = ? AND revoked = 0`, usedFamily); err != nil {
				return err
			}
		}
		return audit(ctx, tx, now.Format(TimeLayout), &c.PersonID, "mcp", "oauth.code.reuse", c.ClientID)
	})
	switch {
	case err == nil && reused:
		return OAuthCode{}, ErrCodeReused
	case errors.Is(err, ErrNotFound):
		return OAuthCode{}, ErrNotFound
	case err != nil:
		return OAuthCode{}, fmt.Errorf("store: take oauth code: %w", err)
	}
	return c, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// NewOAuthTokens is an access and refresh token pair about to be stored.
// Only hashes are kept.
type NewOAuthTokens struct {
	PersonID    int64
	ClientID    string
	Scope       string
	Resource    string
	Family      string
	AccessHash  string
	RefreshHash string
	AccessTTL   time.Duration
	RefreshTTL  time.Duration
	// CodeHash, if set, is the authorization code the pair is issued from,
	// taken by TakeOAuthCode with Family. If that code has been presented
	// again since, nothing is issued (ErrCodeReused): a second use landing
	// between the take and the issue must not leave live tokens behind.
	CodeHash string
}

// IssueOAuthTokens stores a new token pair from an authorization code and
// audits it. A disabled person gets ErrNotFound.
func (s *Store) IssueOAuthTokens(ctx context.Context, t NewOAuthTokens) error {
	now := s.now().UTC()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if t.CodeHash != "" {
			var reused bool
			var family string
			err := tx.QueryRowContext(ctx, `SELECT reused, COALESCE(family, '') FROM oauth_codes WHERE code_hash = ?`, t.CodeHash).
				Scan(&reused, &family)
			if errors.Is(err, sql.ErrNoRows) || reused || family != t.Family {
				return ErrCodeReused
			}
			if err != nil {
				return err
			}
		}
		var disabled bool
		err := tx.QueryRowContext(ctx, `SELECT disabled FROM people WHERE id = ?`, t.PersonID).Scan(&disabled)
		if errors.Is(err, sql.ErrNoRows) || disabled {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := insertPair(ctx, tx, now, t); err != nil {
			return err
		}
		return audit(ctx, tx, now.Format(TimeLayout), &t.PersonID, "mcp", "oauth.token", t.ClientID)
	})
	switch {
	case errors.Is(err, ErrNotFound):
		return ErrNotFound
	case errors.Is(err, ErrCodeReused):
		return ErrCodeReused
	}
	if err != nil {
		return fmt.Errorf("store: issue oauth tokens: %w", err)
	}
	return nil
}

func insertPair(ctx context.Context, tx *sql.Tx, now time.Time, t NewOAuthTokens) error {
	base := NewCredential{PersonID: t.PersonID, ClientID: t.ClientID, Scope: t.Scope, Resource: t.Resource, Family: t.Family}
	access, refresh := base, base
	access.Kind, access.TokenHash, access.TTL = KindOAuthAccess, t.AccessHash, t.AccessTTL
	refresh.Kind, refresh.TokenHash, refresh.TTL = KindOAuthRefresh, t.RefreshHash, t.RefreshTTL
	if _, err := insertCredential(ctx, tx, now, access); err != nil {
		return err
	}
	_, err := insertCredential(ctx, tx, now, refresh)
	return err
}

// RefreshGrant is what a refresh token carries forward.
type RefreshGrant struct {
	Person   Person
	ClientID string
	Scope    string
	Resource string
	Family   string
}

// ErrRefreshReused means a refresh token that was already rotated away was
// presented again. Its whole family has been revoked.
var ErrRefreshReused = errors.New("refresh token reused")

// ErrRefreshRotated means a refresh token was presented again by the client
// it was issued to, within Rotation.Grace of being rotated: most likely a
// parallel refresh or a retry after a lost response. Nothing was changed, and
// the pair it was rotated into stays valid.
var ErrRefreshRotated = errors.New("refresh token already rotated")

// Rotation asks RotateRefresh to swap one refresh token for a new pair.
type Rotation struct {
	OldHash string
	// ClientID is the client presenting the token, and Grace how long after
	// a rotation that client may present the old token again without it
	// counting as a reuse (ErrRefreshRotated instead of ErrRefreshReused).
	ClientID string
	Grace    time.Duration
	// Check runs on the live grant before anything changes. An error aborts
	// the rotation, leaves the old token valid, and is returned as is.
	Check       func(RefreshGrant) error
	AccessHash  string
	RefreshHash string
	AccessTTL   time.Duration
	RefreshTTL  time.Duration
}

// RotateRefresh exchanges a live refresh token for a new access and refresh
// token in the same family, revoking the old refresh token, all in one write
// transaction so two concurrent uses cannot both succeed.
//
// An unknown, expired or wrong-kind token, or one whose person is disabled,
// is ErrNotFound. A revoked one is a reuse: every live token in its family is
// revoked and ErrRefreshReused returned. The exception is a token rotated
// less than r.Grace ago and presented by the same client, which gets
// ErrRefreshRotated and changes nothing.
func (s *Store) RotateRefresh(ctx context.Context, r Rotation) (RefreshGrant, error) {
	now := s.now().UTC()
	var g RefreshGrant
	reused, rotated := false, false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		var revoked bool
		var expires, rotatedAt string
		var family sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT c.id, c.revoked, COALESCE(c.expires, ''), COALESCE(c.rotated_at, ''), COALESCE(c.client_id, ''), c.scope,
				COALESCE(c.resource, ''), c.family, p.id, p.name, p.email, p.disabled, COALESCE(p.last_seen, ''), p.created
			FROM credentials c JOIN people p ON p.id = c.person_id
			WHERE c.token_hash = ? AND c.kind = ?`, r.OldHash, KindOAuthRefresh).
			Scan(&id, &revoked, &expires, &rotatedAt, &g.ClientID, &g.Scope, &g.Resource, &family,
				&g.Person.ID, &g.Person.Name, &g.Person.Email, &g.Person.Disabled, &g.Person.LastSeen, &g.Person.Created)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		g.Family = family.String
		if revoked && rotatedAt != "" && r.Grace > 0 && r.ClientID != "" && r.ClientID == g.ClientID &&
			rotatedAt >= now.Add(-r.Grace).Format(TimeLayout) {
			rotated = true
			return nil
		}
		if revoked {
			reused = true
			if !family.Valid {
				return nil
			}
			res, err := tx.ExecContext(ctx, `UPDATE credentials SET revoked = 1 WHERE family = ? AND revoked = 0`, family.String)
			if err != nil {
				return err
			}
			// Audit only when something was still live, so a client that
			// keeps retrying a dead token does not fill the audit table.
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return err
			}
			return audit(ctx, tx, now.Format(TimeLayout), &g.Person.ID, "mcp", "oauth.refresh.reuse", g.ClientID)
		}
		if g.Person.Disabled || (expires != "" && now.Format(TimeLayout) >= expires) {
			return ErrNotFound
		}
		if r.Check != nil {
			if err := r.Check(g); err != nil {
				return checkError{err}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE credentials SET revoked = 1, rotated_at = ? WHERE id = ?`,
			now.Format(TimeLayout), id); err != nil {
			return err
		}
		if err := insertPair(ctx, tx, now, NewOAuthTokens{
			PersonID: g.Person.ID, ClientID: g.ClientID, Scope: g.Scope, Resource: g.Resource, Family: g.Family,
			AccessHash: r.AccessHash, RefreshHash: r.RefreshHash, AccessTTL: r.AccessTTL, RefreshTTL: r.RefreshTTL,
		}); err != nil {
			return err
		}
		return audit(ctx, tx, now.Format(TimeLayout), &g.Person.ID, "mcp", "oauth.refresh", g.ClientID)
	})
	var ce checkError
	switch {
	case err == nil && rotated:
		return RefreshGrant{}, ErrRefreshRotated
	case err == nil && reused:
		return RefreshGrant{}, ErrRefreshReused
	case errors.Is(err, ErrNotFound):
		return RefreshGrant{}, ErrNotFound
	case errors.As(err, &ce):
		return RefreshGrant{}, ce.err
	case err != nil:
		return RefreshGrant{}, fmt.Errorf("store: rotate refresh token: %w", err)
	}
	return g, nil
}

// LookupBearer returns the live bearer credential (an OAuth access token or a
// CLI token) with this hash, owned by an enabled person. Anything else is
// ErrNotFound. The caller checks the audience.
func (s *Store) LookupBearer(ctx context.Context, tokenHash string) (Credential, error) {
	c, err := scanCredential(s.DB.QueryRowContext(ctx, `SELECT `+credentialCols+`
		FROM credentials c JOIN people p ON p.id = c.person_id
		WHERE c.token_hash = ? AND c.kind IN (?, ?) AND c.revoked = 0 AND p.disabled = 0
		  AND (c.expires IS NULL OR c.expires > ?)`, tokenHash, KindOAuthAccess, KindCLI, s.Now()))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Credential{}, fmt.Errorf("store: lookup bearer: %w", err)
	}
	return c, err
}

// checkError carries a Rotation.Check error out of the transaction unchanged.
type checkError struct{ err error }

func (e checkError) Error() string { return e.err.Error() }
