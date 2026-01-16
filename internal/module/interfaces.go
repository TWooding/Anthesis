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

// BaseModule provides common functionality for modules
type BaseModule struct {
	name    string
	version string
}

// NewBaseModule creates a new base module
func NewBaseModule(name, version string) *BaseModule {
	return &BaseModule{
		name:    name,
		version: version,
	}
}

// Name returns the module name
func (b *BaseModule) Name() string {
	return b.name
}

// Version returns the module version
func (b *BaseModule) Version() string {
	return b.version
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
