package winrm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/logger"
)

// These tests fill the pool directly so they need no WinRM server.
func newPooledManager(conns map[string]*Connection) *ConnectionManager {
	cm := NewConnectionManagerWithConfig(logger.NewWithLevel("error"), 5*time.Second, 5*time.Second)
	cm.connections = conns
	return cm
}

func TestGetConnection_EachHostGetsItsOwnConnection(t *testing.T) {
	cm := newPooledManager(map[string]*Connection{
		"host-a": {host: "10.0.0.1", user: "alice"},
		"host-b": {host: "10.0.0.2", user: "bob"},
	})

	a, err := cm.GetConnection("host-a")
	require.NoError(t, err)
	b, err := cm.GetConnection("host-b")
	require.NoError(t, err)

	assert.Equal(t, "alice", a.User())
	assert.Equal(t, "bob", b.User())
}

func TestGetConnection_HostWithoutConnection_IsNotServedAnotherHostsConnection(t *testing.T) {
	// host-b never connected, so the pool holds host-a's connection only.
	cm := newPooledManager(map[string]*Connection{
		"host-a": {host: "10.0.0.1", user: "alice"},
	})

	conn, err := cm.GetConnection("host-b")

	if conn != nil {
		t.Logf("got a connection for host-b, logged in as %q", conn.User())
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "host-b")
}

func TestGetConnection_FindsConnectionByAddressWhenPooledWithoutHostID(t *testing.T) {
	cm := newPooledManager(map[string]*Connection{
		"alice@10.0.0.1:5985": {host: "10.0.0.1", user: "alice"},
		"bob@10.0.0.2:5985":   {host: "10.0.0.2", user: "bob"},
	})

	conn, err := cm.GetConnection("10.0.0.2")

	require.NoError(t, err)
	assert.Equal(t, "bob", conn.User())
}
