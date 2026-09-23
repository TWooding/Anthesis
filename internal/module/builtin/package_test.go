package builtin

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
