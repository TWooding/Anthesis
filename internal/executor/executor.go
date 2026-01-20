package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
)

// Executor manages the execution of playbooks
type Executor struct {
	logger              logger.Logger
	registry            *module.Registry
	maxParallel         int
	invMgr              *inventory.MultiInventoryManager
	connManagers        map[connector.ConnectionType]connector.Manager
	targetResolver      *TargetResolver
	conditionEvaluator  *ConditionEvaluator
	variableSubstitutor *VariableSubstitutor
	factsCollector      *FactsCollector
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
	StepName     string
	ModuleName   string
	Success      bool
	Changed      bool
	Skipped      bool
	Message      string
	Duration     time.Duration
	Error        error                  // Keep for internal use
	ErrorMessage string                 // Serialized version for JSON
	Details      map[string]interface{} // Details from ApplyResult
	FailedHost   *inventory.Host        // Host that failed, if applicable
}

// Plan represents an execution plan
type Plan struct {
	Modules []PlannedModule
}

// PlannedModule represents a module that will be executed
type PlannedModule struct {
	Name      string
	Type      string
	HostPlans map[string]HostPlan
}

// HostPlan represents the plan for a specific host
type HostPlan struct {
	Changes    []string
	WillChange bool
	Error      error
}

// New creates a new Executor
func New(
	logger logger.Logger,
	invMgr *inventory.MultiInventoryManager,
	registry *module.Registry,
	connManagers map[connector.ConnectionType]connector.Manager,
	maxParallel int,
) *Executor {
	exec := &Executor{
		logger:              logger,
		registry:            registry,
		maxParallel:         maxParallel,
		invMgr:              invMgr,
		connManagers:        connManagers,
		targetResolver:      NewTargetResolver(invMgr, logger),
		conditionEvaluator:  NewConditionEvaluator(logger),
		variableSubstitutor: NewVariableSubstitutor(logger),
		factsCollector:      NewFactsCollector(logger),
	}

	logger.Debug("Created executor", "maxParallel", maxParallel)

	return exec
}

// ResolveTargets resolves a target string to a list of hosts using the inventory manager.
// Deprecated: Use TargetResolver.Resolve instead
func ResolveTargets(pb *playbook.Playbook, invMgr *inventory.MultiInventoryManager) ([]*inventory.Host, error) {
	logger := logger.New()
	resolver := NewTargetResolver(invMgr, logger)
	return resolver.Resolve(pb)
}

// Plan generates an execution plan for the playbook
func (e *Executor) Plan(ctx context.Context, pb *playbook.Playbook) (*Plan, error) {
	e.logger.Info("Generating execution plan", "playbook", pb.Metadata.Name)
	plan := &Plan{
		Modules: make([]PlannedModule, 0, len(pb.Steps)),
	}

	// Resolve targets to show which hosts will be affected
	hosts, err := e.targetResolver.Resolve(pb)
	if err != nil {
		e.logger.Warn("Failed to resolve targets for plan", "error", err)
		hosts = []*inventory.Host{} // Continue with empty list
	}

	for _, moduleConfig := range pb.Steps {
		mod, err := e.registry.Get(moduleConfig.Module)
		if err != nil {
			stepName := moduleConfig.Name
			if stepName == "" {
				stepName = moduleConfig.Module
			}
			diag := diagnostic.ModuleNotFoundError(moduleConfig.Module, stepName, e.registry.List())
			e.logger.ErrorDiagnostic(diag)
			return nil, diag
		}

		// Calculate plan for each host
		hostPlans := make(map[string]HostPlan)

		for _, host := range hosts {
			// Prepare config with host info
			config := make(map[string]interface{})
			for k, v := range moduleConfig.Config {
				config[k] = v
			}
			config["_host"] = host.ID

			// Generate plan for this module on this host
			modulePlan, err := mod.Plan(ctx, config)
			if err != nil {
				e.logger.Error("Failed to plan module", "module", moduleConfig.Module, "host", host.ID, "error", err)
				hostPlans[host.ID] = HostPlan{
					Error: err,
				}
				continue
			}

			hostPlans[host.ID] = HostPlan{
				Changes:    modulePlan.Changes,
				WillChange: modulePlan.WillChange,
			}
		}

		planned := PlannedModule{
			Name:      moduleConfig.Module,
			Type:      moduleConfig.Module,
			HostPlans: hostPlans,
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

	// Resolve targets from the playbook
	hosts, err := e.targetResolver.Resolve(pb)
	if err != nil {
		// If it's already a diagnostic, use it directly
		if diag, ok := err.(*diagnostic.Diagnostic); ok {
			e.logger.ErrorDiagnostic(diag)
			return result, err
		}
		e.logger.Error("Failed to resolve targets", "playbook", pb.Metadata.Name, "error", err)
		return result, err
	}

	// Collect system facts for all hosts
	err = e.collectFactsForHosts(ctx, hosts)
	if err != nil {
		e.logger.Warn("Failed to collect facts for some hosts", "error", err)
		// Continue execution even if facts collection fails
	}

	// Execute modules
	err = e.executeModules(ctx, pb, result, hosts)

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

// collectFactsForHosts collects system facts for all specified hosts
func (e *Executor) collectFactsForHosts(ctx context.Context, hosts []*inventory.Host) error {
	e.logger.Info("Collecting system facts for hosts", "count", len(hosts))

	for _, host := range hosts {
		// Get connection manager and config
		connManager, config, err := e.getConnectionManagerAndConfig(host)
		if err != nil {
			e.logger.Warn("Failed to get connection manager for facts collection", "host", host.ID, "error", err)
			continue
		}

		// Create basic facts
		basicFacts := &SystemFacts{
			InventoryHostname: host.ID,
			ConnectionType:    string(config.ConnectorType),
			User:              host.User,
		}

		var facts *SystemFacts

		// Connect and collect facts
		conn, err := connManager.Connect(ctx, config)
		if err != nil {
			e.logger.Warn("Failed to connect for facts collection", "host", host.ID, "error", err)
			facts = basicFacts
		} else {
			facts, err = e.factsCollector.CollectFacts(ctx, host, conn)
			if err != nil {
				e.logger.Warn("Failed to collect facts", "host", host.ID, "error", err)
				facts = basicFacts
			}
		}

		// Convert facts struct to map for variable substitution
		factsMap := make(map[string]interface{})
		factsJSON, _ := json.Marshal(facts)
		_ = json.Unmarshal(factsJSON, &factsMap)

		// Register facts as variables
		factsVarName := fmt.Sprintf("host_%s_facts", host.ID)
		e.variableSubstitutor.RegisterVariable(factsVarName, factsMap)
		e.conditionEvaluator.RegisterVariable(factsVarName, factsMap)

		// Also register under standard names
		e.variableSubstitutor.RegisterVariable("facts", factsMap)
		e.conditionEvaluator.RegisterVariable("facts", factsMap)

		e.logger.Debug("Registered system facts", "host", host.ID, "var", factsVarName)
	}

	e.logger.Info("Facts collection completed")
	return nil
}

// getConnectionManagerAndConfig returns the appropriate connection manager and config for a host
func (e *Executor) getConnectionManagerAndConfig(host *inventory.Host) (connector.Manager, connector.ConnectionConfig, error) {
	// Determine connector type
	connType := connector.ConnectionTypeSSH
	if host.ConnectorType != "" {
		connType = connector.ConnectionType(host.ConnectorType)
	}

	connManager, exists := e.connManagers[connType]
	if !exists {
		return nil, connector.ConnectionConfig{}, fmt.Errorf("unsupported connector type: %s", connType)
	}

	// Determine the host to connect to: try hostname first, then address
	targetHost := host.Address
	if host.Address == "" {
		targetHost = host.ID
	} else {
		// Try hostname first if different from address
		if host.ID != host.Address {
			// Quick check if hostname works
			testConfig := connector.ConnectionConfig{
				Host:          host.ID,
				Port:          host.Port,
				User:          host.User,
				Timeout:       5 * time.Second, // Short timeout
				ConnectorType: connType,
			}
			if connType == connector.ConnectionTypeSSH {
				if host.KeyFile != "" {
					testConfig.PrivateKeyPath = host.KeyFile
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if conn, err := connManager.Connect(ctx, testConfig); err == nil {
				conn.Close()
				cancel()
				targetHost = host.ID
			} else {
				cancel()
				targetHost = host.Address
			}
		}
	}

	// Create connection config
	config := connector.ConnectionConfig{
		Host:          targetHost,
		Port:          host.Port,
		User:          host.User,
		Timeout:       30 * time.Second,
		ConnectorType: connType,
	}

	if host.Password != "" {
		config.Password = host.Password
	}

	if connType == connector.ConnectionTypeSSH {
		if host.KeyFile != "" {
			config.PrivateKeyPath = host.KeyFile
		} else if defaultKey := findDefaultSSHKey(); defaultKey != "" {
			config.PrivateKeyPath = defaultKey
		}
	}

	return connManager, config, nil
}

// CheckReachability checks if a host is reachable, trying hostname first, then address
func (e *Executor) CheckReachability(ctx context.Context, host *inventory.Host) error {
	// Try hostname first
	if host.ID != "" {
		manager, config, err := e.getConnectionManagerAndConfigWithHost(host, host.ID)
		if err == nil {
			connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			conn, err := manager.Connect(connectCtx, config)
			cancel()
			if err == nil {
				conn.Close()
				return nil
			}
		}
	}

	// Then try address
	if host.Address != "" {
		manager, config, err := e.getConnectionManagerAndConfigWithHost(host, host.Address)
		if err == nil {
			connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			conn, err := manager.Connect(connectCtx, config)
			cancel()
			if err == nil {
				conn.Close()
				return nil
			}
		}
	}

	return fmt.Errorf("cannot connect to hostname %s or address %s", host.ID, host.Address)
}

// getConnectionManagerAndConfigWithHost is like getConnectionManagerAndConfig but with custom host
func (e *Executor) getConnectionManagerAndConfigWithHost(host *inventory.Host, targetHost string) (connector.Manager, connector.ConnectionConfig, error) {
	// Determine connector type
	connType := connector.ConnectionTypeSSH
	if host.ConnectorType != "" {
		connType = connector.ConnectionType(host.ConnectorType)
	}

	connManager, exists := e.connManagers[connType]
	if !exists {
		return nil, connector.ConnectionConfig{}, fmt.Errorf("unsupported connector type: %s", connType)
	}

	// Create connection config
	config := connector.ConnectionConfig{
		Host:          targetHost,
		Port:          host.Port,
		User:          host.User,
		Timeout:       30 * time.Second,
		ConnectorType: connType,
	}

	if host.Password != "" {
		config.Password = host.Password
	}

	if connType == connector.ConnectionTypeSSH {
		if host.KeyFile != "" {
			config.PrivateKeyPath = host.KeyFile
		} else if defaultKey := findDefaultSSHKey(); defaultKey != "" {
			config.PrivateKeyPath = defaultKey
		}
	}

	return connManager, config, nil
}

// executeModules executes modules respecting dependencies
func (e *Executor) executeModules(ctx context.Context, pb *playbook.Playbook, result *ExecutionResult, hosts []*inventory.Host) error {
	// Execute each step using the resolved targets
	for _, step := range pb.Steps {
		// Check condition
		if step.When != "" {
			conditionMet, err := e.conditionEvaluator.Evaluate(step.When)
			if err != nil {
				e.logger.Error("Failed to evaluate condition", "condition", step.When, "error", err)
				return fmt.Errorf("failed to evaluate condition '%s': %w", step.When, err)
			}
			if !conditionMet {
				stepName := step.Name
				if stepName == "" {
					stepName = step.Module
				}
				e.logger.Info("Skipping step", "step", stepName, "module", step.Module, "condition", step.When)
				result.Skipped++
				result.Results = append(result.Results, ModuleResult{
					StepName:   stepName,
					ModuleName: step.Module,
					Skipped:    true,
					Success:    true,
					Message:    fmt.Sprintf("Skipping step: %s (condition: %s)", stepName, step.When),
				})
				continue
			}
		}

		moduleResult := e.executeModule(ctx, step, hosts)
		result.Results = append(result.Results, moduleResult)

		if !moduleResult.Success {
			hostID := "unknown"
			if moduleResult.FailedHost != nil {
				hostID = moduleResult.FailedHost.ID
			} else if len(hosts) > 0 {
				hostID = hosts[0].ID
			}
			diag := diagnostic.ExecutionFailedError(step.Module, hostID, moduleResult.Error)
			e.logger.ErrorDiagnostic(diag)
			return diag
		}

		// Register result if specified
		if step.Register != "" && moduleResult.Details != nil {
			e.conditionEvaluator.RegisterVariable(step.Register, moduleResult.Details)
			e.variableSubstitutor.RegisterVariable(step.Register, moduleResult.Details)
			e.logger.Debug("Registered result variable", "name", step.Register)
		}
	}

	return nil
}

// executeModule executes a single module
// Now takes hosts as argument
func (e *Executor) executeModule(ctx context.Context, moduleConfig playbook.Step, hosts []*inventory.Host) ModuleResult {
	startTime := time.Now()

	var execResult *module.ApplyResult

	// Determine step name (use module name as fallback)
	stepName := moduleConfig.Name
	if stepName == "" {
		stepName = moduleConfig.Module
	}

	e.logger.Info("Executing step", "step", stepName, "module", moduleConfig.Module)

	mod, err := e.registry.Get(moduleConfig.Module)
	if err != nil {
		diag := diagnostic.ModuleNotFoundError(moduleConfig.Module, stepName, e.registry.List())
		e.logger.ErrorDiagnostic(diag)
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Error:        diag,
			ErrorMessage: diag.Error(),
			Duration:     time.Since(startTime),
		}
	}

	// Substitute variables in config
	substitutedConfig, err := e.variableSubstitutor.Substitute(moduleConfig.Config)
	if err != nil {
		e.logger.Error("Variable substitution failed", "step", stepName, "module", moduleConfig.Module, "error", err)
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Message:      fmt.Sprintf("Variable substitution failed: %v", err),
			Error:        err,
			ErrorMessage: err.Error(),
			Duration:     time.Since(startTime),
		}
	}

	// Validate module configuration
	err = mod.Validate(substitutedConfig)
	if err != nil {
		// If it's already a diagnostic, use it
		if diag, ok := err.(*diagnostic.Diagnostic); ok {
			e.logger.ErrorDiagnostic(diag)
			return ModuleResult{
				StepName:     stepName,
				ModuleName:   moduleConfig.Module,
				Success:      false,
				Error:        diag,
				ErrorMessage: diag.Error(),
				Duration:     time.Since(startTime),
			}
		}
		e.logger.Error("Configuration validation failed", "step", stepName, "module", moduleConfig.Module, "error", err)
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Error:        err,
			ErrorMessage: err.Error(),
			Duration:     time.Since(startTime),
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
			e.logger.Error("Step execution failed", "step", stepName, "module", moduleConfig.Module, "error", err)
			return ModuleResult{
				StepName:     stepName,
				ModuleName:   moduleConfig.Module,
				Success:      false,
				Error:        err,
				ErrorMessage: err.Error(),
				Duration:     time.Since(startTime),
				FailedHost:   hosts[0],
			}
		}

		e.logger.Debug(fmt.Sprintf("Step %s successfully applied locally", stepName))

		return ModuleResult{
			StepName:   stepName,
			ModuleName: moduleConfig.Module,
			Success:    true,
			Changed:    execResult.Changed,
			Message:    execResult.Message,
			Duration:   time.Since(startTime),
			Details:    execResult.Details,
		}
	}

	// Execute module for each host
	var anySuccess bool
	var failedHosts []string
	var failedHost *inventory.Host
	for _, host := range hosts {
		// Check reachability first
		if err := e.CheckReachability(ctx, host); err != nil {
			e.logger.Warn("Host not reachable, skipping", "host", host.ID, "error", err)
			failedHosts = append(failedHosts, host.ID)
			continue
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
		// For sudo operations, prefer SudoPassword if set, otherwise fall back to Password for backward compatibility
		sudoPass := host.SudoPassword
		if sudoPass == "" {
			sudoPass = host.Password
		}
		configMapCopy["_host_password"] = sudoPass

		// Apply the module with the updated config
		e.logger.Debug("Applying module", "module", moduleConfig.Module, "host", host.ID)
		execResult, err = mod.Apply(ctx, configMapCopy)
		if err != nil {
			e.logger.Error("Step execution failed", "step", stepName, "module", moduleConfig.Module, "host", host.ID, "error", err)
			failedHosts = append(failedHosts, host.ID)
			failedHost = host
			continue
		}
		anySuccess = true
	}
	if !anySuccess {
		errorMsg := "All hosts failed"
		if len(failedHosts) > 0 {
			errorMsg = fmt.Sprintf("Failed hosts: %s", strings.Join(failedHosts, ", "))
		}
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Error:        fmt.Errorf("%s", errorMsg),
			ErrorMessage: errorMsg,
			Duration:     time.Since(startTime),
			FailedHost:   failedHost,
		}
	}
	if len(failedHosts) > 0 {
		e.logger.Warn("Some hosts failed", "failed", strings.Join(failedHosts, ", "))
	}

	// Check if execResult is nil (this could happen if no hosts were processed)
	if execResult == nil {
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Error:        fmt.Errorf("no result from module execution"),
			ErrorMessage: "no result from module execution",
			Duration:     time.Since(startTime),
		}
	}

	e.logger.Info("Step completed successfully", "step", stepName, "module", moduleConfig.Module, "message", execResult.Message)

	return ModuleResult{
		StepName:   stepName,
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
		result += fmt.Sprintf("Step: %s (Module: %s)\n", module.Name, module.Type)

		for hostID, hostPlan := range module.HostPlans {
			result += fmt.Sprintf("  Host: %s\n", hostID)

			if hostPlan.Error != nil {
				result += fmt.Sprintf("    Error: %v\n", hostPlan.Error)
				continue
			}

			if hostPlan.WillChange {
				result += "    Changes:\n"
				for _, change := range hostPlan.Changes {
					result += fmt.Sprintf("      + %s\n", change)
				}
			} else {
				result += "    No changes required\n"
			}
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
