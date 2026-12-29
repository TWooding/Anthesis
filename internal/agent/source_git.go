package agent

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gitclient "github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
	"golang.org/x/crypto/ssh/knownhosts"
)

func init() {
	gitclient.InstallProtocol("https", githttp.NewClientWithOptions(&http.Client{
		Transport:     http.DefaultTransport,
		CheckRedirect: checkGitHTTPSRedirect,
	}, &githttp.ClientOptions{
		CacheMaxEntries: 8,
	}))
}

func checkGitHTTPSRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !strings.EqualFold(req.URL.Scheme, "https") {
		return fmt.Errorf("refusing redirect from https to %q", req.URL.Scheme)
	}
	if len(via) > 0 && !sameHTTPSOrigin(via[0].URL, req.URL) {
		req.Header.Del("Authorization")
	}
	return nil
}

func sameHTTPSOrigin(a, b *url.URL) bool {
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	portA := a.Port()
	if portA == "" {
		portA = "443"
	}
	portB := b.Port()
	if portB == "" {
		portB = "443"
	}
	return portA == portB
}

// gitSource loads a playbook from an explicitly pinned git ref into memory. No
// working tree is created and only the configured ref and playbook path are read.
type gitSource struct {
	url      string
	ref      string
	path     string
	display  string
	id       string
	username string

	tokenFile         string
	sshKeyFile        string
	sshPassphraseFile string
	knownHostsFile    string
	caBundle          []byte
}

func newGitSource(cfg SourceConfig, u *url.URL) (Source, error) {
	if cfg.Ref == "" {
		return nil, errors.New("git sources require --ref (for example refs/heads/main)")
	}
	if cfg.Path == "" {
		return nil, errors.New("git sources require --path (the playbook path inside the repository)")
	}
	if !validGitRef(cfg.Ref) {
		return nil, fmt.Errorf("invalid --ref %q: use a full ref such as refs/heads/main or refs/tags/v1.0.0", cfg.Ref)
	}
	if !validPlaybookPath(cfg.Path) {
		return nil, fmt.Errorf("invalid --path %q: must be a relative slash-separated path inside the repository", cfg.Path)
	}

	switch u.Scheme {
	case "https":
		if u.User != nil {
			return nil, errors.New("git source URL must not contain credentials; use --git-token-file, $CREDENTIALS_DIRECTORY/git-token, or ANTHESIS_AGENT_GIT_TOKEN")
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("git source URL must not contain a query string or fragment")
		}
	case "ssh":
		if u.User != nil {
			if _, hasPassword := u.User.Password(); hasPassword {
				return nil, errors.New("git source URL must not contain a password")
			}
		}
		if u.Hostname() == "" || strings.Trim(u.Path, "/") == "" {
			return nil, errors.New("git+ssh source URL must include a host and repository path")
		}
		if cfg.KnownHostsFile == "" {
			return nil, errors.New("git+ssh sources require --known-hosts-file with pinned host keys")
		}
		if _, err := os.Stat(cfg.KnownHostsFile); err != nil {
			return nil, fmt.Errorf("known_hosts file: %w", err)
		}
		if cfg.SSHKeyFile != "" {
			if _, err := os.Stat(cfg.SSHKeyFile); err != nil {
				return nil, fmt.Errorf("ssh key file: %w", err)
			}
		}
	default:
		return nil, fmt.Errorf("unsupported git source scheme %q", u.Scheme)
	}

	if u.Hostname() == "" || strings.Trim(u.Path, "/") == "" {
		return nil, errors.New("git source URL must include a host and repository path")
	}

	var caBundle []byte
	if cfg.CAFile != "" {
		data, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("CA file %s contains no valid PEM certificates", cfg.CAFile)
		}
		caBundle = data
	}

	username := cfg.GitUsername
	if username == "" {
		username = "x-access-token"
	}

	display := fmt.Sprintf("git+%s://", u.Scheme)
	if u.User != nil && u.User.Username() != "" {
		display += u.User.Username() + "@"
	}
	display += u.Host + u.Path + "@" + cfg.Ref + ":" + cfg.Path

	return &gitSource{
		url:               u.String(),
		ref:               cfg.Ref,
		path:              cfg.Path,
		display:           display,
		id:                sourceID("git", u.Scheme, u.Host, u.Path, cfg.Ref, cfg.Path),
		username:          username,
		tokenFile:         cfg.TokenFile,
		sshKeyFile:        cfg.SSHKeyFile,
		sshPassphraseFile: cfg.SSHKeyPassphraseFile,
		knownHostsFile:    cfg.KnownHostsFile,
		caBundle:          caBundle,
	}, nil
}

func (s *gitSource) ID() string       { return s.id }
func (s *gitSource) Describe() string { return s.display }

// auth builds the transport auth method for one operation so rotated
// credentials on disk are picked up without restarting the agent.
func (s *gitSource) auth() (transport.AuthMethod, error) {
	u, err := url.Parse(s.url)
	if err != nil {
		return nil, fmt.Errorf("parse git source URL: %w", err)
	}

	if u.Scheme == "ssh" {
		keyFile := s.sshKeyFile
		if keyFile == "" {
			dir := os.Getenv("CREDENTIALS_DIRECTORY")
			if dir == "" {
				return nil, errors.New("git+ssh source requires --ssh-key-file or $CREDENTIALS_DIRECTORY/git-ssh-key")
			}
			keyFile = filepath.Join(dir, "git-ssh-key")
		}
		keyData, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("read ssh key file: %w", err)
		}
		passphrase, err := resolveCredential(s.sshPassphraseFile, "git-ssh-key-passphrase", "ANTHESIS_AGENT_SSH_KEY_PASSPHRASE", "ssh key passphrase")
		if err != nil {
			return nil, err
		}
		user := u.User.Username()
		if user == "" {
			user = "git"
		}
		publicKeys, err := gitssh.NewPublicKeys(user, keyData, passphrase)
		if err != nil {
			return nil, fmt.Errorf("load ssh deploy key: %w", err)
		}
		hostKeyCallback, err := knownhosts.New(s.knownHostsFile)
		if err != nil {
			return nil, fmt.Errorf("load known_hosts: %w", err)
		}
		publicKeys.HostKeyCallback = hostKeyCallback
		return publicKeys, nil
	}

	token, err := resolveCredential(s.tokenFile, "git-token", "ANTHESIS_AGENT_GIT_TOKEN", "git token")
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, nil
	}
	return &githttp.BasicAuth{Username: s.username, Password: token}, nil
}

func (s *gitSource) Probe(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitFetchTimeout)
	defer cancel()

	repo, err := git.Init(memory.NewStorage(), nil)
	if err != nil {
		return "", fmt.Errorf("init git probe: %w", err)
	}
	remote, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{s.url}})
	if err != nil {
		return "", fmt.Errorf("configure git remote: %w", err)
	}
	auth, err := s.auth()
	if err != nil {
		return "", err
	}

	refs, err := remote.ListContext(ctx, &git.ListOptions{
		Auth:          auth,
		CABundle:      s.caBundle,
		PeelingOption: git.AppendPeeled,
	})
	if err != nil {
		return "", fmt.Errorf("list git refs: %w", err)
	}

	var directHash, peeledHash plumbing.Hash
	for _, ref := range refs {
		switch ref.Name().String() {
		case s.ref + "^{}":
			peeledHash = ref.Hash()
		case s.ref:
			directHash = ref.Hash()
		}
	}
	if !peeledHash.IsZero() {
		return peeledHash.String(), nil
	}
	if !directHash.IsZero() {
		return directHash.String(), nil
	}
	return "", fmt.Errorf("ref %q not found in git source", s.ref)
}

func (s *gitSource) Load(ctx context.Context, _ string) (*Bundle, error) {
	ctx, cancel := context.WithTimeout(ctx, gitFetchTimeout)
	defer cancel()

	hash, tree, err := s.fetch(ctx)
	if err != nil {
		return nil, err
	}
	revision := hash.String()
	treeFS := &gitTreeFS{tree: tree}
	data, err := fs.ReadFile(treeFS, s.path)
	if err != nil {
		return nil, fmt.Errorf("read playbook %q at %s: %w", s.path, shortRevision(revision), err)
	}

	return &Bundle{
		Revision: revision,
		Digest:   revision,
		Data:     data,
		ParsePlaybook: func(registry *module.Registry) (*playbook.Playbook, error) {
			res := playbook.ParseBytes(data, playbook.ParseOptions{
				SourceName: s.path,
				ImportFS:   treeFS,
				Registry:   registry,
			})
			if err := res.FirstError(); err != nil {
				return nil, err
			}
			res.Playbook.DisallowLocalFiles = true
			return res.Playbook, nil
		},
	}, nil
}

func (s *gitSource) fetch(ctx context.Context) (plumbing.Hash, *object.Tree, error) {
	repo, err := git.Init(memory.NewStorage(), nil)
	if err != nil {
		return plumbing.ZeroHash, nil, fmt.Errorf("init git repository: %w", err)
	}
	if _, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{s.url}}); err != nil {
		return plumbing.ZeroHash, nil, fmt.Errorf("configure git remote: %w", err)
	}
	auth, err := s.auth()
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}

	refSpec := config.RefSpec(fmt.Sprintf("+%s:%s", s.ref, s.ref))
	if err := repo.FetchContext(ctx, &git.FetchOptions{
		RemoteName: "origin",
		Auth:       auth,
		RefSpecs:   []config.RefSpec{refSpec},
		Depth:      1,
		Force:      true,
		Tags:       git.NoTags,
		CABundle:   s.caBundle,
	}); err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return plumbing.ZeroHash, nil, fmt.Errorf("fetch git ref %q: %w", s.ref, err)
	}

	hash, err := resolveCommitHash(repo, s.ref)
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	commit, err := repo.CommitObject(hash)
	if err != nil {
		return plumbing.ZeroHash, nil, fmt.Errorf("load commit %s: %w", shortRevision(hash.String()), err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return plumbing.ZeroHash, nil, fmt.Errorf("load tree for %s: %w", shortRevision(hash.String()), err)
	}
	return hash, tree, nil
}

// resolveCommitHash resolves ref to a commit, peeling annotated tags.
func resolveCommitHash(repo *git.Repository, ref string) (plumbing.Hash, error) {
	hash, err := repo.ResolveRevision(plumbing.Revision(ref))
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("resolve git ref %q: %w", ref, err)
	}
	for range 5 {
		tag, err := repo.TagObject(*hash)
		if err != nil {
			return *hash, nil
		}
		hash = &tag.Target
	}
	return plumbing.ZeroHash, fmt.Errorf("resolve git ref %q: tag chain too deep", ref)
}

func validGitRef(ref string) bool {
	if !strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/tags/") {
		return false
	}
	if strings.ContainsAny(ref, " ~^:?*[\\\x00\t\r\n") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") {
		return false
	}
	if strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, ".lock") {
		return false
	}
	return !strings.Contains(ref, "//")
}

func shortRevision(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

// gitTreeFS exposes regular files from a git commit tree as a read-only fs.FS.
// Symlinks, submodules, and oversized files are rejected.
type gitTreeFS struct {
	tree *object.Tree
}

func (f *gitTreeFS) Open(name string) (fs.File, error) {
	if name == "." || !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	file, err := f.tree.File(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if file.Mode != filemode.Regular && file.Mode != filemode.Executable {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fmt.Errorf("unsupported file mode %s", file.Mode)}
	}
	if file.Size > maxPlaybookFileBytes {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fmt.Errorf("file exceeds %d byte limit", maxPlaybookFileBytes)}
	}
	data, err := file.Contents()
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return &memFile{name: path.Base(name), data: []byte(data)}, nil
}

type memFile struct {
	name string
	data []byte
	off  int
}

func (f *memFile) Read(p []byte) (int, error) {
	if f.off >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.off:])
	f.off += n
	return n, nil
}

func (f *memFile) Close() error { return nil }

func (f *memFile) Stat() (fs.FileInfo, error) {
	return memFileInfo{name: f.name, size: int64(len(f.data))}, nil
}

type memFileInfo struct {
	name string
	size int64
}

func (i memFileInfo) Name() string       { return i.name }
func (i memFileInfo) Size() int64        { return i.size }
func (i memFileInfo) Mode() fs.FileMode  { return 0o444 }
func (i memFileInfo) ModTime() time.Time { return time.Time{} }
func (i memFileInfo) IsDir() bool        { return false }
func (i memFileInfo) Sys() any           { return nil }
