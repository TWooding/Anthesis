package inventory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/logger"
)

const replaceBundleYAML = `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: alpha
hosts:
  - hostname: alpha-1
    address: 10.0.0.1
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: beta
hosts:
  - hostname: beta-1
    address: 10.0.0.2
`

func TestParseInventoryConfigs_SkipsPlaybookDocs(t *testing.T) {
	data := []byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: pb
---
` + replaceBundleYAML)
	configs, err := ParseInventoryConfigs(data, "bundle.yaml")
	require.NoError(t, err)
	require.Len(t, configs, 2)
	assert.Equal(t, "alpha", configs[0].Metadata.Name)
	assert.Equal(t, "beta", configs[1].Metadata.Name)
}

func TestReplaceInventories_RemovesAndAddsAtomically(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)

	configs, err := ParseInventoryConfigs([]byte(replaceBundleYAML), "bundle.yaml")
	require.NoError(t, err)
	require.NoError(t, mgr.ReplaceInventories(nil, configs))
	assert.ElementsMatch(t, []string{"alpha", "beta"}, mgr.ListInventories())

	// Replace: remove alpha, add gamma, keep beta.
	next, err := ParseInventoryConfigs([]byte(`
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: gamma
hosts:
  - hostname: gamma-1
    address: 10.0.0.3
`), "bundle.yaml")
	require.NoError(t, err)
	require.NoError(t, mgr.ReplaceInventories([]string{"alpha"}, next))
	assert.ElementsMatch(t, []string{"beta", "gamma"}, mgr.ListInventories())

	// An invalid config leaves the manager untouched.
	invalid, err := ParseInventoryConfigs([]byte(`
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: ""
`), "bundle.yaml")
	require.NoError(t, err)
	err = mgr.ReplaceInventories([]string{"beta"}, invalid)
	require.Error(t, err)
	assert.ElementsMatch(t, []string{"beta", "gamma"}, mgr.ListInventories())
}
