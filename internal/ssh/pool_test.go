package ssh

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
)

func newTestManager() *ConnectionManager {
	return NewConnectionManagerWithConfigAndInteractive(newWarnRecorder(), 5*time.Second, time.Minute, false)
}

// connectAs pools a connection to the server under hostID, logging in as user.
func (s *testServer) connectAs(t *testing.T, cm *ConnectionManager, hostID, user string) connector.Connection {
	t.Helper()
	conn, err := cm.Connect(context.Background(), connector.ConnectionConfig{
		HostID:     hostID,
		Host:       s.host,
		Port:       s.port,
		User:       user,
		Password:   "secret",
		Timeout:    5 * time.Second,
		AuthMethod: "password",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestGetConnection_EachHostGetsItsOwnConnection(t *testing.T) {
	useHome(t)
	cm := newTestManager()
	startTestServer(t).connectAs(t, cm, "host-a", "alice")
	startTestServer(t).connectAs(t, cm, "host-b", "bob")

	a, err := cm.GetConnection("host-a")
	require.NoError(t, err)
	b, err := cm.GetConnection("host-b")
	require.NoError(t, err)

	assert.Equal(t, "alice", a.User())
	assert.Equal(t, "bob", b.User())
}

func TestGetConnection_HostWithoutConnection_IsNotServedAnotherHostsConnection(t *testing.T) {
	useHome(t)
	cm := newTestManager()
	// host-b never connected (for example it was unreachable), so the pool
	// holds host-a's connection and nothing else.
	startTestServer(t).connectAs(t, cm, "host-a", "alice")

	conn, err := cm.GetConnection("host-b")

	require.Error(t, err, "got a connection for host-b, logged in as %q", userOf(conn))
	assert.Contains(t, err.Error(), "host-b")
}

func TestGetConnection_FindsConnectionByAddressWhenPooledWithoutHostID(t *testing.T) {
	useHome(t)
	cm := newTestManager()
	srv := startTestServer(t)
	srv.connectAs(t, cm, "", "alice")

	conn, err := cm.GetConnection(srv.host)

	require.NoError(t, err)
	assert.Equal(t, "alice", conn.User())
}

func userOf(conn connector.Connection) string {
	if c, ok := conn.(*Connection); ok && c != nil {
		return c.User()
	}
	return ""
}

func TestCopyFile_RespectsCanceledContext(t *testing.T) {
	useHome(t)
	cm := newTestManager()
	conn := startTestServer(t).connectAs(t, cm, "host-a", "alice")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := conn.CopyFile(ctx, "nonexistent.txt", "/tmp/dest.txt", 0o644)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}
