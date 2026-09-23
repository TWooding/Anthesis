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
