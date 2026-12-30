package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func commitWorktreeFiles(t *testing.T, repo *git.Repository, wt *git.Worktree, files map[string]string, message string) plumbing.Hash {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(wt.Filesystem.Root(), filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
		_, err := wt.Add(name)
		require.NoError(t, err)
	}
	hash, err := wt.Commit(message, &git.CommitOptions{
		Author: &object.Signature{Name: "Test", Email: "test@example.com", When: time.Now()},
	})
	require.NoError(t, err)
	return hash
}

func TestGitSource_BranchesImportsAndTags(t *testing.T) {
	repoDir := t.TempDir()
	repo, err := git.PlainInitWithOptions(repoDir, &git.PlainInitOptions{
		InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")},
	})
	require.NoError(t, err)
	wt, err := repo.Worktree()
	require.NoError(t, err)

	shared := "macros:\n  hello:\n    steps:\n      - name: from-shared\n        module: debug\n"
	mainPlaybook := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: main-playbook
  version: "1.0.0"
import_macros:
  - ../macros/shared.yaml
targets: [localhost]
steps:
  - use: hello
`
	mainHash := commitWorktreeFiles(t, repo, wt, map[string]string{
		"hosts/playbook.yaml": mainPlaybook,
		"macros/shared.yaml":  shared,
		"templates/app.conf":  "hello from git\n",
	}, "main playbook")

	// Create a dev branch with a different playbook.
	require.NoError(t, wt.Checkout(&git.CheckoutOptions{
		Branch: plumbing.NewBranchReferenceName("dev"),
		Create: true,
	}))
	devPlaybook := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: dev-playbook
  version: "1.0.0"
targets: [localhost]
steps:
  - name: debug
    module: debug
    config:
      message: dev
`
	devHash := commitWorktreeFiles(t, repo, wt, map[string]string{
		"hosts/playbook.yaml": devPlaybook,
	}, "dev playbook")

	// Annotated tag on the dev commit.
	_, err = repo.CreateTag("v1.0.0", devHash, &git.CreateTagOptions{
		Tagger:  &object.Signature{Name: "Test", Email: "test@example.com", When: time.Now()},
		Message: "release",
	})
	require.NoError(t, err)

	localURL := "file://" + filepath.ToSlash(repoDir)
	if os.PathSeparator == '\\' {
		localURL = "file:///" + filepath.ToSlash(repoDir)
	}

	t.Run("main branch with relative macro import", func(t *testing.T) {
		src := &gitSource{url: localURL, ref: "refs/heads/main", path: "hosts/playbook.yaml", id: "main", display: "main"}
		rev, err := src.Probe(context.Background())
		require.NoError(t, err)
		assert.Equal(t, mainHash.String(), rev)

		bundle, err := src.Load(context.Background(), rev)
		require.NoError(t, err)
		assert.Equal(t, mainHash.String(), bundle.Revision)

		pb, err := bundle.ParsePlaybook(nil)
		require.NoError(t, err)
		assert.Equal(t, "main-playbook", pb.Metadata.Name)
		require.Len(t, pb.Steps, 1)
		assert.Contains(t, pb.Steps[0].Name, "from-shared")
		require.NotNil(t, pb.SourceFS)
		assert.Equal(t, "hosts", pb.SourceDir)
		tplBytes, err := fs.ReadFile(pb.SourceFS, "templates/app.conf")
		require.NoError(t, err)
		assert.Equal(t, "hello from git\n", string(tplBytes))
	})

	t.Run("dev branch resolves separately", func(t *testing.T) {
		src := &gitSource{url: localURL, ref: "refs/heads/dev", path: "hosts/playbook.yaml", id: "dev", display: "dev"}
		rev, err := src.Probe(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devHash.String(), rev)

		bundle, err := src.Load(context.Background(), rev)
		require.NoError(t, err)
		pb, err := bundle.ParsePlaybook(nil)
		require.NoError(t, err)
		assert.Equal(t, "dev-playbook", pb.Metadata.Name)
	})

	t.Run("annotated tag probe peels to commit", func(t *testing.T) {
		src := &gitSource{url: localURL, ref: "refs/tags/v1.0.0", path: "hosts/playbook.yaml", id: "tag", display: "tag"}
		rev, err := src.Probe(context.Background())
		require.NoError(t, err)
		assert.Equal(t, devHash.String(), rev)

		bundle, err := src.Load(context.Background(), rev)
		require.NoError(t, err)
		assert.Equal(t, devHash.String(), bundle.Revision)
	})

	t.Run("missing path errors without exposing credentials", func(t *testing.T) {
		src := &gitSource{url: localURL, ref: "refs/heads/main", path: "hosts/missing.yaml", id: "missing", display: "missing"}
		_, err := src.Load(context.Background(), "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read playbook")
	})

	t.Run("missing ref errors", func(t *testing.T) {
		src := &gitSource{url: localURL, ref: "refs/heads/nope", path: "hosts/playbook.yaml", id: "nope", display: "nope"}
		_, err := src.Probe(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("path traversal rejected by tree fs", func(t *testing.T) {
		src := &gitSource{url: localURL, ref: "refs/heads/main", path: "../escape.yaml", id: "escape", display: "escape"}
		_, err := src.Load(context.Background(), "")
		require.Error(t, err)
	})
}

func TestGitTreeFS_RejectsSymlinksAndDirectories(t *testing.T) {
	// Build a commit tree directly with a regular file and a symlink entry.
	repoDir := t.TempDir()
	repo, err := git.PlainInit(repoDir, false)
	require.NoError(t, err)
	wt, err := repo.Worktree()
	require.NoError(t, err)
	hash := commitWorktreeFiles(t, repo, wt, map[string]string{
		"dir/nested.yaml": "nested",
		"real.yaml":       "hello",
	}, "init")

	commit, err := repo.CommitObject(hash)
	require.NoError(t, err)
	tree, err := commit.Tree()
	require.NoError(t, err)
	// Build a new tree with a symlink entry pointing outside the tree.
	blob := repo.Storer.NewEncodedObject()
	blob.SetType(plumbing.BlobObject)
	writer, err := blob.Writer()
	require.NoError(t, err)
	_, err = writer.Write([]byte("../../etc/passwd"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	blobHash, err := repo.Storer.SetEncodedObject(blob)
	require.NoError(t, err)

	entries := []object.TreeEntry{
		tree.Entries[0], // "dir"
		{Name: "link.yaml", Mode: 0o120000, Hash: blobHash},
		tree.Entries[1], // "real.yaml"
	}
	newTree := &object.Tree{Entries: entries}
	treeObj := repo.Storer.NewEncodedObject()
	require.NoError(t, newTree.Encode(treeObj))
	treeHash, err := repo.Storer.SetEncodedObject(treeObj)
	require.NoError(t, err)
	tree, err = repo.TreeObject(treeHash)
	require.NoError(t, err)

	fsys := &gitTreeFS{tree: tree}
	file, err := fsys.Open("real.yaml")
	require.NoError(t, err)
	_ = file.Close()

	_, err = fsys.Open("link.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported file mode")

	_, err = fsys.Open("dir")
	require.Error(t, err)

	_, err = fsys.Open("../real.yaml")
	require.Error(t, err)
	_, err = fsys.Open(".")
	require.Error(t, err)
}

func TestGitSource_HTTPSTokenRotationCAAndDowngradeRedirectBlocked(t *testing.T) {
	var plainHits atomic.Int32
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer plainSrv.Close()

	const wantSHA = "0123456789abcdef0123456789abcdef01234567"
	var redirectToHTTP atomic.Bool
	var seenUsers, seenTokens []string

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if redirectToHTTP.Load() {
			http.Redirect(w, r, plainSrv.URL+r.URL.RequestURI(), http.StatusFound)
			return
		}
		user, pass, _ := r.BasicAuth()
		seenUsers = append(seenUsers, user)
		seenTokens = append(seenTokens, pass)
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		refLine := fmt.Sprintf("%s refs/heads/dev\x00\n", wantSHA)
		pkt := fmt.Sprintf("%04x%s", len(refLine)+4, refLine)
		_, _ = w.Write([]byte("001e# service=git-upload-pack\n0000" + pkt + "0000"))
	}))
	defer tlsSrv.Close()

	dir := t.TempDir()
	caPath := filepath.Join(dir, "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	require.NoError(t, os.WriteFile(caPath, caPEM, 0o600))

	tokenPath := filepath.Join(dir, "git-token")
	require.NoError(t, os.WriteFile(tokenPath, []byte("token-v1\n"), 0o600))

	gitURL := "git+" + tlsSrv.URL + "/org/infra.git"
	src, err := NewSource(SourceConfig{
		URL:         gitURL,
		Ref:         "refs/heads/dev",
		Path:        "hosts/web-01/playbook.yaml",
		GitUsername: "oauth2",
		TokenFile:   tokenPath,
		CAFile:      caPath,
	})
	require.NoError(t, err)

	rev, err := src.Probe(context.Background())
	require.NoError(t, err)
	assert.Equal(t, wantSHA, rev)

	// Rotating the token file on disk takes effect on the next Probe without restart.
	require.NoError(t, os.WriteFile(tokenPath, []byte("token-v2\n"), 0o600))
	rev, err = src.Probe(context.Background())
	require.NoError(t, err)
	assert.Equal(t, wantSHA, rev)
	assert.Equal(t, []string{"oauth2", "oauth2"}, seenUsers)
	assert.Equal(t, []string{"token-v1", "token-v2"}, seenTokens)

	// An HTTPS -> HTTP redirect must be blocked before any request hits plain HTTP.
	redirectToHTTP.Store(true)
	_, err = src.Probe(context.Background())
	require.Error(t, err)
	// go-git v5.19.5 rejects the scheme downgrade before CheckRedirect hooks run.
	assert.Contains(t, err.Error(), `changes scheme from "https" to "http"`)
	assert.Zero(t, plainHits.Load(), "git token must never be sent to a plain HTTP redirect target")
}

func TestGitSource_SSHKnownHostsMismatchRejected(t *testing.T) {
	_, pinnedPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	pinnedSigner, err := ssh.NewSignerFromKey(pinnedPriv)
	require.NoError(t, err)

	_, actualPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	actualSigner, err := ssh.NewSignerFromKey(actualPriv)
	require.NoError(t, err)

	_, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	clientPEMBlock, err := ssh.MarshalPrivateKey(clientPriv, "")
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	srvCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
	}
	srvCfg.AddHostKey(actualSigner)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		_, _, _, _ = ssh.NewServerConn(conn, srvCfg)
	}()

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(clientPEMBlock), 0o600))

	knownHostsPath := filepath.Join(dir, "known_hosts")
	line := knownhosts.Line([]string{ln.Addr().String()}, pinnedSigner.PublicKey()) + "\n"
	require.NoError(t, os.WriteFile(knownHostsPath, []byte(line), 0o600))

	src, err := NewSource(SourceConfig{
		URL:            "git+ssh://git@" + ln.Addr().String() + "/org/infra.git",
		Ref:            "refs/heads/main",
		Path:           "playbook.yaml",
		SSHKeyFile:     keyPath,
		KnownHostsFile: knownHostsPath,
	})
	require.NoError(t, err)

	_, err = src.Probe(context.Background())
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "knownhosts: key mismatch") || strings.Contains(err.Error(), "host key"), "got: %v", err)
}
