package ssh

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/twooding/anthesis/internal/logger"
)

// Connection represents an SSH connection to a host
type Connection struct {
	host     string
	port     int
	user     string
	client   *ssh.Client
	config   *ssh.ClientConfig
	lastUsed time.Time
	mutex    sync.RWMutex
	logger   logger.Logger
}

// ConnectionManager manages SSH connections with connection pooling
type ConnectionManager struct {
	connections map[string]*Connection
	mutex       sync.RWMutex
	logger      logger.Logger
	timeout     time.Duration
	keepAlive   time.Duration
}

// ConnectionConfig holds SSH connection configuration
type ConnectionConfig struct {
	Host            string
	Port            int
	User            string
	Password        string
	PrivateKeyPath  string
	PrivateKeyData  []byte
	Timeout         time.Duration
	HostKeyCallback ssh.HostKeyCallback
	UseAgent        bool
}

// CommandResult holds the result of a command execution
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Duration time.Duration
}

// NewConnectionManager creates a new SSH connection manager
func NewConnectionManager(logger logger.Logger) *ConnectionManager {
	return &ConnectionManager{
		connections: make(map[string]*Connection),
		logger:      logger,
		timeout:     30 * time.Second,
		keepAlive:   300 * time.Second, // 5 minutes
	}
}

// Connect establishes an SSH connection to a host
func (cm *ConnectionManager) Connect(ctx context.Context, config ConnectionConfig) (*Connection, error) {
	key := fmt.Sprintf("%s@%s:%d", config.User, config.Host, config.Port)

	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	// Check if we already have a connection
	if conn, exists := cm.connections[key]; exists {
		conn.mutex.RLock()
		if conn.client != nil {
			conn.lastUsed = time.Now()
			conn.mutex.RUnlock()
			return conn, nil
		}
		conn.mutex.RUnlock()
	}

	// Create new connection
	conn, err := cm.createConnection(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create SSH connection: %w", err)
	}

	cm.connections[key] = conn
	return conn, nil
}

// createConnection creates a new SSH connection
func (cm *ConnectionManager) createConnection(config ConnectionConfig) (*Connection, error) {
	sshConfig := &ssh.ClientConfig{
		User:            config.User,
		Timeout:         config.Timeout,
		HostKeyCallback: config.HostKeyCallback,
	}

	if sshConfig.Timeout == 0 {
		sshConfig.Timeout = cm.timeout
	}

	if sshConfig.HostKeyCallback == nil {
		sshConfig.HostKeyCallback = ssh.InsecureIgnoreHostKey() // TODO: Implement proper host key checking
	}

	// Set up authentication methods
	var authMethods []ssh.AuthMethod

	// SSH Agent authentication
	if config.UseAgent {
		if agentConn, err := net.Dial("unix", os.Getenv("SSH_AUTH_SOCK")); err == nil {
			agentClient := agent.NewClient(agentConn)
			authMethods = append(authMethods, ssh.PublicKeysCallback(agentClient.Signers))
		}
	}

	// Private key authentication
	if config.PrivateKeyPath != "" {
		key, err := os.ReadFile(config.PrivateKeyPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read private key: %w", err)
		}
		config.PrivateKeyData = key
	}

	if len(config.PrivateKeyData) > 0 {
		signer, err := ssh.ParsePrivateKey(config.PrivateKeyData)
		if err != nil {
			return nil, fmt.Errorf("failed to parse private key: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}

	// Password authentication
	if config.Password != "" {
		authMethods = append(authMethods, ssh.Password(config.Password))
	}

	sshConfig.Auth = authMethods

	// Establish connection
	address := fmt.Sprintf("%s:%d", config.Host, config.Port)
	client, err := ssh.Dial("tcp", address, sshConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to dial SSH: %w", err)
	}

	conn := &Connection{
		host:     config.Host,
		port:     config.Port,
		user:     config.User,
		client:   client,
		config:   sshConfig,
		lastUsed: time.Now(),
		logger:   cm.logger,
	}

	cm.logger.Info("SSH connection established", "host", config.Host, "user", config.User)
	return conn, nil
}

// ExecuteCommand executes a command on the remote host
func (c *Connection) ExecuteCommand(ctx context.Context, command string) (*CommandResult, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	if c.client == nil {
		return nil, fmt.Errorf("connection is closed")
	}

	session, err := c.client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	defer session.Close()

	c.lastUsed = time.Now()
	startTime := time.Now()

	c.logger.Debug("Executing command", "host", c.host, "command", command)

	// Set up pipes for stdout and stderr
	stdout, err := session.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stdout pipe: %w", err)
	}

	stderr, err := session.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stderr pipe: %w", err)
	}

	// Start the command
	if err := session.Start(command); err != nil {
		return nil, fmt.Errorf("failed to start command: %w", err)
	}

	// Read output
	stdoutData, err := io.ReadAll(stdout)
	if err != nil {
		return nil, fmt.Errorf("failed to read stdout: %w", err)
	}

	stderrData, err := io.ReadAll(stderr)
	if err != nil {
		return nil, fmt.Errorf("failed to read stderr: %w", err)
	}

	// Wait for command to complete
	err = session.Wait()
	exitCode := 0
	if err != nil {
		if exitError, ok := err.(*ssh.ExitError); ok {
			exitCode = exitError.ExitStatus()
		} else {
			return nil, fmt.Errorf("command execution failed: %w", err)
		}
	}

	result := &CommandResult{
		ExitCode: exitCode,
		Stdout:   string(stdoutData),
		Stderr:   string(stderrData),
		Duration: time.Since(startTime),
	}

	c.logger.Debug("Command completed",
		"host", c.host,
		"exitCode", exitCode,
		"duration", result.Duration)

	return result, nil
}

// CopyFile copies a file to the remote host using SCP
func (c *Connection) CopyFile(ctx context.Context, localPath, remotePath string, mode os.FileMode) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	if c.client == nil {
		return fmt.Errorf("connection is closed")
	}

	// Read local file
	data, err := os.ReadFile(localPath)
	if err != nil {
		return fmt.Errorf("failed to read local file: %w", err)
	}

	// Create remote directory if needed
	remoteDir := filepath.Dir(remotePath)
	if remoteDir != "." {
		_, err := c.ExecuteCommand(ctx, fmt.Sprintf("mkdir -p %s", remoteDir))
		if err != nil {
			return fmt.Errorf("failed to create remote directory: %w", err)
		}
	}

	// Use SCP to copy file
	session, err := c.client.NewSession()
	if err != nil {
		return fmt.Errorf("failed to create session: %w", err)
	}
	defer session.Close()

	// Set up SCP command
	scpCommand := fmt.Sprintf("scp -t %s", remotePath)

	stdin, err := session.StdinPipe()
	if err != nil {
		return fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	if err := session.Start(scpCommand); err != nil {
		return fmt.Errorf("failed to start SCP: %w", err)
	}

	// Send file header
	header := fmt.Sprintf("C%04o %d %s\n", mode, len(data), filepath.Base(remotePath))
	if _, err := stdin.Write([]byte(header)); err != nil {
		return fmt.Errorf("failed to write SCP header: %w", err)
	}

	// Send file data
	if _, err := stdin.Write(data); err != nil {
		return fmt.Errorf("failed to write file data: %w", err)
	}

	// Send termination
	if _, err := stdin.Write([]byte{0}); err != nil {
		return fmt.Errorf("failed to write SCP termination: %w", err)
	}

	stdin.Close()

	if err := session.Wait(); err != nil {
		return fmt.Errorf("SCP failed: %w", err)
	}

	c.lastUsed = time.Now()
	c.logger.Debug("File copied", "local", localPath, "remote", remotePath, "host", c.host)

	return nil
}

// Close closes the SSH connection
func (c *Connection) Close() error {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	if c.client != nil {
		err := c.client.Close()
		c.client = nil
		return err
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
			cm.logger.Debug("Closed idle SSH connection", "key", key)
		} else {
			conn.mutex.RUnlock()
		}
	}
}

// CloseAll closes all connections
func (cm *ConnectionManager) CloseAll() {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	for key, conn := range cm.connections {
		conn.Close()
		delete(cm.connections, key)
	}
}
