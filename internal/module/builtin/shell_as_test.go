package builtin

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// recordingConn captures escalated executions performed by the shell module.
type recordingConn struct {
	fakeConn
	mu          sync.Mutex
	commands    []string
	escCommands []string
	escalated   []connector.EscalationConfig
}

func (c *recordingConn) ExecuteCommand(ctx context.Context, command string) (*connector.CommandResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.commands = append(c.commands, command)
	if command == "uname -s" {
		return &connector.CommandResult{ExitCode: 0, Stdout: "Linux"}, nil
	}
	return &connector.CommandResult{ExitCode: 0, Stdout: "root\n"}, nil
}

func (c *recordingConn) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.escCommands = append(c.escCommands, command)
	c.escalated = append(c.escalated, config)
	return &connector.CommandResult{ExitCode: 0, Stdout: "root\n"}, nil
}

type fakeShellManager struct {
	conn connector.Connection
}

func (m *fakeShellManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	return m.conn, nil
}
func (m *fakeShellManager) GetConnection(hostID string) (connector.Connection, error) {
	return m.conn, nil
}
func (m *fakeShellManager) CloseConnection(hostID string) error { return nil }
func (m *fakeShellManager) CloseAll() error                     { return nil }
func (m *fakeShellManager) Type() connector.ConnectionType      { return connector.ConnectionTypeSSH }

func newShellTestModule(t *testing.T) (*ShellModule, *recordingConn) {
	t.Helper()
	conn := &recordingConn{}
	return NewShellModule(&fakeShellManager{conn: conn}, logger.New()), conn
}

func TestShellApply_StepAsUser(t *testing.T) {
	s, conn := newShellTestModule(t)
	ctx := connector.WithEscalation(context.Background(), &connector.EscalationConfig{
		Method:   "sudo",
		User:     "www-data",
		Password: "sekrit",
	})

	res, err := s.Apply(ctx, map[string]any{
		"_host":   "web1",
		"command": "whoami",
	})
	require.NoError(t, err)
	assert.True(t, res.Changed)

	require.Len(t, conn.escalated, 1)
	assert.Equal(t, "sudo", conn.escalated[0].Method)
	assert.Equal(t, "www-data", conn.escalated[0].User)
	assert.Equal(t, "sekrit", conn.escalated[0].Password)
	// Without chdir the command runs in the target user's home, wrapped in a shell.
	assert.Contains(t, conn.escCommands[0], "cd ~www-data")
	assert.Contains(t, conn.escCommands[0], "sh -c")
}

func TestShellValidate_RejectsRunAs(t *testing.T) {
	s, _ := newShellTestModule(t)

	// run_as was removed: declaring it must fail validation with a pointer to
	// the remaining valid config fields.
	err := s.Validate(map[string]any{
		"_host":   "web1",
		"command": "whoami",
		"run_as":  "appuser",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "run_as")
}

func TestShellApply_PlainWithoutUser(t *testing.T) {
	s, conn := newShellTestModule(t)

	// No as declaration → runs as the connecting user, no escalation.
	res, err := s.Apply(context.Background(), map[string]any{
		"_host":   "web1",
		"command": "whoami",
	})
	require.NoError(t, err)
	assert.True(t, res.Changed)

	assert.Empty(t, conn.escalated, "no user switch must run the command unprivileged")
	assert.NotEmpty(t, conn.commands)
}

func TestShellApply_EscalatedAsRoot(t *testing.T) {
	s, conn := newShellTestModule(t)
	ctx := connector.WithEscalation(context.Background(), &connector.EscalationConfig{
		Method: "sudo",
		User:   "root",
	})

	_, err := s.Apply(ctx, map[string]any{
		"_host":   "web1",
		"command": "systemctl restart nginx",
	})
	require.NoError(t, err)

	require.Len(t, conn.escalated, 1)
	assert.Equal(t, "root", conn.escalated[0].User)
}

func TestShellApply_ForbiddenRunsPlain(t *testing.T) {
	s, conn := newShellTestModule(t)
	ctx := connector.WithEscalation(context.Background(), nil)

	_, err := s.Apply(ctx, map[string]any{
		"_host":   "web1",
		"command": "echo hi",
	})
	require.NoError(t, err)

	assert.Empty(t, conn.escalated, "as: none must not escalate")
	assert.NotEmpty(t, conn.commands)
}
