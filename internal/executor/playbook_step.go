package executor

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/playbook"
)

type nestedPlaybookChainKey struct{}

const maxNestedPlaybookDepth = 16

// checkAndPushPlaybookChain prevents self-referential or cyclic nested playbook
// inclusions from infinitely recursing.
func checkAndPushPlaybookChain(ctx context.Context, parentFile, childPath string) (context.Context, string, error) {
	absChild, err := filepath.Abs(childPath)
	if err != nil {
		absChild = filepath.Clean(childPath)
	}

	var chain []string
	if existing, ok := ctx.Value(nestedPlaybookChainKey{}).([]string); ok {
		chain = append(chain, existing...)
	} else if parentFile != "" {
		if absParent, pErr := filepath.Abs(parentFile); pErr == nil {
			chain = append(chain, absParent)
		} else {
			chain = append(chain, filepath.Clean(parentFile))
		}
	}

	if len(chain) >= maxNestedPlaybookDepth {
		return ctx, absChild, fmt.Errorf("nested playbook inclusion exceeded maximum depth of %d", maxNestedPlaybookDepth)
	}

	for _, visited := range chain {
		if visited == absChild {
			return ctx, absChild, fmt.Errorf("cyclic nested playbook reference detected: %s -> %s", visited, absChild)
		}
	}

	nextChain := append(chain, absChild)
	return context.WithValue(ctx, nestedPlaybookChainKey{}, nextChain), absChild, nil
}

// loadNestedPlaybook loads a nested playbook referenced by a step, resolving its
// path against the parent file, checking for cycles, and evaluating templated vars.
func (e *Executor) loadNestedPlaybook(ctx context.Context, parentPb *playbook.Playbook, step playbook.Step, parentFile string, activeParentHosts []*inventory.Host, planMode bool) (context.Context, *playbook.Playbook, error) {
	if parentPb != nil && parentPb.DisallowLocalFiles {
		return ctx, nil, fmt.Errorf("nested playbook steps cannot read local controller files from a remote playbook source")
	}
	ref, err := step.ParsePlaybookRef()
	if err != nil {
		return ctx, nil, fmt.Errorf("failed to parse playbook reference: %w", err)
	}

	var evalScope map[string]any
	if len(activeParentHosts) > 0 {
		evalScope = e.buildHostScope(activeParentHosts[0].ID)
	}

	srcPath := ref.Src
	if substitutedSrc, sErr := e.variableSubstitutor.SubstituteText(srcPath, evalScope, planMode); sErr == nil {
		srcPath = substitutedSrc
	} else {
		return ctx, nil, fmt.Errorf("failed to substitute nested playbook src: %w", sErr)
	}

	path := srcPath
	if !filepath.IsAbs(path) {
		if parentFile == "" {
			return ctx, nil, fmt.Errorf("relative nested playbook %q requires a local parent playbook file", srcPath)
		}
		path = filepath.Join(filepath.Dir(parentFile), path)
	}

	nextCtx, absChild, err := checkAndPushPlaybookChain(ctx, parentFile, path)
	if err != nil {
		return ctx, nil, err
	}

	childPb, err := playbook.LoadFromFileAllowMissingTargets(absChild)
	if err != nil {
		return nextCtx, nil, fmt.Errorf("failed to load nested playbook: %w", err)
	}

	if childPb.Vars == nil {
		childPb.Vars = make(map[string]any)
	}

	// If the child playbook omitted targets entirely, inherit the active parent hosts.
	if len(childPb.Targets) == 0 && childPb.Targets == nil {
		if len(activeParentHosts) == 0 {
			return nextCtx, nil, fmt.Errorf("nested playbook omitted targets and no parent targets are available to inherit")
		}
		childPb.Targets = make([]string, len(activeParentHosts))
		for i, host := range activeParentHosts {
			childPb.Targets[i] = host.ID
		}
	}

	if len(ref.Vars) > 0 {
		resolvedVars, vErr := e.variableSubstitutor.SubstituteWithScopeAndPlanMode(ref.Vars, evalScope, planMode)
		if vErr != nil {
			if planMode {
				e.logger.Warn("Variable not available while planning nested playbook vars", "playbook", childPb.Metadata.Name, "error", vErr)
				resolvedVars = ref.Vars
			} else {
				return nextCtx, nil, fmt.Errorf("failed to resolve nested playbook vars: %w", vErr)
			}
		}
		for k, v := range resolvedVars {
			childPb.Vars[k] = v
		}
	}
	return nextCtx, childPb, nil
}
// executePlaybookStep executes a nested playbook reference
func (e *Executor) executePlaybookStep(ctx context.Context, parentPb *playbook.Playbook, step playbook.Step, activeParentHosts []*inventory.Host, parentFile string) ModuleResult {
	startTime := time.Now()
	stepName := step.Name
	if stepName == "" {
		stepName = "playbook"
	}

	e.logger.Info("Executing playbook step", "step", stepName)

	nextCtx, childPb, err := e.loadNestedPlaybook(ctx, parentPb, step, parentFile, activeParentHosts, false)
	if err != nil {
		return ModuleResult{
			StepName:   stepName,
			ModuleName: "playbook",
			Success:    false,
			Error:      err,
			Message:    fmt.Sprintf("Failed to load nested playbook: %v", err),
		}
	}

	// Inherit parent/step failure policy when the child playbook didn't declare its own
	if !childPb.FailFast && childPb.MaxFailPercentage == nil {
		if step.FailFast != nil || step.MaxFailPercentage != nil {
			childPb.FailFast = step.FailFast != nil && *step.FailFast
			childPb.MaxFailPercentage = step.MaxFailPercentage
		} else if parentPb != nil {
			childPb.FailFast = parentPb.FailFast
			childPb.MaxFailPercentage = parentPb.MaxFailPercentage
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

	e.registerInventoryHostVars(childHosts)

	// Collect facts since targets might be entirely different from the parent
	successfulChildHosts, factsResult := e.collectFactsForHosts(nextCtx, childPb, childHosts)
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

	err = e.executeModules(nextCtx, childPb, childResult, successfulChildHosts, len(childHosts))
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

	parentHostSet := make(map[string]bool, len(activeParentHosts))
	for _, h := range activeParentHosts {
		parentHostSet[h.ID] = true
	}

	var failedParentIDs []string
	if childFailed {
		for _, h := range activeParentHosts {
			failedParentIDs = append(failedParentIDs, h.ID)
		}
	} else {
		// Propagate partial child host failures back to matching parent hosts so
		// parent activeHosts and parent max_fail_percentage stay consistent.
		seenFailed := make(map[string]bool)
		for _, cr := range childResult.Results {
			for _, fid := range cr.FailedHosts {
				if parentHostSet[fid] && !seenFailed[fid] {
					seenFailed[fid] = true
					failedParentIDs = append(failedParentIDs, fid)
					if err == nil && cr.Error != nil {
						err = cr.Error
					}
				}
			}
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
func (e *Executor) planPlaybookStep(ctx context.Context, parentPb *playbook.Playbook, step playbook.Step, activeParentHosts []*inventory.Host, parentFile string) (*Plan, error) {
	nextCtx, childPb, err := e.loadNestedPlaybook(ctx, parentPb, step, parentFile, activeParentHosts, true)
	if err != nil {
		return nil, err
	}

	return e.Plan(nextCtx, childPb)
}
