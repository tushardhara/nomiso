// Package version holds the build version, overridden at link time with
// -ldflags "-X github.com/tushardhara/nomiso/internal/version.Version=...".
package version

// Version is the current build version.
var Version = "0.0.0-dev"
