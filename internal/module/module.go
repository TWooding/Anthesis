package module

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Sentinel errors for registry operations. Wrap with %w so callers can use errors.Is.
var (
	// ErrModuleAlreadyRegistered is returned by Registry.Register when the type is taken.
	ErrModuleAlreadyRegistered = errors.New("module already registered")
	// ErrModuleNotFound is returned by Registry.Get when no module is registered under the type.
	ErrModuleNotFound = errors.New("module not found")
)

// Module defines the interface that all Anthesis modules must implement
type Module interface {
	// Name returns the module name
	Name() string

	// Apply executes the module with the given configuration
	Apply(ctx context.Context, config any) (*ApplyResult, error)

	// Plan generates an execution plan for the module
	Plan(ctx context.Context, config any) (*PlanResult, error)

	// Validate validates the module configuration
	Validate(config any) error
}

// ApplyResult contains the result of a module execution
type ApplyResult struct {
	Changed bool
	Message string
	Changes []string // Add Changes field to match PlanResult
	Details map[string]any
}

// PlanResult contains the planned changes for a module
type PlanResult struct {
	WillChange bool
	Changes    []string
	Details    map[string]any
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
		return fmt.Errorf("module %s already registered: %w", moduleType, ErrModuleAlreadyRegistered)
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
		return nil, fmt.Errorf("module %s not found: %w", moduleType, ErrModuleNotFound)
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
