// Package version exposes build information injected with -ldflags.
package version

// Set at build time with -ldflags "-X inference.local/lab/internal/version.Version=...".
var (
	// Version is the release version, or "dev" for local builds.
	Version = "dev"
	// Commit is the Git revision the binary was built from.
	Commit = "unknown"
)

// String returns a human-readable version string.
func String() string {
	return Version + " (" + Commit + ")"
}
