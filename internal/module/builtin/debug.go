package builtin

import (
	"context"
	"fmt"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
	module "github.com/twooding/anthesis/internal/module"
)

// DebugModule is a simple module for testing and debugging
type DebugModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// NewDebugModule creates a new debug module
func NewDebugModule(connManager connector.Manager, logger logger.Logger) *DebugModule {
	return &DebugModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (d *DebugModule) Name() string {
	return "debug"
}

func (d *DebugModule) Version() string {
	return "1.0.0"
}

func (d *DebugModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("invalid configuration type")
	}

	message, ok := configMap["message"].(string)
	if !ok {
		message = "Debug module executed"
	}

	// Print message on DEBUG level if logger is available
	if d.logger != nil {
		d.logger.Debug("Debug module execution", "message", message)
	}

	return &module.ApplyResult{
		Changed: false,
		Message: "Debug message printed to log",
		Changes: []string{},
		Details: configMap,
	}, nil
}

func (d *DebugModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	return &module.PlanResult{
		WillChange: false,
		Changes:    []string{"Debug module will output message"},
	}, nil
}

func (d *DebugModule) Validate(config any) error {
	_, ok := config.(map[string]interface{})
	if !ok {
		return fmt.Errorf("configuration must be a map")
	}

	return nil
}
