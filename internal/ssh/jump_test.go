package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/twooding/anthesis/internal/connector"
)

// startJumpServer starts an in-process SSH bastion that supports direct-tcpip
// forwarding and accepts either password "jump-secret" or allowedPub.
func startJumpServer(t *testing.T, allowedPub gossh.PublicKey) *testServer {
	t.Helper()
	hostKey := newKey(t)

	cfg := &gossh.ServerConfig{
		PasswordCallback: func(_ gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
			if string(pw) == "jump-secret" {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
		PublicKeyCallback: func(_ gossh.ConnMetadata, pub gossh.PublicKey) (*gossh.Permissions, error) {
			if allowedPub != nil && bytes.Equal(pub.Marshal(), allowedPub.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unknown key")
		},
	}
	cfg.AddHostKey(hostKey)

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
				for newCh := range chans {
					if newCh.ChannelType() != "direct-tcpip" {
						_ = newCh.Reject(gossh.UnknownChannelType, "unsupported")
						continue
					}
					var payload struct {
						DestAddr string
						DestPort uint32
						OrigAddr string
						OrigPort uint32
					}
					if err := gossh.Unmarshal(newCh.ExtraData(), &payload); err != nil {
						_ = newCh.Reject(gossh.ConnectionFailed, err.Error())
						continue
					}
					dst, err := net.DialTimeout("tcp", net.JoinHostPort(payload.DestAddr, itoaPort(payload.DestPort)), 5*time.Second)
					if err != nil {
						_ = newCh.Reject(gossh.ConnectionFailed, err.Error())
						continue
					}
					ch, chReqs, err := newCh.Accept()
					if err != nil {
						_ = dst.Close()
						continue
					}
					go gossh.DiscardRequests(chReqs)
					go func() {
						defer ch.Close()
						defer dst.Close()
						_, _ = io.Copy(dst, ch)
					}()
					go func() {
						defer ch.Close()
						defer dst.Close()
						_, _ = io.Copy(ch, dst)
					}()
				}
			}()
		}
	}()

	tcp := l.Addr().(*net.TCPAddr)
	return &testServer{host: tcp.IP.String(), port: tcp.Port, key: hostKey}
}

func itoaPort(p uint32) string {
	return (&net.TCPAddr{Port: int(p)}).String()[1:]
}

func startTestAgent(t *testing.T, privKey any) string {
	t.Helper()
	kr := agent.NewKeyring()
	require.NoError(t, kr.Add(agent.AddedKey{PrivateKey: privKey}))

	// Short path in TempDir so unix socket path stays well under sun_path limits.
	dir, err := os.MkdirTemp("", "anth-agent-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "agent.sock")
	l, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })

	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = agent.ServeAgent(kr, c)
			}()
		}
	}()

	return sockPath
}

func TestDialWithJump_AgentAuthAndClose(t *testing.T) {
	useHome(t)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := gossh.NewSignerFromKey(priv)
	require.NoError(t, err)

	sock := startTestAgent(t, priv)
	t.Setenv("SSH_AUTH_SOCK", sock)

	jump := startJumpServer(t, signer.PublicKey())
	target := startTestServer(t)

	cm := newTestManager()
	conn, err := cm.Connect(context.Background(), connector.ConnectionConfig{
		HostID:     "target-via-agent-jump",
		Host:       target.host,
		Port:       target.port,
		User:       "alice",
		Password:   "secret",
		AuthMethod: "password",
		Timeout:    5 * time.Second,
		SSHJump: []connector.SSHHopConfig{
			{
				Host:       jump.host,
				Port:       jump.port,
				User:       "jumpuser",
				AuthMethod: "agent",
				UseAgent:   true,
			},
		},
	})
	require.NoError(t, err)
	sshConn := conn.(*Connection)
	assert.Len(t, sshConn.jumpClients, 1)
	require.NoError(t, conn.Close())
	assert.Empty(t, sshConn.jumpClients)
}

func TestDialWithJump_AgentUnavailableReturnsClearError(t *testing.T) {
	useHome(t)
	t.Setenv("SSH_AUTH_SOCK", "")

	jump := startJumpServer(t, nil)
	target := startTestServer(t)

	cm := newTestManager()
	_, err := cm.Connect(context.Background(), connector.ConnectionConfig{
		HostID:     "target-no-agent",
		Host:       target.host,
		Port:       target.port,
		User:       "alice",
		Password:   "secret",
		AuthMethod: "password",
		Timeout:    5 * time.Second,
		SSHJump: []connector.SSHHopConfig{
			{
				Host:       jump.host,
				Port:       jump.port,
				User:       "jumpuser",
				AuthMethod: "agent",
				UseAgent:   true,
			},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ssh-agent")
}

func TestDialWithJump_PasswordAuthIgnoresStaleKeyPath(t *testing.T) {
	useHome(t)
	jump := startJumpServer(t, nil)
	target := startTestServer(t)

	cm := newTestManager()
	conn, err := cm.Connect(context.Background(), connector.ConnectionConfig{
		HostID:     "target-via-pw-jump",
		Host:       target.host,
		Port:       target.port,
		User:       "alice",
		Password:   "secret",
		AuthMethod: "password",
		Timeout:    5 * time.Second,
		SSHJump: []connector.SSHHopConfig{
			{
				Host:           jump.host,
				Port:           jump.port,
				User:           "jumpuser",
				AuthMethod:     "password",
				Password:       "jump-secret",
				PrivateKeyPath: "/nonexistent/stale-key",
			},
		},
	})
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}
