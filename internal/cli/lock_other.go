//go:build !(darwin || linux)

package cli

// lockFile is a no-op where flock(2) is not wired up. Parallel refreshes
// then rely on the server's 60-second grace for the same client.
func lockFile(string) (func(), error) { return func() {}, nil }
