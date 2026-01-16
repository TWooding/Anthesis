package executor

import (
	"errors"
	"fmt"
)

// Error types for better error handling and debugging
var (
	ErrNoTargets        = errors.New("no valid targets found")
	ErrInvalidCondition = errors.New("invalid condition format")
	ErrVariableNotFound = errors.New("variable not found")
	ErrModuleNotFound   = errors.New("module not found")
	ErrConnectionFailed = errors.New("connection failed")
	ErrValidationFailed = errors.New("validation failed")
	ErrExecutionFailed  = errors.New("execution failed")
)

// ExecutionError wraps errors with context
type ExecutionError struct {
	Op      string
	Module  string
	Host    string
	Err     error
	Context map[string]interface{}
}

func (e *ExecutionError) Error() string {
	if len(e.Context) > 0 {
		return fmt.Sprintf("%s: %s (module: %s, host: %s, context: %v)",
			e.Op, e.Err, e.Module, e.Host, e.Context)
	}
	return fmt.Sprintf("%s: %s (module: %s, host: %s)",
		e.Op, e.Err, e.Module, e.Host)
}

func (e *ExecutionError) Unwrap() error {
	return e.Err
}

// NewExecutionError creates a new execution error
func NewExecutionError(op, module, host string, err error) *ExecutionError {
	return &ExecutionError{
		Op:     op,
		Module: module,
		Host:   host,
		Err:    err,
	}
}

// WithContext adds context to an execution error
func (e *ExecutionError) WithContext(key string, value interface{}) *ExecutionError {
	if e.Context == nil {
		e.Context = make(map[string]interface{})
	}
	e.Context[key] = value
	return e
}
