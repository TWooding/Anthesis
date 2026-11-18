package connector

import (
	"context"
	"errors"
	"os"
	"time"
)

// ErrConnectionNotFound is returned when a pooled connection for the requested
// host does not exist. Producers wrap it with %w; callers use errors.Is.
var ErrConnectionNotFound = errors.New("connection not found")

// ConnectionType represents the type of connection (SSH, WinRM, etc.)
type ConnectionType string

const (
	ConnectionTypeSSH   ConnectionType = "ssh"
	ConnectionTypeWinRM ConnectionType = "winrm"
	ConnectionTypeLocal ConnectionType = "local"
)

// CommandResult holds the result of a command execution
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Duration time.Duration
}

// EscalationConfig holds configuration for privilege escalation
type EscalationConfig struct {
	Method   string // e.g. "sudo", "su", "doas"
	User     string // e.g. "root" (default)
	Password string // Password for escalation
}

// ErrEscalationForbidden is returned by ExecuteEscalatedCommand when the
// current step forbids privilege escalation (as: none). Producers return it
// unchanged; callers can match it with errors.Is.
var ErrEscalationForbidden = errors.New("privilege escalation is forbidden for this step (as: none)")

type escalationContextKey struct{}

// WithEscalation attaches the resolved step escalation config to ctx.
//
// A nil cfg marks the step as escalation-forbidden (as: none): every
// ExecuteEscalatedCommand implementation must refuse to run and return
// ErrEscalationForbidden.
func WithEscalation(ctx context.Context, cfg *EscalationConfig) context.Context {
	if ctx == nil {
		// Tolerate nil contexts: some callers (e.g. plan previews) invoke the
		// executor without one.
		ctx = context.Background()
	}
	return context.WithValue(ctx, escalationContextKey{}, cfg)
}

// EscalationFromContext returns the escalation config attached to the context
// by WithEscalation. present is false when no escalation context was declared.
func EscalationFromContext(ctx context.Context) (cfg *EscalationConfig, present bool) {
	cfg, ok := ctx.Value(escalationContextKey{}).(*EscalationConfig)
	return cfg, ok
}

// EscalationForbidden reports whether the context forbids privilege escalation
// for the current step (as: none).
func EscalationForbidden(ctx context.Context) bool {
	cfg, ok := EscalationFromContext(ctx)
	return ok && cfg == nil
}

// checkEscalationForbidden returns ErrEscalationForbidden when the current
// step forbids escalation. Used by in-package ExecuteEscalatedCommand
// implementations as the first guard.
func checkEscalationForbidden(ctx context.Context) error {
	if EscalationForbidden(ctx) {
		return ErrEscalationForbidden
	}
	return nil
}

type stdinContextKey struct{}

// WithStdin attaches stdin bytes to ctx for the next ExecuteCommand or
// ExecuteEscalatedCommand call. Used to deliver secrets (such as shell
// environment variables) over stdin rather than argv so they never appear in
// /proc/<pid>/cmdline or ps on the target host.
func WithStdin(ctx context.Context, stdin []byte) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, stdinContextKey{}, stdin)
}

// StdinFromContext returns any stdin payload attached to ctx by WithStdin.
func StdinFromContext(ctx context.Context) []byte {
	if ctx == nil {
		return nil
	}
	b, _ := ctx.Value(stdinContextKey{}).([]byte)
	return b
}

// Connection represents a connection to a remote host
// This interface abstracts away the underlying protocol (SSH, WinRM, etc.)
type Connection interface {
	// ExecuteCommand executes a command on the remote host
	ExecuteCommand(ctx context.Context, command string) (*CommandResult, error)

	// ExecuteEscalatedCommand executes a command with privilege escalation
	ExecuteEscalatedCommand(ctx context.Context, command string, config EscalationConfig) (*CommandResult, error)

	// Close closes the connection
	Close() error

	// Host returns the host identifier
	Host() string

	// User returns the username
	User() string

	// CopyFile copies a local file to the remote host
	CopyFile(ctx context.Context, localPath string, remotePath string, mode os.FileMode) error

	// IsAlive checks if the connection is still active
	IsAlive() bool
}

// SSHHopConfig holds configuration for one intermediate SSH jump host
type SSHHopConfig struct {
	Host           string
	Port           int
	User           string
	Password       string
	PrivateKeyPath string
	PrivateKeyData []byte
	UseAgent       bool
	AuthMethod     string
}

// ConnectionConfig holds generic connection configuration
type ConnectionConfig struct {
	// Common fields
	HostID        string
	Host          string
	Port          int
	User          string
	Password      string
	Timeout       time.Duration
	ConnectorType ConnectionType

	// SSH-specific fields
	PrivateKeyPath string
	PrivateKeyData []byte
	UseAgent       bool
	AuthMethod     string
	SSHJump        []SSHHopConfig

	// WinRM-specific fields
	UseHTTPS bool
	Insecure bool
	CACert   string
	Cert     string
	Key      string

	// Additional metadata
	Metadata map[string]any
}

// Manager manages connections to remote hosts with connection pooling
// This interface abstracts away the underlying protocol (SSH, WinRM, etc.)
type Manager interface {
	// Connect establishes a connection to a host
	Connect(ctx context.Context, config ConnectionConfig) (Connection, error)

	// GetConnection retrieves an existing connection by host ID
	GetConnection(hostID string) (Connection, error)

	// CloseConnection closes a specific connection
	CloseConnection(hostID string) error

	// CloseAll closes all connections
	CloseAll() error

	// Type returns the connector type this manager handles
	Type() ConnectionType
}
