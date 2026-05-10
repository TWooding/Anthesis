package winrm

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/masterzen/winrm"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// Connection represents a WinRM connection to a Windows host
type Connection struct {
	host     string
	port     int
	user     string
	password string
	useHTTPS bool
	insecure bool
	client   *winrm.Client // TODO: Enable when WinRM library is available
	lastUsed time.Time
	mutex    sync.RWMutex
	logger   logger.Logger
}

// ConnectionManager manages WinRM connections with connection pooling
type ConnectionManager struct {
	connections map[string]*Connection
	mutex       sync.RWMutex
	logger      logger.Logger
	timeout     time.Duration
	keepAlive   time.Duration
}

// Ensure Connection implements connector.Connection interface
var _ connector.Connection = (*Connection)(nil)

// Ensure ConnectionManager implements connector.Manager interface
var _ connector.Manager = (*ConnectionManager)(nil)

// NewConnectionManager creates a new WinRM connection manager
func NewConnectionManager(logger logger.Logger) *ConnectionManager {
	return NewConnectionManagerWithConfig(logger, 30*time.Second, 300*time.Second)
}

// NewConnectionManagerWithConfig creates a new WinRM connection manager with custom config
func NewConnectionManagerWithConfig(logger logger.Logger, timeout, keepAlive time.Duration) *ConnectionManager {
	return &ConnectionManager{
		connections: make(map[string]*Connection),
		logger:      logger,
		timeout:     timeout,
		keepAlive:   keepAlive,
	}
}

// Connect establishes a WinRM connection to a host
func (cm *ConnectionManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	key := config.HostID
	if key == "" {
		key = fmt.Sprintf("%s@%s:%d", config.User, config.Host, config.Port)
	}
	cm.logger.Debug("Connecting to WinRM", "key", key, "host", config.Host, "user", config.User)

	cm.mutex.RLock()
	// Check if we already have a connection
	if conn, exists := cm.connections[key]; exists && conn != nil {
		cm.mutex.RUnlock()
		conn.mutex.Lock()
		conn.lastUsed = time.Now()
		conn.mutex.Unlock()
		cm.logger.Debug("Reusing existing WinRM connection", "key", key)
		return conn, nil
	}
	cm.mutex.RUnlock()

	// Create new connection (This executes a network call, do not hold lock!)
	conn, err := cm.createConnection(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create WinRM connection: %w", err)
	}

	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	// Check again in case another goroutine established it while we were waiting on network
	if existingConn, exists := cm.connections[key]; exists && existingConn != nil {
		cm.logger.Debug("Reusing existing WinRM connection (created concurrently)", "key", key)
		// Clean up the connection we just created
		go conn.Close()

		existingConn.mutex.Lock()
		existingConn.lastUsed = time.Now()
		existingConn.mutex.Unlock()
		return existingConn, nil
	}

	cm.connections[key] = conn
	cm.logger.Debug("WinRM connection stored", "key", key, "total_connections", len(cm.connections))
	return conn, nil
}

// createConnection creates a new WinRM connection
func (cm *ConnectionManager) createConnection(ctx context.Context, config connector.ConnectionConfig) (*Connection, error) {
	// Set default port if not specified
	port := config.Port
	if port == 0 {
		if config.UseHTTPS {
			port = 5986
		} else {
			port = 5985
		}
	}

	endpoint := winrm.NewEndpoint(config.Host, port, config.UseHTTPS, config.Insecure, nil, nil, nil, config.Timeout)

	setupClient, err := winrm.NewClient(endpoint, config.User, config.Password)
	if err != nil {
		return nil, fmt.Errorf("failed to create WinRM client: %w", err)
	}

	// Validate the connection actually works using the provided context
	_, _, _, err = setupClient.RunCmdWithContext(ctx, "echo OK")
	if err != nil {
		return nil, fmt.Errorf("failed to test WinRM connection: %w", err)
	}

	conn := &Connection{
		host:     config.Host,
		port:     port,
		user:     config.User,
		password: config.Password,
		useHTTPS: config.UseHTTPS,
		insecure: config.Insecure,
		client:   setupClient,
		lastUsed: time.Now(),
		logger:   cm.logger,
	}

	protocol := "http"
	if config.UseHTTPS {
		protocol = "https"
	}

	cm.logger.Debug("WinRM connection created", "host", config.Host, "user", config.User, "protocol", protocol, "port", port)
	return conn, nil
}

// GetConnection retrieves an existing connection by host ID
func (cm *ConnectionManager) GetConnection(hostID string) (connector.Connection, error) {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()

	// Log all available connections for debugging
	cm.logger.Debug("Looking for WinRM connection", "hostID", hostID)
	for key := range cm.connections {
		cm.logger.Debug("Available WinRM connection", "key", key)
	}

	// First try exact match on key
	if conn, exists := cm.connections[hostID]; exists {
		cm.logger.Debug("Found WinRM connection by exact key match", "key", hostID)
		return conn, nil
	}

	// Check if we have any connections at all
	if len(cm.connections) == 0 {
		return nil, fmt.Errorf("no WinRM connections available in connection manager")
	}

	// If we only have one connection, return it
	if len(cm.connections) == 1 {
		for _, conn := range cm.connections {
			cm.logger.Debug("Only one WinRM connection exists, returning it", "host", conn.host)
			return conn, nil
		}
	}

	// Try looking up by host instead of full key
	for key, conn := range cm.connections {
		if conn.host == hostID {
			cm.logger.Debug("Found WinRM connection by host match", "key", key, "host", hostID)
			return conn, nil
		}

		// Try as substring of key (user@hostID:port)
		if strings.Contains(key, "@"+hostID+":") {
			cm.logger.Debug("Found WinRM connection by substring match", "key", key, "hostID", hostID)
			return conn, nil
		}
	}

	// Log all available connections for debugging errors
	keys := make([]string, 0, len(cm.connections))
	for key := range cm.connections {
		keys = append(keys, key)
	}
	return nil, fmt.Errorf("no WinRM connection found for host: %s (available connections: %v)", hostID, keys)
}

// CloseConnection closes a specific connection
func (cm *ConnectionManager) CloseConnection(hostID string) error {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	if conn, exists := cm.connections[hostID]; exists {
		err := conn.Close()
		delete(cm.connections, hostID)
		return err
	}

	// Fallback: try close by host or substring match
	for key, conn := range cm.connections {
		if conn.host == hostID || strings.Contains(key, "@"+hostID+":") {
			err := conn.Close()
			delete(cm.connections, key)
			return err
		}
	}

	return fmt.Errorf("WinRM connection not found: %s", hostID)
}

// CloseAll closes all connections
func (cm *ConnectionManager) CloseAll() error {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	var lastErr error
	for key, conn := range cm.connections {
		if err := conn.Close(); err != nil {
			lastErr = err
			cm.logger.Error("Failed to close WinRM connection", "key", key, "error", err)
		}
		delete(cm.connections, key)
	}

	return lastErr
}

// Type returns the connector type
func (cm *ConnectionManager) Type() connector.ConnectionType {
	return connector.ConnectionTypeWinRM
}

// ExecuteCommand executes a command on the remote Windows host
func (c *Connection) ExecuteCommand(ctx context.Context, command string) (*connector.CommandResult, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	c.logger.Debug("Executing WinRM command", "host", c.host, "command", command)

	var stdOut, stdErr strings.Builder
	exitCode, err := c.client.RunWithContext(ctx, command, &stdOut, &stdErr)

	if err != nil && exitCode == 0 {
		return nil, fmt.Errorf("WinRM command execution failed: %w", err)
	}

	return &connector.CommandResult{
		Stdout:   stdOut.String(),
		Stderr:   stdErr.String(),
		ExitCode: exitCode,
	}, nil
}

// ExecuteEscalatedCommand executes a command with privilege escalation
func (c *Connection) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	// WinRM sessions usually run with the privileges of the connected user.
	// If the user has Administrative privileges, they are applied.
	// "sudo" concept doesn't map 1:1. "RunAs" is possible but complex remotely without CredSSP/Kerberos delegation sometimes.
	// For now, we pass through to ExecuteCommand, assuming the user is already privileged.

	if config.Method != "" && config.Method != "sudo" && config.Method != "runas" {
		c.logger.Debug("Ignoring unsupported escalation method for WinRM", "method", config.Method)
	}

	return c.ExecuteCommand(ctx, command)
}

// Close closes the WinRM connection
func (c *Connection) Close() error {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	c.logger.Debug("WinRM connection closed", "host", c.host)
	return nil // WinRM client doesn't need explicit close usually, it communicates per command
}

// Host returns the host identifier
func (c *Connection) Host() string {
	return c.host
}

// User returns the username
func (c *Connection) User() string {
	return c.user
}

// Password returns the password
func (c *Connection) Password() string {
	return c.password
}

// Port returns the port
func (c *Connection) Port() int {
	return c.port
}

// IsAlive checks if the connection is still active
func (c *Connection) IsAlive() bool {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	return true // Keep it true to save roundtrips or assume it reconnects per command
}

func (c *Connection) buildCopyFilePowerShellScript(localPath, remotePath string) (string, error) {
	absSrc, err := filepath.Abs(localPath)
	if err != nil {
		return "", fmt.Errorf("failed to get absolute path of source: %w", err)
	}

	escape := func(s string) string {
		return strings.ReplaceAll(s, "'", "''")
	}

	sessionOpts := ""
	if c.useHTTPS {
		sessionOpts += "-UseSSL "
	}
	if c.insecure {
		sessionOpts += "-SessionOption (New-PSSessionOption -SkipCACheck -SkipCNCheck) "
	}

	script := fmt.Sprintf(`
$p = ConvertTo-SecureString '%s' -AsPlainText -Force
$c = New-Object Management.Automation.PSCredential ('%s', $p)
$s = New-PSSession -ComputerName '%s' -Port %d -Credential $c %s
try {
    Copy-Item -Path '%s' -Destination '%s' -ToSession $s -Force -Recurse
} finally {
    Remove-PSSession $s
}
`, escape(c.password), escape(c.user), escape(c.host), c.port, sessionOpts, escape(absSrc), escape(remotePath))

	return script, nil
}

// CopyFile copies a file to the remote Windows host
func (c *Connection) CopyFile(ctx context.Context, localPath, remotePath string, mode os.FileMode) error {
	// Use PowerShell Copy-Item -ToSession as recommended
	// We need to construct a PowerShell script to run locally that establishes a session
	// and copies the file.

	psScript, err := c.buildCopyFilePowerShellScript(localPath, remotePath)
	if err != nil {
		return err
	}

	// Determine if we should use 'pwsh' (Core) or 'powershell' (Windows)
	shellBin := "powershell"
	if _, err := exec.LookPath("pwsh"); err == nil {
		shellBin = "pwsh"
	}

	cmd := exec.CommandContext(ctx, shellBin, "-NoProfile", "-NonInteractive", "-Command", psScript)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("PowerShell transfer failed: %w. Output: %s", err, string(output))
	}

	return nil
}

// CleanupConnections closes idle connections
func (cm *ConnectionManager) CleanupConnections() {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	cutoff := time.Now().Add(-cm.keepAlive)

	for key, conn := range cm.connections {
		conn.mutex.RLock()
		if conn.lastUsed.Before(cutoff) {
			conn.mutex.RUnlock()
			conn.Close()
			delete(cm.connections, key)
			cm.logger.Debug("Closed idle WinRM connection", "key", key)
		} else {
			conn.mutex.RUnlock()
		}
	}
}

// NewWinRMManager creates a new WinRM connection manager that implements connector.Manager
func NewWinRMManager(logger logger.Logger) connector.Manager {
	return NewConnectionManager(logger)
}

// NewWinRMManagerWithConfig creates a new WinRM connection manager with custom config
func NewWinRMManagerWithConfig(logger logger.Logger, timeout, keepAlive time.Duration) connector.Manager {
	return NewConnectionManagerWithConfig(logger, timeout, keepAlive)
}
