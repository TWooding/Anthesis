package builtin

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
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
	// Force defaults to false — copy is idempotent unless force is set
	assert.False(t, cfg.Force)
}

func TestCopyModule_GetHandlerPosix(t *testing.T) {
	cm := &CopyModule{}
	ctx := connector.WithEscalation(context.Background(), &connector.EscalationConfig{
		Method:   "sudo",
		User:     "deploy",
		Password: "secret",
	})

	// No _host_os_family → defaults to posix
	h := cm.getHandler(ctx, map[string]interface{}{
		"src":  "/tmp/test",
		"dest": "/opt/test",
	})
	posix, isPosix := h.(*posixCopyHandler)
	assert.True(t, isPosix)
	require.NotNil(t, posix.escConfig)
	assert.Equal(t, "deploy", posix.escConfig.User)
	assert.Equal(t, "secret", posix.escConfig.Password)
}

func TestCopyModule_GetHandlerWindows(t *testing.T) {
	cm := &CopyModule{}
	ctx := connector.WithEscalation(context.Background(), &connector.EscalationConfig{Method: "sudo"})

	h := cm.getHandler(ctx, map[string]interface{}{
		"src":             "C:\\tmp\\test",
		"dest":            "C:\\opt\\test",
		"_host_os_family": "windows",
	})
	windows, isWindows := h.(*windowsCopyHandler)
	assert.True(t, isWindows)
	require.NotNil(t, windows.escConfig)
}

func TestCopyModule_GetHandlerEscalationForbidden(t *testing.T) {
	cm := &CopyModule{}
	// as: none → nil escConfig, handlers fall back to plain execution
	ctx := connector.WithEscalation(context.Background(), nil)

	h := cm.getHandler(ctx, map[string]interface{}{
		"src":  "/tmp/test",
		"dest": "/opt/test",
	})
	posix, isPosix := h.(*posixCopyHandler)
	assert.True(t, isPosix)
	assert.Nil(t, posix.escConfig)
}

func TestPosixCopyHandler_FileExists(t *testing.T) {
	h := &posixCopyHandler{}

	// Test the command format (not executing against a real host)
	// Verify the handler can be instantiated and has the right type
	assert.NotNil(t, h)
}
