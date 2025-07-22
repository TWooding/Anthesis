package executor

import (
	"context"
	"fmt"
	"time"

	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
)

// Executor manages the execution of playbooks
type Executor struct {
	logger      logger.Logger
	registry    *module.Registry
	maxParallel int
}

// ExecutionResult contains the results of a playbook execution
type ExecutionResult struct {
	Success  bool
	Changed  int
	Failed   int
	Skipped  int
	Duration time.Duration
	Results  []ModuleResult
}

// ModuleResult contains the result of a single module execution
type ModuleResult struct {
	ModuleName string
	Success    bool
	Changed    bool
	Message    string
	Duration   time.Duration
	Error      error
}

// Plan represents an execution plan
type Plan struct {
	Modules []PlannedModule
}

// PlannedModule represents a module that will be executed
type PlannedModule struct {
	Name       string
	Type       string
	Targets    []string
	Changes    []string
	WillChange bool
}

// New creates a new executor
func New(logger logger.Logger) *Executor {
	return &Executor{
		logger:      logger,
		registry:    module.NewRegistry(),
		maxParallel: 10, // Default parallelism
	}
}

// Plan generates an execution plan for the playbook
func (e *Executor) Plan(ctx context.Context, pb *playbook.Playbook) (*Plan, error) {
	e.logger.Info(fmt.Sprintf("Generating execution plan for playbook: %s", pb.Metadata.Name))
	e.logger.Info("")
	plan := &Plan{
		Modules: make([]PlannedModule, 0, len(pb.Modules)),
	}

	for _, moduleConfig := range pb.Modules {
		mod, err := e.registry.Get(moduleConfig.Type)
		if err != nil {
			e.logger.Error(fmt.Sprintf("Module %s not found: %v", moduleConfig.Type, err))
			return nil, fmt.Errorf("module %s not found: %w", moduleConfig.Type, err)
		}

		// Generate plan for this module
		modulePlan, err := mod.Plan(ctx, moduleConfig.Config)
		if err != nil {
			e.logger.Error(fmt.Sprintf("Failed to plan module %s: %v", moduleConfig.Name, err))
			return nil, fmt.Errorf("failed to plan module %s: %w", moduleConfig.Name, err)
		}

		planned := PlannedModule{
			Name:       moduleConfig.Name,
			Type:       moduleConfig.Type,
			Targets:    []string{moduleConfig.Targets}, // Simplified for now
			Changes:    modulePlan.Changes,
			WillChange: modulePlan.WillChange,
		}

		plan.Modules = append(plan.Modules, planned)
	}

	return plan, nil
}

// Apply executes the playbook
func (e *Executor) Apply(ctx context.Context, pb *playbook.Playbook) (*ExecutionResult, error) {
	startTime := time.Now()

	e.logger.Info(fmt.Sprintf("Applying playbook: %s version: %s", pb.Metadata.Name, pb.Metadata.Version))
	e.logger.Info("Starting playbook execution")

	result := &ExecutionResult{
		Results: make([]ModuleResult, 0, len(pb.Modules)),
	}

	// Execute modules with dependency resolution
	err := e.executeModules(ctx, pb.Modules, result)

	// Calculate totals (always calculate, even if there was an error)
	for _, moduleResult := range result.Results {
		if moduleResult.Success {
			if moduleResult.Changed {
				result.Changed++
			}
		} else {
			result.Failed++
		}
	}

	if err != nil {
		result.Success = false
		result.Duration = time.Since(startTime)
		return result, err
	}

	result.Success = result.Failed == 0
	result.Duration = time.Since(startTime)

	e.logger.Info("")
	e.logger.Info("===========================================")
	e.logger.Info("Execution summary")
	e.logger.Info(fmt.Sprintf("Changed: %d", result.Changed))
	e.logger.Info(fmt.Sprintf("Failed: %d", result.Failed))
	e.logger.Info(fmt.Sprintf("Skipped: %d", result.Skipped))
	e.logger.Info(fmt.Sprintf("Duration: %s", result.Duration))
	e.logger.Info("===========================================")

	e.logger.Info(fmt.Sprintf("Playbook execution completed - Success: %t, Changed: %d, Failed: %d, Duration: %s",
		result.Success, result.Changed, result.Failed, result.Duration))

	return result, nil
}

// executeModules executes modules respecting dependencies
func (e *Executor) executeModules(ctx context.Context, modules []playbook.Module, result *ExecutionResult) error {
	// Simple sequential execution for now (TODO: implement dependency graph)
	for _, moduleConfig := range modules {
		moduleResult := e.executeModule(ctx, moduleConfig)
		result.Results = append(result.Results, moduleResult)

		if !moduleResult.Success {
			e.logger.Error(fmt.Sprintf("Module %s failed: %v", moduleConfig.Name, moduleResult.Error))
			return fmt.Errorf("module %s failed: %w", moduleConfig.Name, moduleResult.Error)
		}
	}

	return nil
}

// executeModule executes a single module
func (e *Executor) executeModule(ctx context.Context, moduleConfig playbook.Module) ModuleResult {
	startTime := time.Now()

	e.logger.Info("")
	e.logger.Info(fmt.Sprintf("Executing module: %s", moduleConfig.Name))

	mod, err := e.registry.Get(moduleConfig.Type)
	if err != nil {
		e.logger.Error(fmt.Sprintf("Module not found: %v", err))
		return ModuleResult{
			ModuleName: moduleConfig.Name,
			Success:    false,
			Error:      fmt.Errorf("module not found: %w", err),
			Duration:   time.Since(startTime),
		}
	}

	// Validate module configuration
	if err := mod.Validate(moduleConfig.Config); err != nil {
		e.logger.Error(fmt.Sprintf("Configuration validation failed: %v", err))
		return ModuleResult{
			ModuleName: moduleConfig.Name,
			Success:    false,
			Error:      fmt.Errorf("configuration validation failed: %w", err),
			Duration:   time.Since(startTime),
		}
	}

	// Execute module
	execResult, err := mod.Apply(ctx, moduleConfig.Config)
	if err != nil {
		return ModuleResult{
			ModuleName: moduleConfig.Name,
			Success:    false,
			Error:      err,
			Duration:   time.Since(startTime),
		}
	}

	e.logger.Info(fmt.Sprintf("Module completed successfully: %s", execResult.Message))

	return ModuleResult{
		ModuleName: moduleConfig.Name,
		Success:    true,
		Changed:    execResult.Changed,
		Message:    execResult.Message,
		Duration:   time.Since(startTime),
	}
}

// String returns a string representation of the execution plan
func (p *Plan) String() string {
	result := "Execution Plan:\n"
	result += "==============\n\n"

	for _, module := range p.Modules {
		result += fmt.Sprintf("Module: %s (%s)\n", module.Name, module.Type)
		result += fmt.Sprintf("  Targets: %v\n", module.Targets)

		if module.WillChange {
			result += "  Changes:\n"
			for _, change := range module.Changes {
				result += fmt.Sprintf("    - %s\n", change)
			}
		} else {
			result += "  No changes required\n"
		}
		result += "\n"
	}

	return result
}
