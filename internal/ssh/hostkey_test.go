package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// warnRecorder records Warn calls; every other method is the real logger's.
type warnRecorder struct {
	logger.Logger
	mu    sync.Mutex
	warns []string
}

func newWarnRecorder() *warnRecorder {
	return &warnRecorder{Logger: logger.New()}
}

func (r *warnRecorder) Warn(msg string, keysAndValues ...interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warns = append(r.warns, fmt.Sprintln(append([]interface{}{msg}, keysAndValues...)...))
}

func (r *warnRecorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.warns, "")
}

type testServer struct {
	host string
	port int
	key  gossh.Signer
}

func (s *testServer) addr() string {
	return net.JoinHostPort(s.host, strconv.Itoa(s.port))
}

func (s *testServer) remote() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP(s.host), Port: s.port}
}

func (s *testServer) hostLine(key gossh.PublicKey) string {
	return knownhosts.Line([]string{knownhosts.Normalize(s.addr())}, key)
}

func newKey(t *testing.T) gossh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := gossh.NewSignerFromKey(priv)
	require.NoError(t, err)
	return signer
}

// startTestServer starts an in-process SSH server that accepts the password
// "secret" and rejects every channel.
func startTestServer(t *testing.T) *testServer {
	t.Helper()
	key := newKey(t)

	cfg := &gossh.ServerConfig{
		PasswordCallback: func(c gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
			if string(pw) == "secret" {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
	}
	cfg.AddHostKey(key)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })

	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := gossh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go gossh.DiscardRequests(reqs)
				for ch := range chans {
					_ = ch.Reject(gossh.Prohibited, "not supported")
				}
			}()
		}
	}()

	tcp := l.Addr().(*net.TCPAddr)
	return &testServer{host: tcp.IP.String(), port: tcp.Port, key: key}
}

// connect dials the server through a fresh ConnectionManager so no pooled
// connection is reused.
func (s *testServer) connect(t *testing.T, log logger.Logger, insecure bool) error {
	t.Helper()
	cm := NewConnectionManagerWithConfigAndInteractive(log, 5*time.Second, time.Minute, false)
	conn, err := cm.Connect(context.Background(), connector.ConnectionConfig{
		HostID:     "test-host",
		Host:       s.host,
		Port:       s.port,
		User:       "tester",
		Password:   "secret",
		Timeout:    5 * time.Second,
		AuthMethod: "password",
		Insecure:   insecure,
	})
	if err == nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return err
}

// useHome points the user's home directory at a fresh temp dir and returns
// the path of the known_hosts file inside it (not created).
func useHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return filepath.Join(home, ".ssh", "known_hosts")
}

func writeKnownHosts(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// trusts reports whether the known_hosts file at path accepts key for the
// server, judged by the knownhosts parser rather than by our own code.
func (s *testServer) trusts(t *testing.T, path string, key gossh.PublicKey) bool {
	t.Helper()
	cb, err := knownhosts.New(path)
	require.NoError(t, err, "known_hosts must stay parseable")
	return cb(s.addr(), s.remote(), key) == nil
}

func entryCount(t *testing.T, path string) int {
	t.Helper()
	n := 0
	for _, line := range strings.Split(readFile(t, path), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			n++
		}
	}
	return n
}

func TestConnect_UnknownHost_IsTrustedOnFirstUseAndRecorded(t *testing.T) {
	srv := startTestServer(t)
	otherLine := knownhosts.Line([]string{"other-host.example:22"}, newKey(t).PublicKey()) + "\n"

	tests := []struct {
		name        string
		initial     string
		wantEntries int
	}{
		{"known_hosts file does not exist", "", 1},
		{"known_hosts lists only other hosts", otherLine, 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := useHome(t)
			if tt.initial != "" {
				writeKnownHosts(t, path, tt.initial)
			}
			log := newWarnRecorder()

			err := srv.connect(t, log, false)

			require.NoError(t, err)
			assert.True(t, srv.trusts(t, path, srv.key.PublicKey()), "the server's key must be recorded")
			assert.Equal(t, tt.wantEntries, entryCount(t, path))
			assert.True(t, strings.HasPrefix(readFile(t, path), tt.initial), "existing entries must be preserved")
			assert.Contains(t, log.text(), gossh.FingerprintSHA256(srv.key.PublicKey()), "the notice must show the fingerprint that was trusted")
		})
	}
}

func TestConnect_RecordedHost_IsTrustedWithoutBeingRecordedAgain(t *testing.T) {
	srv := startTestServer(t)
	path := useHome(t)
	require.NoError(t, srv.connect(t, newWarnRecorder(), false))

	second := newWarnRecorder()
	err := srv.connect(t, second, false)

	require.NoError(t, err)
	assert.Equal(t, 1, entryCount(t, path))
	assert.Empty(t, second.text(), "a known host must connect silently")
}

func TestConnect_ChangedHostKey_IsRejectedAndFileLeftAlone(t *testing.T) {
	srv := startTestServer(t)
	path := useHome(t)
	initial := srv.hostLine(newKey(t).PublicKey()) + "\n"
	writeKnownHosts(t, path, initial)

	err := srv.connect(t, newWarnRecorder(), false)

	require.Error(t, err)
	assert.True(t, IsHostKeyError(err), "expected a host key error, got: %v", err)
	assert.Equal(t, initial, readFile(t, path))
}

func TestConnect_KnownHostsWithoutTrailingNewline_KeepsEntriesIntact(t *testing.T) {
	srv := startTestServer(t)
	path := useHome(t)
	otherKey := newKey(t).PublicKey()
	writeKnownHosts(t, path, knownhosts.Line([]string{"other-host.example:22"}, otherKey))

	err := srv.connect(t, newWarnRecorder(), false)

	require.NoError(t, err)
	assert.Equal(t, 2, entryCount(t, path))
	assert.True(t, srv.trusts(t, path, srv.key.PublicKey()))
	cb, err := knownhosts.New(path)
	require.NoError(t, err)
	other := &net.TCPAddr{IP: net.ParseIP("203.0.113.9"), Port: 22}
	assert.NoError(t, cb("other-host.example:22", other, otherKey), "the entry that lacked a newline must still be valid")
}

func TestConnect_UnparseableKnownHosts_FailsInsteadOfDisablingVerification(t *testing.T) {
	srv := startTestServer(t)
	path := useHome(t)
	const garbage = "this is not a known_hosts line\n"
	writeKnownHosts(t, path, garbage)

	err := srv.connect(t, newWarnRecorder(), false)

	require.Error(t, err)
	assert.False(t, IsHostKeyError(err))
	assert.True(t, IsKnownHostsError(err), "expected a known_hosts error, got: %v", err)
	assert.Contains(t, err.Error(), path, "the error must name the file to fix")
	assert.Equal(t, garbage, readFile(t, path))
}

func TestConnect_KnownHostsCannotBeCreated_FailsInsteadOfDisablingVerification(t *testing.T) {
	srv := startTestServer(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// A regular file where the .ssh directory should be.
	require.NoError(t, os.WriteFile(filepath.Join(home, ".ssh"), []byte("not a directory"), 0o600))

	err := srv.connect(t, newWarnRecorder(), false)

	require.Error(t, err)
	assert.True(t, IsKnownHostsError(err), "expected a known_hosts error, got: %v", err)
	assert.Contains(t, err.Error(), filepath.Join(home, ".ssh", "known_hosts"))
}

func TestConnect_NoHomeDirectory_FailsInsteadOfDisablingVerification(t *testing.T) {
	srv := startTestServer(t)
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")

	err := srv.connect(t, newWarnRecorder(), false)

	require.Error(t, err)
	assert.True(t, IsKnownHostsError(err), "expected a known_hosts error, got: %v", err)
}

func TestConnect_Insecure_NeverTouchesKnownHosts(t *testing.T) {
	srv := startTestServer(t)
	path := useHome(t)

	err := srv.connect(t, newWarnRecorder(), true)

	require.NoError(t, err)
	_, statErr := os.Stat(path)
	assert.True(t, os.IsNotExist(statErr), "insecure mode must not create or modify known_hosts")
}

func TestHostKeyCallback_TwoFirstContactsRecordTheHostOnce(t *testing.T) {
	srv := startTestServer(t)
	path := filepath.Join(t.TempDir(), ".ssh", "known_hosts")
	log := newWarnRecorder()
	// Both callbacks are built before either connection finishes, as happens
	// when two steps connect to the same new host in parallel.
	first, err := newHostKeyCallback(log, path)
	require.NoError(t, err)
	second, err := newHostKeyCallback(log, path)
	require.NoError(t, err)

	require.NoError(t, first(srv.addr(), srv.remote(), srv.key.PublicKey()))
	require.NoError(t, second(srv.addr(), srv.remote(), srv.key.PublicKey()))

	assert.Equal(t, 1, entryCount(t, path))
}

func TestHostKeyCallback_UnwritableKnownHosts_StillConnectsWithWarning(t *testing.T) {
	srv := startTestServer(t)
	path := useHome(t)
	initial := knownhosts.Line([]string{"other-host.example:22"}, newKey(t).PublicKey()) + "\n"
	writeKnownHosts(t, path, initial)
	require.NoError(t, os.Chmod(path, 0o400))
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	if f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0); err == nil {
		f.Close()
		t.Skip("known_hosts is still writable (running as root?)")
	}
	log := newWarnRecorder()

	cb, err := newHostKeyCallback(log, path)
	require.NoError(t, err)

	assert.NoError(t, cb(srv.addr(), srv.remote(), srv.key.PublicKey()))
	assert.NotEmpty(t, log.text(), "failing to record the host must be reported")
	assert.Equal(t, initial, readFile(t, path))
}

func TestIsKnownHostsError(t *testing.T) {
	assert.True(t, IsKnownHostsError(fmt.Errorf("failed to create SSH connection: %w", &KnownHostsError{Path: "/x", Err: errors.New("bad line")})))
	assert.False(t, IsKnownHostsError(&knownhosts.KeyError{}))
	assert.False(t, IsKnownHostsError(nil))
}

func TestIsHostKeyError(t *testing.T) {
	wrap := func(err error) error {
		return fmt.Errorf("failed to create SSH connection: failed to dial SSH: ssh: handshake failed: %w", err)
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"unknown host", wrap(&knownhosts.KeyError{}), true},
		{"changed key", wrap(&knownhosts.KeyError{Want: []knownhosts.KnownKey{{}}}), true},
		{"revoked key", wrap(&knownhosts.RevokedError{}), true},
		{"authentication failure", wrap(errors.New("ssh: unable to authenticate, attempted methods [none password]")), false},
		{"nil", nil, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsHostKeyError(tt.err))
		})
	}
}
