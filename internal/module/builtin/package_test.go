package builtin

import (
	"context"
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

// pkgRecordingConn records escalated executions; everything else answers
// like fakeConn.
type pkgRecordingConn struct {
	fakeConn
	escalatedCommands []string
}

func (c *pkgRecordingConn) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	c.escalatedCommands = append(c.escalatedCommands, command)
	return c.responseFor(command)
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
			conn := &pkgRecordingConn{}
			m := NewPackageModule(&fakeShellManager{conn: conn}, logger.New())

			changed, err := m.refreshPackageCache(context.Background(), conn, tt.pm, connector.EscalationConfig{})

			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, []string{tt.want}, conn.escalatedCommands)
		})
	}
}

func TestRefreshPackageCache_ChocolateyIsNoop(t *testing.T) {
	conn := &pkgRecordingConn{}
	m := NewPackageModule(&fakeShellManager{conn: conn}, logger.New())

	changed, err := m.refreshPackageCache(context.Background(), conn, "chocolatey", connector.EscalationConfig{})

	require.NoError(t, err)
	assert.False(t, changed)
	assert.Empty(t, conn.escalatedCommands, "choco has no local cache; nothing should execute")
}

func TestRefreshPackageCache_FailureIsError(t *testing.T) {
	conn := &pkgRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{contains: "apt-get update", result: &connector.CommandResult{ExitCode: 100, Stderr: "temporary failure resolving 'deb.debian.org'"}},
	}}}
	m := NewPackageModule(&fakeShellManager{conn: conn}, logger.New())

	_, err := m.refreshPackageCache(context.Background(), conn, "apt", connector.EscalationConfig{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cache update failed")
	assert.Contains(t, err.Error(), "temporary failure resolving")
}

func TestRefreshPackageCache_UnsupportedManagerIsError(t *testing.T) {
	conn := &pkgRecordingConn{}
	m := NewPackageModule(&fakeShellManager{conn: conn}, logger.New())

	_, err := m.refreshPackageCache(context.Background(), conn, "unknown", connector.EscalationConfig{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported package manager")
	assert.Empty(t, conn.escalatedCommands)
}
