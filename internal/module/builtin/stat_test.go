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

func TestStatModuleValidate(t *testing.T) {
	mod := NewStatModule(nil, logger.New())

	tests := []struct {
		name    string
		config  map[string]any
		wantErr string
	}{
		{
			name:   "valid path only",
			config: map[string]any{"path": "/etc/hosts"},
		},
		{
			name:   "valid path with follow",
			config: map[string]any{"path": "/etc/hosts", "follow": true},
		},
		{
			name:    "missing path",
			config:  map[string]any{},
			wantErr: "path is required",
		},
		{
			name:    "invalid follow type",
			config:  map[string]any{"path": "/etc/hosts", "follow": "yes"},
			wantErr: "follow must be a boolean",
		},
		{
			name:    "unknown field",
			config:  map[string]any{"path": "/etc/hosts", "checksum": true},
			wantErr: "checksum",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := mod.Validate(tt.config)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestParseStatOutput(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		output string
		want   statResult
	}{
		{
			name: "regular file",
			path: "/etc/hosts",
			output: "exists=true\nis_file=true\nis_dir=false\nis_link=false\ntarget=\n" +
				"mode=644\nowner=root\ngroup=root\nsize=123\nentry_count=0\n",
			want: statResult{
				Path: "/etc/hosts", Exists: true, IsFile: true, Mode: "0644",
				Owner: "root", Group: "root", Size: 123,
			},
		},
		{
			name: "directory with contents",
			path: "/var/lib/app",
			output: "exists=true\nis_file=false\nis_dir=true\nis_link=false\ntarget=\n" +
				"mode=0755\nowner=app\ngroup=app\nsize=4096\nentry_count=2\n",
			want: statResult{
				Path: "/var/lib/app", Exists: true, IsDir: true, Mode: "0755",
				Owner: "app", Group: "app", Size: 4096, EntryCount: 2, HasContents: true,
			},
		},
		{
			name: "symlink without follow",
			path: "/var/www/dokuwiki/data",
			output: "exists=1\nis_file=0\nis_dir=0\nis_link=1\ntarget=/mnt/data/dokuwiki_data\n" +
				"mode=777\nowner=root\ngroup=root\nsize=17\nentry_count=0\n",
			want: statResult{
				Path: "/var/www/dokuwiki/data", Exists: true, IsLink: true,
				Target: "/mnt/data/dokuwiki_data", Mode: "0777",
				Owner: "root", Group: "root", Size: 17,
			},
		},
		{
			name: "missing path",
			path: "/does/not/exist",
			output: "exists=false\nis_file=false\nis_dir=false\nis_link=false\ntarget=\n" +
				"mode=\nowner=\ngroup=\nsize=0\nentry_count=0\n",
			want: statResult{Path: "/does/not/exist"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseStatOutput(tt.path, tt.output)
			assert.Equal(t, tt.want, *got)
		})
	}
}

func TestPosixStatScript(t *testing.T) {
	withoutFollow := posixStatScript("/tmp/a'b", false)
	assert.Contains(t, withoutFollow, `path='/tmp/a'\''b'`)
	assert.Contains(t, withoutFollow, "follow=0")
	assert.Contains(t, withoutFollow, "stat -c '%a|%U|%G|%s'")
	assert.Contains(t, withoutFollow, `find "$path/." -mindepth 1 -maxdepth 1`)

	withFollow := posixStatScript("/tmp/link", true)
	assert.Contains(t, withFollow, "follow=1")
	assert.Contains(t, withFollow, "stat -L -c '%a|%U|%G|%s'")
}

func TestStatModuleApplyReturnsDetails(t *testing.T) {
	output := "exists=true\nis_file=false\nis_dir=true\nis_link=false\ntarget=\n" +
		"mode=755\nowner=www-data\ngroup=www-data\nsize=4096\nentry_count=3\n"
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "/var/www/dokuwiki", result: &connector.CommandResult{ExitCode: 0, Stdout: output}},
	}}
	mod := NewStatModule(&fakeManager{conn: conn}, logger.New())

	result, err := mod.Apply(context.Background(), map[string]any{
		"_host": "web1",
		"path":  "/var/www/dokuwiki",
	})

	require.NoError(t, err)
	assert.False(t, result.Changed)
	assert.Empty(t, result.Changes)
	assert.Contains(t, result.Message, "directory with 3 entries")
	assert.Equal(t, true, result.Details["exists"])
	assert.Equal(t, true, result.Details["is_dir"])
	assert.Equal(t, false, result.Details["is_file"])
	assert.Equal(t, false, result.Details["is_link"])
	assert.Equal(t, "0755", result.Details["mode"])
	assert.Equal(t, 3, result.Details["entry_count"])
	assert.Equal(t, true, result.Details["has_contents"])
}

func TestStatModulePlanIsReadOnly(t *testing.T) {
	output := "exists=true\nis_file=true\nis_dir=false\nis_link=false\ntarget=\n" +
		"mode=644\nowner=root\ngroup=root\nsize=12\nentry_count=0\n"
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "/etc/hosts", result: &connector.CommandResult{ExitCode: 0, Stdout: output}},
	}}
	mod := NewStatModule(&fakeManager{conn: conn}, logger.New())

	plan, err := mod.Plan(context.Background(), map[string]any{
		"_host": "web1",
		"path":  "/etc/hosts",
	})

	require.NoError(t, err)
	assert.False(t, plan.WillChange)
	assert.Equal(t, []string{"Inspect /etc/hosts: file (12 bytes)"}, plan.Changes)
	assert.Equal(t, true, plan.Details["is_file"])
}

func TestStatModuleWindowsHandler(t *testing.T) {
	script := windowsStatScript(`C:\temp\app`, true)
	assert.Contains(t, script, `$p = 'C:\temp\app'`)
	assert.Contains(t, script, "$follow = $true")
	assert.Contains(t, script, "Get-Item")
	assert.Contains(t, script, "Get-Acl")

	output := "exists=True\r\nis_file=False\r\nis_dir=True\r\nis_link=False\r\n" +
		"target=\r\nmode=\r\nowner=BUILTIN\\Administrators\r\ngroup=\r\nsize=0\r\nentry_count=4\r\n"
	conn := &fakeConn{responses: []fakeResponse{
		{contains: `$p = 'C:\temp\app'`, result: &connector.CommandResult{ExitCode: 0, Stdout: output}},
	}}
	mod := NewStatModule(&fakeManager{conn: conn}, logger.New())

	result, err := mod.Apply(context.Background(), map[string]any{
		"_host":           "win1",
		"_host_os_family": "windows",
		"path":            `C:\temp\app`,
	})

	require.NoError(t, err)
	assert.Equal(t, true, result.Details["is_dir"])
	assert.Equal(t, 4, result.Details["entry_count"])
	assert.Equal(t, true, result.Details["has_contents"])
	assert.Equal(t, `BUILTIN\Administrators`, result.Details["owner"])
}

func TestStatModuleInspectError(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "/etc/hosts", err: errors.New("connection lost")},
	}}
	mod := NewStatModule(&fakeManager{conn: conn}, logger.New())

	_, err := mod.Apply(context.Background(), map[string]any{
		"_host": "web1",
		"path":  "/etc/hosts",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to stat /etc/hosts")
}
