package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SettingProfile is the install_settings key of the organization profile
// marker (migration 0012).
const SettingProfile = "profile"

// markPlayableUpgrade is migration 0012's hook: a database that already has
// people keeps the Playable profile.
func (s *Store) markPlayableUpgrade(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO install_settings (key, value, note, set_at)
SELECT ?, 'playable', 'migration 0012: this database had people before organization profiles existed', ?
WHERE EXISTS (SELECT 1 FROM people)`, SettingProfile, s.Now())
	return err
}

// InstallSetting returns the value stored for key, or "" if none is.
func (s *Store) InstallSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM install_settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: install setting %s: %w", key, err)
	}
	return v, nil
}

// SetDigestRender sets what WithDigestRender sets, after Open: nomisod
// learns its time zone from the configuration, which can depend on the
// profile marker read from this database.
func (s *Store) SetDigestRender(render func(DigestInput) string) { s.digestRender = render }
