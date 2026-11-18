package inventory

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/logger"
)

func TestLoadSecretsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.env")
	require.NoError(t, os.WriteFile(path, []byte(`
# comment line

GHCR_PAT=abc123
QUOTED="double quoted"
SINGLE='single quoted'
SPACED =  padded value  
EMPTY=
`), 0o600))

	secrets, err := LoadSecretsFile(path)
	require.NoError(t, err)
	assert.Equal(t, "abc123", secrets["GHCR_PAT"])
	assert.Equal(t, "double quoted", secrets["QUOTED"])
	assert.Equal(t, "single quoted", secrets["SINGLE"])
	assert.Equal(t, "padded value", secrets["SPACED"])
	_, hasEmpty := secrets["EMPTY"]
	assert.True(t, hasEmpty, "empty values must load (the key exists)")
}

func TestLoadSecretsFileInvalidLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.env")
	require.NoError(t, os.WriteFile(path, []byte("NOT_AN_ASSIGNMENT\n"), 0o600))

	_, err := LoadSecretsFile(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "line 1")
}

func TestLoadSecretsFileMissing(t *testing.T) {
	_, err := LoadSecretsFile(filepath.Join(t.TempDir(), "nope.env"))
	require.Error(t, err)
}

func TestHostUnmarshalSecrets(t *testing.T) {
	m := NewMultiInventoryManager(logger.New())
	require.NoError(t, m.LoadInventoriesFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: test-inv
hosts:
  - hostname: web1
    groups: [web]
    secrets:
      host_key: host-value
    secrets_file: ignored-here.env
groups:
  web:
    secrets:
      group_key: group-value
    secrets_file: group.env
`), "test.yaml"))

	h, err := m.GetHost("web1")
	require.NoError(t, err)
	assert.Equal(t, "host-value", h.Secrets["host_key"])
	assert.Equal(t, "ignored-here.env", h.SecretsFile)

	cfg, ok := m.GetInventoryConfig("test-inv")
	require.True(t, ok)
	assert.Equal(t, "group-value", cfg.Groups["web"].Secrets["group_key"])
	assert.Equal(t, "group.env", cfg.Groups["web"].SecretsFile)
}

func TestSecretsForHostMergeOrder(t *testing.T) {
	dir := t.TempDir()
	groupFile := filepath.Join(dir, "group.env")
	require.NoError(t, os.WriteFile(groupFile, []byte("from_group_file=gv\nshared=group-wins\n"), 0o600))
	hostFile := filepath.Join(dir, "host.env")
	require.NoError(t, os.WriteFile(hostFile, []byte("from_host_file=hv\nshared=host-wins\n"), 0o600))

	m := NewMultiInventoryManager(logger.New())
	require.NoError(t, m.LoadInventoriesFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: prod
hosts:
  - hostname: web1
    groups: [web]
    secrets:
      shared: host-inline-wins
    secrets_file: `+hostFile+`
groups:
  web:
    secrets:
      group_inline: gi
    secrets_file: `+groupFile+`
`), "prod.yaml"))

	h, err := m.GetHost("web1")
	require.NoError(t, err)

	secrets, err := m.SecretsForHost(h)
	require.NoError(t, err)
	assert.Equal(t, "gv", secrets["from_group_file"])
	assert.Equal(t, "gi", secrets["group_inline"])
	assert.Equal(t, "hv", secrets["from_host_file"])
	assert.Equal(t, "host-inline-wins", secrets["shared"], "host inline secrets override everything")
}

func TestSecretsForHostWithoutSecrets(t *testing.T) {
	m := NewMultiInventoryManager(logger.New())
	require.NoError(t, m.LoadInventoriesFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: prod
hosts:
  - hostname: plain
`), "prod.yaml"))

	h, err := m.GetHost("plain")
	require.NoError(t, err)

	secrets, err := m.SecretsForHost(h)
	require.NoError(t, err)
	assert.Nil(t, secrets)
}

func TestSecretsForHostMissingFileFailsLoudly(t *testing.T) {
	m := NewMultiInventoryManager(logger.New())
	require.NoError(t, m.LoadInventoriesFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: prod
hosts:
  - hostname: web1
    secrets_file: does-not-exist.env
`), "prod.yaml"))

	h, err := m.GetHost("web1")
	require.NoError(t, err)

	_, err = m.SecretsForHost(h)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does-not-exist.env")
}

func TestRangeExpansionDeepCopiesHostSecrets(t *testing.T) {
	m := NewMultiInventoryManager(logger.New())
	require.NoError(t, m.LoadInventoriesFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: prod
hosts:
  - hostname: web-[01..02]
    address: 10.0.0.[1..2]
    secrets:
      shared_token: initial
`), "prod.yaml"))

	h1, err := m.GetHost("web-01")
	require.NoError(t, err)
	h2, err := m.GetHost("web-02")
	require.NoError(t, err)

	h1.Secrets["shared_token"] = "mutated"
	assert.Equal(t, "initial", h2.Secrets["shared_token"], "expanded hosts must not share the same Secrets map pointer")
}
