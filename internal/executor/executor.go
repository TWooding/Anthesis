package executor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
	"github.com/twooding/anthesis/internal/ssh"
)

// Executor manages the execution of playbooks
type Executor struct {
	logger      logger.Logger
	registry    *module.Registry
	maxParallel int
	invMgr      *inventory.MultiInventoryManager
	sshManager  *ssh.ConnectionManager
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

// New creates a new Executor
func New(logger logger.Logger, invMgr *inventory.MultiInventoryManager) *Executor {
	return NewWithConfig(logger, invMgr, 10, 30*time.Second, 300*time.Second) // Default values
}

func NewWithConfig(logger logger.Logger, invMgr *inventory.MultiInventoryManager, maxParallel int, sshTimeout, sshKeepAlive time.Duration) *Executor {
	sshManager := ssh.NewConnectionManagerWithConfig(logger, sshTimeout, sshKeepAlive)
	registry := module.NewRegistry()

	// INFO: Register Modules
	registry.Register("debug", &module.DebugModule{})
	registry.Register("file", module.NewFileModule(sshManager, logger))
	registry.Register("package", module.NewPackageModule(sshManager, logger))
	registry.Register("service", module.NewServiceModule(sshManager, logger))
	registry.Register("shell", module.NewShellModule(sshManager, logger))

	exec := &Executor{
		logger:      logger,
		registry:    registry,
		maxParallel: maxParallel,
		invMgr:      invMgr,
		sshManager:  sshManager,
	}

	logger.WithField("maxParallel", maxParallel).WithField("sshTimeout", sshTimeout).WithField("sshKeepAlive", sshKeepAlive).Debug("Created executor")

	return exec
}

// ResolveTargets resolves a target string to a list of hosts using the inventory manager.
func ResolveTargets(pb *playbook.Playbook, invMgr *inventory.MultiInventoryManager) ([]*inventory.Host, error) {
	var allHosts []*inventory.Host

	// Resolve each target in the playbook
	for _, target := range pb.Targets {
		// target is very dynamic, it can be an inventory group, a host ID, or a specific host

		// If target is an inventory name, get all hosts in that inventory (First Priority)
		if inv, ok := invMgr.GetInventory(target); ok {
			// Get all hosts in this inventory
			hosts := inv.GetAllHosts()
			allHosts = append(allHosts, hosts...)
			continue
		}

		// If target is a group, get all hosts in that group (Second Priority)
		for _, invName := range invMgr.ListInventories() {
			inv, _ := invMgr.GetInventory(invName)

			// Try as group
			if group, ok := inv.GetGroup(target); ok {
				hosts, err := inv.GetHostsByGroup(group.Name)
				if err == nil && len(hosts) > 0 {
					allHosts = append(allHosts, hosts...)
					continue
				}
			}
		}
		// If target is a specific host ID, get that host (Third Priority)
		for _, invName := range invMgr.ListInventories() {
			inv, _ := invMgr.GetInventory(invName)

			if host, ok := inv.GetHost(target); ok {
				allHosts = append(allHosts, host)
				continue
			}

		}

		// Special case: localhost
		if target == "localhost" {
			allHosts = append(allHosts, &inventory.Host{
				ID:      "localhost",
				Address: "127.0.0.1",
				User:    "",
			})
		}
	}

	if len(allHosts) == 0 {
		return nil, fmt.Errorf("no valid targets found in playbook")
	}

	return allHosts, nil
}

// Plan generates an execution plan for the playbook
func (e *Executor) Plan(ctx context.Context, pb *playbook.Playbook) (*Plan, error) {
	e.logger.Info(fmt.Sprintf("Generating execution plan for playbook: %s", pb.Metadata.Name))
	e.logger.Info("")
	plan := &Plan{
		Modules: make([]PlannedModule, 0, len(pb.Steps)),
	}

	for _, moduleConfig := range pb.Steps {
		mod, err := e.registry.Get(moduleConfig.Module)
		if err != nil {
			e.logger.Error(fmt.Sprintf("Module %s not found: %v", moduleConfig.Module, err))
			return nil, fmt.Errorf("module %s not found: %w", moduleConfig.Module, err)
		}

		// Generate plan for this module
		modulePlan, err := mod.Plan(ctx, moduleConfig.Config)
		if err != nil {
			e.logger.Error(fmt.Sprintf("Failed to plan module %s: %v", moduleConfig.Module, err))
			return nil, fmt.Errorf("failed to plan module %s: %w", moduleConfig.Module, err)
		}

		planned := PlannedModule{
			Name:       moduleConfig.Module,
			Type:       moduleConfig.Module,
			Targets:    []string{moduleConfig.Target}, // Simplified for now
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
		Results: make([]ModuleResult, 0, len(pb.Steps)),
	}

	// Execute modules with dependency resolution
	err := e.executeModules(ctx, pb, result)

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
func (e *Executor) executeModules(ctx context.Context, pb *playbook.Playbook, result *ExecutionResult) error {
	// Resolve targets from the playbook
	hosts, err := ResolveTargets(pb, e.invMgr)
	if err != nil {
		e.logger.Error(fmt.Sprintf("Failed to resolve targets for playbook %s: %v", pb.Metadata.Name, err))
		return err
	}

	// Execute each step using the resolved targets
	for _, step := range pb.Steps {
		moduleResult := e.executeModule(ctx, step, hosts)
		result.Results = append(result.Results, moduleResult)

		if !moduleResult.Success {
			e.logger.Error(fmt.Sprintf("Module %s failed: %v", step.Module, moduleResult.Error))
			return fmt.Errorf("module %s failed: %w", step.Module, moduleResult.Error)
		}
	}

	return nil
}

// executeModule executes a single module
// Now takes hosts as argument
func (e *Executor) executeModule(ctx context.Context, moduleConfig playbook.Step, hosts []*inventory.Host) ModuleResult {
	startTime := time.Now()

	e.logger.Info("")
	e.logger.Info(fmt.Sprintf("Executing module: %s", moduleConfig.Module))

	mod, err := e.registry.Get(moduleConfig.Module)
	if err != nil {
		e.logger.Error(fmt.Sprintf("Module not found: %v", err))
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      fmt.Errorf("module not found: %w", err),
			Duration:   time.Since(startTime),
		}
	}

	// Validate module configuration
	if err := mod.Validate(moduleConfig.Config); err != nil {
		e.logger.Error(fmt.Sprintf("Configuration validation failed: %v", err))
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      fmt.Errorf("configuration validation failed: %w", err),
			Duration:   time.Since(startTime),
		}
	}

	// Execute module for each host
	var lastErr error
	var execResult *module.ApplyResult
	for _, host := range hosts {
		// Connect to host via SSH
		e.logger.Info(fmt.Sprintf("Connecting to host: %s (%s)", host.ID, host.Address))

		config := ssh.ConnectionConfig{
			Host:    host.Address,
			Port:    host.Port,
			User:    host.User,
			Timeout: 30 * time.Second,
		}

		// Set password if provided (though this is not recommended for security)
		if host.Password != "" {
			config.Password = host.Password
		}

		// Set auth method based on host configuration
		switch host.AuthMethod {
		case "ssh_key", "key":
			// Use SSH key authentication
			config.UseAgent = true

			// If a specific key file is provided, use it
			if host.KeyFile != "" {
				config.PrivateKeyPath = host.KeyFile
				e.logger.Info("Using specified SSH key file", "key_file", host.KeyFile)
			} else {
				// Try to find default SSH keys
				if defaultKey := findDefaultSSHKey(); defaultKey != "" {
					config.PrivateKeyPath = defaultKey
					e.logger.Info("Using default SSH key", "key_file", defaultKey)
				} else {
					e.logger.Info("No SSH key found, will try SSH agent authentication")
				}
			}
		case "password":
			// Password will be prompted at runtime if not provided
			e.logger.Info("Using password authentication")
			// Password field intentionally left empty to trigger prompt
		case "agent":
			// Use SSH agent only
			config.UseAgent = true
			e.logger.Info("Using SSH agent authentication")
		default:
			// Default to SSH key authentication with agent
			config.UseAgent = true
			if defaultKey := findDefaultSSHKey(); defaultKey != "" {
				config.PrivateKeyPath = defaultKey
				e.logger.Info("Using default SSH key (default auth method)", "key_file", defaultKey)
			} else {
				e.logger.Info("Using SSH agent authentication (default auth method)")
			}
		}

		// Connect to the host
		_, err := e.sshManager.Connect(ctx, config)
		if err != nil {
			e.logger.Error(fmt.Sprintf("Failed to connect to host %s: %v", host.ID, err))
			return ModuleResult{
				ModuleName: moduleConfig.Module,
				Success:    false,
				Error:      fmt.Errorf("failed to connect to host %s: %w", host.ID, err),
				Duration:   time.Since(startTime),
			}
		}

		// Create a copy of the config map with host information
		configMapCopy := make(map[string]interface{})
		// Copy the original config
		for k, v := range moduleConfig.Config {
			configMapCopy[k] = v
		}

		// Add host info to config
		configMapCopy["_host"] = host.ID
		configMapCopy["_host_address"] = host.Address
		configMapCopy["_host_key"] = fmt.Sprintf("%s@%s:%d", host.User, host.Address, host.Port)

		// Apply the module with the updated config
		e.logger.Info(fmt.Sprintf("Applying module %s on host %s", moduleConfig.Module, host.ID))
		execResult, err = mod.Apply(ctx, configMapCopy)
		if err != nil {
			e.logger.Error(fmt.Sprintf("Module execution failed: %v", err))
			lastErr = err
			break
		}
		e.logger.Info(fmt.Sprintf("Module %s successfully applied on host %s", moduleConfig.Module, host.ID))
	}
	if err != nil {
		// Create a more detailed error message with context
		errorDetails := ""
		if lastErr != nil {
			errorDetails = lastErr.Error()
			// Add additional context if available from the error
			if execErrWithContext, ok := lastErr.(interface{ Context() map[string]interface{} }); ok {
				ctx := execErrWithContext.Context()
				if len(ctx) > 0 {
					errorDetails += " [Context: "
					for k, v := range ctx {
						errorDetails += fmt.Sprintf("%s=%v, ", k, v)
					}
					errorDetails = strings.TrimSuffix(errorDetails, ", ") + "]"
				}
			}
		}

		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      fmt.Errorf("module execution failed: %s", errorDetails),
			Duration:   time.Since(startTime),
		}
	}

	// Check if execResult is nil (this could happen if no hosts were processed)
	if execResult == nil {
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      fmt.Errorf("no result from module execution"),
			Duration:   time.Since(startTime),
		}
	}

	e.logger.Info(fmt.Sprintf("Module completed successfully: %s", execResult.Message))

	return ModuleResult{
		ModuleName: moduleConfig.Module,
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

// findDefaultSSHKey attempts to find a default SSH private key in the user's home directory
func findDefaultSSHKey() string {
	var sshDir string

	// Get user's home directory
	if runtime.GOOS == "windows" {
		sshDir = filepath.Join(os.Getenv("USERPROFILE"), ".ssh")
	} else {
		if home := os.Getenv("HOME"); home != "" {
			sshDir = filepath.Join(home, ".ssh")
		} else {
			return ""
		}
	}

	// Common SSH key filenames in order of preference
	keyFiles := []string{
		"id_rsa",
		"id_ed25519",
		"id_ecdsa",
		"id_dsa",
	}

	for _, keyFile := range keyFiles {
		keyPath := filepath.Join(sshDir, keyFile)
		if _, err := os.Stat(keyPath); err == nil {
			return keyPath
		}
	}

	return ""
}
