// Package version holds the application version.
package version

// Version is the single source of truth for the release version. It is
// injected at build time from the git tag via
// -ldflags "-X github.com/twooding/anthesis/internal/version.Version=X.Y.Z";
// "dev" means an untagged local build.
var Version = "dev"
