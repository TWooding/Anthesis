package builtin

import (
	"context"
	"testing"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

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
