package playbook

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/diagnostic"
)

const maxMacroExpansionDepth = 16

// ExpandMacros expands step-level loops and `use` macro invocations into
// concrete playbook steps, supporting nested macro calls with cycle/depth protection.
func ExpandMacros(pb *Playbook) error {
	for i := range pb.Steps {
		if pb.Steps[i].originStep == 0 {
			pb.Steps[i].originStep = i + 1
		}
	}
	macroCounter := 0
	expanded, err := expandStepsRecursive(pb.Steps, pb, &macroCounter, nil, 0)
	if err != nil {
		return err
	}
	pb.Steps = expanded
	return nil
}

func expandStepsRecursive(steps []Step, pb *Playbook, macroCounter *int, callStack []string, depth int) ([]Step, error) {
	if depth > maxMacroExpansionDepth {
		return nil, diagnostic.PlaybookMacroError(pb.Filename,
			fmt.Sprintf("macro expansion exceeded maximum nesting depth of %d", maxMacroExpansionDepth),
			string(pb.source))
	}

	// Expand step-level loops at this level first.
	loopExpanded, err := expandLoops(steps, pb)
	if err != nil {
		return nil, err
	}

	var expandedSteps []Step
	macroLastStepRenames := make(map[string]string)

	for _, step := range loopExpanded {
		if step.Use == "" {
			expandedSteps = append(expandedSteps, step)
			continue
		}

		for _, active := range callStack {
			if active == step.Use {
				return nil, diagnostic.PlaybookMacroError(pb.Filename,
					fmt.Sprintf("recursive macro call detected: %s -> %s", strings.Join(callStack, " -> "), step.Use),
					string(pb.source))
			}
		}

		if len(pb.Macros) == 0 {
			return nil, diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("macro '%s' used but not defined (no macros configured)", step.Use), string(pb.source))
		}

		macro, exists := pb.Macros[step.Use]
		if !exists {
			return nil, diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("macro '%s' used but not defined", step.Use), string(pb.source))
		}

		// Resolve args for standard invocation or with_items
		var argsList []map[string]any
		if step.WithItems != nil {
			resolvedItems, err := resolveStaticListRef(step.WithItems, pb.Vars)
			if err != nil {
				return nil, diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("with_items on macro '%s' %v", step.Use, err), string(pb.source))
			}
			argsList = make([]map[string]any, 0, len(resolvedItems))
			for _, item := range resolvedItems {
				itemArgs := make(map[string]any)
				for k, v := range step.Args {
					itemArgs[k] = v
				}
				if mapItem, ok := item.(map[string]any); ok {
					for k, v := range mapItem {
						itemArgs[k] = v
					}
				} else {
					itemArgs["item"] = item
				}
				argsList = append(argsList, itemArgs)
			}
		} else {
			baseArgs := make(map[string]any, len(step.Args))
			for k, v := range step.Args {
				baseArgs[k] = v
			}
			argsList = []map[string]any{baseArgs}
		}

		// Validate declared params for each invocation's argument map
		if err := validateMacroParams(pb, step.Use, macro, argsList); err != nil {
			return nil, err
		}

		*macroCounter++
		invID := *macroCounter

		exposedSet := make(map[string]bool, len(macro.Expose))
		for _, exp := range macro.Expose {
			exposedSet[exp] = true
		}

		var lastGeneratedStepName string

		for itemIdx, args := range argsList {
			// Pre-compute internal step name mapping so intra-macro depends_on references stay wired.
			internalNameMap := make(map[string]string, len(macro.Steps))
			var bodySteps []Step
			for stepIndex, mStep := range macro.Steps {
				stepCopy, err := cloneStepAndSubstitute(mStep, args)
				if err != nil {
					return nil, diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("failed to expand macro '%s': %v", step.Use, err), string(pb.source))
				}
				stepCopy.originStep = step.originStep

				origRawName := mStep.Name
				renderedName := stepCopy.Name
				if renderedName == "" {
					renderedName = "unnamed"
				}
				var uniqueName string
				if step.WithItems != nil && len(argsList) > 1 && renderedName == origRawName {
					uniqueName = fmt.Sprintf("%s (%s invocation %d item %d step %d)", renderedName, step.Use, invID, itemIdx, stepIndex)
				} else {
					uniqueName = fmt.Sprintf("%s (%s invocation %d step %d)", renderedName, step.Use, invID, stepIndex)
				}

				if origRawName != "" {
					internalNameMap[origRawName] = uniqueName
				}
				if stepCopy.Name != "" && stepCopy.Name != origRawName {
					internalNameMap[stepCopy.Name] = uniqueName
				}
				stepCopy.Name = uniqueName
				bodySteps = append(bodySteps, stepCopy)
			}

			for stepIndex := range bodySteps {
				stepCopy := &bodySteps[stepIndex]
				mStep := macro.Steps[stepIndex]

				// Rewrite intra-macro depends_on before appending invocation-level depends_on
				if len(stepCopy.DependsOn) > 0 {
					rewritten := make([]string, len(stepCopy.DependsOn))
					for di, dep := range stepCopy.DependsOn {
						if mapped, ok := internalNameMap[dep]; ok {
							rewritten[di] = mapped
						} else {
							rewritten[di] = dep
						}
					}
					stepCopy.DependsOn = rewritten
				}

				if step.When != "" {
					if stepCopy.When != "" {
						stepCopy.When = fmt.Sprintf("(%s) && (%s)", step.When, stepCopy.When)
					} else {
						stepCopy.When = step.When
					}
				}

				if len(step.DependsOn) > 0 {
					stepCopy.DependsOn = append(stepCopy.DependsOn, step.DependsOn...)
				}

				if len(step.Targets) > 0 && len(stepCopy.Targets) == 0 {
					stepCopy.Targets = step.Targets
				}

				// Inherit invocation-level privilege declaration (`as`) when the macro step didn't specify one
				if step.As != nil && stepCopy.As == nil {
					stepCopy.As = step.As
				}

				// Inherit invocation-level failure policy when the macro step didn't specify one
				if (step.FailFast != nil || step.MaxFailPercentage != nil) &&
					stepCopy.FailFast == nil && stepCopy.MaxFailPercentage == nil {
					stepCopy.FailFast = step.FailFast
					stepCopy.MaxFailPercentage = step.MaxFailPercentage
				}
				// Scope register unless explicitly exposed via macro.Expose
				if stepCopy.Register != "" {
					if exposedSet[mStep.Register] || exposedSet[stepCopy.Register] {
						// Keep caller-visible register name as exposed
					} else {
						stepCopy.Register = fmt.Sprintf("_macro_%s_%d_%s", step.Use, invID, stepCopy.Register)
					}
				}

				lastGeneratedStepName = stepCopy.Name
			}

			// Recursively expand any nested macro (`use`) or `loop` inside the expanded macro body
			nestedExpanded, err := expandStepsRecursive(bodySteps, pb, macroCounter, append(callStack, step.Use), depth+1)
			if err != nil {
				return nil, err
			}
			if len(nestedExpanded) > 0 {
				lastGeneratedStepName = nestedExpanded[len(nestedExpanded)-1].Name
			}
			expandedSteps = append(expandedSteps, nestedExpanded...)
		}

		if step.Name != "" && lastGeneratedStepName != "" {
			macroLastStepRenames[step.Name] = lastGeneratedStepName
		}
	}

	if len(macroLastStepRenames) > 0 {
		for i := range expandedSteps {
			for j, dep := range expandedSteps[i].DependsOn {
				if mapped, ok := macroLastStepRenames[dep]; ok {
					expandedSteps[i].DependsOn[j] = mapped
				}
			}
		}
	}

	return expandedSteps, nil
}

// resolveStaticListRef resolves either a literal YAML sequence or a "{{ var }}" reference
// pointing to a slice in playbook vars.
func resolveStaticListRef(raw any, pbVars map[string]any) ([]any, error) {
	switch v := raw.(type) {
	case []any:
		return v, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") {
			expr := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
			if !strings.Contains(expr, "{{") && !strings.Contains(expr, "}}") && pbVars != nil {
				val, ok := lookupStaticPath(pbVars, expr)
				if !ok {
					return nil, fmt.Errorf("variable '%s' not found in playbook vars", expr)
				}
				slice, ok := val.([]any)
				if !ok {
					return nil, fmt.Errorf("variable '%s' must be an array, got %T", expr, val)
				}
				return slice, nil
			}
		}
		return nil, fmt.Errorf("must be an array, got string")
	default:
		return nil, fmt.Errorf("must be an array, got %T", raw)
	}
}

// validateMacroParams verifies that declared macro params without a `| default(...)`
// fallback in the macro body are supplied by the caller.
func validateMacroParams(pb *Playbook, macroName string, macro Macro, argsList []map[string]any) error {
	if len(macro.Params) == 0 {
		return nil
	}

	paramSet := make(map[string]bool, len(macro.Params))
	for _, p := range macro.Params {
		paramSet[p] = true
	}

	// Check which params have a `| default(...)` fallback in the macro body
	bodyJSON, _ := json.Marshal(macro.Steps)
	hasDefaultFallback := make(map[string]bool)
	bodyStr := string(bodyJSON)
	for _, param := range macro.Params {
		if paramHasDefaultInText(bodyStr, param) {
			hasDefaultFallback[param] = true
		}
	}

	for _, args := range argsList {
		for k := range args {
			if k == "item" {
				continue
			}
			if !paramSet[k] {
				return diagnostic.PlaybookMacroError(pb.Filename,
					fmt.Sprintf("unknown argument '%s' passed to macro '%s' (declared params: %s)", k, macroName, strings.Join(macro.Params, ", ")),
					string(pb.source))
			}
		}
		for _, param := range macro.Params {
			if _, provided := args[param]; !provided && !hasDefaultFallback[param] {
				return diagnostic.PlaybookMacroError(pb.Filename,
					fmt.Sprintf("missing required parameter '%s' for macro '%s'", param, macroName),
					string(pb.source))
			}
		}
	}
	return nil
}

func paramHasDefaultInText(text, param string) bool {
	from := 0
	for {
		openRel := strings.Index(text[from:], "{{")
		if openRel == -1 {
			return false
		}
		open := from + openRel
		closeRel := strings.Index(text[open+2:], "}}")
		if closeRel == -1 {
			return false
		}
		closeIdx := open + 2 + closeRel
		expr := strings.TrimSpace(text[open+2 : closeIdx])
		if idx := strings.Index(expr, "|"); idx != -1 {
			lhs := strings.TrimSpace(expr[:idx])
			rhs := strings.TrimSpace(expr[idx+1:])
			if lhs == param && strings.HasPrefix(rhs, "default(") && strings.HasSuffix(rhs, ")") {
				return true
			}
		}
		from = closeIdx + 2
	}
}

// cloneStepAndSubstitute deep-copies original and substitutes macro/loop args,
// preserving native types (slices, booleans, ints, maps) on standalone `{{ expr }}`
// references and supporting arbitrary whitespace and `| default(...)`.
func cloneStepAndSubstitute(original Step, args map[string]any) (Step, error) {
	b, err := json.Marshal(original)
	if err != nil {
		return Step{}, err
	}

	var intermediate any
	if err := json.Unmarshal(b, &intermediate); err != nil {
		return Step{}, err
	}

	substituted := substitutePlaceholders(intermediate, args)

	finalBytes, err := json.Marshal(substituted)
	if err != nil {
		return Step{}, err
	}

	var cloned Step
	err = json.Unmarshal(finalBytes, &cloned)
	return cloned, err
}

func substitutePlaceholders(value any, args map[string]any) any {
	switch v := value.(type) {
	case string:
		if !strings.Contains(v, "{{") {
			return v
		}
		// Standalone "{{ expr }}" — preserve native Go type when resolved!
		if strings.HasPrefix(v, "{{") && strings.HasSuffix(v, "}}") {
			inner := v[2 : len(v)-2]
			if !strings.Contains(inner, "{{") && !strings.Contains(inner, "}}") {
				if resolved, ok := resolveMacroExpr(strings.TrimSpace(inner), args); ok {
					return resolved
				}
				return v
			}
		}

		var b strings.Builder
		from := 0
		for {
			openRel := strings.Index(v[from:], "{{")
			if openRel == -1 {
				b.WriteString(v[from:])
				break
			}
			open := from + openRel
			b.WriteString(v[from:open])

			closeRel := strings.Index(v[open+2:], "}}")
			if closeRel == -1 {
				b.WriteString(v[open:])
				break
			}
			closeIdx := open + 2 + closeRel
			expr := strings.TrimSpace(v[open+2 : closeIdx])
			if resolved, ok := resolveMacroExpr(expr, args); ok {
				b.WriteString(fmt.Sprintf("%v", resolved))
			} else {
				// Leave runtime variables (e.g. {{ facts.os }}) untouched for execution phase
				b.WriteString(v[open : closeIdx+2])
			}
			from = closeIdx + 2
		}
		return b.String()
	case map[string]any:
		for key, item := range v {
			v[key] = substitutePlaceholders(item, args)
		}
		return v
	case []any:
		for idx, item := range v {
			v[idx] = substitutePlaceholders(item, args)
		}
		return v
	default:
		return v
	}
}

func resolveMacroExpr(expr string, args map[string]any) (any, bool) {
	if len(args) == 0 && !strings.Contains(expr, "|") {
		return nil, false
	}

	varPath := expr
	hasDefault := false
	var defaultVal any

	if idx := strings.Index(expr, "|"); idx != -1 {
		lhs := strings.TrimSpace(expr[:idx])
		rhs := strings.TrimSpace(expr[idx+1:])
		if lhs != "" && strings.HasPrefix(rhs, "default(") && strings.HasSuffix(rhs, ")") {
			varPath = lhs
			hasDefault = true
			argStr := strings.TrimSpace(rhs[len("default(") : len(rhs)-1])
			if len(argStr) >= 2 && ((argStr[0] == '\'' && argStr[len(argStr)-1] == '\'') || (argStr[0] == '"' && argStr[len(argStr)-1] == '"')) {
				defaultVal = argStr[1 : len(argStr)-1]
			} else if argStr == "true" {
				defaultVal = true
			} else if argStr == "false" {
				defaultVal = false
			} else {
				defaultVal = argStr
			}
		}
	}

	val, found := lookupStaticPath(args, varPath)
	if !found || val == nil {
		if hasDefault {
			return defaultVal, true
		}
		return nil, false
	}
	if s, ok := val.(string); ok && s == "" && hasDefault {
		return defaultVal, true
	}
	return val, true
}

func lookupStaticPath(root map[string]any, path string) (any, bool) {
	if root == nil || path == "" {
		return nil, false
	}
	parts := strings.Split(path, ".")
	var current any = root
	for _, part := range parts {
		if part == "" {
			return nil, false
		}
		m, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[part]
		if !exists {
			return nil, false
		}
		current = next
	}
	return current, true
}

// expandLoops replaces any step with a `loop` field into N concrete steps,
// one per item, supporting literal arrays and `{{ var }}` references to playbook vars.
func expandLoops(steps []Step, pb *Playbook) ([]Step, error) {
	var expanded []Step
	loopRenames := make(map[string]string)
	removedEmptyLoops := make(map[string]bool)

	for _, step := range steps {
		if step.Loop == nil {
			expanded = append(expanded, step)
			continue
		}

		if step.Use != "" {
			return nil, diagnostic.PlaybookMacroError(pb.Filename,
				"step cannot specify both 'loop' and 'use' (use macro with_items instead)",
				string(pb.source))
		}

		if step.Loop.Items == nil {
			return nil, diagnostic.PlaybookMacroError(pb.Filename,
				"loop requires 'items' field",
				string(pb.source))
		}

		items, err := resolveStaticListRef(step.Loop.Items, pb.Vars)
		if err != nil {
			return nil, diagnostic.PlaybookMacroError(pb.Filename,
				fmt.Sprintf("loop.items %v", err),
				string(pb.source))
		}

		originalName := step.Name
		if originalName == "" {
			originalName = "unnamed"
		}

		if len(items) == 0 {
			if step.Name != "" {
				removedEmptyLoops[step.Name] = true
			}
			continue
		}

		var lastExpandedName string

		for i, rawItem := range items {
			args := map[string]any{
				"item": rawItem,
			}

			if step.Loop.Index != "" {
				args[step.Loop.Index] = i
			}

			stepCopy, err := cloneStepAndSubstitute(step, args)
			if err != nil {
				return nil, diagnostic.PlaybookMacroError(pb.Filename,
					fmt.Sprintf("failed to expand loop on step '%s': %v", originalName, err),
					string(pb.source))
			}
			stepCopy.originStep = step.originStep

			stepCopy.Name = fmt.Sprintf("%s (loop %d)", originalName, i)
			stepCopy.Loop = nil
			lastExpandedName = stepCopy.Name

			expanded = append(expanded, stepCopy)
		}

		if originalName != lastExpandedName {
			loopRenames[originalName] = lastExpandedName
		}
	}

	if len(loopRenames) > 0 || len(removedEmptyLoops) > 0 {
		for i := range expanded {
			filtered := make([]string, 0, len(expanded[i].DependsOn))
			for _, dep := range expanded[i].DependsOn {
				if removedEmptyLoops[dep] {
					continue
				}
				if newName, ok := loopRenames[dep]; ok {
					filtered = append(filtered, newName)
				} else {
					filtered = append(filtered, dep)
				}
			}
			expanded[i].DependsOn = filtered
		}
	}

	return expanded, nil
}
