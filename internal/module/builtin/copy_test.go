package builtin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopyModule_Validate(t *testing.T) {
	cm := &CopyModule{}

	// Valid config
	err := cm.Validate(map[string]interface{}{
		"src":  "/tmp/source.txt",
		"dest": "/opt/dest.txt",
	})
	assert.NoError(t, err)

	// Missing src
	err = cm.Validate(map[string]interface{}{
		"dest": "/opt/dest.txt",
	})
	assert.Error(t, err)

	// Missing dest
	err = cm.Validate(map[string]interface{}{
		"src": "/tmp/source.txt",
	})
	assert.Error(t, err)
}

func TestCopyModule_ParseConfig(t *testing.T) {
	cm := &CopyModule{}

	cfg, err := cm.parseConfig(map[string]interface{}{
		"src":       "/tmp/src/*",
		"dest":      "/opt/dest/",
		"mode":      "755",
		"owner":     "root",
		"group":     "root",
		"recursive": true,
		"force":     true,
	})

	require.NoError(t, err)
	assert.Equal(t, "/tmp/src/*", cfg.Src)
	assert.Equal(t, "/opt/dest/", cfg.Dest)
	assert.Equal(t, "755", cfg.Mode)
	assert.Equal(t, "root", cfg.Owner)
	assert.Equal(t, "root", cfg.Group)
	assert.True(t, cfg.Recursive)
	assert.True(t, cfg.Force)
}

func TestCopyModule_ParseConfigDefaults(t *testing.T) {
	cm := &CopyModule{}

	cfg, err := cm.parseConfig(map[string]interface{}{
		"src":  "/tmp/source.txt",
		"dest": "/opt/dest.txt",
	})

	require.NoError(t, err)
	assert.Equal(t, "", cfg.Mode)
	assert.Equal(t, "", cfg.Owner)
	assert.False(t, cfg.Recursive)
	assert.False(t, cfg.Force)
}
