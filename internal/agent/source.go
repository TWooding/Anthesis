package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
)

const (
	// maxSourceBytes caps a single source bundle download.
	maxSourceBytes = 10 << 20
	// maxPlaybookFileBytes caps any single file read from a git tree.
	maxPlaybookFileBytes = 1 << 20
	// sourceHTTPTimeout bounds a single HTTP fetch.
	sourceHTTPTimeout = 30 * time.Second
	// gitFetchTimeout bounds a single git list/fetch operation.
	gitFetchTimeout = 2 * time.Minute
)

// Bundle is a loaded revision of an agent source.
type Bundle struct {
	Revision      string
	Digest        string
	Data          []byte
	ParsePlaybook func(registry *module.Registry) (*playbook.Playbook, error)
}

// Source resolves and loads a revision of an agent configuration bundle.
// Implementations must never expose credentials through ID, Describe, or errors.
type Source interface {
	// ID returns a stable, credential-free identity for the configured source.
	ID() string
	// Describe returns a human-readable description for logs and state.
	Describe() string
	// Probe resolves the current revision without loading the bundle when the
	// source protocol supports a cheap ref lookup.
	Probe(ctx context.Context) (string, error)
	// Load returns the bundle for revision.
	Load(ctx context.Context, revision string) (*Bundle, error)
}

// SourceConfig configures the agent's authoritative source.
type SourceConfig struct {
	URL                  string
	Ref                  string
	Path                 string
	GitUsername          string
	TokenFile            string
	SSHKeyFile           string
	SSHKeyPassphraseFile string
	KnownHostsFile       string
	CAFile               string
}

// NewSource validates cfg and constructs the matching Source.
func NewSource(cfg SourceConfig) (Source, error) {
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" {
		return nil, errors.New("agent source is required")
	}

	// A value without a scheme is a local file path.
	if !strings.Contains(raw, "://") {
		if cfg.Ref != "" || cfg.Path != "" {
			return nil, errors.New("--ref and --path are only valid for git sources")
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, fmt.Errorf("resolve source path: %w", err)
		}
		return newFileSource(raw, abs), nil
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid source URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)

	switch scheme {
	case "file":
		if cfg.Ref != "" || cfg.Path != "" {
			return nil, errors.New("--ref and --path are only valid for git sources")
		}
		if u.Host != "" && u.Host != "localhost" {
			return nil, fmt.Errorf("unsupported file source host %q", u.Host)
		}
		p := u.Path
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:] // Windows drive path (file:///C:/...)
		}
		if p == "" {
			return nil, errors.New("file source URL must include a path")
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("resolve source path: %w", err)
		}
		return newFileSource(p, abs), nil

	case "https", "http":
		if cfg.Ref != "" || cfg.Path != "" {
			return nil, errors.New("--ref and --path are only valid for git sources")
		}
		if u.User != nil {
			return nil, errors.New("source URL must not contain credentials; use a credential file or environment variable")
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("source URL must not contain a query string or fragment")
		}
		if scheme == "http" && !isLoopbackHost(u.Host) {
			// Preserve the existing error text for compatibility with callers/tests.
			return nil, fmt.Errorf("refusing insecure remote HTTP source %q: use https:// (plain http:// is only allowed for loopback hosts)", raw)
		}
		if u.Host == "" {
			return nil, errors.New("source URL must include a host")
		}
		return newHTTPSource(u), nil

	case "git+https", "git+ssh":
		inner := *u
		inner.Scheme = strings.TrimPrefix(scheme, "git+")
		return newGitSource(cfg, &inner)

	default:
		return nil, fmt.Errorf("unsupported source scheme %q", u.Scheme)
	}
}

func sourceID(parts ...string) string {
	h := sha256.New()
	for i, part := range parts {
		if i > 0 {
			_, _ = io.WriteString(h, "\x00")
		}
		_, _ = io.WriteString(h, part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func isLoopbackHost(host string) bool {
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// resolveCredential reads a secret from an explicit file, a systemd credential
// directory entry, or an environment variable, in that order. It returns ""
// when none is configured and never includes secret values in errors.
func resolveCredential(filePath, credentialName, envName, label string) (string, error) {
	if filePath != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("read %s file: %w", label, err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	if dir := os.Getenv("CREDENTIALS_DIRECTORY"); dir != "" {
		data, err := os.ReadFile(filepath.Join(dir, credentialName))
		if err == nil {
			return strings.TrimSpace(string(data)), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read %s credential: %w", label, err)
		}
	}
	if envName != "" {
		return strings.TrimSpace(os.Getenv(envName)), nil
	}
	return "", nil
}

// httpSource fetches a raw playbook/inventory bundle over HTTP(S).
type httpSource struct {
	url       string
	canonical string
	id        string
	client    *http.Client

	cachedRevision string
	cachedData     []byte
}

func newHTTPSource(u *url.URL) *httpSource {
	canonical := *u
	canonical.User = nil
	canonical.RawQuery = ""
	canonical.Fragment = ""
	display := canonical.String()

	client := &http.Client{
		Timeout: sourceHTTPTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme == "http" && !isLoopbackHost(req.URL.Host) {
				return fmt.Errorf("refusing redirect to insecure remote HTTP URL %q", req.URL.Redacted())
			}
			if scheme != "https" && scheme != "http" {
				return fmt.Errorf("refusing redirect to unsupported scheme %q", req.URL.Scheme)
			}
			return nil
		},
	}

	return &httpSource{
		url:       u.String(),
		canonical: display,
		id:        sourceID("http", display),
		client:    client,
	}
}

func (s *httpSource) ID() string       { return s.id }
func (s *httpSource) Describe() string { return s.canonical }

func (s *httpSource) fetch(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create source request: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch source: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bad status fetching source: %s", resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSourceBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read source body: %w", err)
	}
	if len(data) > maxSourceBytes {
		return nil, fmt.Errorf("remote source exceeds maximum size of %d bytes", maxSourceBytes)
	}
	return data, nil
}

func (s *httpSource) Probe(ctx context.Context) (string, error) {
	data, err := s.fetch(ctx)
	if err != nil {
		return "", err
	}
	revision := sha256Hex(data)
	s.cachedRevision = revision
	s.cachedData = data
	return revision, nil
}

func (s *httpSource) Load(ctx context.Context, revision string) (*Bundle, error) {
	var data []byte
	if s.cachedData != nil && s.cachedRevision == revision {
		data = s.cachedData
		s.cachedData = nil
	} else {
		var err error
		data, err = s.fetch(ctx)
		if err != nil {
			return nil, err
		}
	}
	digest := sha256Hex(data)
	return &Bundle{
		Revision: digest,
		Digest:   digest,
		Data:     data,
		ParsePlaybook: func(registry *module.Registry) (*playbook.Playbook, error) {
			res := playbook.ParseBytes(data, playbook.ParseOptions{
				SourceName:       s.canonical,
				AllowFileImports: false,
				Registry:         registry,
			})
			if err := res.FirstError(); err != nil {
				return nil, err
			}
			res.Playbook.DisallowLocalFiles = true
			return res.Playbook, nil
		},
	}, nil
}

// fileSource reads a playbook from the local filesystem. Its revision is a
// digest of the playbook and any macro files it imports.
type fileSource struct {
	display string
	abs     string
	id      string
}

func newFileSource(display, abs string) *fileSource {
	return &fileSource{
		display: display,
		abs:     abs,
		id:      sourceID("file", abs),
	}
}

func (s *fileSource) ID() string       { return s.id }
func (s *fileSource) Describe() string { return s.display }

func (s *fileSource) Probe(_ context.Context) (string, error) {
	_, digest, err := readFileBundle(s.abs)
	return digest, err
}

func (s *fileSource) Load(_ context.Context, _ string) (*Bundle, error) {
	data, digest, err := readFileBundle(s.abs)
	if err != nil {
		return nil, err
	}
	return &Bundle{
		Revision: digest,
		Digest:   digest,
		Data:     data,
		ParsePlaybook: func(registry *module.Registry) (*playbook.Playbook, error) {
			res := playbook.ParseBytes(data, playbook.ParseOptions{
				SourceName:       s.abs,
				AllowFileImports: true,
				Registry:         registry,
			})
			if err := res.FirstError(); err != nil {
				return nil, err
			}
			return res.Playbook, nil
		},
	}, nil
}

// readFileBundle reads absPath once and hashes it together with any macro files
// listed in its import_macros so edits to imported libraries change the revision.
func readFileBundle(absPath string) ([]byte, string, error) {
	primary, err := os.ReadFile(absPath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to read source: %w", err)
	}
	parts := []string{"playbook\x00" + sha256Hex(primary)}

	baseDir := filepath.Dir(absPath)
	for _, importPath := range importedMacroPaths(primary) {
		full := importPath
		if !filepath.IsAbs(full) {
			full = filepath.Join(baseDir, full)
		}
		full = filepath.Clean(full)
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, "", fmt.Errorf("failed to read imported macro file %q: %w", importPath, err)
		}
		parts = append(parts, "import\x00"+filepath.ToSlash(full)+"\x00"+sha256Hex(data))
	}
	sort.Strings(parts)

	h := sha256.New()
	for _, part := range parts {
		_, _ = io.WriteString(h, part)
		_, _ = io.WriteString(h, "\n")
	}
	return primary, hex.EncodeToString(h.Sum(nil)), nil
}

// decodeAgentYAML decodes a single YAML document, converting decoder panics
// (goccy/go-yaml panics on some malformed node shapes) into errors.
func decodeAgentYAML(decoder *yaml.Decoder, out any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("invalid YAML structure: %v", r)
		}
	}()
	return decoder.Decode(out)
}

// importedMacroPaths extracts import_macros from every YAML document in data.
// Invalid YAML yields no imports; playbook parsing reports the real error.
func importedMacroPaths(data []byte) []string {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var paths []string
	for {
		var doc struct {
			ImportMacros []string `yaml:"import_macros"`
		}
		if err := decodeAgentYAML(decoder, &doc); err != nil {
			break
		}
		paths = append(paths, doc.ImportMacros...)
	}
	return paths
}

// validPlaybookPath checks a slash-separated path inside a source tree.
func validPlaybookPath(p string) bool {
	return p != "" && p != "." && !strings.Contains(p, "\\") && fs.ValidPath(p)
}
