package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewSource_Validation(t *testing.T) {
	tests := []struct {
		name string
		cfg  SourceConfig
		want string
	}{
		{
			name: "empty source",
			cfg:  SourceConfig{},
			want: "source is required",
		},
		{
			name: "plain remote http rejected",
			cfg:  SourceConfig{URL: "http://example.com/playbook.yaml"},
			want: "refusing insecure remote HTTP source",
		},
		{
			name: "credentials in source URL rejected",
			cfg:  SourceConfig{URL: "https://user:secret@example.com/playbook.yaml"},
			want: "must not contain credentials",
		},
		{
			name: "query string in source URL rejected",
			cfg:  SourceConfig{URL: "https://example.com/playbook.yaml?token=secret"},
			want: "must not contain a query string",
		},
		{
			name: "unsupported scheme",
			cfg:  SourceConfig{URL: "ftp://example.com/playbook.yaml"},
			want: "unsupported source scheme",
		},
		{
			name: "ref on non-git source rejected",
			cfg:  SourceConfig{URL: "https://example.com/playbook.yaml", Ref: "refs/heads/main"},
			want: "only valid for git sources",
		},
		{
			name: "git source requires ref",
			cfg:  SourceConfig{URL: "git+https://example.com/org/repo.git", Path: "playbook.yaml"},
			want: "require --ref",
		},
		{
			name: "git source requires path",
			cfg:  SourceConfig{URL: "git+https://example.com/org/repo.git", Ref: "refs/heads/main"},
			want: "require --path",
		},
		{
			name: "git source rejects short ref",
			cfg:  SourceConfig{URL: "git+https://example.com/org/repo.git", Ref: "main", Path: "playbook.yaml"},
			want: "invalid --ref",
		},
		{
			name: "git source rejects escaping path",
			cfg:  SourceConfig{URL: "git+https://example.com/org/repo.git", Ref: "refs/heads/main", Path: "../playbook.yaml"},
			want: "invalid --path",
		},
		{
			name: "git https rejects credentials",
			cfg:  SourceConfig{URL: "git+https://user:token@example.com/org/repo.git", Ref: "refs/heads/main", Path: "playbook.yaml"},
			want: "must not contain credentials",
		},
		{
			name: "git ssh requires known hosts",
			cfg:  SourceConfig{URL: "git+ssh://git@example.com/org/repo.git", Ref: "refs/heads/main", Path: "playbook.yaml"},
			want: "require --known-hosts-file",
		},
		{
			name: "git ssh rejects password",
			cfg:  SourceConfig{URL: "git+ssh://git:secret@example.com/org/repo.git", Ref: "refs/heads/main", Path: "playbook.yaml", KnownHostsFile: "known_hosts"},
			want: "must not contain a password",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewSource(tt.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestNewSource_GitHTTPSAccepted(t *testing.T) {
	src, err := NewSource(SourceConfig{
		URL:  "git+https://example.com/org/repo.git",
		Ref:  "refs/heads/dev",
		Path: "hosts/web-01/playbook.yaml",
	})
	require.NoError(t, err)
	assert.Equal(t, "git+https://example.com/org/repo.git@refs/heads/dev:hosts/web-01/playbook.yaml", src.Describe())
	assert.NotEmpty(t, src.ID())
}

func TestResolveCredential_Precedence(t *testing.T) {
	dir := t.TempDir()
	credDir := filepath.Join(dir, "creds")
	require.NoError(t, os.MkdirAll(credDir, 0o700))
	explicit := filepath.Join(dir, "explicit-token")
	require.NoError(t, os.WriteFile(explicit, []byte("explicit-token\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(credDir, "git-token"), []byte("dir-token\n"), 0o600))

	t.Setenv("CREDENTIALS_DIRECTORY", credDir)
	t.Setenv("ANTHESIS_AGENT_GIT_TOKEN", "env-token")

	got, err := resolveCredential(explicit, "git-token", "ANTHESIS_AGENT_GIT_TOKEN", "git token")
	require.NoError(t, err)
	assert.Equal(t, "explicit-token", got)

	got, err = resolveCredential("", "git-token", "ANTHESIS_AGENT_GIT_TOKEN", "git token")
	require.NoError(t, err)
	assert.Equal(t, "dir-token", got)

	require.NoError(t, os.Remove(filepath.Join(credDir, "git-token")))
	got, err = resolveCredential("", "git-token", "ANTHESIS_AGENT_GIT_TOKEN", "git token")
	require.NoError(t, err)
	assert.Equal(t, "env-token", got)

	t.Setenv("ANTHESIS_AGENT_GIT_TOKEN", "")
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	got, err = resolveCredential("", "git-token", "ANTHESIS_AGENT_GIT_TOKEN", "git token")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestHTTPSource_ProbeAndLoadUseCachedBody(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte("apiVersion: anthesis/v1\nkind: Playbook\n"))
	}))
	defer server.Close()

	src, err := NewSource(SourceConfig{URL: server.URL + "/playbook.yaml"})
	require.NoError(t, err)

	rev, err := src.Probe(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, rev)
	assert.Equal(t, 1, requests)

	bundle, err := src.Load(context.Background(), rev)
	require.NoError(t, err)
	assert.Equal(t, rev, bundle.Revision)
	assert.Equal(t, 1, requests, "Load should reuse the body fetched by Probe")

	// A different revision forces a new fetch.
	_, err = src.Load(context.Background(), "other")
	require.NoError(t, err)
	assert.Equal(t, 2, requests)
}

func TestFileSource_ProbeMissingFileErrors(t *testing.T) {
	src, err := NewSource(SourceConfig{URL: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	_, err = src.Probe(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read source")
}
