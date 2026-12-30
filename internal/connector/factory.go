package connector

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/twooding/anthesis/internal/logger"
)

// LocalConnection implements a local connection (no actual network connection)
type LocalConnection struct {
	logger logger.Logger
}

// LocalManager manages local connections
type LocalManager struct {
	logger logger.Logger
	conn   *LocalConnection
}

// NewLocalManager creates a new local connection manager
func NewLocalManager(logger logger.Logger) Manager {
	return &LocalManager{
		logger: logger,
	}
}

// Connect establishes a "connection" to localhost (no-op)
func (m *LocalManager) Connect(ctx context.Context, config ConnectionConfig) (Connection, error) {
	if m.conn == nil {
		m.conn = &LocalConnection{
			logger: m.logger,
		}
	}
	return m.conn, nil
}

// GetConnection retrieves the local connection
func (m *LocalManager) GetConnection(hostID string) (Connection, error) {
	if m.conn == nil {
		// Auto-connect for localhost
		if hostID == "localhost" {
			// The Manager interface carries no ctx; bound the auto-connect
			// with a timeout so it cannot hang indefinitely.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			conn, err := m.Connect(ctx, ConnectionConfig{})
			if err != nil {
				return nil, err
			}
			return conn, nil
		}
		return nil, fmt.Errorf("no local connection established")
	}
	return m.conn, nil
}

// CloseConnection is a no-op for local connections
func (m *LocalManager) CloseConnection(hostID string) error {
	return nil
}

// CloseAll is a no-op for local connections
func (m *LocalManager) CloseAll() error {
	m.conn = nil
	return nil
}

// Type returns the connector type
func (m *LocalManager) Type() ConnectionType {
	return ConnectionTypeLocal
}

// Host returns the host identifier
func (c *LocalConnection) Host() string {
	return "localhost"
}

// User returns the username
func (c *LocalConnection) User() string {
	return "local"
}

// IsAlive checks if the connection is still active
func (c *LocalConnection) IsAlive() bool {
	return true
}

// Close closes the connection
func (c *LocalConnection) Close() error {
	return nil
}

// CopyFile copies a file or directory locally
func (c *LocalConnection) CopyFile(ctx context.Context, localPath, remotePath string, mode os.FileMode) error {
	// For local connection, src is localPath and dest is remotePath (also local)

	// Check if src == dest
	if localPath == remotePath {
		return nil
	}

	info, err := os.Stat(localPath)
	if err != nil {
		return fmt.Errorf("failed to stat source: %w", err)
	}

	if info.IsDir() {
		return c.copyDir(ctx, localPath, remotePath, mode)
	}

	// Open source
	srcFile, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("failed to open source file: %w", err)
	}
	defer srcFile.Close()

	// Ensure destination directory exists
	destDir := filepath.Dir(remotePath)
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("failed to create destination directory: %w", err)
	}

	// Create destination
	destFile, err := os.OpenFile(remotePath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("failed to create destination file: %w", err)
	}
	defer destFile.Close()

	// Copy content
	if _, err := io.Copy(destFile, srcFile); err != nil {
		return fmt.Errorf("failed to copy content: %w", err)
	}

	return nil
}

func (c *LocalConnection) copyDir(ctx context.Context, src, dest string, mode os.FileMode) error {
	if err := os.MkdirAll(dest, 0755); err != nil {
		return fmt.Errorf("failed to create destination directory: %w", err)
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("failed to read source directory: %w", err)
	}

	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		destPath := filepath.Join(dest, entry.Name())

		if err := c.CopyFile(ctx, srcPath, destPath, mode); err != nil {
			return err
		}
	}

	return nil
}

// ExecuteCommand executes a command locally
func (c *LocalConnection) ExecuteCommand(ctx context.Context, command string) (*CommandResult, error) {
	return c.executeWithStdin(ctx, command, StdinFromContext(ctx))
}

func (c *LocalConnection) executeWithStdin(ctx context.Context, command string, stdin []byte) (*CommandResult, error) {
	c.logger.Debug("Executing local command", "command_len", len(command))
	startTime := time.Now()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "powershell", "-Command", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}

	err := cmd.Run()
	duration := time.Since(startTime)
	exitCode := 0

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
			// Don't return error here if it's just a non-zero exit code,
			// let the caller handle it via ExitCode field
		} else {
			return nil, fmt.Errorf("failed to execute local command: %w", err)
		}
	}

	return &CommandResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Duration: duration,
	}, nil
}

// ExecuteEscalatedCommand executes a command locally with privilege escalation
func (c *LocalConnection) ExecuteEscalatedCommand(ctx context.Context, command string, config EscalationConfig) (*CommandResult, error) {
	if err := checkEscalationForbidden(ctx); err != nil {
		return nil, err
	}

	if runtime.GOOS == "windows" {
		// On Windows, escalation inside a process is complex.
		// For now, assume the user is running the agent/CLI as Admin if they need privileges.
		// Or we could try "runas" but that requires interactive password input usually.
		return c.ExecuteCommand(ctx, command)
	}

	// On Unix-like systems
	if os.Getuid() == 0 {
		return c.ExecuteCommand(ctx, command)
	}

	var escalatedCommand string
	method := config.Method
	if method == "" {
		method = "sudo"
	}

	switch method {
	case "sudo":
		if config.Password != "" {
			// Password goes over stdin, never into argv: the command line of
			// `sh -c` is readable by every local user via /proc/<pid>/cmdline
			// and ps, and it would also land in the debug log. Any command
			// stdin payload follows the password line.
			stdin := append([]byte(config.Password+"\n"), StdinFromContext(ctx)...)
			return c.executeWithStdin(ctx, "sudo -S -p '' "+command, stdin)
		}
		escalatedCommand = fmt.Sprintf("sudo %s", command)
	case "su":
		return nil, fmt.Errorf("su escalation method not implemented for local execution yet")
	default:
		return nil, fmt.Errorf("unsupported escalation method: %s", method)
	}

	return c.ExecuteCommand(ctx, escalatedCommand)
}
