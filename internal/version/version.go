// Package version holds the application version.
package version

import (
	"runtime/debug"
	"strings"
	"time"
)

// Version is the release version, injected at build time from the git tag
// via -ldflags "-X github.com/twooding/anthesis/internal/version.Version=vX.Y.Z".
// The default means "not injected"; Get resolves it to a SemVer prerelease
// built from the VCS commit date and short SHA instead.
var Version = "dev"

const shortSHALen = 7

// Get returns the effective version, always "v"-prefixed and valid SemVer:
//   - the injected release version (CI builds from a git tag), e.g. v1.2.3
//   - v0.0.0-YYYYMMDD-<short-sha> from the build's VCS info (untagged builds)
//   - v0.0.0 when neither is available (no VCS context and no ldflags)
func Get() string {
	if v := strings.TrimSpace(Version); v != "" && v != "dev" {
		if strings.HasPrefix(v, "v") {
			return v
		}
		return "v" + v
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := fromBuildSettings(info.Settings); v != "" {
			return v
		}
	}
	return "v0.0.0"
}

func fromBuildSettings(settings []debug.BuildSetting) string {
	var date, sha string
	for _, s := range settings {
		switch s.Key {
		case "vcs.time":
			if t, err := time.Parse(time.RFC3339, s.Value); err == nil {
				date = t.UTC().Format("20060102")
			}
		case "vcs.revision":
			sha = s.Value
			if len(sha) > shortSHALen {
				sha = sha[:shortSHALen]
			}
		}
	}
	switch {
	case date != "" && sha != "":
		return "v0.0.0-" + date + "-" + sha
	case date != "":
		return "v0.0.0-" + date
	default:
		return ""
	}
}
