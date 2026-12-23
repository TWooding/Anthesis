package builtin

import (
	"context"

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

func (d *DebugModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"message"},
	}
}

func (d *DebugModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	configMap, err := module.ValidateConfigMap("debug", config)
	if err != nil {
		return nil, err
	}

	message, err := module.ParseOptionalStringField("debug", configMap, "message")
	if err != nil {
		return nil, err
	}
	if message == "" {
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
	cfgMap, err := module.ValidateConfigMap("debug", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("debug", cfgMap, d.ConfigSchema()); err != nil {
		return err
	}
	if _, err := module.ParseOptionalStringField("debug", cfgMap, "message"); err != nil {
		return err
	}
	return nil
}
