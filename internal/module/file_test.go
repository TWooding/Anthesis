package module

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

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

func (c *fakeConn) Close() error { return nil }
func (c *fakeConn) Host() string   { return "fake" }
func (c *fakeConn) User() string   { return "fakeuser" }
func (c *fakeConn) IsAlive() bool  { return true }
func (c *fakeConn) CopyFile(ctx context.Context, localPath string, remotePath string, mode os.FileMode) error {
	return nil
}

func TestPosixFileHandlerSetPermissionsNoopWithoutRecursive(t *testing.T) {
	h := &posixFileHandler{logger: logger.New()}
	cfg := &FileConfig{
		Path:  "/tmp/testdir",
		Mode:  "0755",
		Owner: "root",
		Group: "root",
	}
	conn := &fakeConn{
		responses: []fakeResponse{
			{contains: "stat -c '%a %U %G' '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: "755 root root"}},
		},
	}

	changed, err := h.setPermissions(context.Background(), conn, cfg)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if changed {
		t.Fatalf("expected no change, got changed=%v", changed)
	}
}

func TestPosixFileHandlerSetPermissionsNoopWithRecursive(t *testing.T) {
	h := &posixFileHandler{logger: logger.New()}
	cfg := &FileConfig{
		Path:      "/tmp/testdir",
		Mode:      "0755",
		Owner:     "root",
		Group:     "root",
		Recursive: true,
	}
	conn := &fakeConn{
		responses: []fakeResponse{
			{contains: "chmod -R -c 0755 '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: ""}},
			{contains: "chown -R -c root:root '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: ""}},
			{contains: "stat -c '%a %U %G' '/tmp/testdir'", result: &connector.CommandResult{ExitCode: 0, Stdout: "755 root root"}},
		},
	}

	changed, err := h.setPermissions(context.Background(), conn, cfg)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if changed {
		t.Fatalf("expected no change for recursive no-op, got changed=%v", changed)
	}
}
