package builtin

import (
	"context"
	"os"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
)

// Shared test doubles for the builtin modules. Module test files hold only
// tests; fakes used across modules live here.

// fakeConn answers each command with the first response whose contains
// substring matches it, defaulting to a successful empty result.
type fakeConn struct {
	responses []fakeResponse
}

type fakeResponse struct {
	contains string
	result   *connector.CommandResult
	err      error
}

func (c *fakeConn) responseFor(command string) (*connector.CommandResult, error) {
	for _, resp := range c.responses {
		if strings.Contains(command, resp.contains) {
			return resp.result, resp.err
		}
	}
	return &connector.CommandResult{ExitCode: 0, Stdout: ""}, nil
}

func (c *fakeConn) ExecuteCommand(ctx context.Context, command string) (*connector.CommandResult, error) {
	return c.responseFor(command)
}

func (c *fakeConn) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	return c.responseFor(command)
}

func (c *fakeConn) Close() error  { return nil }
func (c *fakeConn) Host() string  { return "fake" }
func (c *fakeConn) User() string  { return "fakeuser" }
func (c *fakeConn) IsAlive() bool { return true }
func (c *fakeConn) CopyFile(ctx context.Context, localPath string, remotePath string, mode os.FileMode) error {
	return nil
}

// fakeManager hands out a single connection for every host.
type fakeManager struct {
	conn connector.Connection
}

func (m *fakeManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	return m.conn, nil
}
func (m *fakeManager) GetConnection(hostID string) (connector.Connection, error) {
	return m.conn, nil
}
func (m *fakeManager) CloseConnection(hostID string) error { return nil }
func (m *fakeManager) CloseAll() error                     { return nil }
func (m *fakeManager) Type() connector.ConnectionType      { return connector.ConnectionTypeSSH }

// escalationRecordingConn records escalated executions; everything else answers
// like fakeConn.
type escalationRecordingConn struct {
	fakeConn
	escalatedCommands []string
}

func (c *escalationRecordingConn) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	c.escalatedCommands = append(c.escalatedCommands, command)
	return c.responseFor(command)
}

// commandRecordingConn records plain (unescalated) executions; everything
// else answers like fakeConn.
type commandRecordingConn struct {
	fakeConn
	commands []string
}

func (c *commandRecordingConn) ExecuteCommand(ctx context.Context, command string) (*connector.CommandResult, error) {
	c.commands = append(c.commands, command)
	return c.responseFor(command)
}
