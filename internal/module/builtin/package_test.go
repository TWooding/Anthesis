package builtin

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func TestPackageModule_ValidateAcceptsQueryState(t *testing.T) {
	pm := &PackageModule{}

	// query should be accepted as a valid state
	err := pm.Validate(map[string]interface{}{
		"packages": []interface{}{
			map[string]interface{}{
				"name":  "nginx",
				"state": "query",
			},
		},
	})
	assert.NoError(t, err, "expected 'query' to be a valid state")

	// invalid state should still be rejected
	err = pm.Validate(map[string]interface{}{
		"packages": []interface{}{
			map[string]interface{}{
				"name":  "nginx",
				"state": "install",
			},
		},
	})
	assert.Error(t, err, "expected 'install' to be rejected as invalid state")
}

func TestPackageModule_ValidateAcceptsMixedStates(t *testing.T) {
	pm := &PackageModule{}

	// A mix of query and present should be valid
	err := pm.Validate(map[string]interface{}{
		"packages": []interface{}{
			map[string]interface{}{
				"name":  "nginx",
				"state": "query",
			},
			map[string]interface{}{
				"name":  "curl",
				"state": "present",
			},
		},
	})
	assert.NoError(t, err)
}

func TestPackageModule_ValidateTopLevelStateDefault(t *testing.T) {
	pm := &PackageModule{}

	// Top-level state should be accepted as a valid default
	err := pm.Validate(map[string]interface{}{
		"state": "present",
		"packages": []interface{}{
			map[string]interface{}{
				"name": "nginx",
			},
		},
	})
	assert.NoError(t, err)

	// Invalid top-level state should be rejected
	err = pm.Validate(map[string]interface{}{
		"state": "install",
		"packages": []interface{}{
			map[string]interface{}{
				"name": "nginx",
			},
		},
	})
	assert.Error(t, err)
}

func TestResolvePackageState(t *testing.T) {
	tests := []struct {
		name         string
		pkgMap       map[string]interface{}
		defaultState string
		expected     string
	}{
		{
			name:         "per-package state overrides default",
			pkgMap:       map[string]interface{}{"name": "nginx", "state": "absent"},
			defaultState: "present",
			expected:     "absent",
		},
		{
			name:         "empty per-package state uses default",
			pkgMap:       map[string]interface{}{"name": "nginx", "state": ""},
			defaultState: "present",
			expected:     "present",
		},
		{
			name:         "missing per-package state uses default",
			pkgMap:       map[string]interface{}{"name": "nginx"},
			defaultState: "query",
			expected:     "query",
		},
		{
			name:         "no per-package state and no default falls back to present",
			pkgMap:       map[string]interface{}{"name": "nginx"},
			defaultState: "",
			expected:     "present",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := resolvePackageState(tt.pkgMap, tt.defaultState)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGroupPackagesByState(t *testing.T) {
	packagesList := []interface{}{
		map[string]interface{}{"name": "nginx", "state": "present"},
		map[string]interface{}{"name": "curl", "state": "present"},
		map[string]interface{}{"name": "telnet", "state": "absent"},
		map[string]interface{}{"name": "htop"}, // inherits default
	}

	groups := groupPackagesByState(packagesList, "present")

	assert.Len(t, groups["present"], 3, "nginx, curl, htop should be present")
	assert.Contains(t, groups["present"], "nginx")
	assert.Contains(t, groups["present"], "curl")
	assert.Contains(t, groups["present"], "htop")
	assert.Len(t, groups["absent"], 1)
	assert.Contains(t, groups["absent"], "telnet")
}

func TestRefreshPackageCache_PerManagerCommand(t *testing.T) {
	tests := []struct {
		pm   string
		want string
	}{
		{"apt", "bash -c 'DEBIAN_FRONTEND=noninteractive apt-get update'"},
		{"yum", "bash -c 'yum makecache'"},
		{"dnf", "bash -c 'dnf makecache'"},
		{"pacman", "bash -c 'pacman -Sy --noconfirm'"},
		{"zypper", "bash -c 'zypper --non-interactive refresh'"},
		{"brew", "bash -c 'brew update'"},
		{"winget", "bash -c 'winget source update'"},
	}

	for _, tt := range tests {
		t.Run(tt.pm, func(t *testing.T) {
			conn := &escalationRecordingConn{}
			m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

			changed, err := m.refreshPackageCache(context.Background(), conn, tt.pm, connector.EscalationConfig{})

			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, []string{tt.want}, conn.escalatedCommands)
		})
	}
}

func TestRefreshPackageCache_ChocolateyIsNoop(t *testing.T) {
	conn := &escalationRecordingConn{}
	m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

	changed, err := m.refreshPackageCache(context.Background(), conn, "chocolatey", connector.EscalationConfig{})

	require.NoError(t, err)
	assert.False(t, changed)
	assert.Empty(t, conn.escalatedCommands, "choco has no local cache; nothing should execute")
}

func TestRefreshPackageCache_FailureIsError(t *testing.T) {
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{contains: "apt-get update", result: &connector.CommandResult{ExitCode: 100, Stderr: "temporary failure resolving 'deb.debian.org'"}},
	}}}
	m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

	_, err := m.refreshPackageCache(context.Background(), conn, "apt", connector.EscalationConfig{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cache update failed")
	assert.Contains(t, err.Error(), "temporary failure resolving")
}

func TestRefreshPackageCache_UnsupportedManagerIsError(t *testing.T) {
	conn := &escalationRecordingConn{}
	m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

	_, err := m.refreshPackageCache(context.Background(), conn, "unknown", connector.EscalationConfig{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported package manager")
	assert.Empty(t, conn.escalatedCommands)
}

func TestPackagePlan_ReportsEveryPackageInList(t *testing.T) {
	// Regression: Plan used a single willChange flag across the whole list,
	// so every package after the first change was dropped from Changes and
	// the plan showed only 1 of N packages.
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "dpkg -s nginx", result: &connector.CommandResult{ExitCode: 1}},
		{contains: "dpkg -s curl", result: &connector.CommandResult{ExitCode: 1}},
		{contains: "dpkg -s htop", result: &connector.CommandResult{ExitCode: 0}},
	}}
	m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

	res, err := m.Plan(context.Background(), map[string]any{
		"_host":           "web1",
		"package_manager": "apt",
		"state":           "present",
		"packages": []any{
			map[string]any{"name": "nginx"},
			map[string]any{"name": "curl"},
			map[string]any{"name": "htop"},
		},
	})
	require.NoError(t, err)
	assert.True(t, res.WillChange)
	assert.Equal(t, []string{
		"Install package nginx",
		"Install package curl",
		"Ensure package htop is installed",
	}, res.Changes)
}

func TestPackagePlan_QueryMixedWithChanges(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "dpkg -s nginx", result: &connector.CommandResult{ExitCode: 1}},
		{contains: "dpkg -s curl", result: &connector.CommandResult{ExitCode: 0}},
	}}
	m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

	res, err := m.Plan(context.Background(), map[string]any{
		"_host":           "web1",
		"package_manager": "apt",
		"packages": []any{
			map[string]any{"name": "nginx", "state": "present"},
			map[string]any{"name": "curl", "state": "query"},
		},
	})
	require.NoError(t, err)
	assert.True(t, res.WillChange)
	assert.Contains(t, res.Changes, "Install package nginx")
	assert.Contains(t, res.Changes, "Package curl is installed (query only, no changes)")
}

func TestBatchCheckInstalled_ExactNameMatching(t *testing.T) {
	// Regression: statuses were parsed with substring matching, so a missing
	// "nginx" was reported installed whenever "nginx-light" was installed.
	tests := []struct {
		name     string
		pm       string
		marker   string
		stdout   string
		expected map[string]bool
	}{
		{
			name:     "apt sibling prefix cannot flip status",
			pm:       "apt",
			marker:   "dpkg-query -W",
			stdout:   "nginx-light install ok installed\ncurl install ok installed\n",
			expected: map[string]bool{"nginx": false, "nginx-light": true, "curl": true},
		},
		{
			name:     "rpm lists installed names only",
			pm:       "yum",
			marker:   "rpm -q --qf",
			stdout:   "nginx\ncurl\n",
			expected: map[string]bool{"nginx": true, "nginx-light": false, "curl": true},
		},
		{
			name:     "zypper uses the same rpm listing",
			pm:       "zypper",
			marker:   "rpm -q --qf",
			stdout:   "nginx\ncurl\n",
			expected: map[string]bool{"nginx": true, "nginx-light": false, "curl": true},
		},
		{
			name:     "pacman first field is the name",
			pm:       "pacman",
			marker:   "pacman -Q",
			stdout:   "nginx 1.2.3\ncurl 8.0.1\n",
			expected: map[string]bool{"nginx": true, "nginx-light": false, "curl": true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := &fakeConn{responses: []fakeResponse{
				{contains: tt.marker, result: &connector.CommandResult{ExitCode: 0, Stdout: tt.stdout}},
			}}
			m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

			statuses, err := m.batchCheckInstalled(context.Background(), conn, tt.pm, []string{"nginx", "nginx-light", "curl"})
			require.NoError(t, err)
			assert.Equal(t, tt.expected, statuses)
		})
	}
}

func TestBatchCheckInstalled_BrewFallsBackToPerPackageChecks(t *testing.T) {
	// Regression: `brew list <joined names>` lists owned files, not names, so
	// the batched parse marked every package not installed. Brew must use the
	// same per-package check Plan uses.
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "brew list nginx", result: &connector.CommandResult{ExitCode: 1}},
	}}
	m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

	statuses, err := m.batchCheckInstalled(context.Background(), conn, "brew", []string{"nginx", "curl"})

	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"nginx": false, "curl": true}, statuses)
}

func TestPackagePlanAndApplyAgreeInBatchMode(t *testing.T) {
	// Regression: Plan's per-package check said "install nginx", but the
	// batched Apply substring-matched nginx-light's listing line, concluded
	// nginx was installed, and reported no changes.
	config := func() map[string]any {
		return map[string]any{
			"_host":           "web1",
			"package_manager": "apt",
			"batch":           true,
			"state":           "present",
			"packages": []any{
				map[string]any{"name": "nginx"},
				map[string]any{"name": "nginx-light"},
			},
		}
	}

	planConn := &fakeConn{responses: []fakeResponse{
		{contains: "dpkg -s nginx 2", result: &connector.CommandResult{ExitCode: 1}},
	}}
	planRes, err := NewPackageModule(&fakeManager{conn: planConn}, logger.New()).Plan(context.Background(), config())
	require.NoError(t, err)
	assert.True(t, planRes.WillChange)
	assert.Equal(t, []string{"Install package nginx", "Ensure package nginx-light is installed"}, planRes.Changes)

	applyConn := &fakeConn{responses: []fakeResponse{
		{contains: "dpkg-query -W", result: &connector.CommandResult{ExitCode: 0, Stdout: "nginx-light install ok installed\n"}},
	}}
	applyRes, err := NewPackageModule(&fakeManager{conn: applyConn}, logger.New()).Apply(context.Background(), config())
	require.NoError(t, err)
	assert.True(t, applyRes.Changed, "Apply must agree with Plan: nginx is not installed")
	assert.Contains(t, applyRes.Changes, "Installed packages: nginx")
}

func TestPackagePlanAndApplyAgree_LatestBatchUpgrades(t *testing.T) {
	// Regression: batch mode dropped upgrade results and never set changed
	// for state=latest, while Plan always reports a change for latest.
	config := map[string]any{
		"_host":           "web1",
		"package_manager": "apt",
		"batch":           true,
		"state":           "latest",
		"packages":        []any{map[string]any{"name": "nginx"}},
	}

	planConn := &fakeConn{responses: []fakeResponse{
		{contains: "dpkg -s nginx", result: &connector.CommandResult{ExitCode: 0}},
	}}
	planRes, err := NewPackageModule(&fakeManager{conn: planConn}, logger.New()).Plan(context.Background(), config)
	require.NoError(t, err)
	assert.True(t, planRes.WillChange)
	assert.Equal(t, []string{"Upgrade package nginx to latest version"}, planRes.Changes)

	applyConn := &fakeConn{responses: []fakeResponse{
		{contains: "dpkg-query -W", result: &connector.CommandResult{ExitCode: 0, Stdout: "nginx install ok installed\n"}},
	}}
	applyRes, err := NewPackageModule(&fakeManager{conn: applyConn}, logger.New()).Apply(context.Background(), config)
	require.NoError(t, err)
	assert.True(t, applyRes.Changed)
	assert.Contains(t, applyRes.Changes, "Upgraded package nginx")
}

func TestUpgradePackage_ExecuteErrorIsError(t *testing.T) {
	// Regression: upgradePackage swallowed execution errors and reported
	// "no changes" instead of surfacing the failure.
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "apt-get upgrade", err: errors.New("ssh: connection lost")},
	}}
	m := NewPackageModule(&fakeManager{conn: conn}, logger.New())

	_, err := m.upgradePackage(context.Background(), conn, "apt", "nginx", nil, connector.EscalationConfig{Method: "sudo"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to upgrade package")
	assert.Contains(t, err.Error(), "ssh: connection lost")
}

func TestPackageModule_SingleNameShorthandAndShellSafety(t *testing.T) {
	pm := &PackageModule{}

	// Documented single-package shorthand `name: curl`
	require.NoError(t, pm.Validate(map[string]any{
		"name":  "curl",
		"state": "present",
	}))

	// Reject shell metacharacters / whitespace in package name and options
	for _, bad := range []string{"curl; uname -a #", "nginx && id", "pkg name"} {
		err := pm.Validate(map[string]any{"name": bad, "state": "present"})
		require.Error(t, err, "expected package name %q to be rejected", bad)
	}
	err := pm.Validate(map[string]any{
		"name":    "curl",
		"options": []any{"--allow;id"},
	})
	require.Error(t, err)
}
