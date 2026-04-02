package winrm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func TestWinRMConnectionManager_ConnectAndReuse(t *testing.T) {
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
	cm := NewConnectionManagerWithConfig(logger.NewWithLevel("error"), 5*time.Second, 5*time.Second)
	ctx := context.Background()
	cfg := connector.ConnectionConfig{Host: "1.2.3.4", Port: 5985, User: "user", Password: "pass", ConnectorType: connector.ConnectionTypeWinRM}

	conn, err := cm.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	if err := cm.CloseConnection("1.2.3.4"); err != nil {
		t.Fatalf("CloseConnection by host failed: %v", err)
	}

	if _, err := cm.GetConnection("1.2.3.4"); err == nil {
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
	if _, err := cm.GetConnection("1.2.3.4"); err == nil {
		t.Fatalf("expected no connection after CloseAll")
	}

	// Reclose should return error
	if err := cm.CloseConnection("1.2.3.4"); err == nil {
		t.Fatalf("expected error closing missing connection")
	}

	_ = conn.Close()
}

func TestWinRMConnectionManager_CleanupConnections(t *testing.T) {
	cm := NewConnectionManagerWithConfig(logger.NewWithLevel("error"), 5*time.Second, 100*time.Millisecond)
	ctx := context.Background()
	cfg := connector.ConnectionConfig{Host: "cleanup-host", Port: 5985, User: "user", Password: "pass", ConnectorType: connector.ConnectionTypeWinRM}

	conn, err := cm.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	backend := conn.(*Connection)
	backend.mutex.Lock()
	backend.lastUsed = time.Now().Add(-200 * time.Millisecond)
	backend.mutex.Unlock()

	cm.CleanupConnections()
	if _, err := cm.GetConnection("cleanup-host"); err == nil {
		t.Fatalf("expected cleaned-up connection not found")
	}
}

func TestWinRMConnection_ExecuteCommandNotImplemented(t *testing.T) {
	c := &Connection{host: "h", port: 5985, user: "u", password: "p", logger: logger.NewWithLevel("error")}
	_, err := c.ExecuteCommand(context.Background(), "echo hi")
	if err == nil || !strings.Contains(err.Error(), "not yet implemented") {
		t.Fatalf("expected not implemented error, got %v", err)
	}
}

func TestWinRMConnection_ExecuteEscalatedCommand(t *testing.T) {
	c := &Connection{host: "h", port: 5985, user: "u", password: "p", logger: logger.NewWithLevel("error")}
	_, err := c.ExecuteEscalatedCommand(context.Background(), "echo hi", connector.EscalationConfig{Method: "runas"})
	if err == nil || !strings.Contains(err.Error(), "not yet implemented") {
		t.Fatalf("expected not implemented error from escalated command, got %v", err)
	}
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
