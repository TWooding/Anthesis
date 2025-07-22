package module

import (
	"context"
	"fmt"
	"sync"
)

// Module defines the interface that all Anthesis modules must implement
type Module interface {
	// Name returns the module name
	Name() string

	// Version returns the module version
	Version() string

	// Apply executes the module with the given configuration
	Apply(ctx context.Context, config interface{}) (*ApplyResult, error)

	// Plan generates an execution plan for the module
	Plan(ctx context.Context, config interface{}) (*PlanResult, error)

	// Validate validates the module configuration
	Validate(config interface{}) error
}

// ApplyResult contains the result of a module execution
type ApplyResult struct {
	Changed bool
	Message string
	Changes []string // Add Changes field to match PlanResult
	Details map[string]interface{}
}

// PlanResult contains the planned changes for a module
type PlanResult struct {
	WillChange bool
	Changes    []string
	Details    map[string]interface{}
}

// Registry manages module registration and retrieval
type Registry struct {
	modules map[string]Module
	mutex   sync.RWMutex
}

// NewRegistry creates a new module registry
func NewRegistry() *Registry {
	registry := &Registry{
		modules: make(map[string]Module),
	}

	// Don't automatically register built-in modules
	// The executor should register modules with proper dependencies

	return registry
}

// Register registers a module in the registry
func (r *Registry) Register(moduleType string, module Module) error {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	if _, exists := r.modules[moduleType]; exists {
		return fmt.Errorf("module %s already registered", moduleType)
	}

	r.modules[moduleType] = module
	return nil
}

// Get retrieves a module from the registry
func (r *Registry) Get(moduleType string) (Module, error) {
	r.mutex.RLock()
	defer r.mutex.RUnlock()

	module, exists := r.modules[moduleType]
	if !exists {
		return nil, fmt.Errorf("module %s not found", moduleType)
	}

	return module, nil
}

// List returns all registered module types
func (r *Registry) List() []string {
	r.mutex.RLock()
	defer r.mutex.RUnlock()

	types := make([]string, 0, len(r.modules))
	for moduleType := range r.modules {
		types = append(types, moduleType)
	}

	return types
}

// registerBuiltinModules registers the built-in modules
func (r *Registry) registerBuiltinModules() {
	// This function should NOT be called when the registry is initialized from executor.go
	// It's only here for testing or standalone use
	fmt.Println("WARNING: registerBuiltinModules called - this should not happen in normal operation")

	// Register a simple debug module for testing
	r.Register("anthesis/debug", &DebugModule{})
	// Additional modules would be registered here in real implementation
	r.Register("anthesis/file", NewFileModule(nil))
	r.Register("anthesis/package", NewPackageModule(nil))
	r.Register("anthesis/service", NewServiceModule(nil))
}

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
