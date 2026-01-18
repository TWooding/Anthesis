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
	"github.com/twooding/anthesis/internal/ssh"
	"github.com/twooding/anthesis/internal/winrm"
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
func New(logger logger.Logger, invMgr *inventory.MultiInventoryManager) *Executor {
	return NewWithConfig(logger, invMgr, 10, 30*time.Second, 300*time.Second, true) // Default to interactive
}

func NewWithConfig(logger logger.Logger, invMgr *inventory.MultiInventoryManager, maxParallel int, sshTimeout, sshKeepAlive time.Duration, interactive bool) *Executor {
	// Initialize connector managers for different protocols
	connManagers := make(map[connector.ConnectionType]connector.Manager)

	// Create SSH connection manager
	sshManager := ssh.NewSSHManagerWithConfigAndInteractive(logger, sshTimeout, sshKeepAlive, interactive)
	connManagers[connector.ConnectionTypeSSH] = sshManager

	// Create WinRM connection manager
	winrmManager := winrm.NewWinRMManagerWithConfig(logger, sshTimeout, sshKeepAlive)
	connManagers[connector.ConnectionTypeWinRM] = winrmManager

	// Create local connection manager
	localManager := connector.NewLocalManager(logger)
	connManagers[connector.ConnectionTypeLocal] = localManager

	// Create composite manager to route requests to appropriate connection manager
	compositeManager := NewCompositeManager(invMgr, connManagers)

	registry := module.NewRegistry()

	// Register Modules with composite manager
	_ = registry.Register("debug", &module.DebugModule{})
	_ = registry.Register("file", module.NewFileModule(compositeManager, logger))
	_ = registry.Register("package", module.NewPackageModule(compositeManager, logger))
	_ = registry.Register("service", module.NewServiceModule(compositeManager, logger))
	_ = registry.Register("shell", module.NewShellModule(compositeManager, logger))
	_ = registry.Register("user", module.NewUserModule(compositeManager, logger))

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

	logger.Debug("Created executor", "maxParallel", maxParallel, "sshTimeout", sshTimeout, "sshKeepAlive", sshKeepAlive)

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

	// Create connection config
	config := connector.ConnectionConfig{
		Host:          host.Address,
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
				e.logger.Info("Skipping step", "name", step.Name, "condition", step.When)
				result.Skipped++
				continue
			}
		}

		moduleResult := e.executeModule(ctx, step, hosts)
		result.Results = append(result.Results, moduleResult)

		if !moduleResult.Success {
			diag := diagnostic.ExecutionFailedError(step.Module, "multiple hosts", moduleResult.Error)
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

	e.logger.Info("Executing module", "module", moduleConfig.Module)

	mod, err := e.registry.Get(moduleConfig.Module)
	if err != nil {
		stepName := moduleConfig.Name
		if stepName == "" {
			stepName = moduleConfig.Module
		}
		diag := diagnostic.ModuleNotFoundError(moduleConfig.Module, stepName, e.registry.List())
		e.logger.ErrorDiagnostic(diag)
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      diag,
			Duration:   time.Since(startTime),
		}
	}

	// Substitute variables in config
	substitutedConfig, err := e.variableSubstitutor.Substitute(moduleConfig.Config)
	if err != nil {
		e.logger.Error("Variable substitution failed", "error", err)
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Message:    fmt.Sprintf("Variable substitution failed: %v", err),
			Error:      err,
			Duration:   time.Since(startTime),
		}
	}

	// Validate module configuration
	if err := mod.Validate(substitutedConfig); err != nil {
		// If it's already a diagnostic, use it
		if diag, ok := err.(*diagnostic.Diagnostic); ok {
			e.logger.ErrorDiagnostic(diag)
			return ModuleResult{
				ModuleName: moduleConfig.Module,
				Success:    false,
				Error:      diag,
				Duration:   time.Since(startTime),
			}
		}
		e.logger.Error("Configuration validation failed", "error", err)
		return ModuleResult{
			ModuleName: moduleConfig.Module,
			Success:    false,
			Error:      err,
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
