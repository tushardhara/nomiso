package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Credentials is what `nomiso login` keeps: the OAuth tokens and what is
// needed to refresh them. It is stored as one item and never printed.
type Credentials struct {
	Server        string    `json:"server"`         // the issuer, e.g. https://nomiso.example.com
	Resource      string    `json:"resource"`       // the token audience, Server + "/mcp"
	TokenEndpoint string    `json:"token_endpoint"` // on Server's origin (checked at login)
	ClientID      string    `json:"client_id"`      // from DCR at login; a refresh must present it
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token"`
	Expiry        time.Time `json:"expiry"` // of the access token
	Scope         string    `json:"scope"`
}

// String keeps tokens out of anything that formats Credentials.
func (c Credentials) String() string {
	return fmt.Sprintf("Credentials{Server:%s ClientID:%s Scope:%q Expiry:%s tokens:[redacted]}",
		c.Server, c.ClientID, c.Scope, c.Expiry.Format(time.RFC3339))
}

// GoString is String, for %#v.
func (c Credentials) GoString() string { return c.String() }

// ErrNotSignedIn means no credentials are stored.
var ErrNotSignedIn = errors.New("not signed in")

// CredStore keeps one set of credentials.
type CredStore interface {
	// Load returns the stored credentials, or ErrNotSignedIn.
	Load(ctx context.Context) (Credentials, error)
	// Save replaces them in one write, so an access token and the refresh
	// token issued with it are never stored apart.
	Save(ctx context.Context, c Credentials) error
	// Delete removes them. Nothing stored is not an error.
	Delete(ctx context.Context) error
	// Lock takes an exclusive lock that other nomiso processes respect, for
	// a load, refresh and save that must not interleave with another.
	Lock() (unlock func(), err error)
}

// Where credentials go: NOMISO_CREDENTIALS picks the store.
const (
	EnvCredentials  = "NOMISO_CREDENTIALS" // "keychain" (default on macOS) or "file" (default on Linux)
	keychainService = "nomiso"
	keychainAccount = "credentials"
)

// chooseStore picks the credential store for goos: the macOS Keychain by
// default on macOS (PRD 9), a file only the person can read on Linux, and
// the file on macOS too when NOMISO_CREDENTIALS=file asks for it.
//
// Linux has no store as universal as the Keychain: libsecret's secret-tool
// needs a desktop session's D-Bus and an unlocked keyring, which a server
// over SSH lacks, and so may the scheduled flush; so the file it is.
func chooseStore(getenv func(string) string, goos string) (CredStore, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}
	v := getenv(EnvCredentials)
	switch {
	case v == "file", v == "" && goos != "darwin":
		return &FileStore{Path: credentialsFile(getenv, home)}, nil
	case v == "" || v == "keychain":
		if goos != "darwin" {
			return nil, fmt.Errorf("credentials: %s=keychain needs the macOS Keychain, which %s does not have; unset it to keep the tokens in %s (mode 0600)",
				EnvCredentials, goos, credentialsFile(getenv, home))
		}
		return &Keychain{LockPath: filepath.Join(stateDir(getenv, home), "credentials.lock")}, nil
	default:
		return nil, fmt.Errorf("credentials: %s=%q: want keychain or file", EnvCredentials, v)
	}
}

// credentialsFile is $XDG_CONFIG_HOME/nomiso/credentials.json, by default
// ~/.config/nomiso/credentials.json.
func credentialsFile(getenv func(string) string, home string) string {
	dir := getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "nomiso", "credentials.json")
}

// stateDir is $XDG_STATE_HOME/nomiso, by default ~/.local/state/nomiso, where
// the capture queue lives too (PRD 11.1).
func stateDir(getenv func(string) string, home string) string {
	dir := getenv("XDG_STATE_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "nomiso")
}

// Runner runs /usr/bin/security with args and stdin, and returns its stdout,
// stderr and exit code. err is set only when it could not run at all.
type Runner func(ctx context.Context, stdin []byte, args ...string) (stdout, stderr []byte, code int, err error)

// securityPath is absolute, so a PATH entry cannot stand in for it.
const securityPath = "/usr/bin/security"

func runSecurity(ctx context.Context, stdin []byte, args ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, securityPath, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.Bytes(), errOut.Bytes(), exit.ExitCode(), nil
	}
	if err != nil {
		return nil, nil, -1, err
	}
	return out.Bytes(), errOut.Bytes(), 0, nil
}

// Keychain stores credentials as one generic password item in the login
// keychain (service "nomiso", account "credentials") through Apple's
// security(1) tool, so there is no cgo and no new dependency.
//
// From `man 1 security` on macOS (Darwin 27.2.0, read 10 Dec 2026):
// add-generic-password -U updates an existing item, -w gives the password;
// find-generic-password -w prints only the password; -i reads commands from
// stdin until EOF. A missing item exits with status 44, in -i mode too
// (checked with a lookup of a nonexistent item on 10 Dec 2026).
//
// The secret goes on stdin in -i mode, never in the arguments, where other
// local users could read it in the process list. It is base64, which has no
// space or quote for the -i tokeniser to split on and which -w prints back
// unchanged. As with any Keychain item, a process running as this user can
// ask for it; by default security(1) itself is the trusted app.
type Keychain struct {
	Run      Runner // nil: /usr/bin/security
	LockPath string
}

// errKeychainNotFound is security(1)'s exit status for "The specified item
// could not be found in the keychain" (errSecItemNotFound).
const errKeychainNotFound = 44

// maxInteractiveLine stays under the longest line `security -i` reads
// whole. go-keyring, which stores secrets the same way, puts it at 4095
// bytes with the newline, and notes that a longer line is split, which can
// hide a failed add; it base64-encodes secrets because security hex-encodes
// multi-line or non-ASCII ones on the way back
// (https://github.com/zalando/go-keyring/blob/master/keyring_darwin.go,
// read 10 Dec 2026). man security states no limit.
const maxInteractiveLine = 4000

func (k *Keychain) run(ctx context.Context, stdin []byte, args ...string) ([]byte, []byte, int, error) {
	if k.Run != nil {
		return k.Run(ctx, stdin, args...)
	}
	return runSecurity(ctx, stdin, args...)
}

// Load reads the item.
func (k *Keychain) Load(ctx context.Context) (Credentials, error) {
	out, errOut, code, err := k.run(ctx, nil, "find-generic-password", "-s", keychainService, "-a", keychainAccount, "-w")
	switch {
	case err != nil:
		return Credentials{}, fmt.Errorf("keychain: %w", err)
	case code == errKeychainNotFound:
		return Credentials{}, ErrNotSignedIn
	case code != 0:
		return Credentials{}, fmt.Errorf("keychain: reading the nomiso item failed (security exit %d: %s)", code, firstLine(errOut))
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		return Credentials{}, errors.New("keychain: the nomiso item is not in the expected format; run nomiso login again")
	}
	return decodeCredentials(raw, "keychain")
}

// Save adds or replaces the item.
func (k *Keychain) Save(ctx context.Context, c Credentials) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("keychain: %w", err)
	}
	line := "add-generic-password -U -s " + keychainService + " -a " + keychainAccount +
		" -w " + base64.StdEncoding.EncodeToString(raw) + "\n"
	if len(line) > maxInteractiveLine {
		return errors.New("keychain: credentials too large for one security command")
	}
	// The secret is in stdin, so stderr is not quoted back: only the code.
	_, _, code, err := k.run(ctx, []byte(line), "-i")
	if err != nil {
		return fmt.Errorf("keychain: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("keychain: saving the nomiso item failed (security exit %d)", code)
	}
	return nil
}

// Delete removes the item.
func (k *Keychain) Delete(ctx context.Context) error {
	_, errOut, code, err := k.run(ctx, nil, "delete-generic-password", "-s", keychainService, "-a", keychainAccount)
	switch {
	case err != nil:
		return fmt.Errorf("keychain: %w", err)
	case code == 0, code == errKeychainNotFound:
		return nil
	}
	return fmt.Errorf("keychain: deleting the nomiso item failed (security exit %d: %s)", code, firstLine(errOut))
}

// Lock locks LockPath.
func (k *Keychain) Lock() (func(), error) { return lockFile(k.LockPath) }

// FileStore keeps credentials in a JSON file readable only by its owner:
// the default on Linux, and on macOS when NOMISO_CREDENTIALS=file.
type FileStore struct {
	Path string
}

// Load reads the file, and refuses one that others can read.
func (f *FileStore) Load(_ context.Context) (Credentials, error) {
	fh, err := os.Open(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Credentials{}, ErrNotSignedIn
	}
	if err != nil {
		return Credentials{}, fmt.Errorf("credentials file: %w", err)
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return Credentials{}, fmt.Errorf("credentials file: %w", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return Credentials{}, fmt.Errorf("credentials file %s can be read by others (mode %04o); run: chmod 600 %s",
			f.Path, st.Mode().Perm(), f.Path)
	}
	raw, err := readAllLimited(fh, 64<<10)
	if err != nil {
		return Credentials{}, fmt.Errorf("credentials file: %w", err)
	}
	return decodeCredentials(raw, "credentials file "+f.Path)
}

// Save writes a temporary file with mode 0600 and renames it over the old
// one, so a reader sees the old pair or the new pair, never half of each.
func (f *FileStore) Save(_ context.Context, c Credentials) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("credentials file: %w", err)
	}
	dir := filepath.Dir(f.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("credentials file: %w", err)
	}
	// MkdirAll keeps the mode of a directory that was already there.
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("credentials file: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".credentials-*.tmp") // created 0600
	if err != nil {
		return fmt.Errorf("credentials file: %w", err)
	}
	defer os.Remove(tmp.Name()) // fails harmlessly after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("credentials file: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("credentials file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("credentials file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("credentials file: %w", err)
	}
	if err := os.Rename(tmp.Name(), f.Path); err != nil {
		return fmt.Errorf("credentials file: %w", err)
	}
	return nil
}

// Delete removes the file.
func (f *FileStore) Delete(_ context.Context) error {
	if err := os.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("credentials file: %w", err)
	}
	return nil
}

// Lock locks Path + ".lock".
func (f *FileStore) Lock() (func(), error) { return lockFile(f.Path + ".lock") }

func decodeCredentials(raw []byte, where string) (Credentials, error) {
	var c Credentials
	if err := json.Unmarshal(raw, &c); err != nil {
		return Credentials{}, fmt.Errorf("%s is not valid; run nomiso login again", where)
	}
	if c.Server == "" || c.TokenEndpoint == "" || c.ClientID == "" || c.RefreshToken == "" {
		return Credentials{}, fmt.Errorf("%s is incomplete; run nomiso login again", where)
	}
	return c, nil
}

func firstLine(b []byte) string {
	s, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return clean(s)
}
