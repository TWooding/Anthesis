package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/term"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// Connection represents an SSH connection to a host
type Connection struct {
	host         string
	port         int
	user         string
	password     string
	client       *ssh.Client
	jumpClients  []*ssh.Client
	config       *ssh.ClientConfig
	agentConn    net.Conn
	done         chan struct{}
	closed       bool
	mutex        sync.RWMutex
	logger       logger.Logger
	sudoChecked  bool
	sudoNoPasswd bool
}

// ConnectionManager manages SSH connections with connection pooling
type ConnectionManager struct {
	connections map[string]*Connection
	mutex       sync.RWMutex
	logger      logger.Logger
	timeout     time.Duration
	keepAlive   time.Duration
	interactive bool
}

// Ensure Connection implements connector.Connection interface
var _ connector.Connection = (*Connection)(nil)

// ConnectionConfig holds SSH connection configuration
type ConnectionConfig struct {
	HostID          string
	Host            string
	Port            int
	User            string
	Password        string
	PrivateKeyPath  string
	PrivateKeyData  []byte
	Timeout         time.Duration
	HostKeyCallback ssh.HostKeyCallback
	Insecure        bool
	UseAgent        bool
	AuthMethod      string
	SSHJump         []connector.SSHHopConfig
}

// NewConnectionManagerWithConfigAndInteractive creates a new SSH connection manager with custom config and interactive flag.
// The manager registers itself so interrupt cleanup can reach every live
// manager via CloseAllRegistered; the library installs no signal handlers.
func NewConnectionManagerWithConfigAndInteractive(logger logger.Logger, timeout, keepAlive time.Duration, interactive bool) *ConnectionManager {
	manager := &ConnectionManager{
		connections: make(map[string]*Connection),
		logger:      logger,
		timeout:     timeout,
		keepAlive:   keepAlive,
		interactive: interactive,
	}
	manager.register()

	return manager
}

// dialSSHAgent connects to the local ssh-agent socket.
// shortcut: dials SSH_AUTH_SOCK as a unix socket, add Windows named-pipe support if running ssh-agent on Windows.
func dialSSHAgent() (net.Conn, error) {
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, fmt.Errorf("SSH_AUTH_SOCK is not set")
	}
	return net.Dial("unix", sock)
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
		if config.Insecure {
			sshConfig.HostKeyCallback = ssh.InsecureIgnoreHostKey()
			cm.logger.Warn("Using insecure SSH host key validation", "host", config.Host)
		} else {
			knownHostsPath, err := defaultKnownHostsPath()
			if err != nil {
				return nil, err
			}
			sshConfig.HostKeyCallback, err = newHostKeyCallback(cm.logger, knownHostsPath)
			if err != nil {
				return nil, err
			}
		}
	}

	// Set up authentication methods
	var authMethods []ssh.AuthMethod

	// SSH Agent authentication. The agent socket is kept open for the
	// lifetime of the connection (the auth callback is also reused by
	// reconnects) and closed in Connection.Close; on error paths below it is
	// closed before returning.
	var agentConn net.Conn
	var agentErr error
	if config.UseAgent || strings.EqualFold(config.AuthMethod, "agent") {
		if ac, dialErr := dialSSHAgent(); dialErr == nil {
			agentConn = ac
			agentClient := agent.NewClient(agentConn)
			authMethods = append(authMethods, ssh.PublicKeysCallback(agentClient.Signers))
		} else {
			agentErr = dialErr
		}
	}
	closeAgentConn := func() {
		if agentConn != nil {
			_ = agentConn.Close()
		}
	}

	// Private key authentication
	if !strings.EqualFold(config.AuthMethod, "password") && config.PrivateKeyPath != "" {
		key, err := os.ReadFile(config.PrivateKeyPath)
		if err != nil {
			closeAgentConn()
			return nil, fmt.Errorf("failed to read private key: %w", err)
		}
		config.PrivateKeyData = key
	}

	if !strings.EqualFold(config.AuthMethod, "password") && len(config.PrivateKeyData) > 0 {
		signer, err := ssh.ParsePrivateKey(config.PrivateKeyData)
		if err != nil {
			closeAgentConn()
			return nil, fmt.Errorf("failed to parse private key: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}

	// Password authentication
	if config.Password != "" {
		// If both private key and password are provided, the server will try them in the order added to authMethods.
		// We already added public keys above, so password will be the fallback.
		authMethods = append(authMethods, ssh.Password(config.Password))

		// Add keyboard-interactive fallback which many modern Linux distributions require for password auth via PAM
		authMethods = append(authMethods, ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) (answers []string, err error) {
			answers = make([]string, len(questions))
			for i := range answers {
				answers[i] = config.Password
			}
			return answers, nil
		}))
	} else if cm.interactive {
		// Only add interactive password prompt when interactive mode is enabled
		authMethods = append(authMethods, ssh.PasswordCallback(func() (string, error) {
			fmt.Printf("SSH Password for %s@%s: ", config.User, config.Host)

			// Attempt to disable echo for password input
			password, err := readPasswordFromTerminal()
			if err != nil {
				// Fallback to regular input if terminal control fails
				var simplePassword string
				_, err := fmt.Scanln(&simplePassword)
				if err != nil {
					return "", fmt.Errorf("failed to read password: %w", err)
				}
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
						_, err := fmt.Scanln(&answer)
						if err != nil {
							return nil, fmt.Errorf("failed to read input: %w", err)
						}
						answers = append(answers, answer)
					} else {
						answers = append(answers, password)
					}
				} else {
					var answer string
					_, err := fmt.Scanln(&answer)
					if err != nil {
						return nil, fmt.Errorf("failed to read input: %w", err)
					}
					answers = append(answers, answer)
				}
			}

			return answers, nil
		}))
	}

	if len(authMethods) == 0 && agentErr != nil {
		closeAgentConn()
		return nil, fmt.Errorf("host %s requires ssh-agent auth, but agent is unavailable: %w", config.Host, agentErr)
	}

	sshConfig.Auth = authMethods

	var client *ssh.Client
	var jumpClients []*ssh.Client
	var err error

	if len(config.SSHJump) > 0 {
		client, jumpClients, err = cm.dialWithJump(config, sshConfig)
	} else {
		// Establish connection directly
		address := net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
		client, err = ssh.Dial("tcp", address, sshConfig)
	}

	if err != nil {
		closeAgentConn()
		return nil, fmt.Errorf("failed to dial SSH: %w", err)
	}

	conn := &Connection{
		host:        config.Host,
		port:        config.Port,
		user:        config.User,
		password:    config.Password,
		client:      client,
		jumpClients: jumpClients,
		config:      sshConfig,
		agentConn:   agentConn,
		done:        make(chan struct{}),
		logger:      cm.logger,
	}
	conn.startKeepAlive(cm.keepAlive)

	cm.logger.Debug("SSH connection established", "host", config.Host, "user", config.User)
	return conn, nil
}

func (cm *ConnectionManager) dialWithJump(config ConnectionConfig, finalConfig *ssh.ClientConfig) (*ssh.Client, []*ssh.Client, error) {
	if len(config.SSHJump) == 0 {
		return nil, nil, fmt.Errorf("no jump hosts provided")
	}

	var currentClient *ssh.Client
	var jumpClients []*ssh.Client
	closeJumps := func() {
		for i := len(jumpClients) - 1; i >= 0; i-- {
			_ = jumpClients[i].Close()
		}
	}

	var agentConn net.Conn
	defer func() {
		if agentConn != nil {
			_ = agentConn.Close()
		}
	}()

	for i, jump := range config.SSHJump {
		jumpSshConfig := &ssh.ClientConfig{
			User:            jump.User,
			Timeout:         config.Timeout,
			HostKeyCallback: finalConfig.HostKeyCallback, // Use the same callback logic as the final host
		}

		if jumpSshConfig.Timeout == 0 {
			jumpSshConfig.Timeout = cm.timeout
		}

		var jumpAuths []ssh.AuthMethod
		var agentErr error
		if jump.UseAgent || strings.EqualFold(jump.AuthMethod, "agent") {
			if agentConn == nil {
				agentConn, agentErr = dialSSHAgent()
			}
			if agentConn != nil {
				jumpAuths = append(jumpAuths, ssh.PublicKeysCallback(agent.NewClient(agentConn).Signers))
			}
		}

		// If private key is configured, it must load: silently degrading to
		// password auth would connect with weaker credentials than configured.
		if !strings.EqualFold(jump.AuthMethod, "password") {
			if jump.PrivateKeyPath != "" {
				keyData, err := os.ReadFile(jump.PrivateKeyPath)
				if err != nil {
					closeJumps()
					return nil, nil, fmt.Errorf("failed to read jump host private key for %s: %w", jump.Host, err)
				}
				signer, err := ssh.ParsePrivateKey(keyData)
				if err != nil {
					closeJumps()
					return nil, nil, fmt.Errorf("failed to parse jump host private key for %s: %w", jump.Host, err)
				}
				jumpAuths = append(jumpAuths, ssh.PublicKeys(signer))
			} else if len(jump.PrivateKeyData) > 0 {
				signer, err := ssh.ParsePrivateKey(jump.PrivateKeyData)
				if err != nil {
					closeJumps()
					return nil, nil, fmt.Errorf("failed to parse jump host private key data for %s: %w", jump.Host, err)
				}
				jumpAuths = append(jumpAuths, ssh.PublicKeys(signer))
			}
		}

		if jump.Password != "" {
			jumpAuths = append(jumpAuths, ssh.Password(jump.Password))
		}
		if len(jumpAuths) == 0 && agentErr != nil {
			closeJumps()
			return nil, nil, fmt.Errorf("jump host %s requires ssh-agent auth, but agent is unavailable: %w", jump.Host, agentErr)
		}

		jumpSshConfig.Auth = jumpAuths
		jumpAddr := net.JoinHostPort(jump.Host, strconv.Itoa(jump.Port))

		if i == 0 {
			// First jump connects via internet/LAN
			c, err := ssh.Dial("tcp", jumpAddr, jumpSshConfig)
			if err != nil {
				closeJumps()
				return nil, nil, fmt.Errorf("failed to dial first jump host %s: %w", jump.Host, err)
			}
			currentClient = c
		} else {
			// Subsequent jumps dial through previous client
			conn, err := currentClient.Dial("tcp", jumpAddr)
			if err != nil {
				closeJumps()
				return nil, nil, fmt.Errorf("failed to dial intermediate jump host %s: %w", jump.Host, err)
			}

			c, chans, reqs, err := ssh.NewClientConn(conn, jumpAddr, jumpSshConfig)
			if err != nil {
				_ = conn.Close()
				closeJumps()
				return nil, nil, fmt.Errorf("failed to create SSH client for jump host %s: %w", jump.Host, err)
			}
			currentClient = ssh.NewClient(c, chans, reqs)
		}
		jumpClients = append(jumpClients, currentClient)
	}

	// Finally, dial the actual target through the last jump client
	targetAddr := net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
	finalConn, err := currentClient.Dial("tcp", targetAddr)
	if err != nil {
		closeJumps()
		return nil, nil, fmt.Errorf("failed to dial target host %s through jump hosts: %w", targetAddr, err)
	}

	c, chans, reqs, err := ssh.NewClientConn(finalConn, targetAddr, finalConfig)
	if err != nil {
		_ = finalConn.Close()
		closeJumps()
		return nil, nil, fmt.Errorf("failed to establish ssh connection for target host %s: %w", targetAddr, err)
	}
	return ssh.NewClient(c, chans, reqs), jumpClients, nil
}

// ExecuteCommand executes a command on the remote host
func (c *Connection) ExecuteCommand(ctx context.Context, command string) (*connector.CommandResult, error) {
	return c.executeCommandWithStdin(ctx, command, connector.StdinFromContext(ctx))
}

// newSession acquires a new SSH session from the underlying client, attempting
// a single reconnect if the client is nil or broken. Holds c.mutex only while
// inspecting/reconnecting c.client and opening the channel, never during I/O.
func (c *Connection) newSession() (*ssh.Session, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	if c.closed {
		return nil, fmt.Errorf("connection is closed")
	}

	if c.client == nil {
		c.logger.Debug("Connection is nil, attempting to reconnect", "host", c.host)
		if reconnectErr := c.reconnectLocked(); reconnectErr != nil {
			return nil, fmt.Errorf("connection is closed and failed to reconnect: %w", reconnectErr)
		}
	}

	session, err := c.client.NewSession()
	if err != nil {
		if shouldRetrySessionCreation(err) {
			c.logger.Debug("Session creation failed, retrying after reconnect", "host", c.host, "error", err)
			if reconnectErr := c.reconnectLocked(); reconnectErr == nil {
				session, err = c.client.NewSession()
			}
		}
		if err != nil {
			return nil, fmt.Errorf("failed to create session: %w", err)
		}
	}
	return session, nil
}

func (c *Connection) executeCommandWithStdin(ctx context.Context, command string, stdin []byte) (*connector.CommandResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("command execution interrupted: %w", err)
	}

	session, err := c.newSession()
	if err != nil {
		return nil, err
	}
	// Use a channel to handle command completion
	done := make(chan struct{})
	var result *connector.CommandResult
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

	startTime := time.Now()

	c.logger.Debug("Executing command", "host", c.host, "command_len", len(command))

	// Buffers (not pipes read one after the other) so both streams drain
	// concurrently: they share one SSH flow-control window, and an unread
	// stderr would stall stdout once the window fills.
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr

	// Start the command in a goroutine to be able to handle context cancellation
	go func() {
		defer close(done)

		if len(stdin) > 0 {
			if stdinPipe, err := session.StdinPipe(); err == nil {
				go func() {
					stdinPipe.Write(stdin)
					stdinPipe.Close()
				}()
			}
		}

		// Start the command
		if err := session.Start(command); err != nil {
			execErr = fmt.Errorf("failed to start command: %w", err)
			return
		}

		// Wait for command to complete (also waits for output copying)
		err := session.Wait()
		exitCode := 0
		if err != nil {
			if exitError, ok := err.(*ssh.ExitError); ok {
				exitCode = exitError.ExitStatus()
			} else {
				execErr = fmt.Errorf("command execution failed: %w", err)
				return
			}
		}

		result = &connector.CommandResult{
			ExitCode: exitCode,
			Stdout:   stdout.String(),
			Stderr:   stderr.String(),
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
		_ = session.Signal(ssh.SIGINT)

		// Give the remote process a brief grace period to handle the signal
		select {
		case <-done:
			// Process exited early gracefully
		case <-time.After(100 * time.Millisecond):
			// Process did not exit, proceed with forceful close
		}

		session.Close()

		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("command timed out after %s: %s", time.Since(startTime), command)
		}
		return nil, fmt.Errorf("command execution interrupted: %s", command)
	}
}

func shouldRetrySessionCreation(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, io.EOF) {
		return true
	}

	// String fallback: golang.org/x/crypto/ssh surfaces some broken-connection
	// failures from the channel/mux layer as freshly created errors that do
	// not wrap io.EOF or net.ErrClosed, so they cannot be matched with
	// errors.Is. Keep the substring check for those until the library wraps
	// its errors.
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "eof") || strings.Contains(lower, "closed network connection")
}

// reconnectLocked re-establishes the SSH client. Caller must hold c.mutex.
func (c *Connection) reconnectLocked() error {
	if c.config == nil {
		return fmt.Errorf("ssh config is missing")
	}

	if c.client != nil {
		_ = c.client.Close()
		c.client = nil
	}

	address := fmt.Sprintf("%s:%d", c.host, c.port)
	client, err := ssh.Dial("tcp", address, c.config)
	if err != nil {
		return fmt.Errorf("failed to reconnect SSH: %w", err)
	}

	c.client = client
	c.sudoChecked = false

	c.sudoNoPasswd = false

	return nil
}

// ExecuteEscalatedCommand executes a command on the remote host with privilege escalation
func (c *Connection) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	if connector.EscalationForbidden(ctx) {
		return nil, connector.ErrEscalationForbidden
	}

	if config.Method == "" {
		config.Method = "sudo"
	}

	// The step already runs as the requested user: no escalation needed.
	if config.User != "" && config.User == c.user {
		return c.ExecuteCommand(ctx, command)
	}

	// If no explicit sudo password
	// is passed, fall back to the SSH login password when available.
	if strings.TrimSpace(config.Password) == "" {
		config.Password = strings.TrimSpace(c.password)
	}

	if config.Method != "sudo" {
		return nil, fmt.Errorf("ssh connector only supports sudo escalation, got: %s", config.Method)
	}

	sudoCmd := "sudo"
	if config.User != "" && config.User != "root" {
		if strings.ContainsAny(config.User, " \t\r\n;|&`$()<>'\"\\#*?[]{}") || strings.HasPrefix(config.User, "-") {
			return nil, fmt.Errorf("invalid escalation target user %q", config.User)
		}
		sudoCmd = fmt.Sprintf("sudo -u '%s'", config.User)
	}
	// Check if already root
	if c.user == "root" && (config.User == "" || config.User == "root") {
		return c.ExecuteCommand(ctx, command)
	}

	// Check local cache for NOPASSWD status
	// We need a lock for reading/writing sudoChecked/sudoNoPasswd
	c.mutex.Lock()
	checked := c.sudoChecked
	noPasswd := c.sudoNoPasswd
	c.mutex.Unlock()

	if noPasswd {
		res, err := c.ExecuteCommand(ctx, fmt.Sprintf("%s -n %s", sudoCmd, command))
		if err != nil {
			return nil, err
		}

		// If cached state is stale or policy changed, retry with password when available.
		if res.ExitCode != 0 && requiresSudoPassword(res) {
			c.mutex.Lock()
			c.sudoNoPasswd = false
			c.mutex.Unlock()
			if config.Password != "" {
				escalatedCmd := fmt.Sprintf("%s -S -p '' %s", sudoCmd, command)
				stdin := append([]byte(config.Password+"\n"), connector.StdinFromContext(ctx)...)
				return c.executeCommandWithStdin(ctx, escalatedCmd, stdin)
			}
		}

		return res, nil
	}

	if !checked {
		checkCtx, cancel := context.WithTimeout(connector.WithStdin(ctx, nil), 10*time.Second)
		// Run check
		res, err := c.ExecuteCommand(checkCtx, fmt.Sprintf("%s -n true 2>/dev/null && echo 'capable' || echo 'incapable'", sudoCmd))
		cancel()

		// Cache the outcome only when the probe succeeded: a failed probe
		// (timeout, broken connection) must not poison the cache.
		if err == nil {
			c.mutex.Lock()
			c.sudoChecked = true
			if strings.TrimSpace(res.Stdout) == "capable" {
				c.sudoNoPasswd = true
				c.mutex.Unlock()
				return c.ExecuteCommand(ctx, fmt.Sprintf("%s -n %s", sudoCmd, command))
			}
			c.mutex.Unlock()
		}
	}

	// Password required
	if config.Password == "" {
		return nil, fmt.Errorf("sudo password required but not provided")
	}

	escalatedCmd := fmt.Sprintf("%s -S -p '' %s", sudoCmd, command)

	// Execute with password (and any command stdin payload) provided via stdin
	stdin := append([]byte(config.Password+"\n"), connector.StdinFromContext(ctx)...)
	return c.executeCommandWithStdin(ctx, escalatedCmd, stdin)
}

func requiresSudoPassword(res *connector.CommandResult) bool {
	if res == nil {
		return false
	}

	combined := strings.ToLower(strings.TrimSpace(res.Stderr + "\n" + res.Stdout))
	return strings.Contains(combined, "a password is required") ||
		strings.Contains(combined, "no tty present") ||
		strings.Contains(combined, "no askpass program specified") ||
		strings.Contains(combined, "sorry, try again")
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
	return c.client != nil
}

// CopyFile copies a file to the remote host using SCP
func (c *Connection) CopyFile(ctx context.Context, localPath, remotePath string, mode os.FileMode) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("file transfer canceled: %w", err)
	}
	if !c.IsAlive() {
		return fmt.Errorf("connection is closed")
	}

	// Check if source is a directory
	info, err := os.Stat(localPath)
	if err != nil {
		return fmt.Errorf("failed to stat local path: %w", err)
	}

	if info.IsDir() {
		return c.copyDir(ctx, localPath, remotePath, mode)
	}

	// Create remote directory if needed (respecting ctx cancellation)
	remoteDir := path.Dir(remotePath)
	if remoteDir != "." {
		quotedRemoteDir := fmt.Sprintf("'%s'", strings.ReplaceAll(remoteDir, "'", "'\\''"))
		res, err := c.ExecuteCommand(ctx, fmt.Sprintf("mkdir -p %s", quotedRemoteDir))
		if err != nil {
			return fmt.Errorf("failed to create remote directory: %w", err)
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("failed to create remote directory: exit code %d, output: %s", res.ExitCode, res.Stderr+res.Stdout)
		}
	}

	// Properly quote the remote path for shell execution
	quotedRemotePath := fmt.Sprintf("'%s'", strings.ReplaceAll(remotePath, "'", "'\\''"))

	// Open local file for streaming
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("failed to open local file: %w", err)
	}
	defer f.Close()

	// Try using SCP first
	err = c.copyFileSCPStream(ctx, quotedRemotePath, remotePath, info.Size(), mode, f)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("file transfer interrupted: %w", ctx.Err())
		}
		// Check if it's a "command not found" error (exit status 127)
		var exitErr *ssh.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitStatus() == 127 {
			c.logger.Debug("SCP not available on remote host, falling back to cat", "host", c.host, "path", remotePath)
			if _, seekErr := f.Seek(0, 0); seekErr != nil {
				return fmt.Errorf("SCP failed and cannot reset file pointer for fallback: %w", seekErr)
			}
			if fallbackErr := c.copyFileCatStream(ctx, quotedRemotePath, mode, f); fallbackErr != nil {
				return fmt.Errorf("both SCP and fallback transfer failed. SCP: %v, Fallback: %w", err, fallbackErr)
			}
		} else {
			return fmt.Errorf("SCP failed: %w", err)
		}
	}

	c.logger.Debug("File copied", "local", localPath, "remote", remotePath, "host", c.host)
	return nil
}

// copyDir recursively copies a directory to the remote host
func (c *Connection) copyDir(ctx context.Context, localPath, remotePath string, mode os.FileMode) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("directory transfer canceled: %w", err)
	}

	quotedRemotePath := fmt.Sprintf("'%s'", strings.ReplaceAll(remotePath, "'", "'\\''"))
	res, err := c.ExecuteCommand(ctx, fmt.Sprintf("mkdir -p %s", quotedRemotePath))
	if err != nil {
		return fmt.Errorf("failed to create remote directory: %w", err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("failed to create remote directory: exit code %d, output: %s", res.ExitCode, res.Stderr+res.Stdout)
	}

	entries, err := os.ReadDir(localPath)
	if err != nil {
		return fmt.Errorf("failed to read local directory: %w", err)
	}

	for _, entry := range entries {
		src := path.Join(localPath, entry.Name())
		dest := path.Join(remotePath, entry.Name())
		if subErr := c.CopyFile(ctx, src, dest, mode); subErr != nil {
			return subErr
		}
	}

	return nil
}

// copyFileSCPStream implements file transfer using the SCP protocol with streaming
func (c *Connection) copyFileSCPStream(ctx context.Context, quotedPath, remotePath string, size int64, mode os.FileMode, data io.Reader) error {
	session, err := c.newSession()
	if err != nil {
		return err
	}
	defer session.Close()

	scpCommand := fmt.Sprintf("scp -t %s", quotedPath)
	stdin, err := session.StdinPipe()
	if err != nil {
		return fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	if err := session.Start(scpCommand); err != nil {
		return fmt.Errorf("failed to start SCP: %w", err)
	}

	done := make(chan error, 1)
	go func() {
		header := fmt.Sprintf("C%04o %d %s\n", mode&0777, size, path.Base(remotePath))
		if _, err := stdin.Write([]byte(header)); err != nil {
			_ = stdin.Close()
			done <- fmt.Errorf("failed to write SCP header: %w", err)
			return
		}
		if _, err := io.Copy(stdin, data); err != nil {
			_ = stdin.Close()
			done <- fmt.Errorf("failed to write file data: %w", err)
			return
		}
		if _, err := stdin.Write([]byte{0}); err != nil {
			_ = stdin.Close()
			done <- fmt.Errorf("failed to write SCP termination: %w", err)
			return
		}
		_ = stdin.Close()
		done <- session.Wait()
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = stdin.Close()
		_ = session.Signal(ssh.SIGINT)
		_ = session.Close()
		return ctx.Err()
	}
}

// copyFileCatStream implements file transfer using cat and stdin redirection with streaming
func (c *Connection) copyFileCatStream(ctx context.Context, quotedPath string, mode os.FileMode, data io.Reader) error {
	session, err := c.newSession()
	if err != nil {
		return err
	}
	defer session.Close()

	stdin, err := session.StdinPipe()
	if err != nil {
		return fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	catCommand := fmt.Sprintf("cat > %s && chmod %04o %s", quotedPath, mode&0777, quotedPath)
	if err := session.Start(catCommand); err != nil {
		return fmt.Errorf("failed to start cat command: %w", err)
	}

	done := make(chan error, 1)
	go func() {
		if _, err := io.Copy(stdin, data); err != nil {
			_ = stdin.Close()
			done <- fmt.Errorf("failed to write file data: %w", err)
			return
		}
		_ = stdin.Close()
		done <- session.Wait()
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = stdin.Close()
		_ = session.Signal(ssh.SIGINT)
		_ = session.Close()
		return ctx.Err()
	}
}
// Close closes the SSH connection, stops its keepalive loop, and releases
// the ssh-agent socket if one was opened for this connection.
func (c *Connection) Close() error {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	if !c.closed {
		c.closed = true
		close(c.done)
	}

	if c.agentConn != nil {
		_ = c.agentConn.Close()
		c.agentConn = nil
	}

	var closeErr error
	if c.client != nil {
		closeErr = c.client.Close()
		c.client = nil
	}
	for i := len(c.jumpClients) - 1; i >= 0; i-- {
		_ = c.jumpClients[i].Close()
	}
	c.jumpClients = nil

	return closeErr
}

// startKeepAlive periodically sends the keepalive@openssh.com global request
// so NAT/firewall state does not time out an idle connection. The loop stops
// when the connection is closed and picks up reconnected clients on each tick.
func (c *Connection) startKeepAlive(interval time.Duration) {
	if interval <= 0 {
		return
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-c.done:
				return
			case <-ticker.C:
				c.mutex.RLock()
				client := c.client
				c.mutex.RUnlock()
				if client == nil {
					continue
				}
				if _, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
					c.logger.Debug("SSH keepalive request failed", "host", c.host, "error", err)
				}
			}
		}
	}()
}

// readPasswordFromTerminal reads a password from the terminal without echoing
func readPasswordFromTerminal() (string, error) {
	// Get the file descriptor for stdin
	fd := int(os.Stdin.Fd())

	// Read the password without echoing to the screen
	password, err := term.ReadPassword(fd)
	if err != nil {
		return "", err
	}

	// Print a newline after the password input (since ReadPassword doesn't add one)
	fmt.Println()

	return string(password), nil
}
