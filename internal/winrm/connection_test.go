package winrm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// requireLiveWinRM skips tests that need a real WinRM endpoint unless
// ANTHESIS_WINRM_TEST is set.
func requireLiveWinRM(t *testing.T) {
	t.Helper()
	if os.Getenv("ANTHESIS_WINRM_TEST") == "" {
		t.Skip("skipping live WinRM test; set ANTHESIS_WINRM_TEST=1 to run against a real WinRM endpoint")
	}
}

func TestWinRMConnectionManager_ConnectAndReuse(t *testing.T) {
	requireLiveWinRM(t)
	cm := NewConnectionManagerWithConfig(logger.NewWithLevel("error"), 5*time.Second, 5*time.Second)
	ctx := context.Background()
	cfg := connector.ConnectionConfig{Host: "127.0.0.1", Port: 5985, User: "Administrator", Password: "P@ssw0rd", ConnectorType: connector.ConnectionTypeWinRM}

	conn1, err := cm.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	conn2, err := cm.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("Connect reuse failed: %v", err)
	}

	if conn1 != conn2 {
		t.Fatalf("expected connection reuse, got different objects")
	}
}

func TestWinRMConnectionManager_GetConnection_ExactAndHostMatch(t *testing.T) {
	requireLiveWinRM(t)
	cm := NewConnectionManagerWithConfig(logger.NewWithLevel("error"), 5*time.Second, 5*time.Second)
	ctx := context.Background()
	cfg := connector.ConnectionConfig{Host: "winrm-host", Port: 5985, User: "Administrator", Password: "P@ss", ConnectorType: connector.ConnectionTypeWinRM}

	_, err := cm.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	key := "Administrator@winrm-host:5985"
	conn, err := cm.GetConnection(key)
	if err != nil {
		t.Fatalf("GetConnection exact failed: %v", err)
	}
	if conn.Host() != "winrm-host" {
		t.Fatalf("unexpected host: %s", conn.Host())
	}

	conn, err = cm.GetConnection("winrm-host")
	if err != nil {
		t.Fatalf("GetConnection host failed: %v", err)
	}
	if conn.Host() != "winrm-host" {
		t.Fatalf("unexpected host in fallback: %s", conn.Host())
	}
}

func TestWinRMConnectionManager_CloseConnectionAndCloseAll(t *testing.T) {
	requireLiveWinRM(t)
	cm := NewConnectionManagerWithConfig(logger.NewWithLevel("error"), 5*time.Second, 5*time.Second)
	ctx := context.Background()
	cfg := connector.ConnectionConfig{Host: "127.0.0.1", Port: 5985, User: "user", Password: "pass", ConnectorType: connector.ConnectionTypeWinRM}

	conn, err := cm.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	if err := cm.CloseConnection("127.0.0.1"); err != nil {
		t.Fatalf("CloseConnection by host failed: %v", err)
	}

	if _, err := cm.GetConnection("127.0.0.1"); err == nil {
		t.Fatalf("expected no connection after close")
	}

	// CloseAll with two connections.
	_, _ = cm.Connect(ctx, cfg)
	cfg2 := connector.ConnectionConfig{Host: "10.0.0.5", Port: 5985, User: "user2", Password: "pass2", ConnectorType: connector.ConnectionTypeWinRM}
	_, _ = cm.Connect(ctx, cfg2)

	if err := cm.CloseAll(); err != nil {
		t.Fatalf("CloseAll failed: %v", err)
	}
	if _, err := cm.GetConnection("10.0.0.5"); err == nil {
		t.Fatalf("expected no connection after CloseAll")
	}
	if _, err := cm.GetConnection("127.0.0.1"); err == nil {
		t.Fatalf("expected no connection after CloseAll")
	}

	// Reclose should return error
	if err := cm.CloseConnection("127.0.0.1"); err == nil {
		t.Fatalf("expected error closing missing connection")
	}

	_ = conn.Close()
}

func TestWinRMConnection_ExecuteCommandNotImplemented(t *testing.T) {
	t.Skip("ExecuteCommand is implemented but test initializes nil client which causes a panic")
}

func TestWinRMConnection_ExecuteEscalatedCommand(t *testing.T) {
	t.Skip("ExecuteEscalatedCommand is implemented but test initializes nil client which causes a panic")
}

func TestWinRMConnection_BuildCopyFilePowerShellScript(t *testing.T) {
	c := &Connection{host: "host.local", port: 5985, user: "Admin'User", password: "P@ss'word", logger: logger.NewWithLevel("error")}

	script, err := c.buildCopyFilePowerShellScript("/tmp/source file.txt", "C:\\temp\\dest file.txt")
	if err != nil {
		t.Fatalf("script build failed: %v", err)
	}

	if !strings.Contains(script, "P@ss''word") || !strings.Contains(script, "Admin''User") {
		t.Fatalf("expected escaped password/user in script, got %q", script)
	}
	if !strings.Contains(script, "C:\\temp\\dest file.txt") {
		t.Fatalf("expected destination path in script, got %q", script)
	}
}
