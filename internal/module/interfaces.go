package module

import (
	"context"
)

// ConfigParser defines an interface for parsing module configurations
type ConfigParser interface {
	// Parse parses a raw configuration into a typed struct
	Parse(config interface{}) (interface{}, error)
}

// ModuleWithTypedConfig extends Module with typed configuration support
type ModuleWithTypedConfig interface {
	Module
	ConfigParser
}

// ModuleExecutor defines a simplified interface for module execution
type ModuleExecutor interface {
	// Execute runs the module with the given context and configuration
	Execute(ctx context.Context, config interface{}) (*ApplyResult, error)
}

// ModulePlanner defines an interface for planning module execution
type ModulePlanner interface {
	// GeneratePlan generates an execution plan for the module
	GeneratePlan(ctx context.Context, config interface{}) (*PlanResult, error)
}

// ModuleValidator defines an interface for validating module configuration
type ModuleValidator interface {
	// ValidateConfig validates the module configuration
	ValidateConfig(config interface{}) error
}
