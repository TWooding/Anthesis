package executor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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
	variables   map[string]interface{} // Registered variables from previous steps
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
	Details    map[string]interface{} // Details from ApplyResult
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
	registry.Register("user", module.NewUserModule(sshManager, logger))

	exec := &Executor{
		logger:      logger,
		registry:    registry,
		maxParallel: maxParallel,
		invMgr:      invMgr,
		sshManager:  sshManager,
		variables:   make(map[string]interface{}),
	}

	logger.Debug("Created executor", "maxParallel", maxParallel, "sshTimeout", sshTimeout, "sshKeepAlive", sshKeepAlive)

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
				Port:    22,
				User:    "",
			})
		}
	}

	if len(allHosts) == 0 {
		return nil, fmt.Errorf("no valid targets found in playbook")
	}

	return allHosts, nil
}

// evaluateCondition evaluates a simple condition expression against registered variables
func (e *Executor) evaluateCondition(condition string) (bool, error) {
	if condition == "" {
		return true, nil
	}

	// Simple condition evaluator supporting: var.field == value, var.field != value, var.field contains value
	parts := strings.Fields(condition)
	if len(parts) < 3 {
		return false, fmt.Errorf("invalid condition format: %s", condition)
	}

	varField := parts[0]
	operator := parts[1]
	value := strings.Join(parts[2:], " ")

	// Remove quotes from value if present
	value = strings.Trim(value, `"'`)

	// Parse var.field
	fieldParts := strings.Split(varField, ".")
	if len(fieldParts) != 2 {
		return false, fmt.Errorf("invalid variable reference: %s", varField)
	}
	varName := fieldParts[0]
	field := fieldParts[1]

	// Get the variable
	varData, exists := e.variables[varName]
	if !exists {
		return false, fmt.Errorf("variable %s not found", varName)
	}

	// For now, assume varData is a map[string]interface{} like ApplyResult.Details
	details, ok := varData.(map[string]interface{})
	if !ok {
		return false, fmt.Errorf("variable %s is not a valid result", varName)
	}

	actualValue, exists := details[field]
	if !exists {
		return false, fmt.Errorf("field %s not found in variable %s", field, varName)
	}

	// Convert actualValue to string for comparison
	var actualStr string
	switch v := actualValue.(type) {
	case string:
		actualStr = v
	case int:
		actualStr = strconv.Itoa(v)
	case bool:
		actualStr = strconv.FormatBool(v)
	default:
		actualStr = fmt.Sprintf("%v", v)
	}

	switch operator {
	case "==":
		return actualStr == value, nil
	case "!=":
		return actualStr != value, nil
	case "contains":
		return strings.Contains(actualStr, value), nil
	default:
		return false, fmt.Errorf("unsupported operator: %s", operator)
	}
}

// substituteVariables substitutes {{var.field}} in config values
func (e *Executor) substituteVariables(config map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{})
	for k, v := range config {
		switch val := v.(type) {
		case string:
			result[k] = e.substituteInString(val)
		case map[string]interface{}:
			result[k] = e.substituteVariables(val)
		default:
			result[k] = v
		}
	}
	return result
}

func (e *Executor) substituteInString(s string) string {
	// Simple substitution for {{var.field}}
	for {
		start := strings.Index(s, "{{")
		if start == -1 {
			break
		}
		end := strings.Index(s[start:], "}}")
		if end == -1 {
			break
		}
		end += start + 2
		varRef := s[start+2 : end-2]
		parts := strings.Split(varRef, ".")
		if len(parts) == 2 {
			varName := parts[0]
			field := parts[1]
			if varData, exists := e.variables[varName]; exists {
				if details, ok := varData.(map[string]interface{}); ok {
					if value, exists := details[field]; exists {
						replacement := fmt.Sprintf("%v", value)
						s = strings.Replace(s, s[start:end], replacement, 1)
						continue
					}
				}
			}
		}
		// If not found, leave as is
		break
	}
	return s
}

// Plan generates an execution plan for the playbook
func (e *Executor) Plan(ctx context.Context, pb *playbook.Playbook) (*Plan, error) {
	e.logger.Info("Generating execution plan", "playbook", pb.Metadata.Name)
	plan := &Plan{
		Modules: make([]PlannedModule, 0, len(pb.Steps)),
	}

	// Resolve targets to show which hosts will be affected
	hosts, err := ResolveTargets(pb, e.invMgr)
	if err != nil {
		e.logger.Warn("Failed to resolve targets for plan", "error", err)
		hosts = []*inventory.Host{} // Continue with empty list
	}

	// Build target list for display
	targetNames := make([]string, 0, len(hosts))
	for _, host := range hosts {
		targetNames = append(targetNames, host.ID)
	}

	for _, moduleConfig := range pb.Steps {
		mod, err := e.registry.Get(moduleConfig.Module)
		if err != nil {
			e.logger.Error("Module not found", "module", moduleConfig.Module, "error", err)
			return nil, fmt.Errorf("module %s not found: %w", moduleConfig.Module, err)
		}

		// Generate plan for this module
		modulePlan, err := mod.Plan(ctx, moduleConfig.Config)
		if err != nil {
			e.logger.Error("Failed to plan module", "module", moduleConfig.Module, "error", err)
			return nil, fmt.Errorf("failed to plan module %s: %w", moduleConfig.Module, err)
		}

		planned := PlannedModule{
			Name:       moduleConfig.Module,
			Type:       moduleConfig.Module,
			Targets:    targetNames,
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

	e.logger.Info("Starting playbook execution", "name", pb.Metadata.Name, "version", pb.Metadata.Version)

	result := &ExecutionResult{
		Results: make([]ModuleResult, 0, len(pb.Steps)),
	}

	// Execute modules
	err := e.executeModules(ctx, pb, result)

	// Calculate totals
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

	e.logger.Info("Playbook execution completed", "success", result.Success, "changed", result.Changed, "failed", result.Failed, "skipped", result.Skipped, "duration", result.Duration)

	return result, nil
}

// executeModules executes modules respecting dependencies
func (e *Executor) executeModules(ctx context.Context, pb *playbook.Playbook, result *ExecutionResult) error {
	// Resolve targets from the playbook
	hosts, err := ResolveTargets(pb, e.invMgr)
	if err != nil {
		e.logger.Error("Failed to resolve targets", "playbook", pb.Metadata.Name, "error", err)
		return err
	}

	// Execute each step using the resolved targets
	for _, step := range pb.Steps {
		// Check condition
		if step.When != "" {
			conditionMet, err := e.evaluateCondition(step.When)
			if err != nil {
				e.logger.Error("Failed to evaluate condition", "condition", step.When, "error", err)
				return fmt.Errorf("failed to evaluate condition '%s': %w", step.When, err)
			}
			if !conditionMet {
				e.logger.Info("Skipping step", "name", step.Name, "condition", step.When)
				result.Skipped++
				continue
			}
		}

		moduleResult := e.executeModule(ctx, step, hosts)
		result.Results = append(result.Results, moduleResult)

		if !moduleResult.Success {
			e.logger.Error("Module execution failed", "module", step.Module, "error", moduleResult.Error)
			return fmt.Errorf("module %s failed: %w", step.Module, moduleResult.Error)
		}

		// Register result if specified
		if step.Register != "" && moduleResult.Details != nil {
			e.variables[step.Register] = moduleResult.Details
			e.logger.Debug("Registered result variable", "name", step.Register)
		}
	}

	return nil
}

// executeModule executes a single module
// Now takes hosts as argument
func (e *Executor) executeModule(ctx context.Context, moduleConfig playbook.Step, hosts []*inventory.Host) ModuleResult {
	startTime := time.Now()

	e.logger.Info("Executing module", "module", moduleConfig.Module)

	mod, err := e.registry.Get(moduleConfig.Module)
	if err != nil {
		e.logger.Error("Module not found", "error", err)
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      fmt.Errorf("module not found: %w", err),
			Duration:   time.Since(startTime),
		}
	}

	// Substitute variables in config
	substitutedConfig := e.substituteVariables(moduleConfig.Config)

	// Validate module configuration
	if err := mod.Validate(substitutedConfig); err != nil {
		e.logger.Error("Configuration validation failed", "error", err)
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      fmt.Errorf("configuration validation failed: %w", err),
			Duration:   time.Since(startTime),
		}
	}

	// Special case for localhost debug modules - run without SSH
	if len(hosts) == 1 && hosts[0].ID == "localhost" && moduleConfig.Module == "debug" {
		configMapCopy := make(map[string]interface{})
		for k, v := range substitutedConfig {
			configMapCopy[k] = v
		}
		configMapCopy["_host"] = "localhost"

		e.logger.Debug("Running module locally", "host", hosts[0].ID)
		execResult, err := mod.Apply(ctx, configMapCopy)
		if err != nil {
			e.logger.Error("Module execution failed", "error", err)
			return ModuleResult{
				ModuleName: moduleConfig.Module,
				Success:    false,
				Error:      err,
				Duration:   time.Since(startTime),
			}
		}

		e.logger.Debug(fmt.Sprintf("Module %s successfully applied locally", moduleConfig.Module))

		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    true,
			Changed:    execResult.Changed,
			Message:    execResult.Message,
			Duration:   time.Since(startTime),
			Details:    execResult.Details,
		}
	}

	// Execute module for each host
	var lastErr error
	var execResult *module.ApplyResult
	for _, host := range hosts {
		// Connect to host via SSH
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
				e.logger.Debug("Using SSH key", "keyFile", host.KeyFile)
			} else if defaultKey := findDefaultSSHKey(); defaultKey != "" {
				config.PrivateKeyPath = defaultKey
				e.logger.Debug("Using default SSH key", "keyFile", defaultKey)
			}
		case "password":
			// Password will be prompted at runtime if not provided
			e.logger.Debug("Using password authentication")
		case "agent":
			// Use SSH agent only
			config.UseAgent = true
			e.logger.Debug("Using SSH agent")
		default:
			// Default to SSH key authentication with agent
			config.UseAgent = true
			if defaultKey := findDefaultSSHKey(); defaultKey != "" {
				config.PrivateKeyPath = defaultKey
				e.logger.Debug("Using default SSH key", "keyFile", defaultKey)
			}
		}

		// Connect to the host
		_, err := e.sshManager.Connect(ctx, config)
		if err != nil {
			e.logger.Error("Failed to connect to host", "host", host.ID, "error", err)
			return ModuleResult{
				ModuleName: moduleConfig.Module,
				Success:    false,
				Error:      fmt.Errorf("failed to connect to host %s: %w", host.ID, err),
				Duration:   time.Since(startTime),
			}
		}

		// Create a copy of the substituted config map with host information
		configMapCopy := make(map[string]interface{})
		// Copy the substituted config
		for k, v := range substitutedConfig {
			configMapCopy[k] = v
		}

		// Add host info to config
		configMapCopy["_host"] = host.ID
		configMapCopy["_host_address"] = host.Address
		configMapCopy["_host_key"] = fmt.Sprintf("%s@%s:%d", host.User, host.Address, host.Port)

		// Apply the module with the updated config
		e.logger.Debug("Applying module", "module", moduleConfig.Module, "host", host.ID)
		execResult, err = mod.Apply(ctx, configMapCopy)
		if err != nil {
			e.logger.Error("Module execution failed", "error", err)
			lastErr = err
			break
		}
	}
	if lastErr != nil {
		// Create a more detailed error message with context
		errorDetails := lastErr.Error()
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
		Details:    execResult.Details,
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
