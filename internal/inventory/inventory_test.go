package inventory

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

func TestLoadInventoriesFromBytes(t *testing.T) {
	log := logger.New()

	tests := []struct {
		name          string
		yamlData      string
		expectedCount int
		expectError   bool
		checkNames    []string
	}{
		{
			name: "single inventory",
			yamlData: `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: prod
hosts:
  - hostname: web1
`,
			expectedCount: 1,
			expectError:   false,
			checkNames:    []string{"prod"},
		},
		{
			name: "mixed playbook and inventory",
			yamlData: `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: mixed-inv
hosts:
  - hostname: web2
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: pb1
`,
			expectedCount: 1,
			expectError:   false,
			checkNames:    []string{"mixed-inv"},
		},
		{
			name: "multiple inventories",
			yamlData: `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv1
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv2
`,
			expectedCount: 2,
			expectError:   false,
			checkNames:    []string{"inv1", "inv2"},
		},
		{
			name: "only playbook",
			yamlData: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: pb-only
`,
			expectedCount: 0,
			expectError:   false,
			checkNames:    []string{},
		},
		{
			name: "invalid yaml",
			yamlData: `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: broken
hosts:
  - [broken
`,
			expectedCount: 0,
			expectError:   true,
			checkNames:    []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr := NewMultiInventoryManager(log)
			err := mgr.LoadInventoriesFromBytes([]byte(tt.yamlData), "test-source")

			if tt.expectError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedCount, len(mgr.configs))

				for _, name := range tt.checkNames {
					_, exists := mgr.GetInventory(name)
					assert.True(t, exists, "Inventory %s should exist", name)
				}
			}
		})
	}
}
func TestLoadInventoriesDefaultsConnectorTypeToSSH(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)
	yamlData := `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: default-connector
hosts:
  - hostname: web1
`

	err := mgr.LoadInventoriesFromBytes([]byte(yamlData), "default-connector-test")
	require.NoError(t, err)

	host, err := mgr.GetHost("web1")
	require.NoError(t, err)
	require.NotNil(t, host)
	assert.Equal(t, "ssh", host.ConnectorType)
}

func TestLoadInventoriesRejectsUnsupportedConnectorType(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)
	yamlData := `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: invalid-connector
hosts:
  - hostname: web2
    connector_type: unsupported
`

	err := mgr.LoadInventoriesFromBytes([]byte(yamlData), "invalid-connector-test")
	require.Error(t, err)

	diag, ok := diagnostic.As(err)
	require.True(t, ok, "Error should be a diagnostic")
	assert.Equal(t, diagnostic.ErrCodeInventoryParse, diag.Code)
	// The underlying validation error is wrapped in a parse error during Load
	assert.Contains(t, diag.Message, "unsupported connector_type")
}
func TestLoadInventoriesFromFile(t *testing.T) {
	log := logger.New()

	t.Run("successful load mixed file", func(t *testing.T) {
		content := `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: test-file-inv
hosts: []
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
`
		tmpDir := t.TempDir()
		tmpFile := filepath.Join(tmpDir, "mixed.yaml")
		err := os.WriteFile(tmpFile, []byte(content), 0644)
		require.NoError(t, err)

		mgr := NewMultiInventoryManager(log)
		err = mgr.LoadInventoriesFromFile(tmpFile)
		require.NoError(t, err)

		_, exists := mgr.GetInventory("test-file-inv")
		assert.True(t, exists)
	})

	t.Run("file not found", func(t *testing.T) {
		mgr := NewMultiInventoryManager(log)
		err := mgr.LoadInventoriesFromFile("non-existent.yaml")
		require.Error(t, err)
	})

	t.Run("empty file", func(t *testing.T) {
		tmpDir := t.TempDir()
		tmpFile := filepath.Join(tmpDir, "empty.yaml")
		err := os.WriteFile(tmpFile, []byte(""), 0644)
		require.NoError(t, err)

		mgr := NewMultiInventoryManager(log)
		err = mgr.LoadInventoriesFromFile(tmpFile)
		require.NoError(t, err)
		assert.Equal(t, 0, len(mgr.configs))
	})
}

func TestExpandHostRangeWithStep(t *testing.T) {
	ids, err := expandHostRange("node-[1..10:3]")
	require.NoError(t, err)
	assert.Equal(t, []string{"node-01", "node-04", "node-07", "node-10"}, ids)
}

func TestExpandHostRangeRejectsOversizedRange(t *testing.T) {
	_, err := expandHostRange("node-[0..999999]")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "node-[0..999999]")
	assert.Contains(t, err.Error(), "expands to 1000000 hosts")
	assert.Contains(t, err.Error(), "maximum of 10000")
}

func TestInventoryHostRangeExpansionWithExcept(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)

	yamlData := `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: range-except-test
hosts:
  - hostname: "node-[01..05:2]"
    groups: [cluster]
    except: [node-03]
`

	err := mgr.LoadInventoriesFromBytes([]byte(yamlData), "range-except-test")
	require.NoError(t, err)

	hostIDs := mgr.ListHostIDs()
	assert.ElementsMatch(t, []string{"node-01", "node-05"}, hostIDs)
}

func TestInventoryMappingKeyForm(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)

	yamlData := `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: mapping-key-test
hosts:
  "node-[01..05:2]":
    groups: [cluster]
    except: [node-03]
  "node-03":
    groups: [explicit]
`

	err := mgr.LoadInventoriesFromBytes([]byte(yamlData), "mapping-key-test")
	require.NoError(t, err)

	hostIDs := mgr.ListHostIDs()
	assert.ElementsMatch(t, []string{"node-01", "node-03", "node-05"}, hostIDs)

	h, err := mgr.GetHost("node-03")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"explicit"}, h.Groups)
}

func TestMultiInventoryManagerIndexedLookups(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)

	yamlData := `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv-a
hosts:
  - hostname: localhost
    groups: [local]
  - hostname: web-01
    groups: [web]
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv-b
hosts:
  - hostname: db-01
    groups: [db]
  - hostname: web-02
    groups: [web]
`

	err := mgr.LoadInventoriesFromBytes([]byte(yamlData), "indexed-test")
	require.NoError(t, err)

	host, err := mgr.GetHost("web-02")
	require.NoError(t, err)
	assert.Equal(t, "web-02", host.ID)

	webHosts, ok := mgr.GetHostsByGroup("web")
	require.True(t, ok)
	if assert.Len(t, webHosts, 2) {
		assert.ElementsMatch(t, []string{"web-01", "web-02"}, []string{webHosts[0].ID, webHosts[1].ID})
	}

	groups := mgr.ListGroups()
	assert.ElementsMatch(t, []string{"local", "web", "db"}, groups)

	hostIDs := mgr.ListHostIDs()
	assert.ElementsMatch(t, []string{"localhost", "web-01", "db-01", "web-02"}, hostIDs)
}

func TestGetInventoriesByLabelUsesIndex(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)
	yamlData := `
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv-a
  labels:
    environment: prod
    region: eu
hosts:
  - hostname: web1
---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv-b
  labels:
    environment: staging
    region: eu
hosts:
  - hostname: web2
`

	err := mgr.LoadInventoriesFromBytes([]byte(yamlData), "label-index-test")
	require.NoError(t, err)

	inventories := mgr.GetInventoriesByLabel(map[string]string{"environment": "prod"})
	assert.Len(t, inventories, 1)
	assert.Equal(t, "inv-a", inventories[0].GetMetadata().Name)

	inventories = mgr.GetInventoriesByLabel(map[string]string{"region": "eu", "environment": "staging"})
	assert.Len(t, inventories, 1)
	assert.Equal(t, "inv-b", inventories[0].GetMetadata().Name)

	inventories = mgr.GetInventoriesByLabel(map[string]string{"environment": "nonexistent"})
	assert.Len(t, inventories, 0)
}
