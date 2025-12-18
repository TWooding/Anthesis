package ssh

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/term"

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
	return NewConnectionManagerWithConfig(logger, 30*time.Second, 300*time.Second) // Default values
}

// NewConnectionManagerWithConfig creates a new SSH connection manager with custom config
func NewConnectionManagerWithConfig(logger logger.Logger, timeout, keepAlive time.Duration) *ConnectionManager {
	manager := &ConnectionManager{
		connections: make(map[string]*Connection),
		logger:      logger,
		timeout:     timeout,
		keepAlive:   keepAlive,
	}

	// Initialize and start the signal handler
	signalHandler := GetGlobalSignalHandler(manager)
	signalHandler.Start()

	return manager
}

// Connect establishes an SSH connection to a host
func (cm *ConnectionManager) Connect(ctx context.Context, config ConnectionConfig) (*Connection, error) {
	key := fmt.Sprintf("%s@%s:%d", config.User, config.Host, config.Port)
	cm.logger.Debug("Connecting to SSH", "key", key, "host", config.Host, "user", config.User)

	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	// Check if we already have a connection
	if conn, exists := cm.connections[key]; exists {
		conn.mutex.RLock()
		if conn.client != nil {
			conn.lastUsed = time.Now()
			conn.mutex.RUnlock()
			cm.logger.Debug("Reusing existing SSH connection", "key", key)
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
	cm.logger.Debug("SSH connection stored", "key", key, "total_connections", len(cm.connections))
	return conn, nil
}

// GetConnection retrieves an existing connection by host ID
func (cm *ConnectionManager) GetConnection(hostID string) (*Connection, error) {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()

	// Log all available connections for debugging
	cm.logger.Debug("Looking for connection", "hostID", hostID)
	for key, _ := range cm.connections {
		cm.logger.Debug("Available connection", "key", key)
	}

	// First try exact match on key
	if conn, exists := cm.connections[hostID]; exists {
		cm.logger.Debug("Found connection by exact key match", "key", hostID)
		return conn, nil
	}

	// Check if we have any connections at all
	if len(cm.connections) == 0 {
		return nil, fmt.Errorf("no connections available in connection manager")
	}

	// If we only have one connection and it's likely the one we need, just return it
	if len(cm.connections) == 1 {
		for _, conn := range cm.connections {
			cm.logger.Debug("Only one connection exists, returning it", "host", conn.host)
			return conn, nil
		}
	}

	// Try looking up by host instead of full key
	for key, conn := range cm.connections {
		if conn.host == hostID {
			cm.logger.Debug("Found connection by host match", "key", key, "host", hostID)
			return conn, nil
		}

		// Try as substring of key (user@hostID:port)
		if strings.Contains(key, "@"+hostID+":") {
			cm.logger.Debug("Found connection by substring match", "key", key, "hostID", hostID)
			return conn, nil
		}
	}

	// Log all available connections for debugging errors
	keys := make([]string, 0, len(cm.connections))
	for key := range cm.connections {
		keys = append(keys, key)
	}
	return nil, fmt.Errorf("no connection found for host: %s (available connections: %v)", hostID, keys)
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
	} else {
		// Add password auth that prompts user when no password is provided
		authMethods = append(authMethods, ssh.PasswordCallback(func() (string, error) {
			fmt.Printf("SSH Password for %s@%s: ", config.User, config.Host)

			// Attempt to disable echo for password input
			password, err := readPasswordFromTerminal()
			if err != nil {
				// Fallback to regular input if terminal control fails
				var simplePassword string
				fmt.Scanln(&simplePassword)
				return simplePassword, nil
			}

			return password, nil
		}))

		// Also add keyboard-interactive auth for servers that require it
		authMethods = append(authMethods, ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			// Handle interactive authentication
			if len(questions) == 0 {
				return []string{}, nil
			}

			answers := make([]string, 0, len(questions))
			for i, question := range questions {
				fmt.Printf("%s: ", question)

				if !echos[i] { // Don't echo (for passwords)
					password, err := readPasswordFromTerminal()
					if err != nil {
						var answer string
						fmt.Scanln(&answer)
						answers = append(answers, answer)
					} else {
						answers = append(answers, password)
					}
				} else {
					var answer string
					fmt.Scanln(&answer)
					answers = append(answers, answer)
				}
			}

			return answers, nil
		}))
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

	cm.logger.Debug("SSH connection established", "host", config.Host, "user", config.User)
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

	// Use a channel to handle command completion
	done := make(chan struct{})
	var result *CommandResult
	var execErr error

	// Create a context with timeout if none was provided
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		// Default timeout of 5 minutes for commands
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}

	// Set up a cleanup function to make sure we close the session
	cleanup := func() {
		session.Close()
	}
	defer cleanup()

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

	// Start the command in a goroutine to be able to handle context cancellation
	go func() {
		defer close(done)

		// Start the command
		if err := session.Start(command); err != nil {
			execErr = fmt.Errorf("failed to start command: %w", err)
			return
		}

		// Read output
		stdoutData, err := io.ReadAll(stdout)
		if err != nil {
			execErr = fmt.Errorf("failed to read stdout: %w", err)
			return
		}

		stderrData, err := io.ReadAll(stderr)
		if err != nil {
			execErr = fmt.Errorf("failed to read stderr: %w", err)
			return
		}

		// Wait for command to complete
		err = session.Wait()
		exitCode := 0
		if err != nil {
			if exitError, ok := err.(*ssh.ExitError); ok {
				exitCode = exitError.ExitStatus()
			} else {
				execErr = fmt.Errorf("command execution failed: %w", err)
				return
			}
		}

		result = &CommandResult{
			ExitCode: exitCode,
			Stdout:   string(stdoutData),
			Stderr:   string(stderrData),
			Duration: time.Since(startTime),
		}
	}()

	// Wait for command completion or context cancellation
	select {
	case <-done:
		if execErr != nil {
			return nil, execErr
		}

		c.logger.Debug("Command completed",
			"host", c.host,
			"exitCode", result.ExitCode,
			"duration", result.Duration)

		return result, nil

	case <-ctx.Done():
		// Force session to close on timeout/cancellation
		session.Signal(ssh.SIGINT)
		time.Sleep(100 * time.Millisecond)
		session.Close()

		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("command timed out after %s: %s", time.Since(startTime), command)
		}
		return nil, fmt.Errorf("command execution interrupted: %s", command)
	}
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

// readPasswordFromTerminal reads a password from the terminal without echoing
func readPasswordFromTerminal() (string, error) {
	// Get the file descriptor for stdin
	fd := int(syscall.Stdin)

	// Read the password without echoing to the screen
	password, err := term.ReadPassword(fd)
	if err != nil {
		return "", err
	}

	// Print a newline after the password input (since ReadPassword doesn't add one)
	fmt.Println()

	return string(password), nil
}
