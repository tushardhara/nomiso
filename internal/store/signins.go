package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Signin is one pending email sign-in (PRD 9.1). Only hashes are stored.
type Signin struct {
	ID           int64
	Email        string
	OAuthRequest string // "" for a web sign-in
	Attempts     int
	State        string // pending, confirmed, used, dead
	Expires      string
	Created      string
}

// MaxCodeAttempts is how many wrong codes kill a sign-in (PRD 9.1).
const MaxCodeAttempts = 5

// SigninOutcome says what a code or link check did.
type SigninOutcome int

const (
	SigninNone      SigninOutcome = iota // no live sign-in for this browser or link
	SigninExpired                        // too late
	SigninWrongCode                      // attempts left
	SigninDead                           // too many wrong codes, or already dead
	SigninUsed                           // already used: single use
	SigninConfirmed                      // link opened in another browser: the first tab may continue
	SigninComplete                       // signed in; the caller finishes (session or OAuth)
)

// NewSignin is what CreateSignin stores.
type NewSignin struct {
	Email        string
	LinkHash     string
	CodeHash     string
	BrowserHash  string
	OAuthRequest string
	Decoy        bool // no email was sent; see migration 0002
	TTL          time.Duration
}

// CountSigninsSince counts sign-in emails sent to an address since t,
// for the 5-an-hour limit.
func (s *Store) CountSigninsSince(ctx context.Context, email string, t time.Time) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM signins WHERE email = ? AND decoy = 0 AND created >= ?`,
		email, t.UTC().Format(TimeLayout)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count signins: %w", err)
	}
	return n, nil
}

// CountAllSigninsSince counts every sign-in, decoys included, since t: a
// global cap on unauthenticated inserts.
func (s *Store) CountAllSigninsSince(ctx context.Context, t time.Time) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM signins WHERE created >= ?`, t.UTC().Format(TimeLayout)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count all signins: %w", err)
	}
	return n, nil
}

// CreateSignin records a sign-in: one about to be emailed, or a decoy.
func (s *Store) CreateSignin(ctx context.Context, n NewSignin) (int64, error) {
	now := s.now().UTC()
	var req any
	if n.OAuthRequest != "" {
		req = n.OAuthRequest
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO signins (email, link_hash, code_hash, browser_hash, oauth_request, decoy, expires, created)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, n.Email, n.LinkHash, n.CodeHash, n.BrowserHash, req, n.Decoy,
		now.Add(n.TTL).Format(TimeLayout), now.Format(TimeLayout))
	if err != nil {
		return 0, fmt.Errorf("store: create signin: %w", err)
	}
	return res.LastInsertId()
}

const signinCols = `id, email, COALESCE(oauth_request, ''), attempts, state, expires, created`

func scanSignin(row interface{ Scan(...any) error }) (Signin, error) {
	var si Signin
	err := row.Scan(&si.ID, &si.Email, &si.OAuthRequest, &si.Attempts, &si.State, &si.Expires, &si.Created)
	return si, err
}

// latestForBrowser returns the newest sign-in started by this browser.
func latestForBrowser(ctx context.Context, tx *sql.Tx, browserHash string) (Signin, string, error) {
	var codeHash string
	var si Signin
	err := tx.QueryRowContext(ctx, `SELECT `+signinCols+`, code_hash FROM signins
		WHERE browser_hash = ? ORDER BY id DESC LIMIT 1`, browserHash).
		Scan(&si.ID, &si.Email, &si.OAuthRequest, &si.Attempts, &si.State, &si.Expires, &si.Created, &codeHash)
	return si, codeHash, err
}

// SigninState returns the state of this browser's newest sign-in, for the
// waiting tab's poll: "none", "pending", "confirmed", "used", "dead" or
// "expired".
func (s *Store) SigninState(ctx context.Context, browserHash string) (string, error) {
	if browserHash == "" {
		return "none", nil
	}
	si, err := scanSignin(s.DB.QueryRowContext(ctx, `SELECT `+signinCols+` FROM signins
		WHERE browser_hash = ? ORDER BY id DESC LIMIT 1`, browserHash))
	if errors.Is(err, sql.ErrNoRows) {
		return "none", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: signin state: %w", err)
	}
	if (si.State == "pending" || si.State == "confirmed") && s.Now() >= si.Expires {
		return "expired", nil
	}
	return si.State, nil
}

// TryCode checks a typed code against this browser's newest sign-in. A right
// code completes it (single use); a wrong one counts, and the fifth wrong one
// kills it.
func (s *Store) TryCode(ctx context.Context, browserHash, codeHash string) (Signin, SigninOutcome, error) {
	var si Signin
	out := SigninNone
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var want string
		var err error
		si, want, err = latestForBrowser(ctx, tx, browserHash)
		if errors.Is(err, sql.ErrNoRows) || browserHash == "" {
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case si.State == "used":
			out = SigninUsed
			return nil
		case si.State == "dead":
			out = SigninDead
			return nil
		case s.Now() >= si.Expires:
			out = SigninExpired
			return nil
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(codeHash)) == 1 {
			out = SigninComplete
			_, err := tx.ExecContext(ctx, `UPDATE signins SET state = 'used' WHERE id = ?`, si.ID)
			return err
		}
		si.Attempts++
		out = SigninWrongCode
		state := si.State
		if si.Attempts >= MaxCodeAttempts {
			out, state = SigninDead, "dead"
		}
		_, err = tx.ExecContext(ctx, `UPDATE signins SET attempts = ?, state = ? WHERE id = ?`, si.Attempts, state, si.ID)
		return err
	})
	if err != nil {
		return Signin{}, SigninNone, fmt.Errorf("store: try code: %w", err)
	}
	return si, out, nil
}

// UseLink handles a confirmed click on the emailed link. In the browser that
// started the sign-in it completes; in any other browser it only confirms,
// and the first tab continues with ContinueConfirmed.
func (s *Store) UseLink(ctx context.Context, linkHash, browserHash string) (Signin, SigninOutcome, error) {
	var si Signin
	out := SigninNone
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var owner sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT `+signinCols+`, browser_hash FROM signins WHERE link_hash = ?`, linkHash).
			Scan(&si.ID, &si.Email, &si.OAuthRequest, &si.Attempts, &si.State, &si.Expires, &si.Created, &owner)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case si.State == "used":
			out = SigninUsed
			return nil
		case si.State == "dead":
			out = SigninDead
			return nil
		case s.Now() >= si.Expires:
			out = SigninExpired
			return nil
		}
		same := browserHash != "" && owner.Valid && subtle.ConstantTimeCompare([]byte(owner.String), []byte(browserHash)) == 1
		state := "confirmed"
		out = SigninConfirmed
		if same {
			state, out = "used", SigninComplete
		}
		_, err = tx.ExecContext(ctx, `UPDATE signins SET state = ? WHERE id = ?`, state, si.ID)
		return err
	})
	if err != nil {
		return Signin{}, SigninNone, fmt.Errorf("store: use link: %w", err)
	}
	return si, out, nil
}

// PeekLink returns the sign-in behind a link without changing it, so the
// confirmation page can say what is being confirmed.
func (s *Store) PeekLink(ctx context.Context, linkHash string) (Signin, error) {
	si, err := scanSignin(s.DB.QueryRowContext(ctx, `SELECT `+signinCols+` FROM signins WHERE link_hash = ?`, linkHash))
	if errors.Is(err, sql.ErrNoRows) {
		return Signin{}, ErrNotFound
	}
	if err != nil {
		return Signin{}, fmt.Errorf("store: peek link: %w", err)
	}
	return si, nil
}

// ContinueConfirmed completes this browser's newest sign-in once its link was
// confirmed elsewhere.
func (s *Store) ContinueConfirmed(ctx context.Context, browserHash string) (Signin, SigninOutcome, error) {
	var si Signin
	out := SigninNone
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		si, _, err = latestForBrowser(ctx, tx, browserHash)
		if errors.Is(err, sql.ErrNoRows) || browserHash == "" {
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case si.State == "used":
			out = SigninUsed
			return nil
		case si.State == "dead":
			out = SigninDead
			return nil
		case s.Now() >= si.Expires:
			out = SigninExpired
			return nil
		case si.State != "confirmed":
			return nil // still pending
		}
		out = SigninComplete
		_, err = tx.ExecContext(ctx, `UPDATE signins SET state = 'used' WHERE id = ?`, si.ID)
		return err
	})
	if err != nil {
		return Signin{}, SigninNone, fmt.Errorf("store: continue signin: %w", err)
	}
	return si, out, nil
}

// NewCredential is what CreateCredential stores.
type NewCredential struct {
	PersonID  int64
	Kind      string // cli, oauth_access, oauth_refresh, web_session
	TokenHash string
	ClientID  string
	Scope     string
	Resource  string
	TTL       time.Duration // 0: no expiry
}

// CreateCredential stores a hashed token and marks the person as seen.
func (s *Store) CreateCredential(ctx context.Context, c NewCredential) (int64, error) {
	now := s.now().UTC()
	var expires, client, resource any
	if c.TTL > 0 {
		expires = now.Add(c.TTL).Format(TimeLayout)
	}
	if c.ClientID != "" {
		client = c.ClientID
	}
	if c.Resource != "" {
		resource = c.Resource
	}
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO credentials (person_id, kind, token_hash, client_id, scope, resource, expires, created)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, c.PersonID, c.Kind, c.TokenHash, client, c.Scope, resource, expires, now.Format(TimeLayout))
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE people SET last_seen = ? WHERE id = ?`, now.Format(TimeLayout), c.PersonID)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("store: create credential: %w", err)
	}
	return id, nil
}

// Credential is a live token's owner and grant.
type Credential struct {
	ID       int64
	Person   Person
	Kind     string
	ClientID string
	Scope    string
	Resource string
}

// LookupCredential returns the live credential of this kind with this token
// hash: not revoked, not expired, and owned by an enabled person. Anything
// else is ErrNotFound.
func (s *Store) LookupCredential(ctx context.Context, kind, tokenHash string) (Credential, error) {
	var c Credential
	err := s.DB.QueryRowContext(ctx, `SELECT c.id, c.kind, COALESCE(c.client_id, ''), c.scope, COALESCE(c.resource, ''),
			p.id, p.name, p.email, p.disabled, COALESCE(p.last_seen, ''), p.created
		FROM credentials c JOIN people p ON p.id = c.person_id
		WHERE c.token_hash = ? AND c.kind = ? AND c.revoked = 0 AND p.disabled = 0
		  AND (c.expires IS NULL OR c.expires > ?)`, tokenHash, kind, s.Now()).
		Scan(&c.ID, &c.Kind, &c.ClientID, &c.Scope, &c.Resource,
			&c.Person.ID, &c.Person.Name, &c.Person.Email, &c.Person.Disabled, &c.Person.LastSeen, &c.Person.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return Credential{}, ErrNotFound
	}
	if err != nil {
		return Credential{}, fmt.Errorf("store: lookup credential: %w", err)
	}
	return c, nil
}

// RevokeCredential revokes one credential by token hash. Revoking an unknown
// or already revoked token is not an error.
func (s *Store) RevokeCredential(ctx context.Context, tokenHash string) error {
	if _, err := s.DB.ExecContext(ctx, `UPDATE credentials SET revoked = 1 WHERE token_hash = ?`, tokenHash); err != nil {
		return fmt.Errorf("store: revoke credential: %w", err)
	}
	return nil
}
