package executor

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/playbook"
)

// loadNestedPlaybook loads a nested playbook referenced by a step, resolving its
// path against the parent file and inheriting parent targets if it omits its own.
func (e *Executor) loadNestedPlaybook(step playbook.Step, parentFile string, activeParentHosts []*inventory.Host) (*playbook.Playbook, error) {
	ref, err := step.ParsePlaybookRef()
	if err != nil {
		return nil, fmt.Errorf("failed to parse playbook reference: %w", err)
	}

	path := ref.Src
	if !filepath.IsAbs(path) && parentFile != "" {
		path = filepath.Join(filepath.Dir(parentFile), path)
	}

	childPb, err := playbook.LoadFromFileAllowMissingTargets(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load nested playbook: %w", err)
	}

	if childPb.Vars == nil {
		childPb.Vars = make(map[string]any)
	}

	// If the child playbook omitted targets entirely, inherit the active parent hosts.
	if len(childPb.Targets) == 0 && childPb.Targets == nil {
		if len(activeParentHosts) == 0 {
			return nil, fmt.Errorf("nested playbook omitted targets and no parent targets are available to inherit")
		}
		childPb.Targets = make([]string, len(activeParentHosts))
		for i, host := range activeParentHosts {
			childPb.Targets[i] = host.ID
		}
	}
	for k, v := range ref.Vars {
		childPb.Vars[k] = v
	}
	return childPb, nil
}

// executePlaybookStep executes a nested playbook reference
func (e *Executor) executePlaybookStep(ctx context.Context, step playbook.Step, activeParentHosts []*inventory.Host, parentFile string) ModuleResult {
	startTime := time.Now()
	stepName := step.Name
	if stepName == "" {
		stepName = "playbook"
	}

	e.logger.Info("Executing playbook step", "step", stepName)

	childPb, err := e.loadNestedPlaybook(step, parentFile, activeParentHosts)
	if err != nil {
		return ModuleResult{
			StepName:   stepName,
			ModuleName: "playbook",
			Success:    false,
			Error:      err,
			Message:    fmt.Sprintf("Failed to load nested playbook: %v", err),
		}
	}

	// Resolve the child playbook targets
	childHosts, err := e.targetResolver.Resolve(childPb)
	if err != nil {
		return ModuleResult{
			StepName:   stepName,
			ModuleName: "playbook",
			Success:    false,
			Error:      err,
			Message:    fmt.Sprintf("Failed to resolve targets for nested playbook: %v", err),
		}
	}

	if err := e.registerHostSecrets(childHosts); err != nil {
		e.logger.Error("Failed to load host secrets for nested playbook", "step", stepName, "playbook", childPb.Metadata.Name, "error", err)
		return ModuleResult{
			StepName:     stepName,
			ModuleName:   "playbook",
			Success:      false,
			Error:        err,
			ErrorMessage: err.Error(),
			Message:      fmt.Sprintf("Failed to load host secrets for nested playbook: %v", err),
			Duration:     time.Since(startTime),
		}
	}

	// Collect facts since targets might be entirely different from the parent
	successfulChildHosts, factsResult := e.collectFactsForHosts(ctx, childPb, childHosts)
	if len(factsResult.FailedHosts) > 0 {
		// Just fail the active parent hosts so they don't continue if the playbook execution fails on its targets
		var failedParentIDs []string
		for _, h := range activeParentHosts {
			failedParentIDs = append(failedParentIDs, h.ID)
		}

		// Wrap the underlying facts collection error instead of discarding it.
		factsErr := fmt.Errorf("facts collection failed for nested playbook hosts")
		message := "Facts collection failed for nested playbook hosts"
		if factsResult.Error != nil {
			factsErr = fmt.Errorf("facts collection failed for nested playbook hosts: %w", factsResult.Error)
			message = fmt.Sprintf("%s: %v", message, factsResult.Error)
		}

		return ModuleResult{
			StepName:    stepName,
			ModuleName:  "playbook",
			Success:     false,
			Error:       factsErr,
			Message:     message,
			FailedHosts: failedParentIDs,
		}
	}

	// Evaluate variables for this PB context
	e.registerPlaybookVars(childPb)

	childResult := &ExecutionResult{
		Results: make([]ModuleResult, 0, len(childPb.Steps)),
	}

	err = e.executeModules(ctx, childPb, childResult, successfulChildHosts)

	// Combine results
	childFailed := err != nil || len(childResult.Results) > 0 && !childResult.Results[len(childResult.Results)-1].Success
	success := !childFailed

	if err == nil && !success {
		lastResult := childResult.Results[len(childResult.Results)-1]
		if lastResult.Error != nil {
			err = fmt.Errorf("nested playbook '%s' execution failed: %w", childPb.Metadata.Name, lastResult.Error)
		} else {
			err = fmt.Errorf("nested playbook '%s' execution failed", childPb.Metadata.Name)
		}
	}

	var failedParentIDs []string
	if childFailed {
		for _, h := range activeParentHosts {
			failedParentIDs = append(failedParentIDs, h.ID)
		}
	}

	changed := false
	for _, cr := range childResult.Results {
		if cr.Changed {
			changed = true
			break
		}
	}

	return ModuleResult{
		StepName:    stepName,
		ModuleName:  "playbook",
		Success:     success,
		Changed:     changed,
		Duration:    time.Since(startTime),
		Error:       err,
		Message:     fmt.Sprintf("Nested playbook %s finished (success: %v)", childPb.Metadata.Name, success),
		FailedHosts: failedParentIDs, // returning parent hosts here so that the parent executing step marks all active hosts as failed
	}
}

// planPlaybookStep generates a plan for a nested playbook reference
func (e *Executor) planPlaybookStep(ctx context.Context, step playbook.Step, activeParentHosts []*inventory.Host, parentFile string) (*Plan, error) {
	childPb, err := e.loadNestedPlaybook(step, parentFile, activeParentHosts)
	if err != nil {
		return nil, err
	}

	return e.Plan(ctx, childPb)
}
