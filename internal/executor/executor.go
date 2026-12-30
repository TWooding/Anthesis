package executor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/crypto"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
)

// expandTilde expands ~ to the user's home directory in a platform-agnostic way
func expandTilde(path string) (string, error) {
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("failed to get user home directory: %w", err)
		}
		return strings.Replace(path, "~", home, 1), nil
	}
	return path, nil
}

// Executor manages the execution of playbooks
type Executor struct {
	logger              logger.Logger
	registry            *module.Registry
	maxParallel         int
	invMgr              *inventory.MultiInventoryManager
	connManagers        map[connector.ConnectionType]connector.Manager
	targetResolver      *TargetResolver
	conditionEvaluator  *condition.ConditionEvaluator
	variableSubstitutor *VariableSubstitutor
	factsCollector      *FactsCollector
	resolvedAddresses   map[string]string
	resolvedAddrMutex   sync.RWMutex
	disallowLocal       bool
	defaultAsUser       string
	defaultEscalate     bool
	// Merged per-host secrets, updated by registerHostSecrets under
	// hostSecretsMutex and read via getHostSecrets.
	hostSecretsScope map[string]map[string]any
	hostSecretsMutex sync.RWMutex
	parent           *Executor
}

// newRunExecutor returns an execution-scoped shallow clone of Executor with
// isolated variable, condition, secret-scope, and address-cache state so
// concurrent Plan/Apply calls cannot cross-contaminate variables or secrets.
func (e *Executor) newRunExecutor() *Executor {
	root := e
	if e.parent != nil {
		root = e.parent
	}
	return &Executor{
		logger:              e.logger,
		registry:            e.registry,
		maxParallel:         e.maxParallel,
		invMgr:              e.invMgr,
		connManagers:        e.connManagers,
		targetResolver:      e.targetResolver,
		conditionEvaluator:  condition.NewConditionEvaluator(e.logger),
		variableSubstitutor: NewVariableSubstitutor(e.logger),
		factsCollector:      e.factsCollector,
		resolvedAddresses:   make(map[string]string),
		disallowLocal:       e.disallowLocal,
		defaultAsUser:       e.defaultAsUser,
		defaultEscalate:     e.defaultEscalate,
		hostSecretsScope:    make(map[string]map[string]any),
		parent:              root,
	}
}

// ExecutionResult contains the results of a playbook execution
type ExecutionResult struct {
	Success  bool
	OK       int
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
	Error        error           // Keep for internal use
	ErrorMessage string          // Serialized version for JSON
	Diagnostic   any             // Structured diagnostic data (diagnostic.DiagnosticData)
	Details      map[string]any  // Details from ApplyResult
	HostResults  map[string]any  // Results per host (map[string]*module.ApplyResult) - using any to avoid circular imports if any, but module is fine
	FailedHost   *inventory.Host // Host that failed, if applicable
	FailedHosts  []string        // List of all hosts that failed this step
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
	disallowLocal bool,
) *Executor {
	exec := &Executor{
		logger:              logger,
		registry:            registry,
		maxParallel:         maxParallel,
		invMgr:              invMgr,
		connManagers:        connManagers,
		targetResolver:      NewTargetResolver(invMgr, logger, disallowLocal),
		conditionEvaluator:  condition.NewConditionEvaluator(logger),
		variableSubstitutor: NewVariableSubstitutor(logger),
		factsCollector:      NewFactsCollector(logger),
		resolvedAddresses:   make(map[string]string),
		disallowLocal:       disallowLocal,
	}

	logger.Debug("Created executor", "maxParallel", maxParallel)

	return exec
}

// CloseConnection closes any cached connection for the specified host ID and clears cached address resolution.
func (e *Executor) CloseConnection(hostID string) error {
	e.resolvedAddrMutex.Lock()
	delete(e.resolvedAddresses, hostID)
	e.resolvedAddrMutex.Unlock()

	var errs []error
	for _, connType := range slices.Sorted(maps.Keys(e.connManagers)) {
		mgr := e.connManagers[connType]
		if err := mgr.CloseConnection(hostID); err != nil {
			if !errors.Is(err, connector.ErrConnectionNotFound) {
				e.logger.Warn("Failed to close cached connection", "hostID", hostID, "connector_type", connType, "error", err)
				errs = append(errs, err)
			}
		} else {
			e.logger.Debug("Cleared cached connection for host", "hostID", hostID, "connector_type", connType)
		}
	}

	return errors.Join(errs...)
}

// Registry returns the module registry used by this executor.
func (e *Executor) Registry() *module.Registry {
	return e.registry
}

// RedactString masks registered secret values. The container binds the
// modules' RedactingLogger to this so every log line is safe by construction.
func (e *Executor) RedactString(s string) string {
	return e.variableSubstitutor.RedactString(s)
}

// redactModuleResultPresentation masks registered secret values in every
// string a module result carries at rest — messages, error text, changes,
// diagnostics and details — before the result is stored, serialized or
// registered for later steps. Raw secret values live only inside the
// in-flight module config; registered results therefore carry placeholders
// for any secret they happen to contain.
func (e *Executor) redactModuleResultPresentation(res ModuleResult) ModuleResult {
	res.Message = e.variableSubstitutor.RedactString(res.Message)
	res.ErrorMessage = e.variableSubstitutor.RedactString(res.ErrorMessage)
	if res.Error != nil {
		res.Error = redactError(e.variableSubstitutor, res.Error)
	}
	if res.Diagnostic != nil {
		res.Diagnostic = redactDeep(e.variableSubstitutor, res.Diagnostic)
	}
	if res.Details != nil {
		res.Details, _ = redactDeep(e.variableSubstitutor, res.Details).(map[string]any)
	}
	for _, hr := range res.HostResults {
		if applyRes, ok := hr.(*module.ApplyResult); ok {
			applyRes.Message = e.variableSubstitutor.RedactString(applyRes.Message)
			if len(applyRes.Changes) > 0 {
				applyRes.Changes = e.variableSubstitutor.RedactStrings(applyRes.Changes)
			}
			if applyRes.Details != nil {
				applyRes.Details, _ = redactDeep(e.variableSubstitutor, applyRes.Details).(map[string]any)
			}
		}
	}
	return res
}

type redactedExecError struct {
	inner error
	msg   string
}

func (e redactedExecError) Error() string { return e.msg }
func (e redactedExecError) Unwrap() error { return e.inner }

// redactError masks secret values in an error and in any *diagnostic.Diagnostic
// in its unwrap chain while preserving errors.Is / errors.As behavior.
func redactError(vs *VariableSubstitutor, err error) error {
	if err == nil {
		return nil
	}
	var diag *diagnostic.Diagnostic
	if errors.As(err, &diag) && diag != nil {
		diag.Message = vs.RedactString(diag.Message)
		diag.Help = vs.RedactString(diag.Help)
		diag.Notes = vs.RedactStrings(diag.Notes)
		diag.SuggestedFixes = vs.RedactStrings(diag.SuggestedFixes)
		diag.SimilarIssues = vs.RedactStrings(diag.SimilarIssues)
		for k, val := range diag.DebugInfo {
			diag.DebugInfo[k] = vs.RedactString(val)
		}
	}
	redactedMsg := vs.RedactString(err.Error())
	if redactedMsg == err.Error() {
		return err
	}
	return redactedExecError{inner: err, msg: redactedMsg}
}

// redactDeep walks strings, maps, slices and DiagnosticData structs and masks
// every registered secret value it finds.
func redactDeep(vs *VariableSubstitutor, v any) any {
	switch t := v.(type) {
	case string:
		return vs.RedactString(t)
	case []string:
		return vs.RedactStrings(t)
	case map[string]string:
		for k, s := range t {
			t[k] = vs.RedactString(s)
		}
		return t
	case map[string]any:
		for k, s := range t {
			t[k] = redactDeep(vs, s)
		}
		return t
	case []any:
		for i, s := range t {
			t[i] = redactDeep(vs, s)
		}
		return t
	case diagnostic.DiagnosticData:
		t.Message = vs.RedactString(t.Message)
		t.Help = vs.RedactString(t.Help)
		t.Notes = vs.RedactStrings(t.Notes)
		t.SuggestedFixes = vs.RedactStrings(t.SuggestedFixes)
		t.SimilarIssues = vs.RedactStrings(t.SimilarIssues)
		t.SourceSnippet = vs.RedactString(t.SourceSnippet)
		for k, val := range t.DebugInfo {
			t.DebugInfo[k] = vs.RedactString(val)
		}
		return t
	case *diagnostic.DiagnosticData:
		if t != nil {
			redacted := redactDeep(vs, *t).(diagnostic.DiagnosticData)
			*t = redacted
		}
		return t
	default:
		return v
	}
}

// registerHostSecrets merges each targeted host's inventory secrets into the
// substitutor: values land in that host's isolated substitution scope and in
// the redaction registry so every output sink masks them. Updates per-host
// entries under hostSecretsMutex without wiping other hosts, so nested
// playbooks and concurrent runs stay isolated.
func (e *Executor) registerHostSecrets(hosts []*inventory.Host) error {
	var firstErr error
	for _, h := range hosts {
		secrets, err := e.invMgr.SecretsForHost(h)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if len(secrets) > 0 {
			e.variableSubstitutor.RegisterSecrets(secrets)
			if e.parent != nil && e.parent.variableSubstitutor != nil {
				e.parent.variableSubstitutor.RegisterSecrets(secrets)
			}
		}
		e.setHostSecrets(h.ID, secrets)
	}
	return firstErr
}

func (e *Executor) setHostSecrets(hostID string, secrets map[string]any) {
	copied := make(map[string]any, len(secrets))
	for k, v := range secrets {
		copied[k] = v
	}
	e.hostSecretsMutex.Lock()
	if e.hostSecretsScope == nil {
		e.hostSecretsScope = make(map[string]map[string]any)
	}
	e.hostSecretsScope[hostID] = copied
	e.hostSecretsMutex.Unlock()
}

func (e *Executor) getHostSecrets(hostID string) map[string]any {
	e.hostSecretsMutex.RLock()
	secrets, ok := e.hostSecretsScope[hostID]
	e.hostSecretsMutex.RUnlock()
	if !ok || secrets == nil {
		return map[string]any{}
	}
	return secrets
}

func (e *Executor) buildHostScope(hostID string) map[string]any {
	hostScope := make(map[string]any)

	factsVarName := fmt.Sprintf("host_%s_facts", hostID)
	if facts, ok := e.variableSubstitutor.GetVariable(factsVarName); ok {
		hostScope["facts"] = facts
	}

	invVarsName := fmt.Sprintf("host_%s_inv_vars", hostID)
	if invVal, ok := e.variableSubstitutor.GetVariable(invVarsName); ok {
		if invMap, ok := invVal.(map[string]any); ok {
			for k, v := range invMap {
				hostScope[k] = v
			}
		}
	}

	varsVarName := fmt.Sprintf("host_%s_vars", hostID)
	if varsVal, ok := e.variableSubstitutor.GetVariable(varsVarName); ok {
		if varsMap, ok := varsVal.(map[string]any); ok {
			for k, v := range varsMap {
				hostScope[k] = v
			}
		}
	}

	// Always bind the host's own secrets map (even when empty) so lookup
	// never falls back to another host's secrets in the global map and no
	// registered variable named "secrets" can shadow it.
	hostScope[secretsNamespace] = e.getHostSecrets(hostID)
	return hostScope
}

// buildConditionVariables constructs a completely isolated variable map for
// evaluating a `when` condition on a single host, preventing cross-host register leaks.
func (e *Executor) buildConditionVariables(hostID string) map[string]any {
	vars := make(map[string]any)
	for k, v := range e.variableSubstitutor.getSnapshot() {
		if strings.HasPrefix(k, "host_") || k == secretsNamespace {
			continue
		}
		vars[k] = v
	}
	vars["facts"] = map[string]any{}
	for k, v := range e.buildHostScope(hostID) {
		vars[k] = v
	}
	return vars
}

// withContentFileContext supplies modules such as `file` with the playbook
// directory and per-host variable rendering for `content_file` templates.
func (e *Executor) withContentFileContext(ctx context.Context, pb *playbook.Playbook, hostScope map[string]any, planMode bool, stepName, hostID string) context.Context {
	playbookDir := ""
	if pb != nil && pb.Filename != "" {
		playbookDir = filepath.Dir(pb.Filename)
	}
	render := func(content string) (string, error) {
		rendered, err := e.variableSubstitutor.SubstituteText(content, hostScope, planMode)
		if err != nil {
			if planMode {
				if diag, ok := diagnostic.As(err); ok && diag.Code == diagnostic.ErrCodeVariableNotFound {
					e.logger.Warn("Variable not available during planning in content_file (will resolve at apply time)", "step", stepName, "host", hostID, "error", err)
					return content, nil
				}
			}
			return "", err
		}
		return rendered, nil
	}
	var sourceFS fs.FS
	sourceDir := ""
	if pb != nil {
		sourceFS = pb.SourceFS
		sourceDir = pb.SourceDir
	}
	return module.WithContentFileContext(ctx, module.ContentFileContext{
		PlaybookDir:        playbookDir,
		SourceFS:           sourceFS,
		SourceDir:          sourceDir,
		DisallowLocalFiles: pb != nil && pb.DisallowLocalFiles,
		Render:             render,
	})
}

// registerInventoryHostVars registers group vars, host metadata, and host vars
// for each targeted host so `{{ var }}` and `when` conditions can resolve them.
func (e *Executor) registerInventoryHostVars(hosts []*inventory.Host) {
	if e.invMgr == nil || len(hosts) == 0 {
		return
	}
	batch := make(map[string]any, len(hosts))
	for _, h := range hosts {
		if h == nil {
			continue
		}
		if merged := e.invMgr.VarsForHost(h); len(merged) > 0 {
			batch[fmt.Sprintf("host_%s_inv_vars", h.ID)] = merged
		}
	}
	if len(batch) > 0 {
		e.variableSubstitutor.RegisterVariables(batch)
	}
}

// resolveStepTargets resolves step-level `targets` (supporting `{{ var }}` templating)
// and intersects them with candidateHosts. Invalid targets fail fast instead of
// falling back to all parent hosts.
func (e *Executor) resolveStepTargets(stepTargets []string, candidateHosts []*inventory.Host, planMode bool) ([]*inventory.Host, error) {
	if len(stepTargets) == 0 {
		return candidateHosts, nil
	}
	var evalScope map[string]any
	if len(candidateHosts) > 0 {
		evalScope = e.buildHostScope(candidateHosts[0].ID)
	}
	expandedTargets := make([]string, 0, len(stepTargets))
	for _, rawTarget := range stepTargets {
		t, err := e.variableSubstitutor.SubstituteText(rawTarget, evalScope, planMode)
		if err != nil {
			return nil, err
		}
		expandedTargets = append(expandedTargets, t)
	}
	resolvedHosts, err := e.targetResolver.Resolve(&playbook.Playbook{Targets: expandedTargets})
	if err != nil {
		return nil, err
	}
	stepHostsMap := make(map[string]bool, len(resolvedHosts))
	for _, rh := range resolvedHosts {
		stepHostsMap[rh.ID] = true
	}
	intersected := make([]*inventory.Host, 0, len(candidateHosts))
	for _, ch := range candidateHosts {
		if stepHostsMap[ch.ID] {
			intersected = append(intersected, ch)
		}
	}
	return intersected, nil
}

// resolveStepAsForHost resolves a step's privilege declaration and expands any
// `{{ var }}` expression in `as.user` against the host's variable scope.
func (e *Executor) resolveStepAsForHost(pb *playbook.Playbook, step *playbook.Step, hostScope map[string]any, planMode bool) (playbook.ResolvedAs, error) {
	resolvedAs, err := playbook.ResolveStepAs(pb, step, e.defaultAsUser, e.defaultEscalate)
	if err != nil {
		return playbook.ResolvedAs{}, err
	}
	if strings.Contains(resolvedAs.User, "{{") {
		subUser, sErr := e.variableSubstitutor.SubstituteText(resolvedAs.User, hostScope, planMode)
		if sErr != nil {
			if planMode {
				if diag, ok := diagnostic.As(sErr); ok && diag.Code == diagnostic.ErrCodeVariableNotFound {
					resolvedAs.User = "root"
					return resolvedAs, nil
				}
			}
			return playbook.ResolvedAs{}, fmt.Errorf("failed to substitute 'as' user %q: %w", resolvedAs.User, sErr)
		}
		resolvedAs.User = strings.TrimSpace(subUser)
		if resolvedAs.User != "" && !planMode && !playbook.IsValidTargetUser(resolvedAs.User) {
			return playbook.ResolvedAs{}, fmt.Errorf("invalid resolved 'as' target user %q", resolvedAs.User)
		}
	}
	return resolvedAs, nil
}

// hostSemaphore returns the semaphore bounding per-host concurrency for a
// playbook. A playbook-level parallel setting (> 0) overrides the executor's
// global maxParallel; otherwise the global default applies (minimum 1).
func (e *Executor) hostSemaphore(pb *playbook.Playbook) chan struct{} {
	limit := e.maxParallel
	if pb != nil && pb.Parallel > 0 {
		limit = pb.Parallel
	}
	if limit < 1 {
		limit = 1
	}
	return make(chan struct{}, limit)
}

// registerPlaybookVars registers playbook-level vars for both substitution and condition evaluation.
func (e *Executor) registerPlaybookVars(pb *playbook.Playbook) {
	if pb == nil || len(pb.Vars) == 0 {
		return
	}

	for name, value := range pb.Vars {
		e.variableSubstitutor.RegisterVariable(name, value)
		e.conditionEvaluator.RegisterVariable(name, value)
	}

	e.logger.Debug("Registered playbook vars", "count", len(pb.Vars))
}

// orderStepsByDependency orders steps so each step runs after the steps named
// in its depends_on (Kahn's algorithm, stable in document order). Unknown
// dependency names are ignored; on a cycle the remaining steps keep document
// order. Returns cyclic=true when a cycle was detected.
func orderStepsByDependency(steps []playbook.Step) ([]playbook.Step, bool) {
	byName := make(map[string]int, len(steps))
	for i := range steps {
		if steps[i].Name != "" {
			byName[steps[i].Name] = i
		}
	}

	indegree := make([]int, len(steps))
	dependents := make([][]int, len(steps))
	for i := range steps {
		for _, dep := range steps[i].DependsOn {
			if j, ok := byName[dep]; ok && j != i {
				indegree[i]++
				dependents[j] = append(dependents[j], i)
			}
		}
	}

	ready := make([]int, 0, len(steps))
	for i := range steps {
		if indegree[i] == 0 {
			ready = append(ready, i)
		}
	}

	ordered := make([]playbook.Step, 0, len(steps))
	seen := make([]bool, len(steps))
	for len(ready) > 0 {
		i := ready[0]
		ready = ready[1:]
		ordered = append(ordered, steps[i])
		seen[i] = true
		for _, j := range dependents[i] {
			indegree[j]--
			if indegree[j] == 0 {
				ready = append(ready, j)
			}
		}
	}

	cyclic := false
	for i := range steps {
		if !seen[i] {
			cyclic = true
			ordered = append(ordered, steps[i])
		}
	}
	return ordered, cyclic
}

// Plan generates an execution plan for the playbook
func (e *Executor) Plan(ctx context.Context, pb *playbook.Playbook) (*Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	e = e.newRunExecutor()
	e.logger.Info("Generating execution plan", "playbook", pb.Metadata.Name)
	plan := &Plan{
		Modules: make([]PlannedModule, 0, len(pb.Steps)),
	}

	e.registerPlaybookVars(pb)

	// Resolve targets to show which hosts will be affected
	hosts, err := e.targetResolver.Resolve(pb)
	if err != nil {
		e.logger.Error("Failed to resolve targets for plan", "playbook", pb.Metadata.Name, "error", err)
		return nil, err
	}

	// Register inventory secrets: values resolve into {{ secrets.<name> }}
	// and are masked at every output sink. A broken secrets_file aborts.
	if err := e.registerHostSecrets(hosts); err != nil {
		e.logger.Error("Failed to load host secrets", "playbook", pb.Metadata.Name, "error", err)
		return nil, err
	}
	e.registerInventoryHostVars(hosts)

	// Collect system facts for hosts to resolve variables in plan
	_, _, failedFactsByID := e.collectFacts(ctx, pb, hosts)

	// Track names of steps defined in this playbook that might register variables later
	definedRegisters := make(map[string]bool)
	for _, st := range pb.Steps {
		if st.Register != "" {
			definedRegisters[st.Register] = true
		}
	}

	steps, cyclic := orderStepsByDependency(pb.Steps)
	if cyclic {
		e.logger.Warn("Cyclic depends_on detected, running remaining steps in document order", "playbook", pb.Metadata.Name)
	}

	for _, moduleConfig := range steps {
		stepName := moduleConfig.Name
		if stepName == "" {
			stepName = moduleConfig.Module
		}

		stepHosts, targetErr := e.resolveStepTargets(moduleConfig.Targets, hosts, true)
		if targetErr != nil {
			e.logger.Error("Failed to resolve step targets for plan", "step", stepName, "error", targetErr)
			return nil, targetErr
		}

		// Filter stepHosts by `when` condition during planning when variables are known
		if strings.TrimSpace(moduleConfig.When) != "" {
			filtered := make([]*inventory.Host, 0, len(stepHosts))
			for _, h := range stepHosts {
				condScope := e.buildConditionVariables(h.ID)
				whenExpr := moduleConfig.When
				if strings.Contains(whenExpr, "{{") {
					if sub, sErr := e.variableSubstitutor.SubstituteText(whenExpr, e.buildHostScope(h.ID), true); sErr == nil {
						whenExpr = sub
					}
				}
				if err := condition.Validate(whenExpr); err != nil {
					return nil, err
				}
				met, evalErr := condition.EvaluateWithVariables(whenExpr, condScope)
				if evalErr != nil {
					// If the condition references a register from an earlier step not yet executed,
					// conservatively include the host in the plan; otherwise fail the plan!
					if diag, ok := diagnostic.As(evalErr); ok && diag.Code == diagnostic.ErrCodeVariableNotFound {
						referencedRegistered := false
						for regName := range definedRegisters {
							if strings.Contains(whenExpr, regName) {
								referencedRegistered = true
								break
							}
						}
						if referencedRegistered {
							e.logger.Warn("Condition references registered variable not yet available during planning; assuming true for plan", "step", stepName, "host", h.ID, "condition", moduleConfig.When)
							filtered = append(filtered, h)
							continue
						}
					}
					return nil, evalErr
				}
				if met {
					filtered = append(filtered, h)
				}
			}
			stepHosts = filtered
		}

		if len(stepHosts) == 0 {
			continue
		}

		// If this is a nested playbook step instead of a module:
		if moduleConfig.Playbook != nil && moduleConfig.Module == "" {
			nestedPlan, err := e.planPlaybookStep(ctx, pb, moduleConfig, stepHosts, pb.Filename)
			if err != nil {
				e.logger.Error("Failed to plan nested playbook", "step", stepName, "error", err)
				return nil, err
			}

			// Prefix nested modules with parent step name for better reporting
			for _, nestedMod := range nestedPlan.Modules {
				nestedMod.Name = fmt.Sprintf("%s -> %s", stepName, nestedMod.Name)
				plan.Modules = append(plan.Modules, nestedMod)
			}
			continue
		}

		mod, err := e.registry.Get(moduleConfig.Module)
		if err != nil {
			diag := diagnostic.ModuleNotFoundError(moduleConfig.Module, stepName, e.registry.List())
			e.logger.ErrorDiagnostic(diag)
			return nil, diag
		}

		// Validate static `as` syntax early
		if _, resolveErr := playbook.ResolveStepAs(pb, &moduleConfig, e.defaultAsUser, e.defaultEscalate); resolveErr != nil {
			return nil, diagnostic.PlaybookValidationError(pb.Filename, resolveErr.Error(), "")
		}

		// Calculate plan for each targeted & condition-matched host
		hostPlans := make(map[string]HostPlan)

		for _, host := range stepHosts {
			// Prepare host-specific variables
			hostScope := e.buildHostScope(host.ID)

			resolvedAs, asErr := e.resolveStepAsForHost(pb, &moduleConfig, hostScope, true)
			if asErr != nil {
				hostPlans[host.ID] = HostPlan{
					Error: redactError(e.variableSubstitutor, asErr),
				}
				continue
			}

			// Substitute variables in config using host scope in plan mode
			substitutedConfig, err := e.variableSubstitutor.SubstituteWithScopeAndPlanMode(moduleConfig.Config, hostScope, true)
			if err != nil {
				if diag, ok := diagnostic.As(err); ok && diag.Code == diagnostic.ErrCodeVariableNotFound {
					e.logger.Warn("Variable not available during planning (will resolve at apply time)", "module", moduleConfig.Module, "host", host.ID, "variable", diag.Message)
				} else {
					e.logger.Warn("Failed to substitute variables for plan", "module", moduleConfig.Module, "host", host.ID, "error", err)
				}
				substitutedConfig = moduleConfig.Config
			}

			// Prepare config with host info
			config := make(map[string]any)
			for k, v := range substitutedConfig {
				config[k] = v
			}
			config["_host"] = host.ID

			// Add OS family from facts if available, so Plan and Apply select
			// the same OS-specific behavior (e.g. file module handlers)
			if facts, ok := hostScope["facts"].(map[string]any); ok {
				if osFamily, ok := facts["os_family"].(string); ok {
					config["_host_os_family"] = osFamily
				}
			}

			// Attach the resolved privilege declaration. Plan never decrypts host
			// credentials, so the escalation password stays empty here.
			stepCtx := connector.WithEscalation(ctx, escalationContextConfig(resolvedAs, ""))
			stepCtx = e.withContentFileContext(stepCtx, pb, hostScope, true, stepName, host.ID)

			// Validate module configuration
			if err := mod.Validate(config); err != nil {
				e.logger.Error("Failed to validate module configuration during planning", "module", moduleConfig.Module, "host", host.ID, "error", err)
				hostPlans[host.ID] = HostPlan{
					Error: redactError(e.variableSubstitutor, err),
				}
				continue
			}

			// Generate plan for this module on this host
			modulePlan, err := mod.Plan(stepCtx, config)
			if err != nil {
				e.logger.Error("Failed to plan module", "module", moduleConfig.Module, "host", host.ID, "error", err)
				hostPlans[host.ID] = HostPlan{
					Error: redactError(e.variableSubstitutor, err),
				}
				continue
			}

			hostPlans[host.ID] = HostPlan{
				Changes:    e.variableSubstitutor.RedactStrings(modulePlan.Changes),
				WillChange: modulePlan.WillChange,
			}
		}
		planned := PlannedModule{
			Name:      stepName,
			Type:      moduleConfig.Module,
			HostPlans: hostPlans,
		}

		plan.Modules = append(plan.Modules, planned)
	}

	if len(failedFactsByID) > 0 {
		reported := make(map[string]bool)
		for _, m := range plan.Modules {
			for hid, hp := range m.HostPlans {
				if hp.Error != nil {
					reported[hid] = true
				}
			}
		}
		setupPlans := make(map[string]HostPlan)
		for _, h := range hosts {
			if herr, failed := failedFactsByID[h.ID]; failed && !reported[h.ID] {
				setupPlans[h.ID] = HostPlan{Error: redactError(e.variableSubstitutor, herr)}
			}
		}
		if len(setupPlans) > 0 {
			plan.Modules = append(plan.Modules, PlannedModule{
				Name:      "Gathering Facts",
				Type:      "setup",
				HostPlans: setupPlans,
			})
		}
	}

	return plan, nil
}

// Apply executes the playbook
func (e *Executor) Apply(ctx context.Context, pb *playbook.Playbook) (*ExecutionResult, error) {
	e = e.newRunExecutor()
	startTime := time.Now()
	e.logger.Info("Starting playbook execution", "name", pb.Metadata.Name, "version", pb.Metadata.Version)

	result := &ExecutionResult{
		Results: make([]ModuleResult, 0, len(pb.Steps)),
	}

	e.registerPlaybookVars(pb)

	// Resolve targets from the playbook
	hosts, err := e.targetResolver.Resolve(pb)
	if err != nil {
		// If it's already a diagnostic, use it directly
		if diag, ok := diagnostic.As(err); ok {
			e.logger.ErrorDiagnostic(diag)
			return result, err
		}
		e.logger.Error("Failed to resolve targets", "playbook", pb.Metadata.Name, "error", err)
		return result, err
	}

	// Register inventory secrets: values resolve into {{ secrets.<name> }}
	// and are masked at every output sink. A broken secrets_file aborts.
	if err := e.registerHostSecrets(hosts); err != nil {
		e.logger.Error("Failed to load host secrets", "playbook", pb.Metadata.Name, "error", err)
		return result, err
	}

	e.registerInventoryHostVars(hosts)

	// Collect system facts for all hosts
	successfulHosts, factsResult := e.collectFactsForHosts(ctx, pb, hosts)

	// Add facts result if there were any actions (or always?)
	// Always add the stats result to track failures during connection
	if len(factsResult.HostResults) > 0 || len(factsResult.FailedHosts) > 0 {
		result.Results = append(result.Results, factsResult)
	}

	totalHosts := len(hosts)
	if exceeded, reason := playbook.FailureThresholdExceeded(pb, nil, len(factsResult.FailedHosts), totalHosts); exceeded {
		hostID := "unknown"
		if factsResult.FailedHost != nil {
			hostID = factsResult.FailedHost.ID
		} else if len(factsResult.FailedHosts) > 0 {
			hostID = factsResult.FailedHosts[0]
		}
		diag := diagnostic.ExecutionFailedError("setup", hostID, factsResult.Error).
			WithNote(fmt.Sprintf("Playbook halted during fact gathering: %s", reason))
		e.logger.ErrorDiagnostic(diag)
		err = diag
	} else if len(successfulHosts) == 0 && totalHosts > 0 {
		hostID := "unknown"
		if factsResult.FailedHost != nil {
			hostID = factsResult.FailedHost.ID
		} else if len(factsResult.FailedHosts) > 0 {
			hostID = factsResult.FailedHosts[0]
		}
		diag := diagnostic.ExecutionFailedError("setup", hostID, factsResult.Error).
			WithNote("All targeted hosts failed during fact gathering")
		e.logger.ErrorDiagnostic(diag)
		err = diag
	} else {
		// Execute modules on reachable hosts, passing totalHosts so cumulative
		// max_fail_percentage / fail_fast checks evaluate against the full fleet.
		err = e.executeModules(ctx, pb, result, successfulHosts, totalHosts)
	}

	// Calculate totals based on HOST status, not task status
	// OK = All hosts - Failed hosts
	// Failed = Count of distinct hosts that failed at any point
	// Changed = Count of distinct hosts that had at least one change

	// Create maps to track status per host
	changedHostIDs := make(map[string]bool)
	hostErrors := make(map[string]bool)
	// We need the full set of initial hosts to calculate OK
	// But detailed results are in results list

	// First pass: gather failures and changes
	for _, moduleResult := range result.Results {
		// Identify failed hosts
		if len(moduleResult.FailedHosts) > 0 {
			for _, hid := range moduleResult.FailedHosts {
				hostErrors[hid] = true
			}
		} else if !moduleResult.Success && moduleResult.FailedHost != nil {
			// Fallback for single failed host field
			hostErrors[moduleResult.FailedHost.ID] = true
		}

		// Identify changed hosts
		if moduleResult.HostResults != nil {
			for hid, res := range moduleResult.HostResults {
				if applyRes, ok := res.(*module.ApplyResult); ok {
					if applyRes.Changed {
						changedHostIDs[hid] = true
					}
				}
			}
		} else if moduleResult.Changed && moduleResult.Success {
			// If result is generic but successful and changed (e.g. localhost/setup)
			// effectively treat as "1 execution changed"
			// But we don't have host ID here easily if HostResults is missing
			// Usually HostResults is present except maybe for legacy paths?
			// Setup module now adds HostResults.
		}
	}

	result.Failed = len(hostErrors)
	result.Changed = len(changedHostIDs)

	// Calculate OK hosts: Total unique hosts participated - Failed hosts
	// We need to know the total set of unique hosts that were targeted.
	// Since successfulHosts contains the hosts that started execution (after facts gathering)
	// And facts gathering itself might have failed hosts.

	// Let's use a map of all observed host IDs
	allHostIDs := make(map[string]bool)

	// Add hosts from facts result
	if len(result.Results) > 0 {
		// First result is typically gathering facts which includes all attempted hosts in HostResults + FailedHosts
		firstRes := result.Results[0]
		if firstRes.HostResults != nil {
			for hid := range firstRes.HostResults {
				allHostIDs[hid] = true
			}
		}
		for _, hid := range firstRes.FailedHosts {
			allHostIDs[hid] = true
		}
	}

	// Just to be safe, iterate all results
	for _, res := range result.Results {
		if res.HostResults != nil {
			for hid := range res.HostResults {
				allHostIDs[hid] = true
			}
		}
		for _, hid := range res.FailedHosts {
			allHostIDs[hid] = true
		}
	}

	// OK count = Total - Failed
	result.OK = len(allHostIDs) - len(hostErrors)

	if err != nil {
		result.Success = false
		result.Duration = time.Since(startTime)
		return result, err
	}

	result.Success = result.Failed == 0
	result.Duration = time.Since(startTime)

	e.logger.Info("Playbook execution completed", "success", result.Success, "ok_hosts", result.OK, "changed_hosts", result.Changed, "failed_hosts", result.Failed, "skipped_steps", result.Skipped, "duration", result.Duration)

	return result, nil
}

// collectFactsForHosts collects system facts for all specified hosts
// Returns the list of hosts where facts collection was successful (or at least reachable)
// and a ModuleResult summarizing the operation
func (e *Executor) collectFactsForHosts(ctx context.Context, pb *playbook.Playbook, hosts []*inventory.Host) ([]*inventory.Host, ModuleResult) {
	successfulHosts, result, _ := e.collectFacts(ctx, pb, hosts)
	return successfulHosts, result
}

func (e *Executor) collectFacts(ctx context.Context, pb *playbook.Playbook, hosts []*inventory.Host) ([]*inventory.Host, ModuleResult, map[string]error) {
	startTime := time.Now()
	e.logger.Info("Collecting system facts for hosts", "count", len(hosts))

	var wg sync.WaitGroup
	var mutex sync.Mutex
	successfulHosts := make([]*inventory.Host, 0, len(hosts))

	// Track results for reporting
	hostResults := make(map[string]any)
	failedHostsByID := make(map[string]error)
	factsVars := make(map[string]any, len(hosts))

	semaphore := e.hostSemaphore(pb)

	for _, host := range hosts {
		wg.Add(1)
		semaphore <- struct{}{}

		go func(h *inventory.Host) {
			defer wg.Done()
			defer func() { <-semaphore }()
			defer func() {
				if r := recover(); r != nil {
					pErr := fmt.Errorf("panic collecting facts on host %s: %v", h.ID, r)
					e.logger.Error("Panic in facts collection worker", "host", h.ID, "panic", r)
					mutex.Lock()
					failedHostsByID[h.ID] = pErr
					mutex.Unlock()
				}
			}()
			// Get connection manager and config
			connManager, config, err := e.getConnectionManagerAndConfig(ctx, h)
			if err != nil {
				e.logger.Warn("Failed to get connection manager for facts collection", "host", h.ID, "error", err)
				mutex.Lock()
				failedHostsByID[h.ID] = err
				mutex.Unlock()
				return
			}

			// Create basic facts
			basicFacts := &SystemFacts{
				InventoryHostname: h.ID,
				ConnectionType:    string(config.ConnectorType),
				User:              h.User,
				Tags:              maps.Clone(h.Tags),
				DateTime:          newDateTimeFacts(time.Now()),
			}

			var facts *SystemFacts
			var success bool

			// Connect and collect facts
			conn, err := connManager.Connect(ctx, config)
			if err != nil {
				// Wrap in diagnostic for better error messages
				if config.ConnectorType == connector.ConnectionTypeSSH {
					diag := sshConnectFailureDiagnostic(h.ID, string(config.AuthMethod), err)
					e.logger.ErrorDiagnostic(diag)
				} else {
					e.logger.Warn("Failed to connect for facts collection", "host", h.ID, "error", err)
				}

				facts = basicFacts
				// Connection failed, so we exclude this host from successful list
				success = false
			} else {
				// Connection success!
				success = true

				facts, err = e.factsCollector.CollectFacts(ctx, h, conn)
				if err != nil {
					e.logger.Warn("Failed to collect facts", "host", h.ID, "error", err)
					facts = basicFacts
					// We connected but failed to collect facts.
					// This is "partial success" - the host IS reachable.
					// We keep it as successful so user can try to run other commands?
					// Yes, usually facts failure shouldn't stop execution unless it's connection failure.
					// But we might want to record warning.
				}
			}

			mutex.Lock()
			if success {
				successfulHosts = append(successfulHosts, h)
				hostResults[h.ID] = &module.ApplyResult{
					Changed: false,
					Message: "Facts collected",
					Details: map[string]any{"facts": facts},
				}
			} else {
				failedHostsByID[h.ID] = err
				// Do not add to hostResults as it counts towards "OK"
			}
			mutex.Unlock()

			// Convert facts struct to map for variable substitution
			factsMap := facts.ToMap()

			// Register facts as variables (substitutor batched after wg.Wait)
			factsVarName := fmt.Sprintf("host_%s_facts", h.ID)
			mutex.Lock()
			factsVars[factsVarName] = factsMap
			mutex.Unlock()
			e.conditionEvaluator.RegisterVariable(factsVarName, factsMap)

			// DO NOT register under standard names "facts" globally, as it creates a race condition
			// and makes it impossible to distinguish between hosts.
			// "facts" will be injected per-host during execution.

			e.logger.Debug("Registered system facts", "host", h.ID, "var", factsVarName)
		}(host)
	}
	wg.Wait()
	e.variableSubstitutor.RegisterVariables(factsVars)

	// Derive the failed host list and representative error deterministically
	// in input host order (goroutine completion order is nondeterministic).
	var failedHosts []string
	var failedHost *inventory.Host
	var hostErrs []error
	for _, h := range hosts {
		if herr, ok := failedHostsByID[h.ID]; ok {
			failedHosts = append(failedHosts, h.ID)
			hostErrs = append(hostErrs, herr)
			if failedHost == nil {
				failedHost = h
			}
		}
	}
	factsErr := errors.Join(hostErrs...)

	e.logger.Info("Facts collection completed", "successful_hosts", len(successfulHosts))

	result := ModuleResult{
		StepName:    "Gathering Facts",
		ModuleName:  "setup",
		Success:     len(failedHosts) < len(hosts), // Success if at least one works? Or checking standard behavior
		Changed:     false,
		Message:     fmt.Sprintf("Gathered facts for %d/%d hosts", len(successfulHosts), len(hosts)),
		Duration:    time.Since(startTime),
		HostResults: hostResults,
		FailedHost:  failedHost,
		FailedHosts: failedHosts,
	}
	if factsErr != nil {
		result.Error = factsErr
		result.ErrorMessage = factsErr.Error()
	}

	return successfulHosts, result, failedHostsByID
}

// getConnectionManagerAndConfig returns the appropriate connection manager and config for a host
func (e *Executor) getConnectionManagerAndConfig(ctx context.Context, host *inventory.Host) (connector.Manager, connector.ConnectionConfig, error) {
	// Determine connector type
	connType := connector.ConnectionTypeSSH
	if host.ConnectorType != "" {
		connType = connector.ConnectionType(host.ConnectorType)
	}

	connManager, exists := e.connManagers[connType]
	if !exists {
		return nil, connector.ConnectionConfig{}, fmt.Errorf("unsupported connector type: %s", connType)
	}

	// Disallow local execution when configured.
	if e.disallowLocal && e.targetResolver.isHostLocal(host) {
		return nil, connector.ConnectionConfig{}, fmt.Errorf("local host '%s' denied by security.disallow_local", host.ID)
	}

	// Perform decryption for the password if one is provided
	// For SSH password auth, we fall back to SudoPassword if Password is not set
	var decryptedPassword string
	passwordToDecrypt := host.Password
	if passwordToDecrypt == "" && strings.EqualFold(host.AuthMethod, "password") {
		passwordToDecrypt = host.SudoPassword
	}

	if passwordToDecrypt != "" {
		dec, err := crypto.DecryptCredential(host.CredentialKey, passwordToDecrypt)
		if err != nil {
			e.logger.Warn("Failed to decrypt host password", "host", host.ID, "error", err)
		} else {
			decryptedPassword = dec
		}
	}

	// Determine the host to connect to: try hostname first, then address
	e.resolvedAddrMutex.RLock()
	targetHost, hasCached := e.resolvedAddresses[host.ID]
	e.resolvedAddrMutex.RUnlock()

	if !hasCached {
		if connType == connector.ConnectionTypeLocal {
			targetHost = "localhost"
		} else if host.Address != "" {
			// Prefer the explicitly configured `address` directly instead of stalling
			// on DNS/TCP probes against logical inventory host IDs (e.g. "windows-local").
			targetHost = host.Address
		} else {
			targetHost = host.ID
		}
		e.resolvedAddrMutex.Lock()
		e.resolvedAddresses[host.ID] = targetHost
		e.resolvedAddrMutex.Unlock()
	}

	// Create connection config
	config := connector.ConnectionConfig{
		HostID:        host.ID,
		Host:          targetHost,
		Port:          host.Port,
		User:          host.User,
		Password:      decryptedPassword,
		Timeout:       10 * time.Second,
		ConnectorType: connType,
		AuthMethod:    host.AuthMethod,
	}

	if host.Metadata != nil {
		if strings.ToLower(host.Metadata["insecure"]) == "true" || strings.ToLower(host.Metadata["winrm_insecure"]) == "true" {
			config.Insecure = true
		}
		if strings.ToLower(host.Metadata["winrm_use_https"]) == "true" {
			config.UseHTTPS = true
		}
	}

	if config.Port == 0 {
		switch connType {
		case connector.ConnectionTypeSSH:
			config.Port = 22
		case connector.ConnectionTypeWinRM:
			config.Port = 5985
		}
	}

	if connType == connector.ConnectionTypeSSH {
		if strings.EqualFold(host.AuthMethod, "agent") {
			config.UseAgent = true
		}
		if host.KeyFile != "" {
			config.PrivateKeyPath = expandKeyPath(host.KeyFile)
		} else if !strings.EqualFold(host.AuthMethod, "password") && !strings.EqualFold(host.AuthMethod, "agent") {
			if defaultKey := findDefaultSSHKey(); defaultKey != "" {
				config.PrivateKeyPath = defaultKey
			}
		}

		if len(host.SSHJump) > 0 {
			for _, jump := range host.SSHJump {
				invJump := e.lookupJumpHost(jump.Host, host.ID)

				var hopConfig connector.SSHHopConfig
				// Resolution priority: 1) inventory host, 2) hostname (DNS), 3) IP fallback.
				if invJump != nil {
					if invJump.Address != "" {
						hopConfig.Host = invJump.Address
					} else {
						hopConfig.Host = invJump.ID
					}
				} else {
					hopConfig.Host = strings.TrimSpace(jump.Host)
				}

				hopConfig.Port = jump.Port
				if hopConfig.Port == 0 && invJump != nil {
					hopConfig.Port = invJump.Port
				}
				if hopConfig.Port == 0 {
					hopConfig.Port = 22
				}

				hopConfig.User = jump.User
				if hopConfig.User == "" && invJump != nil {
					hopConfig.User = invJump.User
				}

				authMethod := jump.AuthMethod
				if authMethod == "" && invJump != nil {
					authMethod = invJump.AuthMethod
				}
				hopConfig.AuthMethod = authMethod

				if jump.Password != "" {
					// Stored encrypted by the web UI; plaintext (YAML inventories) passes through.
					if dec, err := crypto.DecryptCredential(host.CredentialKey, jump.Password); err != nil {
						e.logger.Warn("Failed to decrypt jump host password", "host", host.ID, "jump", jump.Host, "error", err)
					} else {
						hopConfig.Password = dec
					}
				} else if invJump != nil && (strings.EqualFold(authMethod, "password") || strings.EqualFold(authMethod, "key+password") || (authMethod == "" && jump.KeyFile == "" && invJump.KeyFile == "")) {
					invPass := invJump.Password
					if invPass == "" && strings.EqualFold(authMethod, "password") {
						invPass = invJump.SudoPassword
					}
					if invPass != "" {
						if dec, err := crypto.DecryptCredential(invJump.CredentialKey, invPass); err != nil {
							e.logger.Warn("Failed to decrypt inventory jump host password", "host", host.ID, "jump", invJump.ID, "error", err)
						} else {
							hopConfig.Password = dec
						}
					}
				}

				switch {
				case strings.EqualFold(authMethod, "password"):
					// Password-only jump hop: do not attach keys or agent.
				case strings.EqualFold(authMethod, "agent"):
					hopConfig.UseAgent = true
					if jump.KeyFile != "" {
						hopConfig.PrivateKeyPath = expandKeyPath(jump.KeyFile)
					} else if invJump != nil && invJump.KeyFile != "" {
						hopConfig.PrivateKeyPath = expandKeyPath(invJump.KeyFile)
					}
				default:
					switch {
					case jump.KeyFile != "":
						hopConfig.PrivateKeyPath = expandKeyPath(jump.KeyFile)
					case invJump != nil && invJump.KeyFile != "":
						hopConfig.PrivateKeyPath = expandKeyPath(invJump.KeyFile)
					case hopConfig.Password == "" || strings.EqualFold(authMethod, "key") || strings.EqualFold(authMethod, "ssh_key") || strings.EqualFold(authMethod, "key+password"):
						// Inherit the target host's resolved server-local key, falling back to ~/.ssh default.
						if config.PrivateKeyPath != "" {
							hopConfig.PrivateKeyPath = config.PrivateKeyPath
						} else if defaultKey := findDefaultSSHKey(); defaultKey != "" {
							hopConfig.PrivateKeyPath = defaultKey
						}
					}
				}
				config.SSHJump = append(config.SSHJump, hopConfig)
			}
		}
	}

	return connManager, config, nil
}

// CheckReachability checks if a host is reachable using getConnectionManagerAndConfig logic (caching included)
func (e *Executor) CheckReachability(ctx context.Context, host *inventory.Host) error {
	// Use the smart connection logic that handles caching and resolution
	manager, config, err := e.getConnectionManagerAndConfig(ctx, host)
	if err != nil {
		return err
	}

	// Try to connect. If successful, we do NOT close the connection effectively.
	// The manager keeps it in the pool.
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	_, err = manager.Connect(connectCtx, config)

	// If local targeting is explicitly denied, reject even if the host appears local
	if e.disallowLocal && e.targetResolver.isHostLocal(host) {
		return fmt.Errorf("local host '%s' denied by security.disallow_local", host.ID)
	}

	// If it's a local connection, it's always reachable, except on an actual error forming connection
	if host.ConnectorType == string(connector.ConnectionTypeLocal) || host.ID == "localhost" {
		return nil
	}

	return err
}

// executeModules executes modules respecting dependencies
func (e *Executor) executeModules(ctx context.Context, pb *playbook.Playbook, result *ExecutionResult, initialHosts []*inventory.Host, totalFleetHosts int) error {
	if totalFleetHosts <= 0 {
		totalFleetHosts = len(initialHosts)
	}
	// Account for any hosts that already failed before executeModules (e.g. during fact gathering)
	preFailedCount := 0
	if totalFleetHosts > len(initialHosts) {
		preFailedCount = totalFleetHosts - len(initialHosts)
	}
	// Keep track of active hosts. If a host fails, remove it from this list.
	activeHosts := make([]*inventory.Host, len(initialHosts))
	copy(activeHosts, initialHosts)

	// Map generic failures to specific failed hosts if possible
	failedHostIDs := make(map[string]bool)

	// Execute each step using the resolved targets
	steps, cyclic := orderStepsByDependency(pb.Steps)
	if cyclic {
		e.logger.Warn("Cyclic depends_on detected, running remaining steps in document order", "playbook", pb.Metadata.Name)
	}
	for _, step := range steps {
		// If no hosts are left, halt execution and report failure if hosts failed
		if len(activeHosts) == 0 {
			e.logger.Warn("No active hosts left for execution, stopping playbook")
			if len(failedHostIDs) > 0 || preFailedCount > 0 {
				return fmt.Errorf("no active hosts remaining: all targeted hosts failed")
			}
			break
		}
		// Handle Playbook call inline
		hostsForStep := activeHosts
		if len(step.Targets) > 0 {
			resolvedStepHosts, err := e.resolveStepTargets(step.Targets, activeHosts, false)
			if err != nil {
				if diag, ok := diagnostic.As(err); ok {
					e.logger.ErrorDiagnostic(diag)
					return diag
				}
				e.logger.Error("Failed to resolve step targets", "step", step.Name, "targets", step.Targets, "error", err)
				return err
			}
			hostsForStep = resolvedStepHosts
			if len(hostsForStep) == 0 {
				stepName := step.Name
				if stepName == "" {
					stepName = step.Module
					if stepName == "" {
						stepName = "playbook"
					}
				}
				e.logger.Info("Skipping step (no active hosts match step targets)", "step", stepName, "targets", step.Targets)
				result.Skipped += len(activeHosts)
				result.Results = append(result.Results, ModuleResult{
					StepName:   stepName,
					ModuleName: step.Module,
					Skipped:    true,
					Success:    true,
					Message:    fmt.Sprintf("Skipping step: %s (unmatched targets: %v)", stepName, step.Targets),
				})
				continue
			}
		}

		// Check `when` condition against `hostsForStep` (preserving any step-level target filtering)
		if strings.TrimSpace(step.When) != "" {
			filteredHosts := make([]*inventory.Host, 0, len(hostsForStep))
			var condErrors []error
			var failedCondHosts []string

			for _, h := range hostsForStep {
				condScope := e.buildConditionVariables(h.ID)
				whenExpr := step.When
				if strings.Contains(whenExpr, "{{") {
					sub, sErr := e.variableSubstitutor.SubstituteText(whenExpr, e.buildHostScope(h.ID), false)
					if sErr != nil {
						e.logger.Error("Failed to substitute variables in 'when' condition", "host", h.ID, "condition", step.When, "error", sErr)
						condErrors = append(condErrors, sErr)
						failedCondHosts = append(failedCondHosts, h.ID)
						continue
					}
					whenExpr = sub
				}

				conditionMet, err := condition.EvaluateWithVariables(whenExpr, condScope)
				if err != nil {
					e.logger.Error("Condition evaluation failed for host", "host", h.ID, "condition", step.When, "error", err)
					condErrors = append(condErrors, err)
					failedCondHosts = append(failedCondHosts, h.ID)
					continue
				}

				if conditionMet {
					filteredHosts = append(filteredHosts, h)
				}
			}

			if len(failedCondHosts) > 0 {
				stepName := step.Name
				if stepName == "" {
					stepName = step.Module
					if stepName == "" {
						stepName = "playbook"
					}
				}
				joinedErr := errors.Join(condErrors...)
				result.Results = append(result.Results, ModuleResult{
					StepName:     stepName,
					ModuleName:   step.Module,
					Success:      len(filteredHosts) > 0,
					Error:        joinedErr,
					ErrorMessage: joinedErr.Error(),
					FailedHosts:  failedCondHosts,
				})
				failedSet := make(map[string]bool, len(failedCondHosts))
				for _, fid := range failedCondHosts {
					failedSet[fid] = true
					failedHostIDs[fid] = true
				}
				nextActive := make([]*inventory.Host, 0, len(activeHosts))
				for _, ah := range activeHosts {
					if !failedSet[ah.ID] {
						nextActive = append(nextActive, ah)
					}
				}
				activeHosts = nextActive
				if len(filteredHosts) == 0 {
					diag := diagnostic.ExecutionFailedError(stepName, failedCondHosts[0], condErrors[0])
					e.logger.ErrorDiagnostic(diag)
					return diag
				}
				if exceeded, reason := playbook.FailureThresholdExceeded(pb, &step, preFailedCount+len(failedHostIDs), totalFleetHosts); exceeded {
					diag := diagnostic.ExecutionFailedError(stepName, failedCondHosts[0], condErrors[0]).
						WithNote(fmt.Sprintf("Playbook halted at step barrier: %s", reason))
					result.Results[len(result.Results)-1].Success = false
					e.logger.ErrorDiagnostic(diag)
					return diag
				}
			}

			if len(filteredHosts) == 0 {
				stepName := step.Name
				if stepName == "" {
					stepName = step.Module
					if stepName == "" {
						stepName = "playbook"
					}
				}
				e.logger.Info("Skipping step (all hosts filtered by condition)", "step", stepName, "module", step.Module, "condition", step.When)
				result.Skipped += len(hostsForStep)
				result.Results = append(result.Results, ModuleResult{
					StepName:   stepName,
					ModuleName: step.Module,
					Skipped:    true,
					Success:    true,
					Message:    fmt.Sprintf("Skipping step: %s (condition: %s)", stepName, step.When),
				})
				continue
			}

			hostsForStep = filteredHosts
		}

		// Handle Playbook call inline (now honoring step-level targets and when!)
		if step.Playbook != nil {
			moduleResult := e.executePlaybookStep(ctx, pb, step, hostsForStep, pb.Filename)
			result.Results = append(result.Results, moduleResult)

			if len(moduleResult.FailedHosts) > 0 {
				newActiveHosts := make([]*inventory.Host, 0, len(activeHosts))
				for _, h := range activeHosts {
					failed := false
					for _, failedID := range moduleResult.FailedHosts {
						if h.ID == failedID {
							failed = true
							break
						}
					}
					if !failed {
						newActiveHosts = append(newActiveHosts, h)
					} else {
						failedHostIDs[h.ID] = true
					}
				}
				activeHosts = newActiveHosts
			}

			if !moduleResult.Success {
				hostID := "unknown"
				if moduleResult.FailedHost != nil {
					hostID = moduleResult.FailedHost.ID
				} else if len(moduleResult.FailedHosts) > 0 {
					hostID = moduleResult.FailedHosts[0]
				} else if len(hostsForStep) > 0 {
					hostID = hostsForStep[0].ID
				}

				moduleName := moduleResult.ModuleName
				if moduleName == "" {
					moduleName = step.Name
					if moduleName == "" {
						moduleName = "playbook"
					}
				}

				diag := diagnostic.PlaybookExecutionFailedError(moduleName, hostID, moduleResult.Error)
				e.logger.ErrorDiagnostic(diag)
				return diag
			}

			if len(moduleResult.FailedHosts) > 0 {
				if exceeded, reason := playbook.FailureThresholdExceeded(pb, &step, preFailedCount+len(failedHostIDs), totalFleetHosts); exceeded {
					hostID := moduleResult.FailedHosts[0]
					diag := diagnostic.PlaybookExecutionFailedError(step.Name, hostID, moduleResult.Error).
						WithNote(fmt.Sprintf("Playbook halted at step barrier: %s", reason))
					result.Results[len(result.Results)-1].Success = false
					e.logger.ErrorDiagnostic(diag)
					return diag
				}
			}
			continue
		}
		moduleResult := e.redactModuleResultPresentation(e.executeModule(ctx, pb, step, hostsForStep))
		result.Results = append(result.Results, moduleResult)

		// Filter out failed hosts
		if len(moduleResult.FailedHosts) > 0 {
			newActiveHosts := make([]*inventory.Host, 0, len(activeHosts))
			for _, h := range activeHosts {
				failed := false
				for _, failedID := range moduleResult.FailedHosts {
					if h.ID == failedID {
						failed = true
						break
					}
				}
				if !failed {
					newActiveHosts = append(newActiveHosts, h)
				} else {
					failedHostIDs[h.ID] = true
				}
			}
			activeHosts = newActiveHosts
		}

		if !moduleResult.Success {
			// All hosts targeted by this step failed (or a step-wide error occurred).
			hostID := "unknown"
			if moduleResult.FailedHost != nil {
				hostID = moduleResult.FailedHost.ID
			} else if len(moduleResult.FailedHosts) > 0 {
				hostID = moduleResult.FailedHosts[0]
			} else if len(hostsForStep) > 0 {
				hostID = hostsForStep[0].ID
			}
			diag := diagnostic.ExecutionFailedError(step.Module, hostID, moduleResult.Error)
			e.logger.ErrorDiagnostic(diag)
			return diag
		}

		// Check whether cumulative failed hosts across the fleet breached fail_fast / max_fail_percentage
		if len(moduleResult.FailedHosts) > 0 {
			if exceeded, reason := playbook.FailureThresholdExceeded(pb, &step, preFailedCount+len(failedHostIDs), totalFleetHosts); exceeded {
				hostID := moduleResult.FailedHosts[0]
				if moduleResult.FailedHost != nil {
					hostID = moduleResult.FailedHost.ID
				}
				stepLabel := step.Module
				if stepLabel == "" {
					stepLabel = step.Name
				}
				diag := diagnostic.ExecutionFailedError(stepLabel, hostID, moduleResult.Error).
					WithNote(fmt.Sprintf("Playbook halted at step barrier: %s", reason))
				result.Results[len(result.Results)-1].Success = false
				e.logger.ErrorDiagnostic(diag)
				return diag
			}
		}

		// Register result if specified
		if step.Register != "" {
			if len(moduleResult.HostResults) > 0 {
				// Register per host; substitutor variables are batched into one snapshot copy
				hostVarsBatch := make(map[string]any, len(moduleResult.HostResults))
				for hostID, resInterface := range moduleResult.HostResults {
					if applyRes, ok := resInterface.(*module.ApplyResult); ok {
						hostDetails := applyRes.Details
						if hostDetails == nil {
							hostDetails = make(map[string]any)
						}
						// Create a copy to prevent accidental sharing
						detailsCopy := make(map[string]any)
						for k, v := range hostDetails {
							detailsCopy[k] = v
						}
						detailsCopy["changed"] = applyRes.Changed
						detailsCopy["success"] = true

						varName := fmt.Sprintf("host_%s_vars", hostID)
						// Copy the existing host vars map instead of mutating the
						// snapshot's reference in place. GetVariable returns a
						// reference into the atomic snapshot; mutating it directly
						// would corrupt the snapshot for any concurrent reader and
						// bypass the copy-on-write semantics.
						existingVars, exists := e.variableSubstitutor.GetVariable(varName)
						hostVarsMap := make(map[string]any)
						if exists && existingVars != nil {
							if m, ok := existingVars.(map[string]any); ok {
								for k, v := range m {
									hostVarsMap[k] = v
								}
							}
						}
						hostVarsMap[step.Register] = detailsCopy
						hostVarsBatch[varName] = hostVarsMap
						e.conditionEvaluator.RegisterVariable(varName, hostVarsMap)
					}
				}
				e.variableSubstitutor.RegisterVariables(hostVarsBatch)
			}
			e.logger.Debug("Registered result variable per host", "name", step.Register, "hosts", len(moduleResult.HostResults))
		}
	}

	return nil
}

// executeModule executes a single module
// Now takes hosts as argument
func (e *Executor) executeModule(ctx context.Context, pb *playbook.Playbook, moduleConfig playbook.Step, hosts []*inventory.Host) ModuleResult {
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
			Diagnostic:   diag.ToStructuredData(),
			Duration:     time.Since(startTime),
		}
	}

	// Validate static `as` declaration early; per-host templating is resolved below.
	if _, err := playbook.ResolveStepAs(pb, &moduleConfig, e.defaultAsUser, e.defaultEscalate); err != nil {
		filename := "playbook.yaml"
		if pb != nil && pb.Filename != "" {
			filename = pb.Filename
		}
		diag := diagnostic.PlaybookValidationError(filename, err.Error(), "")
		e.logger.ErrorDiagnostic(diag)
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Error:        diag,
			ErrorMessage: diag.Error(),
			Diagnostic:   diag.ToStructuredData(),
			Duration:     time.Since(startTime),
		}
	}
	// Substitute variables in config - GLOBAL level
	// This only works for non-host-specific variables.
	// Host-specific variables like "facts" must be substituted per host.
	// However, to keep backward compatibility or common vars, we can try globally first,
	// BUT be careful not to fail if "facts" are missing.
	// Actually, we should defer substitution to the host loop if possible, or do it twice?
	// The current VariableSubstitutor fails if a variable is missing.
	// So we cannot substitute globally if the config contains "facts".
	//
	// Strategy:
	// 1. Check if config uses defaults only? No.
	// 2. We will substitute per-host inside the loop.
	// 3. BUT we need to handle localhost special case separately.

	// Special case for localhost debug modules - run without SSH
	if len(hosts) == 1 && hosts[0].ID == "localhost" && moduleConfig.Module == "debug" {
		// Substitute variables for localhost using its isolated host scope
		hostScope := e.buildHostScope(hosts[0].ID)
		if subName, nErr := e.variableSubstitutor.SubstituteText(stepName, hostScope, false); nErr == nil {
			stepName = subName
		}
		resolvedAs, asErr := e.resolveStepAsForHost(pb, &moduleConfig, hostScope, false)
		if asErr != nil {
			diag := diagnostic.ExecutionFailedError(moduleConfig.Module, hosts[0].ID, asErr)
			return ModuleResult{
				StepName:     stepName,
				ModuleName:   moduleConfig.Module,
				Success:      false,
				Error:        asErr,
				ErrorMessage: asErr.Error(),
				Diagnostic:   diag.ToStructuredData(),
				Duration:     time.Since(startTime),
				FailedHost:   hosts[0],
				FailedHosts:  []string{hosts[0].ID},
			}
		}
		substitutedConfig, err := e.variableSubstitutor.SubstituteWithScope(moduleConfig.Config, hostScope)
		if err != nil {
			e.logger.Error("Variable substitution failed for localhost", "step", stepName, "error", err)
			diag, ok := diagnostic.As(err)
			if !ok {
				diag = diagnostic.NewError(diagnostic.ErrCodeExecutionVariable, "variable substitution failed").
					WithNote(fmt.Sprintf("Step: %s", stepName)).
					WithNote(fmt.Sprintf("Error: %v", err)).
					WithRelatedError(diagnostic.ErrCodeVariableNotFound).
					WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#using-variables")
			}
			return ModuleResult{
				StepName:     stepName,
				ModuleName:   moduleConfig.Module,
				Success:      false,
				Message:      fmt.Sprintf("Variable substitution failed: %v", err),
				Error:        diag,
				ErrorMessage: diag.Error(),
				Diagnostic:   diag.ToStructuredData(),
				Duration:     time.Since(startTime),
			}
		}

		configMapCopy := make(map[string]any)
		for k, v := range substitutedConfig {
			configMapCopy[k] = v
		}
		configMapCopy["_host"] = "localhost"

		e.logger.Debug("Running module locally", "host", hosts[0].ID)
		stepCtx := connector.WithEscalation(ctx, escalationContextConfig(resolvedAs, e.hostEscalationPassword(hosts[0])))
		execResult, err := mod.Apply(stepCtx, configMapCopy)
		if err != nil {
			e.logger.Error("Step execution failed", "step", stepName, "module", moduleConfig.Module, "error", err)
			diag := diagnostic.ExecutionFailedError(moduleConfig.Module, hosts[0].ID, err)
			return ModuleResult{
				StepName:     stepName,
				ModuleName:   moduleConfig.Module,
				Success:      false,
				Error:        err,
				ErrorMessage: err.Error(),
				Diagnostic:   diag.ToStructuredData(),
				Duration:     time.Since(startTime),
				FailedHost:   hosts[0],
				FailedHosts:  []string{hosts[0].ID},
			}
		}

		e.logger.Info("Step completed successfully", "step", stepName, "module", moduleConfig.Module, "message", execResult.Message)

		// Create host results map for data consistency
		hostResults := make(map[string]any)
		hostResults[hosts[0].ID] = execResult

		return ModuleResult{
			StepName:    stepName,
			ModuleName:  moduleConfig.Module,
			Success:     true,
			Changed:     execResult.Changed,
			Message:     execResult.Message,
			Duration:    time.Since(startTime),
			Details:     execResult.Details,
			HostResults: hostResults,
		}
	}

	// Execute module for each host
	var anySuccess bool
	var failedHosts []string
	// keep track of individual host errors for richer diagnostics
	hostErrors := make(map[string]error)
	hostResults := make(map[string]any)

	var wg sync.WaitGroup
	var mutex sync.Mutex

	semaphore := e.hostSemaphore(pb)

	for _, host := range hosts {
		wg.Add(1)
		semaphore <- struct{}{}

		go func(h *inventory.Host) {
			defer wg.Done()
			defer func() { <-semaphore }()
			defer func() {
				if r := recover(); r != nil {
					pErr := fmt.Errorf("panic executing module %s on host %s: %v", moduleConfig.Module, h.ID, r)
					e.logger.Error("Panic in module execution worker", "step", stepName, "module", moduleConfig.Module, "host", h.ID, "panic", r)
					mutex.Lock()
					failedHosts = append(failedHosts, h.ID)
					hostErrors[h.ID] = pErr
					mutex.Unlock()
				}
			}()
			// Ensure connection is active
			connManager, config, err := e.getConnectionManagerAndConfig(ctx, h)
			if err != nil {
				e.logger.Error("Failed to get connection config", "host", h.ID, "error", err)
				mutex.Lock()
				failedHosts = append(failedHosts, h.ID)
				hostErrors[h.ID] = err
				mutex.Unlock()
				return
			}

			// Establish connection (or verify existing one)
			if _, err := connManager.Connect(ctx, config); err != nil {
				if config.ConnectorType == connector.ConnectionTypeSSH {
					diag := sshConnectFailureDiagnostic(h.ID, string(config.AuthMethod), err)
					e.logger.ErrorDiagnostic(diag)
				} else {
					e.logger.Warn("Failed to connect to host", "host", h.ID, "error", err)
				}
				mutex.Lock()
				failedHosts = append(failedHosts, h.ID)
				hostErrors[h.ID] = err
				mutex.Unlock()
				return
			}

			// Prepare host-specific variables
			hostScope := e.buildHostScope(h.ID)

			resolvedAs, asErr := e.resolveStepAsForHost(pb, &moduleConfig, hostScope, false)
			if asErr != nil {
				e.logger.Error("Privilege declaration resolution failed", "step", stepName, "module", moduleConfig.Module, "host", h.ID, "error", asErr)
				mutex.Lock()
				failedHosts = append(failedHosts, h.ID)
				hostErrors[h.ID] = asErr
				mutex.Unlock()
				return
			}

			// Substitute variables in config using host scope
			hostSubstitutedConfig, err := e.variableSubstitutor.SubstituteWithScope(moduleConfig.Config, hostScope)
			if err != nil {
				e.logger.Error("Variable substitution failed", "step", stepName, "module", moduleConfig.Module, "host", h.ID, "error", err)
				mutex.Lock()
				failedHosts = append(failedHosts, h.ID)
				hostErrors[h.ID] = err
				mutex.Unlock()
				return
			}

			// Create a copy of the substituted config map with host information
			configMapCopy := make(map[string]any)
			for k, v := range hostSubstitutedConfig {
				configMapCopy[k] = v
			}

			// Add host info to config
			configMapCopy["_host"] = h.ID
			configMapCopy["_host_address"] = h.Address
			configMapCopy["_host_key"] = fmt.Sprintf("%s@%s:%d", h.User, h.ID, h.Port)

			// Add OS family from facts if available
			if facts, ok := hostScope["facts"].(map[string]any); ok {
				if osFamily, ok := facts["os_family"].(string); ok {
					configMapCopy["_host_os_family"] = osFamily
				}
			}

			sudoPass := e.hostEscalationPassword(h)
			stepCtx := connector.WithEscalation(ctx, escalationContextConfig(resolvedAs, sudoPass))
			stepCtx = e.withContentFileContext(stepCtx, pb, hostScope, false, stepName, h.ID)

			// Validate module configuration
			if err := mod.Validate(configMapCopy); err != nil {
				e.logger.Error("Configuration validation failed", "step", stepName, "module", moduleConfig.Module, "host", h.ID, "error", err)
				mutex.Lock()
				failedHosts = append(failedHosts, h.ID)
				hostErrors[h.ID] = err
				mutex.Unlock()
				return
			}
			// Apply the module with the updated config
			e.logger.Debug("Applying module", "module", moduleConfig.Module, "host", h.ID)
			res, err := mod.Apply(stepCtx, configMapCopy)

			mutex.Lock()
			defer mutex.Unlock()

			if err != nil {
				e.logger.Error("Step execution failed", "step", stepName, "module", moduleConfig.Module, "host", h.ID, "error", err)
				failedHosts = append(failedHosts, h.ID)
				hostErrors[h.ID] = err
			} else {
				anySuccess = true
				execResult = res // This only keeps the last successful result, which is consistent with previous behavior
				hostResults[h.ID] = res
			}
		}(host)
	}
	wg.Wait()

	// Derive the failed host list, representative host, and primary error
	// deterministically in input host order: goroutine completion order and
	// map iteration order are both nondeterministic.
	failedSet := make(map[string]struct{}, len(failedHosts))
	for _, id := range failedHosts {
		failedSet[id] = struct{}{}
	}
	failedHosts = failedHosts[:0]
	var failedHost *inventory.Host
	var hostErrs []error
	for _, h := range hosts {
		if _, ok := failedSet[h.ID]; ok {
			failedHosts = append(failedHosts, h.ID)
			if failedHost == nil {
				failedHost = h
			}
			if herr, ok := hostErrors[h.ID]; ok {
				hostErrs = append(hostErrs, herr)
			}
		}
	}
	primaryErr := errors.Join(hostErrs...)

	if !anySuccess {
		errorMsg := "All hosts failed"
		if primaryErr != nil {
			errorMsg = primaryErr.Error()
		}
		if len(failedHosts) > 0 {
			errorMsg = fmt.Sprintf("%s (failed hosts: %s)", errorMsg, strings.Join(failedHosts, ", "))
		}

		// Determine representative host ID for diagnostic
		hostID := "unknown"
		if failedHost != nil {
			hostID = failedHost.ID
		} else if len(failedHosts) > 0 {
			hostID = failedHosts[0]
		}

		diag := diagnostic.ExecutionFailedError(moduleConfig.Module, hostID, primaryErr)
		// add extra notes for all host-specific errors
		for _, h := range hosts {
			if herr, ok := hostErrors[h.ID]; ok {
				diag.WithNote(fmt.Sprintf("Host %s error: %v", h.ID, herr))
			}
		}

		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Error:        primaryErr,
			ErrorMessage: errorMsg,
			Diagnostic:   diag.ToStructuredData(),
			Duration:     time.Since(startTime),
			FailedHost:   failedHost,
			FailedHosts:  failedHosts,
		}
	}
	if len(failedHosts) > 0 {
		e.logger.Warn("Some hosts failed", "failed", strings.Join(failedHosts, ", "))
	}

	// Check if execResult is nil (this could happen if no hosts were processed)
	if execResult == nil {
		errorMsg := "no result from module execution"
		diag := diagnostic.ExecutionFailedError(moduleConfig.Module, "unknown", fmt.Errorf("%s", errorMsg))
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   moduleConfig.Module,
			Success:      false,
			Error:        fmt.Errorf("%s", errorMsg),
			ErrorMessage: errorMsg,
			Diagnostic:   diag.ToStructuredData(),
			Duration:     time.Since(startTime),
			FailedHosts:  failedHosts,
		}
	}

	e.logger.Info("Step completed successfully", "step", stepName, "module", moduleConfig.Module, "message", execResult.Message)

	// Check if all messages are the same to avoid confusing logs
	// that look like they come from a single host
	finalMessage := execResult.Message
	allSame := true
	var firstMessage string
	var msgCount int

	for _, res := range hostResults {
		if applyRes, ok := res.(*module.ApplyResult); ok {
			if msgCount == 0 {
				firstMessage = applyRes.Message
			} else if applyRes.Message != firstMessage {
				allSame = false
				break
			}
			msgCount++
		}
	}

	// If all messages are the same and contain a count that can be aggregated
	if allSame && len(hostResults) > 1 && strings.HasPrefix(firstMessage, "OK: 1 ") {
		// Aggregate the count: replace "OK: 1 " with "OK: X " where X is the number of hosts
		// Also handle pluralization: "1 host" -> "X hosts"
		remaining := firstMessage[6:] // Remove "OK: 1 "
		if strings.HasPrefix(remaining, "host ") {
			finalMessage = fmt.Sprintf("OK: %d hosts %s", len(hostResults), remaining[5:])
		} else {
			finalMessage = fmt.Sprintf("OK: %d %s", len(hostResults), remaining)
		}
	} else if !allSame && len(hostResults) > 1 {
		finalMessage = fmt.Sprintf("Completed on %d hosts", len(hostResults))
	}

	partialRes := ModuleResult{
		StepName:    stepName,
		ModuleName:  moduleConfig.Module,
		Success:     true,
		Changed:     execResult.Changed,
		Message:     finalMessage,
		Duration:    time.Since(startTime),
		Details:     execResult.Details,
		HostResults: hostResults,
		FailedHost:  failedHost, // First failed host in input order, if any
		FailedHosts: failedHosts,
	}
	if primaryErr != nil {
		partialRes.Error = primaryErr
		partialRes.ErrorMessage = primaryErr.Error()
	}
	return partialRes
}

// String returns a full string representation of the execution plan.
func (p *Plan) String() string {
	return p.Render(true)
}

// Render formats the plan. When includeUnchanged is false, steps and hosts
// with no changes and no errors are omitted.
func (p *Plan) Render(includeUnchanged bool) string {
	hostSet := make(map[string]struct{})
	var changed, errored, unchanged int
	for _, module := range p.Modules {
		for hostID, hostPlan := range module.HostPlans {
			hostSet[hostID] = struct{}{}
			switch {
			case hostPlan.Error != nil:
				errored++
			case hostPlan.WillChange:
				changed++
			default:
				unchanged++
			}
		}
	}

	var b strings.Builder
	b.WriteString("Execution Plan:\n")
	b.WriteString("==============\n")
	fmt.Fprintf(&b, "Steps: %d | Hosts: %d | Changed: %d | Errors: %d | Unchanged: %d\n",
		len(p.Modules), len(hostSet), changed, errored, unchanged)

	for _, module := range p.Modules {
		var block strings.Builder
		fmt.Fprintf(&block, "\nStep: %s (Module: %s)\n", module.Name, module.Type)

		shown := false
		for _, hostID := range slices.Sorted(maps.Keys(module.HostPlans)) {
			hostPlan := module.HostPlans[hostID]
			switch {
			case hostPlan.Error != nil:
				fmt.Fprintf(&block, "  Host: %s\n    Error: %v\n", hostID, hostPlan.Error)
				shown = true
			case hostPlan.WillChange:
				fmt.Fprintf(&block, "  Host: %s\n    Changes:\n", hostID)
				for _, change := range hostPlan.Changes {
					fmt.Fprintf(&block, "      + %s\n", change)
				}
				shown = true
			case includeUnchanged:
				fmt.Fprintf(&block, "  Host: %s\n    No changes required\n", hostID)
				shown = true
			}
		}

		if shown {
			b.WriteString(block.String())
		}
	}

	return b.String()
}

// lookupJumpHost resolves a jump host reference against the loaded inventories
// (exact ID first, then case-insensitive ID), excluding self and non-SSH hosts.
func (e *Executor) lookupJumpHost(hostRef, selfID string) *inventory.Host {
	if e.invMgr == nil {
		return nil
	}
	ref := strings.TrimSpace(hostRef)
	if ref == "" {
		return nil
	}
	isValidJump := func(h *inventory.Host) bool {
		if h == nil || h.ID == selfID {
			return false
		}
		ct := strings.ToLower(strings.TrimSpace(h.ConnectorType))
		return ct == "" || ct == string(connector.ConnectionTypeSSH)
	}
	if h, err := e.invMgr.GetHost(ref); err == nil && isValidJump(h) {
		return h
	}
	for _, h := range e.invMgr.GetAllHosts() {
		if strings.EqualFold(h.ID, ref) && isValidJump(h) {
			return h
		}
	}
	return nil
}

// expandKeyPath resolves a leading ~ in an SSH key path, returning the input unchanged on failure.
func expandKeyPath(p string) string {
	if strings.HasPrefix(p, "~") {
		if exp, err := expandTilde(p); err == nil {
			return filepath.Clean(exp)
		}
	}
	return p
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

// SetDefaultEscalation sets CLI-level escalation defaults, the lowest
// precedence layer beneath playbook-level and step-level `as` declarations.
func (e *Executor) SetDefaultEscalation(user string, escalate bool) {
	e.defaultAsUser = user
	e.defaultEscalate = escalate
}

// hostEscalationPassword returns the decrypted sudo password for a host,
// preferring SudoPassword and falling back to the login Password for
// backward compatibility. On decryption failure the stored value is kept
// (and will fail sudo) to match the historical behavior.
func (e *Executor) hostEscalationPassword(h *inventory.Host) string {
	sudoPass := h.SudoPassword
	if sudoPass == "" {
		sudoPass = h.Password
	}
	if sudoPass != "" {
		decPass, err := crypto.DecryptCredential(h.CredentialKey, sudoPass)
		if err != nil {
			e.logger.Warn("Failed to decrypt host sudo/password in module", "host", h.ID, "error", err)
		} else {
			sudoPass = decPass
		}
	}
	return sudoPass
}

// escalationContextConfig converts a resolved privilege declaration into the
// connector escalation config attached to the execution context. A forbidden
// step maps to nil, which every ExecuteEscalatedCommand implementation
// rejects with connector.ErrEscalationForbidden.
func escalationContextConfig(resolved playbook.ResolvedAs, password string) *connector.EscalationConfig {
	if resolved.Forbidden {
		return nil
	}
	method := resolved.Method
	if method == "" {
		method = "sudo"
	}
	user := resolved.User
	if user == "" && resolved.Escalate {
		user = "root"
	}
	return &connector.EscalationConfig{Method: method, User: user, Password: password}
}
