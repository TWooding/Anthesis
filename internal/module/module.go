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

// ConfigSchema declares the valid configuration keys for a module.
//
// Fields lists valid top-level keys inside a step's `config:` block.
// ListItemFields optionally declares valid keys for maps inside named list
// fields (e.g., `packages` for the package module, `rules` for firewall).
// For polymorphic list items (e.g., `edit` module `edits` items whose allowed
// keys depend on which action key is set), modules may additionally implement
// ListItemFieldsFunc.
//
// Keys starting with "_" are reserved for executor-injected metadata
// (such as "_host" or "_host_os_family") and are always ignored during
// unknown-field checks.
type ConfigSchema struct {
	Fields             []string
	ListItemFields     map[string][]string
	ListItemFieldsFunc map[string]func(item map[string]any) ([]string, bool)
}

// ConfigSchemaProvider is an optional interface implemented by modules that
// declare their supported config keys. When implemented, both static playbook
// validation (even when values contain `{{ ... }}` templates) and runtime
// validation can reject unknown/misspelled config keys uniformly for every
// module.
type ConfigSchemaProvider interface {
	ConfigSchema() ConfigSchema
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
