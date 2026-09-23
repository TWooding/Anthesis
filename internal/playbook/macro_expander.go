package playbook

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/diagnostic"
)

// ExpandMacros iterates over Playbook Steps and replaces any `use` steps with
// the corresponding flattened and substituted Macro steps. Step-level `loop`
// fields are expanded first, reusing the same clone-and-substitute mechanism.
func ExpandMacros(pb *Playbook) error {
	// Expand step-level loops first — each looped step becomes N concrete
	// steps with {{ item }} / {{ item.field }} substituted. This runs before
	// macro expansion so looped steps and macro steps are handled in sequence.
	expanded, err := expandLoops(pb.Steps, pb)
	if err != nil {
		return err
	}
	pb.Steps = expanded

	var expandedSteps []Step
	macroCounter := 0

	for _, step := range pb.Steps {
		if step.Use == "" {
			expandedSteps = append(expandedSteps, step)
			continue
		}

		if len(pb.Macros) == 0 {
			return diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("macro '%s' used but not defined (no macros configured)", step.Use), string(pb.source))
		}

		macro, exists := pb.Macros[step.Use]
		if !exists {
			return diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("macro '%s' used but not defined", step.Use), string(pb.source))
		}

		macroCounter++

		// Resolve args for standard invocation
		argsList := []map[string]interface{}{step.Args}

		// Handle with_items
		if step.WithItems != nil {
			switch items := step.WithItems.(type) {
			case []interface{}:
				argsList = make([]map[string]interface{}, 0, len(items))
				for _, item := range items {
					itemArgs := make(map[string]interface{})
					// Copy base args
					for k, v := range step.Args {
						itemArgs[k] = v
					}
					// Merge custom overrides
					if mapItem, ok := item.(map[string]interface{}); ok {
						for k, v := range mapItem {
							itemArgs[k] = v
						}
					} else {
						// For string slices with macros, how do we bind?
						// We'll map the scalar to "item" for convenience.
						itemArgs["item"] = item
					}
					argsList = append(argsList, itemArgs)
				}
			default:
				return diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("with_items on macro '%s' must be an array", step.Use), string(pb.source))
			}
		}

		for _, args := range argsList {
			for stepIndex, mStep := range macro.Steps {
				// Deep copy the macro step to safely replace placeholders
				stepCopy, err := cloneStepAndSubstitute(mStep, args)
				if err != nil {
					return diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("failed to expand macro '%s': %v", step.Use, err), string(pb.source))
				}

				// Generate deterministic unique name to prevent step name validation collisions
				originalName := stepCopy.Name
				if originalName == "" {
					originalName = "unnamed"
				}
				stepCopy.Name = fmt.Sprintf("%s (%s invocation %d step %d)", originalName, step.Use, macroCounter, stepIndex)

				// Inherit metadata from the invocation if present
				if step.When != "" {
					if stepCopy.When != "" {
						stepCopy.When = fmt.Sprintf("(%s) && (%s)", step.When, stepCopy.When)
					} else {
						stepCopy.When = step.When
					}
				}

				if step.DependsOn != nil {
					stepCopy.DependsOn = append(stepCopy.DependsOn, step.DependsOn...)
				}

				// Optional: inherit targets
				if len(step.Targets) > 0 {
					stepCopy.Targets = step.Targets
				}

				// Scope or inherit register
				if stepCopy.Register != "" {
					stepCopy.Register = fmt.Sprintf("_macro_%s_%d_%s", step.Use, macroCounter, stepCopy.Register)

					// Handle exposure
					for _, exposed := range macro.Expose {
						if exposed == mStep.Register {
							// Expose the register to caller scope using standard register + item context if needed.
							// Currently not fully expanding set_fact here, but scoping is enough to avoid collisions.
						}
					}
				}

				expandedSteps = append(expandedSteps, stepCopy)
			}
		}
	}

	pb.Steps = expandedSteps
	return nil
}

// cloneStepAndSubstitute JSON marshalls the step, replaces `{{ var }}` strings, and unmarshalls.
// A more robust implementation would hook into the runtime's variable substitution engine,
// but doing simple pre-flight templating here ensures macros are expanded statically during the plan.
func cloneStepAndSubstitute(original Step, args map[string]interface{}) (Step, error) {
	b, err := json.Marshal(original)
	if err != nil {
		return Step{}, err
	}

	var intermediate interface{}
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

func substitutePlaceholders(value interface{}, args map[string]interface{}) interface{} {
	switch v := value.(type) {
	case string:
		// First pass: replace {{ key }} with string-converted values.
		// For map-valued args (e.g. item: {name: alice}), skip — they need
		// field-level resolution in the second pass.
		for key, val := range args {
			if _, isMap := val.(map[string]interface{}); isMap {
				continue
			}
			v = strings.ReplaceAll(v, fmt.Sprintf("{{ %s }}", key), fmt.Sprintf("%v", val))
		}
		// Second pass: resolve {{ key.field }} for map-valued args.
		// e.g. item: {name: alice, groups: [admin]} → {{ item.name }} → "alice"
		for key, val := range args {
			m, ok := val.(map[string]interface{})
			if !ok {
				continue
			}
			for fieldKey, fieldVal := range m {
				placeholder := fmt.Sprintf("{{ %s.%s }}", key, fieldKey)
				v = strings.ReplaceAll(v, placeholder, fmt.Sprintf("%v", fieldVal))
			}
		}
		return v
	case map[string]interface{}:
		for key, item := range v {
			v[key] = substitutePlaceholders(item, args)
		}
		return v
	case []interface{}:
		for idx, item := range v {
			v[idx] = substitutePlaceholders(item, args)
		}
		return v
	default:
		return v
	}
}

// expandLoops replaces any step with a `loop` field into N concrete steps,
// one per item. Each expanded step gets {{ item }} / {{ item.field }} and
// optionally {{ index_var }} substituted into its config via the same
// cloneStepAndSubstitute mechanism used by macros.
//
// After expansion, any step that depends on the looped step's original name
// is rewritten to depend on the last expanded step — ensuring the dependency
// chain resolves correctly after renaming.
func expandLoops(steps []Step, pb *Playbook) ([]Step, error) {
	var expanded []Step
	// Map original loop step names to their last expanded name, so we can
	// rewrite depends_on references in subsequent steps.
	loopRenames := make(map[string]string)

	for _, step := range steps {
		if step.Loop == nil {
			expanded = append(expanded, step)
			continue
		}

		// A step can't have both loop and use — macro with_items is the
		// path for iterating over macro invocations.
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

		items, ok := step.Loop.Items.([]interface{})
		if !ok {
			return nil, diagnostic.PlaybookMacroError(pb.Filename,
				fmt.Sprintf("loop.items must be an array, got %T", step.Loop.Items),
				string(pb.source))
		}

		originalName := step.Name
		if originalName == "" {
			originalName = "unnamed"
		}

		var lastExpandedName string

		for i, rawItem := range items {
			args := map[string]interface{}{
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

			stepCopy.Name = fmt.Sprintf("%s (loop %d)", originalName, i)
			stepCopy.Loop = nil
			lastExpandedName = stepCopy.Name

			expanded = append(expanded, stepCopy)
		}

		// Record the rename so subsequent steps' depends_on can be updated
		if originalName != lastExpandedName {
			loopRenames[originalName] = lastExpandedName
		}
	}

	// Rewrite depends_on references: any step that depends on a looped
	// step's original name now depends on the last expanded step.
	if len(loopRenames) > 0 {
		for i := range expanded {
			for j, dep := range expanded[i].DependsOn {
				if newName, ok := loopRenames[dep]; ok {
					expanded[i].DependsOn[j] = newName
				}
			}
		}
	}

	return expanded, nil
}
