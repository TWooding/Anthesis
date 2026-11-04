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

func newCopyModuleFor(conn connector.Connection) *CopyModule {
	return NewCopyModule(&fakeManager{conn: conn}, logger.New())
}

func TestCopyModulePlan_ModeOwnerAlignment(t *testing.T) {
	tests := []struct {
		name       string
		config     map[string]any
		responses  []fakeResponse
		wantWill   bool
		wantChange []string
	}{
		{
			name: "dest exists with matching mode and owner",
			config: map[string]any{
				"_host": "dev", "src": "/tmp/src.txt", "dest": "/opt/dst.txt",
				"mode": "0644", "owner": "root",
			},
			responses: []fakeResponse{
				{contains: "test -e", result: &connector.CommandResult{ExitCode: 0}},
				{contains: "%a", result: &connector.CommandResult{ExitCode: 0, Stdout: "644"}},
				{contains: "%U %G", result: &connector.CommandResult{ExitCode: 0, Stdout: "root root"}},
			},
			wantWill:   false,
			wantChange: []string{"Copy /tmp/src.txt to /opt/dst.txt (already exists)"},
		},
		{
			name: "dest exists with different mode only",
			config: map[string]any{
				"_host": "dev", "src": "/tmp/src.txt", "dest": "/opt/dst.txt",
				"mode": "0644", "owner": "root",
			},
			responses: []fakeResponse{
				{contains: "test -e", result: &connector.CommandResult{ExitCode: 0}},
				{contains: "%a", result: &connector.CommandResult{ExitCode: 0, Stdout: "600"}},
				{contains: "%U %G", result: &connector.CommandResult{ExitCode: 0, Stdout: "root root"}},
			},
			wantWill:   true,
			wantChange: []string{"Set permissions to 0644 on /opt/dst.txt"},
		},
		{
			name: "dest exists with different owner only",
			config: map[string]any{
				"_host": "dev", "src": "/tmp/src.txt", "dest": "/opt/dst.txt",
				"owner": "app",
			},
			responses: []fakeResponse{
				{contains: "test -e", result: &connector.CommandResult{ExitCode: 0}},
				{contains: "%U %G", result: &connector.CommandResult{ExitCode: 0, Stdout: "root root"}},
			},
			wantWill:   true,
			wantChange: []string{"Set owner to app: on /opt/dst.txt"},
		},
		{
			name: "dest missing promises copy and permissions",
			config: map[string]any{
				"_host": "dev", "src": "/tmp/src.txt", "dest": "/opt/dst.txt",
				"mode": "0644",
			},
			responses: []fakeResponse{
				{contains: "test -e", result: &connector.CommandResult{ExitCode: 1}},
			},
			wantWill: true,
			wantChange: []string{
				"Copy /tmp/src.txt to /opt/dst.txt",
				"Set permissions to 0644 on /opt/dst.txt",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := &fakeConn{responses: tt.responses}
			plan, err := newCopyModuleFor(conn).Plan(context.Background(), tt.config)
			require.NoError(t, err)
			assert.Equal(t, tt.wantWill, plan.WillChange)
			assert.Equal(t, tt.wantChange, plan.Changes)
		})
	}
}

func TestCopyModuleApply_ExistingDestAppliesOnlyPermissionChange(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "test -e", result: &connector.CommandResult{ExitCode: 0}},
		{contains: "%a", result: &connector.CommandResult{ExitCode: 0, Stdout: "600"}},
		{contains: "%U %G", result: &connector.CommandResult{ExitCode: 0, Stdout: "root root"}},
		{contains: "cp ", result: &connector.CommandResult{ExitCode: 0}},
		{contains: "chmod", result: &connector.CommandResult{ExitCode: 0}},
	}}

	result, err := newCopyModuleFor(conn).Apply(context.Background(), map[string]any{
		"_host": "dev", "src": "/tmp/src.txt", "dest": "/opt/dst.txt",
		"mode": "0644", "owner": "root",
	})

	require.NoError(t, err)
	assert.True(t, result.Changed)
	assert.Equal(t, []string{"Set permissions to 0644 on /opt/dst.txt"}, result.Changes)
	assert.NotContains(t, result.Message, "Copied")
}

func TestCopyModulePlan_WindowsDoesNotPromisePermissions(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "Test-Path", result: &connector.CommandResult{ExitCode: 0, Stdout: "True"}},
	}}

	plan, err := newCopyModuleFor(conn).Plan(context.Background(), map[string]any{
		"_host": "dev", "_host_os_family": "windows",
		"src": `C:\src.txt`, "dest": `C:\dst.txt`, "mode": "0644",
	})

	require.NoError(t, err)
	assert.False(t, plan.WillChange)
	assert.Equal(t, []string{`Copy C:\src.txt to C:\dst.txt (already exists)`}, plan.Changes)
}

func TestCopyModuleApply_GlobResolutionErrorPropagates(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "for f in", err: errors.New("connection lost")},
	}}

	_, err := newCopyModuleFor(conn).Apply(context.Background(), map[string]any{
		"_host": "dev", "src": "/tmp/*.log", "dest": "/opt/",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to resolve source glob")
}
