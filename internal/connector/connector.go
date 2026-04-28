package connector

import (
	"context"
	"os"
	"time"
)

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

	// IsAlive checks if the connection is still active

	// CopyFile copies a local file to the remote host
	CopyFile(ctx context.Context, localPath string, remotePath string, mode os.FileMode) error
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
	Metadata map[string]interface{}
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

// Factory creates connector managers based on connection type
type Factory interface {
	// CreateManager creates a connector manager for the given type
	CreateManager(connType ConnectionType) (Manager, error)

	// SupportedTypes returns all supported connector types
	SupportedTypes() []ConnectionType
}
