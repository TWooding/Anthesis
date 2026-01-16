package ssh

import (
	"errors"
	"fmt"
)

// SSH error types
var (
	ErrConnectionClosed     = errors.New("connection closed")
	ErrConnectionTimeout    = errors.New("connection timeout")
	ErrAuthenticationFailed = errors.New("authentication failed")
	ErrHostKeyMismatch      = errors.New("host key mismatch")
	ErrCommandFailed        = errors.New("command execution failed")
	ErrInvalidConfig        = errors.New("invalid connection configuration")
)

// ConnectionError wraps SSH connection errors with context
type ConnectionError struct {
	Host    string
	Port    int
	User    string
	Op      string
	Err     error
	Details map[string]interface{}
}

func (e *ConnectionError) Error() string {
	connStr := fmt.Sprintf("%s@%s:%d", e.User, e.Host, e.Port)
	if len(e.Details) > 0 {
		return fmt.Sprintf("%s failed for %s: %s (details: %v)",
			e.Op, connStr, e.Err, e.Details)
	}
	return fmt.Sprintf("%s failed for %s: %s", e.Op, connStr, e.Err)
}

func (e *ConnectionError) Unwrap() error {
	return e.Err
}

// NewConnectionError creates a new connection error
func NewConnectionError(host string, port int, user, op string, err error) *ConnectionError {
	return &ConnectionError{
		Host: host,
		Port: port,
		User: user,
		Op:   op,
		Err:  err,
	}
}

// WithDetail adds a detail to the error
func (e *ConnectionError) WithDetail(key string, value interface{}) *ConnectionError {
	if e.Details == nil {
		e.Details = make(map[string]interface{})
	}
	e.Details[key] = value
	return e
}

// CommandError wraps command execution errors
type CommandError struct {
	Command  string
	ExitCode int
	Stderr   string
	Err      error
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("command '%s' failed with exit code %d: %s (stderr: %s)",
		e.Command, e.ExitCode, e.Err, e.Stderr)
}

func (e *CommandError) Unwrap() error {
	return e.Err
}

// NewCommandError creates a new command error
func NewCommandError(command string, exitCode int, stderr string) *CommandError {
	return &CommandError{
		Command:  command,
		ExitCode: exitCode,
		Stderr:   stderr,
		Err:      ErrCommandFailed,
	}
}
