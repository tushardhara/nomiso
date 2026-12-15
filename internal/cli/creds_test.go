package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testCreds = Credentials{
	Server: "https://nomiso.example.com", Resource: "https://nomiso.example.com/mcp",
	TokenEndpoint: "https://nomiso.example.com/token", ClientID: "nmc_test",
	AccessToken: "access-SECRET-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", RefreshToken: "refresh-SECRET-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	Expiry: time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC), Scope: "offline_access read write",
}

// fakeSecurity stands in for /usr/bin/security: it keeps one item in memory
// and records every call. No real Keychain is touched.
type fakeSecurity struct {
	item  string // the password data, as -w gave it
	has   bool
	calls [][]string
	stdin []string
	fail  int // exit code for the next call, if set
}

func (f *fakeSecurity) run(_ context.Context, stdin []byte, args ...string) ([]byte, []byte, int, error) {
	f.calls = append(f.calls, args)
	f.stdin = append(f.stdin, string(stdin))
	if f.fail != 0 {
		code := f.fail
		f.fail = 0
		return nil, []byte("security: something failed\nmore"), code, nil
	}
	if len(args) == 1 && args[0] == "-i" {
		// Interactive mode: one command line on stdin.
		fields := strings.Fields(string(stdin))
		want := []string{"add-generic-password", "-U", "-s", "nomiso", "-a", "credentials", "-w"}
		if len(fields) != len(want)+1 || strings.Join(fields[:len(want)], " ") != strings.Join(want, " ") {
			return nil, []byte("bad command"), 2, nil
		}
		f.item, f.has = fields[len(want)], true
		return nil, nil, 0, nil
	}
	switch strings.Join(args, " ") {
	case "find-generic-password -s nomiso -a credentials -w":
		if !f.has {
			return nil, []byte("security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain."), 44, nil
		}
		return []byte(f.item + "\n"), nil, 0, nil
	case "delete-generic-password -s nomiso -a credentials":
		if !f.has {
			return nil, nil, 44, nil
		}
		f.has = false
		return nil, nil, 0, nil
	}
	return nil, []byte("unexpected call"), 2, nil
}

func TestKeychainRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := &fakeSecurity{}
	k := &Keychain{Run: f.run, LockPath: filepath.Join(t.TempDir(), "credentials.lock")}

	if _, err := k.Load(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("empty Load: %v", err)
	}
	if err := k.Save(ctx, testCreds); err != nil {
		t.Fatal(err)
	}
	got, err := k.Load(ctx)
	if err != nil || got != testCreds {
		t.Fatalf("Load = %v, %v", got, err)
	}
	updated := testCreds
	updated.RefreshToken = "refresh-SECRET-rotated-cccccccccccccccccccccccccccc"
	if err := k.Save(ctx, updated); err != nil {
		t.Fatal(err)
	}
	if got, _ := k.Load(ctx); got.RefreshToken != updated.RefreshToken {
		t.Fatal("Save did not replace the item")
	}
	if err := k.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if err := k.Delete(ctx); err != nil {
		t.Fatalf("Delete with nothing stored: %v", err)
	}
	if _, err := k.Load(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("Load after Delete: %v", err)
	}

	// Tokens only ever travel on stdin, never in the arguments that other
	// users can see in the process list.
	for _, args := range f.calls {
		for _, a := range args {
			for _, secret := range []string{testCreds.AccessToken, testCreds.RefreshToken, updated.RefreshToken} {
				if strings.Contains(a, secret) {
					t.Fatalf("argument holds a token: %q", args)
				}
			}
		}
	}
	if f.calls[1][0] != "-i" || len(f.calls[1]) != 1 || !strings.HasSuffix(f.stdin[1], "\n") {
		t.Fatalf("Save ran %q with stdin %d bytes", f.calls[1], len(f.stdin[1]))
	}
}

func TestKeychainErrors(t *testing.T) {
	ctx := context.Background()
	f := &fakeSecurity{}
	k := &Keychain{Run: f.run}

	f.fail = 51 // e.g. the person denied access
	if _, err := k.Load(ctx); err == nil || !strings.Contains(err.Error(), "security exit 51: security: something failed") {
		t.Fatalf("Load error %v", err)
	}
	f.fail = 45
	err := k.Save(ctx, testCreds)
	if err == nil || !strings.Contains(err.Error(), "security exit 45") || strings.Contains(err.Error(), "something failed") {
		t.Fatalf("Save error %v (stderr is not quoted, since stdin held the secret)", err)
	}
	f.fail = 51
	if err := k.Delete(ctx); err == nil {
		t.Fatal("Delete ignored a failure")
	}
	// Item data that is not ours.
	f.item, f.has = "not base64 !", true
	if _, err := k.Load(ctx); err == nil || !strings.Contains(err.Error(), "nomiso login") {
		t.Fatalf("Load of a foreign item: %v", err)
	}
	f.item = base64.StdEncoding.EncodeToString([]byte(`{"server":"https://nomiso.example.com"}`))
	if _, err := k.Load(ctx); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("Load of an incomplete item: %v", err)
	}
	runErr := errors.New("exec: no such file")
	k.Run = func(context.Context, []byte, ...string) ([]byte, []byte, int, error) { return nil, nil, -1, runErr }
	if _, err := k.Load(ctx); !errors.Is(err, runErr) {
		t.Fatalf("Load when security cannot run: %v", err)
	}
}

func TestFileStore(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "nomiso")
	f := &FileStore{Path: filepath.Join(dir, "credentials.json")}
	if _, err := f.Load(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("empty Load: %v", err)
	}
	if err := f.Save(ctx, testCreds); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Load(ctx); err != nil || got != testCreds {
		t.Fatalf("Load = %v, %v", got, err)
	}
	fi, _ := os.Stat(f.Path)
	di, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
		t.Fatalf("modes: file %v, dir %v", fi.Mode().Perm(), di.Mode().Perm())
	}
	if err := f.Save(ctx, testCreds); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}

	if err := os.Chmod(f.Path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Load(ctx); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("Load of a world-readable file: %v", err)
	}
	if err := f.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.Delete(ctx); err != nil {
		t.Fatalf("Delete with nothing stored: %v", err)
	}
}

// The lock excludes a second holder until the first lets go.
func TestFileLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x", "credentials.lock")
	unlock, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{})
	go func() {
		u, err := lockFile(path)
		if err == nil {
			u()
		}
		close(got)
	}()
	select {
	case <-got:
		t.Fatal("second lock taken while the first is held")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("second lock not taken after unlock")
	}
}

func TestCredentialsNeverFormatTokens(t *testing.T) {
	for _, s := range []string{fmt.Sprint(testCreds), fmt.Sprintf("%v %+v %#v %s", testCreds, testCreds, testCreds, testCreds)} {
		if strings.Contains(s, "SECRET") {
			t.Fatalf("formatted credentials show a token: %s", s)
		}
	}
}

func TestChooseStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	file := filepath.Join(home, ".config", "nomiso", "credentials.json")

	for _, goos := range []string{"darwin", "linux"} {
		env[EnvCredentials] = "file"
		st, err := chooseStore(getenv, goos)
		if fs, ok := st.(*FileStore); err != nil || !ok || fs.Path != file {
			t.Fatalf("%s file store: %#v, %v", goos, st, err)
		}
		env[EnvCredentials] = "plaintext"
		if _, err := chooseStore(getenv, goos); err == nil {
			t.Fatalf("%s: unknown store accepted", goos)
		}
	}
	env["XDG_CONFIG_HOME"] = filepath.Join(home, "cfg")
	env[EnvCredentials] = "file"
	if st, _ := chooseStore(getenv, "darwin"); st.(*FileStore).Path != filepath.Join(home, "cfg", "nomiso", "credentials.json") {
		t.Fatalf("XDG_CONFIG_HOME ignored: %#v", st)
	}
	delete(env, "XDG_CONFIG_HOME")

	// The defaults: the Keychain on macOS, the file on Linux.
	env[EnvCredentials] = ""
	st, err := chooseStore(getenv, "darwin")
	if k, ok := st.(*Keychain); err != nil || !ok || k.LockPath != filepath.Join(home, ".local", "state", "nomiso", "credentials.lock") || k.Run != nil {
		t.Fatalf("macOS default: %#v, %v", st, err)
	}
	if st, err := chooseStore(getenv, "linux"); err != nil || st.(*FileStore).Path != file {
		t.Fatalf("Linux default: %#v, %v", st, err)
	}
	env[EnvCredentials] = "keychain"
	if _, err := chooseStore(getenv, "darwin"); err != nil {
		t.Fatalf("keychain on macOS: %v", err)
	}
	if _, err := chooseStore(getenv, "linux"); err == nil || !strings.Contains(err.Error(), "needs the macOS Keychain") || !strings.Contains(err.Error(), file) {
		t.Fatalf("keychain on Linux: %v", err)
	}
}

// Save tightens a credentials directory that was already there.
func TestFileStoreTightensDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nomiso")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f := &FileStore{Path: filepath.Join(dir, "credentials.json")}
	if err := f.Save(context.Background(), testCreds); err != nil {
		t.Fatal(err)
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode().Perm())
	}
}
