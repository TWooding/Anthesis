package connector

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"time"

	"github.com/twooding/anthesis/internal/logger"
)

// DefaultFactory is the default connector factory implementation
type DefaultFactory struct {
	logger    logger.Logger
	timeout   time.Duration
	keepAlive time.Duration
}

// NewFactory creates a new connector factory
func NewFactory(logger logger.Logger) Factory {
	return &DefaultFactory{
		logger:    logger,
		timeout:   30 * time.Second,
		keepAlive: 300 * time.Second,
	}
}

// NewFactoryWithConfig creates a new connector factory with custom configuration
func NewFactoryWithConfig(logger logger.Logger, timeout, keepAlive time.Duration) Factory {
	return &DefaultFactory{
		logger:    logger,
		timeout:   timeout,
		keepAlive: keepAlive,
	}
}

// CreateManager creates a connector manager for the given type
func (f *DefaultFactory) CreateManager(connType ConnectionType) (Manager, error) {
	switch connType {
	case ConnectionTypeSSH:
		// Import is done at runtime to avoid circular dependencies
		// This will be handled by the calling code that imports ssh package
		return nil, fmt.Errorf("SSH manager must be created directly using ssh.NewSSHManager()")
	case ConnectionTypeWinRM:
		// Import is done at runtime to avoid circular dependencies
		// This will be handled by the calling code that imports winrm package
		return nil, fmt.Errorf("WinRM manager must be created directly using winrm.NewWinRMManager()")
	case ConnectionTypeLocal:
		return NewLocalManager(f.logger), nil
	default:
		return nil, fmt.Errorf("unsupported connector type: %s", connType)
	}
}

// SupportedTypes returns all supported connector types
func (f *DefaultFactory) SupportedTypes() []ConnectionType {
	return []ConnectionType{
		ConnectionTypeSSH,
		ConnectionTypeWinRM,
		ConnectionTypeLocal,
	}
}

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

// ExecuteCommand executes a command locally
func (c *LocalConnection) ExecuteCommand(ctx context.Context, command string) (*CommandResult, error) {
	c.logger.Debug("Executing local command", "command", command)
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

	err := cmd.Run()
	duration := time.Since(startTime)
	exitCode := 0

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
			// Don't return error here if it's just a non-zero exit code,
			// let the caller handle it via ExitCode field
			err = nil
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

// Close is a no-op for local connections
func (c *LocalConnection) Close() error {
	return nil
}

// Host returns "localhost"
func (c *LocalConnection) Host() string {
	return "localhost"
}

// User returns the current user
func (c *LocalConnection) User() string {
	return "local"
}

// IsAlive always returns true for local connections
func (c *LocalConnection) IsAlive() bool {
	return true
}
