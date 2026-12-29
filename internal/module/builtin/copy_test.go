package builtin

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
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
		"src":            "/tmp/src/*",
		"dest":           "/opt/dest/",
		"mode":           "755",
		"owner":          "root",
		"group":          "root",
		"recursive":      true,
		"force":          true,
		"include_hidden": true,
	})

	require.NoError(t, err)
	assert.Equal(t, "/tmp/src/*", cfg.Src)
	assert.Equal(t, "/opt/dest/", cfg.Dest)
	assert.Equal(t, "755", cfg.Mode)
	assert.Equal(t, "root", cfg.Owner)
	assert.Equal(t, "root", cfg.Group)
	assert.True(t, cfg.Recursive)
	assert.True(t, cfg.Force)
	assert.True(t, cfg.IncludeHidden)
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
	assert.False(t, cfg.IncludeHidden)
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

// fakeCopyHandler provides an in-memory copyHandler for tree/merge tests.
type fakeCopyHandler struct {
	entries map[string]*fakeCopyEntry
	copied  []string
}

type fakeCopyEntry struct {
	kind               copyEntryKind
	target, content    string
	mode, owner, group string
}

func newFakeCopyHandler(entries map[string]*fakeCopyEntry) *fakeCopyHandler {
	if entries == nil {
		entries = map[string]*fakeCopyEntry{}
	}
	return &fakeCopyHandler{entries: entries}
}

func cleanCopyTestPath(p string) string {
	return path.Clean(p)
}

func (f *fakeCopyHandler) resolveGlobs(_ context.Context, _ connector.Connection, pattern string, includeHidden bool) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}
	var matches []string
	for p := range f.entries {
		if ok, _ := path.Match(pattern, p); ok {
			if !includeHidden && strings.HasPrefix(path.Base(p), ".") && !strings.HasPrefix(path.Base(pattern), ".") {
				continue
			}
			matches = append(matches, p)
		}
	}
	sort.Strings(matches)
	return matches, nil
}

func (f *fakeCopyHandler) fileExists(_ context.Context, _ connector.Connection, p string) (bool, error) {
	e, ok := f.entries[cleanCopyTestPath(p)]
	return ok && e.kind != copyEntryMissing, nil
}

func (f *fakeCopyHandler) statEntry(_ context.Context, _ connector.Connection, p string) (*copyEntryInfo, error) {
	e, ok := f.entries[cleanCopyTestPath(p)]
	if !ok || e.kind == copyEntryMissing {
		return &copyEntryInfo{Kind: copyEntryMissing}, nil
	}
	return &copyEntryInfo{Kind: e.kind, Target: e.target}, nil
}

func (f *fakeCopyHandler) listDir(_ context.Context, _ connector.Connection, dir string) ([]string, error) {
	dir = cleanCopyTestPath(dir)
	var names []string
	for p, e := range f.entries {
		if cleanCopyTestPath(path.Dir(p)) == dir && p != dir {
			if e.kind != copyEntryMissing {
				names = append(names, path.Base(p))
			}
		}
	}
	sort.Strings(names)
	return names, nil
}

func (f *fakeCopyHandler) sameContent(_ context.Context, _ connector.Connection, src, dest string) (bool, error) {
	s, ok := f.entries[cleanCopyTestPath(src)]
	if !ok {
		return false, fmt.Errorf("missing source %s", src)
	}
	d, ok := f.entries[cleanCopyTestPath(dest)]
	if !ok {
		return false, fmt.Errorf("missing dest %s", dest)
	}
	if s.kind != copyEntryFile || d.kind != copyEntryFile {
		return false, nil
	}
	return s.content == d.content, nil
}

func (f *fakeCopyHandler) copyFile(_ context.Context, _ connector.Connection, src, dest string, _, _ bool) (bool, error) {
	s, ok := f.entries[cleanCopyTestPath(src)]
	if !ok {
		return false, fmt.Errorf("missing source %s", src)
	}
	cp := *s
	f.entries[cleanCopyTestPath(dest)] = &cp
	f.copied = append(f.copied, cleanCopyTestPath(dest))
	return true, nil
}

func (f *fakeCopyHandler) copySymlink(_ context.Context, _ connector.Connection, target, dest string) error {
	f.entries[cleanCopyTestPath(dest)] = &fakeCopyEntry{kind: copyEntryLink, target: target}
	f.copied = append(f.copied, cleanCopyTestPath(dest))
	return nil
}

func (f *fakeCopyHandler) makeDir(_ context.Context, _ connector.Connection, p string) error {
	f.entries[cleanCopyTestPath(p)] = &fakeCopyEntry{kind: copyEntryDir}
	return nil
}

func (f *fakeCopyHandler) setPermissions(_ context.Context, _ connector.Connection, dest, mode string, recursive bool) (bool, error) {
	f.entries[cleanCopyTestPath(dest)].mode = mode
	if recursive {
		prefix := cleanCopyTestPath(dest) + "/"
		for p, e := range f.entries {
			if strings.HasPrefix(p, prefix) {
				e.mode = mode
			}
		}
	}
	return true, nil
}

func (f *fakeCopyHandler) setOwnership(_ context.Context, _ connector.Connection, dest, owner, group string, recursive bool) (bool, error) {
	e := f.entries[cleanCopyTestPath(dest)]
	e.owner, e.group = owner, group
	if recursive {
		prefix := cleanCopyTestPath(dest) + "/"
		for p, child := range f.entries {
			if strings.HasPrefix(p, prefix) {
				child.owner, child.group = owner, group
			}
		}
	}
	return true, nil
}

func (f *fakeCopyHandler) getCurrentMode(_ context.Context, _ connector.Connection, p string) (string, error) {
	e, ok := f.entries[cleanCopyTestPath(p)]
	if !ok {
		return "", nil
	}
	return e.mode, nil
}

func (f *fakeCopyHandler) getCurrentOwner(_ context.Context, _ connector.Connection, p string) (string, string, error) {
	e, ok := f.entries[cleanCopyTestPath(p)]
	if !ok {
		return "", "", nil
	}
	return e.owner, e.group, nil
}

func newTestCopyConfig(t *testing.T, values map[string]any) *CopyConfig {
	t.Helper()
	cfg, err := (&CopyModule{}).parseConfig(values)
	require.NoError(t, err)
	return cfg
}

func TestCopyModule_RecursiveMergeIsIdempotent(t *testing.T) {
	h := newFakeCopyHandler(map[string]*fakeCopyEntry{
		"/src":                  {kind: copyEntryDir},
		"/src/hello.txt":        {kind: copyEntryFile, content: "hello"},
		"/src/.hidden":          {kind: copyEntryFile, content: "hidden"},
		"/src/nested":           {kind: copyEntryDir},
		"/src/nested/child.txt": {kind: copyEntryFile, content: "child"},
		"/src/empty":            {kind: copyEntryDir},
	})
	mod := &CopyModule{}
	ctx := context.Background()
	hostCtx := &module.TargetHostCtx{OSFamily: "linux"}
	cfg := newTestCopyConfig(t, map[string]any{
		"src": "/src", "dest": "/dest", "recursive": true,
	})

	plan, err := mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	assert.True(t, containsChange(plan.Changes, "Create directory /dest"))
	assert.True(t, containsChange(plan.Changes, "Copy /src/.hidden to /dest/.hidden"))
	assert.True(t, containsChange(plan.Changes, "Create directory /dest/empty"))

	apply, err := mod.applySources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, apply.Changed)
	assert.Equal(t, "hello", h.entries["/dest/hello.txt"].content)
	assert.Equal(t, "hidden", h.entries["/dest/.hidden"].content)
	assert.Equal(t, "child", h.entries["/dest/nested/child.txt"].content)
	assert.Equal(t, copyEntryDir, h.entries["/dest/empty"].kind)

	h.copied = nil
	plan, err = mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.False(t, plan.WillChange)
	assert.Equal(t, []string{"Copy /src to /dest (already exists)"}, plan.Changes)

	apply, err = mod.applySources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.False(t, apply.Changed)
	assert.Empty(t, h.copied)
}

func TestCopyModule_RecursiveMergeForcePreservesThenUpdates(t *testing.T) {
	h := newFakeCopyHandler(map[string]*fakeCopyEntry{
		"/src":              {kind: copyEntryDir},
		"/src/same.txt":     {kind: copyEntryFile, content: "same"},
		"/src/changed.txt":  {kind: copyEntryFile, content: "new"},
		"/src/missing.txt":  {kind: copyEntryFile, content: "missing"},
		"/dest":             {kind: copyEntryDir},
		"/dest/same.txt":    {kind: copyEntryFile, content: "same"},
		"/dest/changed.txt": {kind: copyEntryFile, content: "old"},
		"/dest/extra.txt":   {kind: copyEntryFile, content: "keep"},
	})
	mod := &CopyModule{}
	ctx := context.Background()
	hostCtx := &module.TargetHostCtx{OSFamily: "linux"}

	cfg := newTestCopyConfig(t, map[string]any{
		"src": "/src", "dest": "/dest", "recursive": true, "force": false,
	})
	plan, err := mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	assert.True(t, containsChange(plan.Changes, "Copy /src/missing.txt to /dest/missing.txt"))
	assert.False(t, containsChange(plan.Changes, "Copy /src/changed.txt to /dest/changed.txt"))
	assert.False(t, containsChange(plan.Changes, "Copy /src/same.txt to /dest/same.txt"))

	_, err = mod.applySources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.Equal(t, "old", h.entries["/dest/changed.txt"].content)
	assert.Equal(t, "keep", h.entries["/dest/extra.txt"].content)
	assert.Equal(t, "missing", h.entries["/dest/missing.txt"].content)

	cfgForce := newTestCopyConfig(t, map[string]any{
		"src": "/src", "dest": "/dest", "recursive": true, "force": true,
	})
	h.copied = nil
	plan, err = mod.planSources(ctx, hostCtx, h, cfgForce, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	assert.True(t, containsChange(plan.Changes, "Copy /src/changed.txt to /dest/changed.txt"))
	assert.False(t, containsChange(plan.Changes, "Copy /src/same.txt to /dest/same.txt"))
	assert.False(t, containsChange(plan.Changes, "Copy /src/missing.txt to /dest/missing.txt"))

	apply, err := mod.applySources(ctx, hostCtx, h, cfgForce, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, apply.Changed)
	assert.Equal(t, "new", h.entries["/dest/changed.txt"].content)
	assert.Equal(t, "same", h.entries["/dest/same.txt"].content)
	assert.Equal(t, "keep", h.entries["/dest/extra.txt"].content)
	assert.Equal(t, []string{"/dest/changed.txt"}, h.copied)

	h.copied = nil
	plan, err = mod.planSources(ctx, hostCtx, h, cfgForce, []string{"/src"})
	require.NoError(t, err)
	assert.False(t, plan.WillChange)
}

func TestCopyModule_TopLevelSymlink(t *testing.T) {
	h := newFakeCopyHandler(map[string]*fakeCopyEntry{
		"/src/link": {kind: copyEntryLink, target: "/target/file"},
	})
	mod := &CopyModule{}
	ctx := context.Background()
	hostCtx := &module.TargetHostCtx{OSFamily: "linux"}
	cfg := newTestCopyConfig(t, map[string]any{
		"src": "/src/link", "dest": "/dest/link",
	})

	plan, err := mod.planSources(ctx, hostCtx, h, cfg, []string{"/src/link"})
	require.NoError(t, err)
	assert.True(t, plan.WillChange)

	apply, err := mod.applySources(ctx, hostCtx, h, cfg, []string{"/src/link"})
	require.NoError(t, err)
	assert.True(t, apply.Changed)
	assert.Equal(t, copyEntryLink, h.entries["/dest/link"].kind)
	assert.Equal(t, "/target/file", h.entries["/dest/link"].target)

	h.copied = nil
	plan, err = mod.planSources(ctx, hostCtx, h, cfg, []string{"/src/link"})
	require.NoError(t, err)
	assert.False(t, plan.WillChange)

	cfg.Force = true
	h.entries["/src/link"].target = "/new/target"
	plan, err = mod.planSources(ctx, hostCtx, h, cfg, []string{"/src/link"})
	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	_, err = mod.applySources(ctx, hostCtx, h, cfg, []string{"/src/link"})
	require.NoError(t, err)
	assert.Equal(t, "/new/target", h.entries["/dest/link"].target)
}

func TestCopyModule_RecursiveSymlinks(t *testing.T) {
	h := newFakeCopyHandler(map[string]*fakeCopyEntry{
		"/src":       {kind: copyEntryDir},
		"/src/link":  {kind: copyEntryLink, target: "/target/file"},
		"/dest":      {kind: copyEntryDir},
		"/dest/link": {kind: copyEntryLink, target: "/old/target"},
	})
	mod := &CopyModule{}
	ctx := context.Background()
	hostCtx := &module.TargetHostCtx{OSFamily: "linux"}

	cfg := newTestCopyConfig(t, map[string]any{
		"src": "/src", "dest": "/dest", "recursive": true, "force": false,
	})
	plan, err := mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.False(t, plan.WillChange)

	cfg.Force = true
	plan, err = mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	_, err = mod.applySources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.Equal(t, copyEntryLink, h.entries["/dest/link"].kind)
	assert.Equal(t, "/target/file", h.entries["/dest/link"].target)

	h.copied = nil
	plan, err = mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.False(t, plan.WillChange)
}

func TestCopyModule_RecursiveMetadataIdempotent(t *testing.T) {
	h := newFakeCopyHandler(map[string]*fakeCopyEntry{
		"/src":       {kind: copyEntryDir},
		"/src/a.txt": {kind: copyEntryFile, content: "a"},
	})
	mod := &CopyModule{}
	ctx := context.Background()
	hostCtx := &module.TargetHostCtx{OSFamily: "linux"}
	cfg := newTestCopyConfig(t, map[string]any{
		"src": "/src", "dest": "/dest", "recursive": true, "mode": "0755", "owner": "app", "group": "app",
	})

	plan, err := mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	assert.True(t, containsChange(plan.Changes, "Set permissions to 0755 on /dest"))
	assert.True(t, containsChange(plan.Changes, "Set owner to app:app on /dest"))

	apply, err := mod.applySources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.True(t, apply.Changed)
	assert.Equal(t, "0755", h.entries["/dest"].mode)
	assert.Equal(t, "app", h.entries["/dest/a.txt"].owner)

	h.copied = nil
	plan, err = mod.planSources(ctx, hostCtx, h, cfg, []string{"/src"})
	require.NoError(t, err)
	assert.False(t, plan.WillChange)
}

func containsChange(changes []string, want string) bool {
	for _, change := range changes {
		if change == want {
			return true
		}
	}
	return false
}

func TestCopyModule_PosixGlobScriptIncludeHidden(t *testing.T) {
	withoutHidden := posixGlobScript("/tmp/app/*", false)
	assert.Contains(t, withoutHidden, `if [ "0" = "1" ]; then shopt -s dotglob; fi`)
	assert.Contains(t, withoutHidden, "for f in $PAT; do")
	assert.Contains(t, withoutHidden, `if [ "$b" = "." ] || [ "$b" = ".." ]; then continue; fi`)

	withHidden := posixGlobScript("/tmp/app/*", true)
	assert.Contains(t, withHidden, `if [ "1" = "1" ]; then shopt -s dotglob; fi`)
}

func TestGlobPatternHasLeadingDotSegment(t *testing.T) {
	assert.True(t, globPatternHasLeadingDotSegment(`/tmp/app/.env*`))
	assert.True(t, globPatternHasLeadingDotSegment(`C:\tmp\app\.[a-z]*`))
	assert.False(t, globPatternHasLeadingDotSegment(`/tmp/app/*`))
	assert.False(t, globPatternHasLeadingDotSegment(`/tmp/app/*.conf`))
}

func TestPosixCopyHandler_StatEntryAndSameContent(t *testing.T) {
	h := &posixCopyHandler{}
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "elif [ -d", result: &connector.CommandResult{ExitCode: 0, Stdout: "link\n/target/file\n"}},
		{contains: "cmp -s", result: &connector.CommandResult{ExitCode: 0}},
	}}
	info, err := h.statEntry(context.Background(), conn, "/tmp/link")
	require.NoError(t, err)
	assert.Equal(t, copyEntryLink, info.Kind)
	assert.Equal(t, "/target/file", info.Target)

	same, err := h.sameContent(context.Background(), conn, "/a", "/b")
	require.NoError(t, err)
	assert.True(t, same)
}

func TestPosixCopyHandler_SameContentDifferent(t *testing.T) {
	h := &posixCopyHandler{}
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "cmp -s", result: &connector.CommandResult{ExitCode: 1}},
	}}
	same, err := h.sameContent(context.Background(), conn, "/a", "/b")
	require.NoError(t, err)
	assert.False(t, same)
}

func TestPosixCopyHandler_ListDirIncludesHidden(t *testing.T) {
	h := &posixCopyHandler{}
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "find '/tmp/app'", result: &connector.CommandResult{ExitCode: 0, Stdout: "/tmp/app/.hidden\n/tmp/app/visible\n"}},
	}}
	names, err := h.listDir(context.Background(), conn, "/tmp/app")
	require.NoError(t, err)
	assert.Equal(t, []string{".hidden", "visible"}, names)
}

func TestWindowsCopyHandler_StatEntry(t *testing.T) {
	h := &windowsCopyHandler{}
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "LinkType", result: &connector.CommandResult{ExitCode: 0, Stdout: "link\r\nC:\\target\\file\r\n"}},
	}}
	info, err := h.statEntry(context.Background(), conn, `C:\tmp\link`)
	require.NoError(t, err)
	assert.Equal(t, copyEntryLink, info.Kind)
	assert.Equal(t, `C:\target\file`, info.Target)
}
