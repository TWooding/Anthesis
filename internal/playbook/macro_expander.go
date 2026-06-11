package playbook

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/diagnostic"
)

// ExpandMacros iterates over Playbook Steps and replaces any `use` steps with
// the corresponding flattened and substituted Macro steps.
func ExpandMacros(pb *Playbook) error {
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
		for key, val := range args {
			if valStr, ok := val.(string); ok {
				v = strings.ReplaceAll(v, fmt.Sprintf("{{ %s }}", key), valStr)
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
