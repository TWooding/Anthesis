package module

import (
	"context"
	"fmt"
)

// DebugModule is a simple module for testing and debugging
type DebugModule struct{}

func (d *DebugModule) Name() string {
	return "debug"
}

func (d *DebugModule) Version() string {
	return "1.0.0"
}

func (d *DebugModule) Apply(ctx context.Context, config interface{}) (*ApplyResult, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("invalid configuration type")
	}

	message, ok := configMap["message"].(string)
	if !ok {
		message = "Debug module executed"
	}

	return &ApplyResult{
		Changed: false,
		Message: message,
		Details: configMap,
	}, nil
}

func (d *DebugModule) Plan(ctx context.Context, config interface{}) (*PlanResult, error) {
	return &PlanResult{
		WillChange: false,
		Changes:    []string{"Debug module will output message"},
	}, nil
}

func (d *DebugModule) Validate(config interface{}) error {
	_, ok := config.(map[string]interface{})
	if !ok {
		return fmt.Errorf("configuration must be a map")
	}

	return nil
}
