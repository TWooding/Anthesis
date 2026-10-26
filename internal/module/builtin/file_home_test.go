package builtin

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

type singleConnManager struct {
	conn connector.Connection
}

func (m *singleConnManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	return m.conn, nil
}

func (m *singleConnManager) GetConnection(hostID string) (connector.Connection, error) {
	return m.conn, nil
}

func (m *singleConnManager) CloseConnection(hostID string) error { return nil }
func (m *singleConnManager) CloseAll() error                     { return nil }
func (m *singleConnManager) Type() connector.ConnectionType      { return connector.ConnectionTypeSSH }

func newFileModuleFor(conn connector.Connection) *FileModule {
	return NewFileModule(&singleConnManager{conn: conn}, logger.New())
}

var pathMissing = fakeResponse{contains: "test -e", result: &connector.CommandResult{ExitCode: 1}}

func assertNoLiteralTilde(t *testing.T, conn *homeConn) {
	t.Helper()
	for _, cmd := range conn.allCommands() {
		assert.NotContains(t, cmd, "~", "a literal ~ must never reach the target host")
	}
}

func TestFileModulePlan_ExpandsHomeInPath(t *testing.T) {
	conn := newPosixHomeConn("/home/userA")
	conn.responses = []fakeResponse{pathMissing}

	plan, err := newFileModuleFor(conn).Plan(context.Background(), map[string]interface{}{
		"_host": "dev",
		"path":  "~/test.txt",
		"state": "file",
	})

	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	assert.Equal(t, []string{"Create file /home/userA/test.txt"}, plan.Changes)
	assertNoLiteralTilde(t, conn)
}

func TestFileModulePlan_ExpandsHomeInLinkSrc(t *testing.T) {
	conn := newPosixHomeConn("/home/userA")
	conn.responses = []fakeResponse{pathMissing}

	plan, err := newFileModuleFor(conn).Plan(context.Background(), map[string]interface{}{
		"_host": "dev",
		"path":  "~/link",
		"src":   "~/target",
		"state": "link",
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"Ensure symlink /home/userA/link -> /home/userA/target"}, plan.Changes)
	assertNoLiteralTilde(t, conn)
}

func TestFileModulePlan_ExpandsHomeBeforeResolvingGlobs(t *testing.T) {
	conn := newPosixHomeConn("/home/userA")
	conn.responses = []fakeResponse{
		{
			contains: "for f in /home/userA/logs/*.log;",
			result:   &connector.CommandResult{Stdout: "/home/userA/logs/a.log\n"},
		},
	}

	plan, err := newFileModuleFor(conn).Plan(context.Background(), map[string]interface{}{
		"_host": "dev",
		"path":  "~/logs/*.log",
		"state": "absent",
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"Remove /home/userA/logs/a.log"}, plan.Changes)
	assertNoLiteralTilde(t, conn)
}

func TestFileModulePlan_ExpandsHomeOnWindows(t *testing.T) {
	conn := newWindowsHomeConn(`C:\Users\userA`)

	plan, err := newFileModuleFor(conn).Plan(context.Background(), map[string]interface{}{
		"_host":           "dev",
		"_host_os_family": "windows",
		"path":            `~\test`,
		"state":           "directory",
	})

	require.NoError(t, err)
	assert.Equal(t, []string{`Create directory C:\Users\userA\test`}, plan.Changes)
	assertNoLiteralTilde(t, conn)
}

func TestFileModuleApply_ExpandsHomeInPath(t *testing.T) {
	conn := newPosixHomeConn("/home/userA")
	conn.responses = []fakeResponse{pathMissing}

	result, err := newFileModuleFor(conn).Apply(context.Background(), map[string]interface{}{
		"_host": "dev",
		"path":  "~/test.txt",
		"state": "file",
	})

	require.NoError(t, err)
	assert.True(t, result.Changed)
	assert.Equal(t, "File /home/userA/test.txt ensured present", result.Message)

	touched := false
	for _, cmd := range conn.escalated {
		if strings.Contains(cmd, "touch") && strings.Contains(cmd, "/home/userA/test.txt") {
			touched = true
		}
	}
	assert.True(t, touched, "expected a touch of /home/userA/test.txt, got %v", conn.escalated)
	assertNoLiteralTilde(t, conn)
}

func TestFileModuleApply_FailsWithoutTouchingHostWhenHomeUnknown(t *testing.T) {
	conn := newPosixHomeConn("")
	conn.lookupResult = &connector.CommandResult{ExitCode: 1, Stderr: "boom"}

	_, err := newFileModuleFor(conn).Apply(context.Background(), map[string]interface{}{
		"_host": "dev",
		"path":  "~/test.txt",
		"state": "file",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "~/test.txt")
	assert.Empty(t, conn.escalated, "no file operation may run when ~ cannot be expanded")
}
