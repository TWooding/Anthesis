package builtin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
)

func TestPosixFileHandlerSetPermissionsNoopWithoutRecursive(t *testing.T) {
	h := &posixFileHandler{logger: logger.New()}
	cfg := &FileConfig{
		Path:  "/tmp/testdir",
		Mode:  "0755",
		Owner: "root",
		Group: "root",
	}
	conn := &fakeConn{
		responses: []fakeResponse{
			{contains: "stat -c '%a %U %G' '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: "755 root root"}},
		},
	}

	changed, err := h.setPermissions(context.Background(), conn, cfg)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if changed {
		t.Fatalf("expected no change, got changed=%v", changed)
	}
}

func TestPosixFileHandlerSetPermissionsNoopWithRecursive(t *testing.T) {
	h := &posixFileHandler{logger: logger.New()}
	cfg := &FileConfig{
		Path:      "/tmp/testdir",
		Mode:      "0755",
		Owner:     "root",
		Group:     "root",
		Recursive: true,
	}
	conn := &fakeConn{
		responses: []fakeResponse{
			{contains: "chmod -R -c 0755 '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: ""}},
			{contains: "chown -R -c root:root '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: ""}},
			{contains: "stat -c '%a %U %G' '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: "755 root root"}},
		},
	}

	changed, err := h.setPermissions(context.Background(), conn, cfg)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if changed {
		t.Fatalf("expected no change for recursive no-op, got changed=%v", changed)
	}
}

func TestFileModulePlan_LinkHardCurrentState(t *testing.T) {
	tests := []struct {
		name       string
		state      string
		responses  []fakeResponse
		wantChange string
		wantWill   bool
	}{
		{
			name:  "symlink already points at src",
			state: "link",
			responses: []fakeResponse{
				{contains: "readlink", result: &connector.CommandResult{ExitCode: 0, Stdout: "__LINK__\n/target"}},
			},
			wantChange: "Symlink /tmp/link -> /target already in desired state",
			wantWill:   false,
		},
		{
			name:  "symlink points elsewhere",
			state: "link",
			responses: []fakeResponse{
				{contains: "readlink", result: &connector.CommandResult{ExitCode: 0, Stdout: "__LINK__\n/other"}},
			},
			wantChange: "Ensure symlink /tmp/link -> /target",
			wantWill:   true,
		},
		{
			name:  "hard link already shares inode with src",
			state: "hard",
			responses: []fakeResponse{
				{contains: "%d:%i", result: &connector.CommandResult{ExitCode: 0, Stdout: "8:42\n8:42"}},
			},
			wantChange: "Hard link /tmp/link => /target already in desired state",
			wantWill:   false,
		},
		{
			name:  "hard link has a different inode",
			state: "hard",
			responses: []fakeResponse{
				{contains: "%d:%i", result: &connector.CommandResult{ExitCode: 0, Stdout: "8:42\n8:43"}},
			},
			wantChange: "Ensure hard link /tmp/link => /target",
			wantWill:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := &fakeConn{responses: tt.responses}
			plan, err := newFileModuleFor(conn).Plan(context.Background(), map[string]any{
				"_host": "dev",
				"path":  "/tmp/link",
				"src":   "/target",
				"state": tt.state,
			})
			require.NoError(t, err)
			assert.Equal(t, []string{tt.wantChange}, plan.Changes)
			assert.Equal(t, tt.wantWill, plan.WillChange)
		})
	}
}

func TestFileModulePlan_OwnerOnlyNoChangeWhenMatching(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "test -d", result: &connector.CommandResult{ExitCode: 1}},
		{contains: "%a %U %G", result: &connector.CommandResult{ExitCode: 0, Stdout: "644 root root"}},
	}}

	plan, err := newFileModuleFor(conn).Plan(context.Background(), map[string]any{
		"_host": "dev",
		"path":  "/etc/app.conf",
		"state": "file",
		"owner": "root",
	})

	require.NoError(t, err)
	assert.False(t, plan.WillChange)
	assert.Empty(t, plan.Changes)
}

func TestFileModuleApply_AbsentSkipsPermissions(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "test -d", result: &connector.CommandResult{ExitCode: 1}},
		{contains: "chmod", result: &connector.CommandResult{ExitCode: 1, Stderr: "No such file or directory"}},
	}}

	result, err := newFileModuleFor(conn).Apply(context.Background(), map[string]any{
		"_host": "dev",
		"path":  "/tmp/obsolete.txt",
		"state": "absent",
		"mode":  "0644",
	})

	require.NoError(t, err)
	assert.True(t, result.Changed)
	assert.Equal(t, "Path /tmp/obsolete.txt ensured absent", result.Message)
}

func TestFileContentFieldAcceptsVariablesAndLists(t *testing.T) {
	tests := []struct {
		name    string
		content any
		want    string
		wantErr bool
	}{
		{name: "string", content: "hello", want: "hello"},
		{name: "scalar number", content: 42, want: "42"},
		{name: "scalar bool", content: true, want: "true"},
		{name: "list of strings", content: []any{"line one", "line two"}, want: "line one\nline two"},
		{name: "list of mixed scalars", content: []any{"port", 8080}, want: "port\n8080"},
		{name: "invalid list item", content: []any{map[string]any{"a": "b"}}, wantErr: true},
		{name: "invalid type", content: map[string]any{"a": "b"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseFileContentField(map[string]any{"content": tt.content})
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	// Validate must reject an invalid content value too.
	err := NewFileModule(nil, logger.New()).Validate(map[string]any{
		"path":    "/tmp/test",
		"state":   "file",
		"content": map[string]any{"nested": "value"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "content must be a string")
}

func TestFileContentFileValidation(t *testing.T) {
	mod := NewFileModule(nil, logger.New())

	require.NoError(t, mod.Validate(map[string]any{
		"path":         "/etc/app.conf",
		"state":        "file",
		"content_file": "templates/app.conf",
	}))

	for name, cfg := range map[string]map[string]any{
		"empty": {
			"path":         "/etc/app.conf",
			"state":        "file",
			"content_file": " ",
		},
		"both content and content_file": {
			"path":         "/etc/app.conf",
			"state":        "file",
			"content":      "inline",
			"content_file": "templates/app.conf",
		},
		"non-string content_file": {
			"path":         "/etc/app.conf",
			"state":        "file",
			"content_file": 42,
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, mod.Validate(cfg))
		})
	}
}

func TestResolveFileContentReadsPlaybookRelativeFileAndRenders(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "templates"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", "app.conf"), []byte("hello {{ who }}\n"), 0644))

	ctx := module.WithContentFileContext(context.Background(), module.ContentFileContext{
		PlaybookDir: dir,
		Render: func(s string) (string, error) {
			return strings.ReplaceAll(s, "{{ who }}", "world"), nil
		},
	})
	cfg := &FileConfig{ContentFile: "templates/app.conf"}

	require.NoError(t, resolveFileContent(ctx, cfg))
	assert.Equal(t, "hello world\n", cfg.Content)
}

func TestResolveFileContentMissingFileErrors(t *testing.T) {
	cfg := &FileConfig{ContentFile: "does-not-exist.conf"}
	err := resolveFileContent(context.Background(), cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read content_file")
}

func TestResolveFileContentSourceFSAndRenders(t *testing.T) {
	sourceFS := fstest.MapFS{
		"templates/app.conf": {Data: []byte("hello {{ who }}\n")},
	}
	// DisallowLocalFiles blocks controller OS files, not relative paths inside SourceFS.
	ctx := module.WithContentFileContext(context.Background(), module.ContentFileContext{
		SourceFS:           sourceFS,
		SourceDir:          "hosts",
		DisallowLocalFiles: true,
		Render: func(s string) (string, error) {
			return strings.ReplaceAll(s, "{{ who }}", "world"), nil
		},
	})
	cfg := &FileConfig{ContentFile: "../templates/app.conf"}
	require.NoError(t, resolveFileContent(ctx, cfg))
	assert.Equal(t, "hello world\n", cfg.Content)

	// Path traversal out of SourceFS root is rejected without touching disk.
	err := resolveFileContent(ctx, &FileConfig{ContentFile: "../../etc/passwd"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes the playbook source")

	// Absolute controller paths still respect DisallowLocalFiles even when SourceFS is set.
	err = resolveFileContent(ctx, &FileConfig{ContentFile: "/etc/passwd"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "local controller files cannot be read")

	// Missing template inside SourceFS returns not-exist error.
	err = resolveFileContent(ctx, &FileConfig{ContentFile: "../templates/missing.conf"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read content_file")
}

func TestWindowsFileHandlerSetPermissionsPropagatesOwnerError(t *testing.T) {
	h := &windowsFileHandler{logger: logger.New()}
	cfg := &FileConfig{Path: `C:\temp\file.txt`, Owner: "Admin"}
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "Set-Acl", err: errors.New("connection lost")},
	}}

	_, err := h.setPermissions(context.Background(), conn, cfg)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to set owner Admin")
}

func TestWindowsFileHandlerEnsureAbsentPropagatesCheckError(t *testing.T) {
	h := &windowsFileHandler{logger: logger.New()}
	cfg := &FileConfig{Path: `C:\temp\file.txt`}
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "Test-Path", err: errors.New("connection lost")},
	}}

	_, err := h.ensureAbsent(context.Background(), conn, cfg)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to check whether")
}

func TestWindowsFileHandlerEnsureFilePresentFailsOnNonZeroExit(t *testing.T) {
	h := &windowsFileHandler{logger: logger.New()}
	cfg := &FileConfig{Path: `C:\temp\test's.txt`, Content: "hello"}
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "Test-Path", result: &connector.CommandResult{ExitCode: 0, Stdout: "False\r\n"}},
		{contains: "New-Item -ItemType Directory", result: &connector.CommandResult{ExitCode: 0}},
		{contains: "New-Item -ItemType File", result: &connector.CommandResult{ExitCode: 1, Stderr: "Access denied"}},
	}}

	changed, err := h.ensureFilePresent(context.Background(), conn, cfg)
	require.Error(t, err)
	assert.False(t, changed)
	assert.Contains(t, err.Error(), "Access denied")
}
