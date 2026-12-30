package winrm

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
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
	client   *winrm.Client
	mutex    sync.RWMutex
	logger   logger.Logger
}

// ConnectionManager manages WinRM connections with connection pooling
type ConnectionManager struct {
	connections map[string]*Connection
	mutex       sync.RWMutex
	logger      logger.Logger
	timeout     time.Duration
}

// Ensure Connection implements connector.Connection interface
var _ connector.Connection = (*Connection)(nil)

// Ensure ConnectionManager implements connector.Manager interface
var _ connector.Manager = (*ConnectionManager)(nil)

// NewConnectionManagerWithConfig creates a new WinRM connection manager with custom config.
// WinRM has no persistent session to keep alive (it issues per-command HTTP
// requests), so the keepAlive parameter is accepted but unused.
func NewConnectionManagerWithConfig(logger logger.Logger, timeout, keepAlive time.Duration) *ConnectionManager {
	return &ConnectionManager{
		connections: make(map[string]*Connection),
		logger:      logger,
		timeout:     timeout,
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
		return nil, fmt.Errorf("no WinRM connections available in connection manager: %w", connector.ErrConnectionNotFound)
	}

	// Try looking up by host instead of full key. Never fall back to an
	// unrelated connection: a host that failed to connect must not run on
	// another host's connection, which has a different user and machine.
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
	return nil, fmt.Errorf("%w for host: %s (available connections: %v)", connector.ErrConnectionNotFound, hostID, keys)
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

	return fmt.Errorf("WinRM %w: %s", connector.ErrConnectionNotFound, hostID)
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
	startTime := time.Now()
	c.mutex.Lock()
	defer c.mutex.Unlock()

	c.logger.Debug("Executing WinRM command", "host", c.host, "command_len", len(command))

	var stdOut, stdErr strings.Builder
	var exitCode int
	var err error

	if stdinBytes := connector.StdinFromContext(ctx); len(stdinBytes) > 0 {
		exitCode, err = c.client.RunWithContextWithInput(ctx, command, &stdOut, &stdErr, bytes.NewReader(stdinBytes))
	} else {
		exitCode, err = c.client.RunWithContext(ctx, command, &stdOut, &stdErr)
	}

	if err != nil && exitCode == 0 {
		return nil, fmt.Errorf("WinRM command execution failed: %w", err)
	}

	return &connector.CommandResult{
		Stdout:   stdOut.String(),
		Stderr:   stdErr.String(),
		ExitCode: exitCode,
		Duration: time.Since(startTime),
	}, nil
}

// ExecuteEscalatedCommand executes a command with privilege escalation
func (c *Connection) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	if connector.EscalationForbidden(ctx) {
		return nil, connector.ErrEscalationForbidden
	}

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

// encodePowerShellScript encodes a PowerShell script as UTF-16LE base64 for
// safe execution via `powershell -NoProfile -NonInteractive -EncodedCommand`
// inside WinRM's cmd.exe shell.
func encodePowerShellScript(script string) string {
	wrapped := "$ProgressPreference = 'SilentlyContinue'; " + script
	u16 := utf16.Encode([]rune(wrapped))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return "powershell -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(buf)
}

const winrmUploadChunkBytes = 48 * 1024 // 48 KiB raw -> 64 KiB base64 per stdin payload

// CopyFile copies a local file or directory to the remote Windows host directly
// over the existing WinRM HTTP session (without requiring local pwsh/powershell).
func (c *Connection) CopyFile(ctx context.Context, localPath, remotePath string, mode os.FileMode) error {
	info, err := os.Stat(localPath)
	if err != nil {
		return fmt.Errorf("failed to stat local path %s: %w", localPath, err)
	}

	if info.IsDir() {
		return c.copyDirOverWinRM(ctx, localPath, remotePath, mode)
	}
	return c.copySingleFileOverWinRM(ctx, localPath, remotePath)
}

func (c *Connection) copyDirOverWinRM(ctx context.Context, localDir, remoteDir string, mode os.FileMode) error {
	winDir := strings.ReplaceAll(remoteDir, "/", `\`)
	psDir := strings.ReplaceAll(winDir, "'", "''")
	mkdirCmd := encodePowerShellScript(fmt.Sprintf(`$ErrorActionPreference = 'Stop'; New-Item -ItemType Directory -Force -Path '%s' | Out-Null`, psDir))
	if res, err := c.ExecuteCommand(connector.WithStdin(ctx, nil), mkdirCmd); err != nil || res.ExitCode != 0 {
		return fmt.Errorf("failed to create remote directory %s: %v (%s)", remoteDir, err, getWinRMErr(res))
	}

	return filepath.WalkDir(localDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(localDir, path)
		if err != nil || rel == "." {
			return err
		}
		target := strings.TrimRight(winDir, `\/`) + `\` + strings.ReplaceAll(rel, "/", `\`)
		if d.IsDir() {
			psSub := strings.ReplaceAll(target, "'", "''")
			cmd := encodePowerShellScript(fmt.Sprintf(`$ErrorActionPreference = 'Stop'; New-Item -ItemType Directory -Force -Path '%s' | Out-Null`, psSub))
			if res, err := c.ExecuteCommand(connector.WithStdin(ctx, nil), cmd); err != nil || res.ExitCode != 0 {
				return fmt.Errorf("failed to create remote subdirectory %s: %v (%s)", target, err, getWinRMErr(res))
			}
			return nil
		}
		return c.copySingleFileOverWinRM(ctx, path, target)
	})
}

func (c *Connection) copySingleFileOverWinRM(ctx context.Context, localPath, remotePath string) error {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return fmt.Errorf("failed to read local file %s: %w", localPath, err)
	}

	winDest := strings.ReplaceAll(remotePath, "/", `\`)
	psDest := strings.ReplaceAll(winDest, "'", "''")

	// Small/medium files (<= 48 KiB): write atomically in a single WinRM round trip via stdin base64
	if len(data) <= winrmUploadChunkBytes {
		b64 := base64.StdEncoding.EncodeToString(data)
		script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$dest = '%s'
$parent = Split-Path -Parent $dest
if ($parent -and -not (Test-Path -LiteralPath $parent)) { New-Item -ItemType Directory -Force -Path $parent | Out-Null }
$b64 = [Console]::In.ReadToEnd().Trim()
$bytes = if ($b64.Length -gt 0) { [Convert]::FromBase64String($b64) } else { [byte[]]@() }
[System.IO.File]::WriteAllBytes($dest, $bytes)`, psDest)
		res, err := c.ExecuteCommand(connector.WithStdin(ctx, []byte(b64)), encodePowerShellScript(script))
		if err != nil || res.ExitCode != 0 {
			return fmt.Errorf("WinRM file transfer to %s failed: %v (%s)", remotePath, err, getWinRMErr(res))
		}
		return nil
	}

	// Large files: stream chunks to a temporary file then move into place
	tmpDest := winDest + fmt.Sprintf(".anthesis-tmp-%d", time.Now().UnixNano())
	psTmp := strings.ReplaceAll(tmpDest, "'", "''")
	initScript := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$dest = '%s'
$parent = Split-Path -Parent $dest
if ($parent -and -not (Test-Path -LiteralPath $parent)) { New-Item -ItemType Directory -Force -Path $parent | Out-Null }
[System.IO.File]::WriteAllBytes('%s', [byte[]]@())`, psDest, psTmp)
	if res, err := c.ExecuteCommand(connector.WithStdin(ctx, nil), encodePowerShellScript(initScript)); err != nil || res.ExitCode != 0 {
		return fmt.Errorf("WinRM transfer init for %s failed: %v (%s)", remotePath, err, getWinRMErr(res))
	}

	appendCmd := encodePowerShellScript(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$b64 = [Console]::In.ReadToEnd().Trim()
if ($b64.Length -gt 0) {
    $bytes = [Convert]::FromBase64String($b64)
    $fs = [System.IO.File]::Open('%s', [System.IO.FileMode]::Append, [System.IO.FileAccess]::Write)
    try { $fs.Write($bytes, 0, $bytes.Length) } finally { $fs.Close() }
}`, psTmp))

	for offset := 0; offset < len(data); offset += winrmUploadChunkBytes {
		end := min(offset+winrmUploadChunkBytes, len(data))
		chunkB64 := base64.StdEncoding.EncodeToString(data[offset:end])
		if res, err := c.ExecuteCommand(connector.WithStdin(ctx, []byte(chunkB64)), appendCmd); err != nil || res.ExitCode != 0 {
			cleanup := encodePowerShellScript(fmt.Sprintf(`Remove-Item -LiteralPath '%s' -Force -ErrorAction SilentlyContinue`, psTmp))
			_, _ = c.ExecuteCommand(connector.WithStdin(ctx, nil), cleanup)
			return fmt.Errorf("WinRM chunk upload to %s failed: %v (%s)", remotePath, err, getWinRMErr(res))
		}
	}

	finalizeCmd := encodePowerShellScript(fmt.Sprintf(`$ErrorActionPreference = 'Stop'; Move-Item -LiteralPath '%s' -Destination '%s' -Force`, psTmp, psDest))
	if res, err := c.ExecuteCommand(connector.WithStdin(ctx, nil), finalizeCmd); err != nil || res.ExitCode != 0 {
		cleanup := encodePowerShellScript(fmt.Sprintf(`Remove-Item -LiteralPath '%s' -Force -ErrorAction SilentlyContinue`, psTmp))
		_, _ = c.ExecuteCommand(connector.WithStdin(ctx, nil), cleanup)
		return fmt.Errorf("WinRM finalize move to %s failed: %v (%s)", remotePath, err, getWinRMErr(res))
	}
	return nil
}

func getWinRMErr(res *connector.CommandResult) string {
	if res == nil {
		return "no response"
	}
	msg := strings.TrimSpace(res.Stderr)
	if msg == "" {
		msg = strings.TrimSpace(res.Stdout)
	}
	return fmt.Sprintf("exit %d: %s", res.ExitCode, msg)
}
