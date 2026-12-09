//go:build !(darwin || linux)

package cli

import "os/exec"

// lockFile is a no-op where flock(2) is not wired up. Parallel refreshes
// then rely on the server's 60-second grace for the same client.
func lockFile(string) (func(), error) { return func() {}, nil }

// tryLockFile always succeeds where flock(2) is not wired up.
func tryLockFile(string) (func(), bool, error) { return func() {}, true, nil }

// setProcessGroup does nothing where process groups are not wired up: a
// summariser that times out is killed, but not its children.
func setProcessGroup(*exec.Cmd) {}

// ownedByOther cannot tell where file ownership is not wired up.
func ownedByOther(string) bool { return false }
