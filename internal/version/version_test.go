package version

import (
	"regexp"
	"runtime/debug"
	"testing"
)

func TestGetInjectedVersion(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"1.2.3", "v1.2.3"},
		{"v1.2.3", "v1.2.3"},
		{"2.0.0-rc.1", "v2.0.0-rc.1"},
		{" v1.2.3 ", "v1.2.3"},
	} {
		old := Version
		Version = tc.in
		got := Get()
		Version = old
		if got != tc.want {
			t.Errorf("Get() with Version=%q = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFromBuildSettings(t *testing.T) {
	got := fromBuildSettings([]debug.BuildSetting{
		{Key: "vcs.time", Value: "2026-12-01T14:30:22Z"},
		{Key: "vcs.revision", Value: "1a2b3c4d5e6f7890"},
	})
	if want := "v0.0.0-20261201-1a2b3c4"; got != want {
		t.Errorf("fromBuildSettings(time+rev) = %q, want %q", got, want)
	}

	gotDateOnly := fromBuildSettings([]debug.BuildSetting{
		{Key: "vcs.time", Value: "2026-12-01T14:30:22Z"},
	})
	if want := "v0.0.0-20261201"; gotDateOnly != want {
		t.Errorf("fromBuildSettings(time only) = %q, want %q", gotDateOnly, want)
	}

	if got := fromBuildSettings(nil); got != "" {
		t.Errorf("fromBuildSettings(nil) = %q, want empty", got)
	}
}

func TestGetUnsetVersion(t *testing.T) {
	old := Version
	Version = "dev"
	defer func() { Version = old }()

	if got := Get(); !regexp.MustCompile(`^v0\.0\.0(-\d{8}-[0-9a-f]{7})?$`).MatchString(got) {
		t.Errorf("Get() for an untagged build = %q, want v0.0.0-YYYYMMDD-<7sha> or v0.0.0", got)
	}
}
