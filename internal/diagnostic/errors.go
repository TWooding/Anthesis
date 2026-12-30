package diagnostic

import (
	"fmt"
	"sort"
	"strings"
)

// Error codes - organized by category
const (
	// Playbook errors (E001-E099)
	ErrCodePlaybookParse             = "E001"
	ErrCodePlaybookValidation        = "E002"
	ErrCodePlaybookMissingField      = "E003"
	ErrCodePlaybookInvalidAPIVersion = "E004"
	ErrCodePlaybookInvalidKind       = "E005"
	ErrCodePlaybookNoTargets         = "E006"
	ErrCodePlaybookNoSteps           = "E007"
	ErrCodePlaybookEmptyTarget       = "E008"
	ErrCodePlaybookInvalidTargets    = "E009"
	ErrCodePlaybookExecutionFailed   = "E010"
	ErrCodePlaybookUnknownField      = "E011"

	// Module errors (E100-E199)
	ErrCodeModuleNotFound     = "E100"
	ErrCodeModuleValidation   = "E101"
	ErrCodeModuleMissingField = "E102"
	ErrCodeModuleInvalidState = "E103"
	ErrCodeModuleConfig       = "E105"

	// Inventory errors (E200-E299)
	ErrCodeInventoryNotFound     = "E200"
	ErrCodeInventoryParse        = "E201"
	ErrCodeInventoryValidation   = "E202"
	ErrCodeInventoryInvalidGroup = "E204"
	ErrCodeInventoryInvalidKind  = "E205"

	// Connection errors (E300-E399)
	ErrCodeConnectionFailed  = "E300"
	ErrCodeConnectionAuth    = "E302"
	ErrCodeConnectionHostKey = "E303"

	// Execution errors (E400-E499)
	ErrCodeExecutionFailed    = "E400"
	ErrCodeExecutionCondition = "E402"
	ErrCodeExecutionVariable  = "E403"

	// Variable and condition errors (E500-E599)
	ErrCodeVariableNotFound    = "E500"
	ErrCodeVariableInvalidType = "E501"
	ErrCodeConditionInvalid    = "E502"
	ErrCodeConditionEvaluation = "E503"

	// System and Config errors (E600-E699)
	ErrCodeConfigError = "E601"
	ErrCodeSystemError = "E602"
)

// Predefined diagnostic builders for common errors

// PlaybookErrors

func PlaybookParseError(filename string, line, col int, yamlErr error, source string) *Diagnostic {
	loc := Location{File: filename, Line: line, Column: col}

	return NewError(ErrCodePlaybookParse, "failed to parse playbook YAML").
		WithLocation(loc).
		WithSource(source).
		WithNote(fmt.Sprintf("YAML parsing failed: %v", yamlErr)).
		WithHelp("Check your YAML syntax. Common issues include incorrect indentation, missing colons, or invalid values.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md").
		withCause(yamlErr)
}

// PlaybookUnknownFieldError creates a diagnostic for an unknown YAML field,
// extracting the field name and line position from the goccy error and
// providing targeted suggestions for commonly misplaced or removed fields like run_as.
func PlaybookUnknownFieldError(filename string, fieldName string, line, col int, source string) *Diagnostic {
	loc := Location{File: filename, Line: line, Column: col}

	d := NewError(ErrCodePlaybookUnknownField, fmt.Sprintf("unknown field '%s' in playbook YAML", fieldName)).
		WithLocation(loc).
		WithSource(source).
		WithNote(fmt.Sprintf("The field '%s' is not recognized at this level.", fieldName))

	// Provide targeted suggestions for commonly misplaced fields.
	switch fieldName {
	case "run_as":
		d.WithSuggestedFix("'run_as' has been removed. Declare identity and privilege on the step with the 'as' block; the shorthand `as: <user>` sets the target user.\n\nExample:\n  - name: my-step\n    module: shell\n    as: root\n    config:\n      command: echo hello\n\nFull form:\n\n  - name: my-step\n    module: shell\n    as:\n      user: root\n      escalate: true\n    config:\n      command: echo hello")
	case "state", "path", "command", "message", "packages", "name", "port", "protocol", "rules":
		d.WithSuggestedFix(fmt.Sprintf("The field '%s' looks like a module config option. Move it inside the 'config:' block.\n\nExample:\n  - name: my-step\n    module: <module-name>\n    config:\n      %s: ...", fieldName, fieldName))
	default:
		// Fuzzy-match against valid step-level fields for typo suggestions.
		validStepFields := []string{"name", "module", "playbook", "use", "args", "with_items", "loop", "targets", "depends_on", "when", "register", "config", "fail_fast", "max_fail_percentage", "as"}
		matches := findClosestMatches(fieldName, validStepFields, 3)
		if len(matches) > 0 {
			d.WithSuggestedFix(fmt.Sprintf("Did you mean '%s'?", matches[0]))
		} else {
			d.WithHelp(fmt.Sprintf("Valid step-level fields are: %s.", strings.Join(validStepFields, ", ")))
		}
	}

	return d.WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#step-syntax")
}

func PlaybookMissingFieldError(filename string, fieldName string, source string) *Diagnostic {
	d := NewError(ErrCodePlaybookMissingField, fmt.Sprintf("required field '%s' is missing", fieldName)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp(fmt.Sprintf("Add the required field '%s' to your playbook.", fieldName))

	// Add specific fixes based on field name
	switch fieldName {
	case "metadata.name":
		d.WithSuggestedFix("metadata:\n  name: my-playbook-name")
	case "metadata.version":
		d.WithSuggestedFix("metadata:\n  version: \"1.0.0\"")
	case "metadata.description":
		d.WithSuggestedFix("metadata:\n  description: \"Describe what this playbook does\"")
	case "targets":
		d.WithSuggestedFix("targets:\n  - production  # or your inventory name")
	case "steps":
		d.WithSuggestedFix("steps:\n  - name: first-step\n    module: debug\n    config:\n      message: Hello")
	}

	return d.WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookInvalidAPIVersionError(filename string, version string, line int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookInvalidAPIVersion, fmt.Sprintf("unsupported apiVersion: %s", version)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("Currently, only 'anthesis/v1' is supported.").
		WithHelp("Change 'apiVersion: " + version + "' to 'apiVersion: anthesis/v1'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#minimal-playbook")
}

func PlaybookInvalidKindError(filename string, kind string, line int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookInvalidKind, fmt.Sprintf("invalid kind: %s", kind)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("The 'kind' field must be 'Playbook' for playbook files.").
		WithHelp("Change 'kind: " + kind + "' to 'kind: Playbook'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookNoTargetsError(filename string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookNoTargets, "playbook has no targets defined").
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Add a 'targets' field with at least one inventory group or host. Example:\n  targets:\n    - production\n    - webservers").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookEmptyTargetError(filename string, index int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookEmptyTarget, fmt.Sprintf("target[%d] cannot be empty", index)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Remove blank target entries from the playbook. Targets must be inventory names, groups, host IDs, or 'localhost'.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookValidationError(filename string, reason string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookValidation, fmt.Sprintf("playbook validation failed: %s", reason)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Review the playbook structure and step validation errors. Ensure required fields are present and step names are unique.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookMacroError(filename string, reason string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookValidation, fmt.Sprintf("macro expansion failed: %s", reason)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Check the macro definition and invocation. Ensure the macro name exists under 'macros:' and that any 'with_items' values are valid lists.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/macros.md")
}

func PlaybookMacroFileError(filename string, reason string, line, col int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookValidation, fmt.Sprintf("macro file validation failed: %s", reason)).
		WithLocation(Location{File: filename, Line: line, Column: col}).
		WithSource(source).
		WithHelp("Check the imported macro library file. It uses the same step syntax as playbooks under 'macros:'.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/macros.md")
}

func PlaybookNoStepsError(filename string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookNoSteps, "playbook has no steps defined").
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Add a 'steps' field with at least one step. Example:\n  steps:\n    - name: example\n      module: debug\n      config:\n        message: Hello").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#step-syntax")
}

func PlaybookInvalidTargetsError(filename string, invalidTargets []string, availableInventories []string, availableGroups []string, availableHosts []string, source string) *Diagnostic {
	var message string
	if len(invalidTargets) == 1 {
		message = fmt.Sprintf("target '%s' not found in any inventory", invalidTargets[0])
	} else {
		message = fmt.Sprintf("%d targets not found in any inventory", len(invalidTargets))
	}

	diag := NewError(ErrCodePlaybookInvalidTargets, message).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source)

	// Only add note for multiple targets (avoid redundancy)
	if len(invalidTargets) > 1 {
		diag.WithNote(fmt.Sprintf("Invalid targets: %s", strings.Join(invalidTargets, ", ")))
	}

	// Build help message with available options
	helpMsg := "Targets can be:\n  - Inventory names (to target all hosts in an inventory)\n  - Group names (to target all hosts in a group)\n  - Host IDs (to target specific hosts)\n  - 'localhost' (to target the local machine)\n\n"

	if len(availableInventories) > 0 {
		helpMsg += fmt.Sprintf("Available inventories: %s\n", strings.Join(availableInventories, ", "))
	}
	if len(availableGroups) > 0 {
		// Limit to first 10 groups to avoid overwhelming output
		groups := availableGroups
		if len(groups) > 10 {
			groups = append(groups[:10], "...")
		}
		helpMsg += fmt.Sprintf("Available groups: %s\n", strings.Join(groups, ", "))
	}
	if len(availableHosts) > 0 {
		// Limit to first 5 hosts to avoid overwhelming output
		hosts := availableHosts
		if len(hosts) > 5 {
			hosts = append(hosts[:5], fmt.Sprintf("... and %d more", len(availableHosts)-5))
		}
		helpMsg += fmt.Sprintf("Available hosts: %s\n", strings.Join(hosts, ", "))
	}

	if len(availableInventories) == 0 && len(availableGroups) == 0 && len(availableHosts) == 0 {
		helpMsg += "No inventories loaded. Use --inventories flag to specify inventory files."
	}

	diag.WithHelp(helpMsg)

	// Try to suggest similar targets using fuzzy matching
	allCandidates := make([]string, 0, len(availableInventories)+len(availableGroups)+len(availableHosts))
	allCandidates = append(allCandidates, availableInventories...)
	allCandidates = append(allCandidates, availableGroups...)
	allCandidates = append(allCandidates, availableHosts...)

	for _, invalidTarget := range invalidTargets {
		if invalidTarget == "localhost" {
			continue // localhost is always valid
		}
		closestMatches := findClosestMatches(invalidTarget, allCandidates, 3)
		if len(closestMatches) > 0 {
			for _, match := range closestMatches {
				diag.WithSuggestedFix(fmt.Sprintf("Did you mean '%s' instead of '%s'?", match, invalidTarget))
			}
		}
	}

	return diag.
		WithDebugInfo("invalid_targets", strings.Join(invalidTargets, ",")).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookExecutionFailedError(playbookName, hostID string, err error) *Diagnostic {
	if playbookName == "" {
		playbookName = "playbook"
	}

	return NewError(ErrCodePlaybookExecutionFailed, fmt.Sprintf("execution failed for playbook '%s' on host '%s'", playbookName, hostID)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Review the nested playbook and its execution path. Check the child playbook for invalid targets, failed modules, or runtime errors.").
		WithRelatedError(ErrCodeExecutionFailed).
		WithDebugInfo("playbook", playbookName).
		WithDebugInfo("host", hostID).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/playbook.md#nested-playbook-calls").
		withCause(err)
}

// Module Errors

func ModuleNotFoundError(moduleName, stepName string, availableModules []string) *Diagnostic {
	modulesList := strings.Join(availableModules, ", ")

	diag := NewError(ErrCodeModuleNotFound, fmt.Sprintf("module '%s' not found", moduleName)).
		WithNote(fmt.Sprintf("Referenced in step: %s", stepName)).
		WithHelp(fmt.Sprintf("Available modules: %s\nCheck the module name for typos.", modulesList)).
		WithDebugInfo("requested_module", moduleName).
		WithDebugInfo("step_name", stepName)

	// Find closest matches using fuzzy string matching
	closestMatches := findClosestMatches(moduleName, availableModules, 3)
	if len(closestMatches) > 0 {
		for _, match := range closestMatches {
			diag.WithSuggestedFix(fmt.Sprintf("Did you mean '%s' instead of '%s'?", match, moduleName))
		}
	}

	return diag.WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules.md")
}

func ModuleValidationError(moduleName, reason string) *Diagnostic {
	return NewError(ErrCodeModuleValidation, fmt.Sprintf("module '%s' validation failed", moduleName)).
		WithNote(reason).
		WithHelp("Review the module documentation for required fields and valid values").
		WithSimilarIssue("Common causes: typos in field names, incorrect data types, missing required fields").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules/%s.md", moduleName))
}

func ModuleUnsupportedFieldsError(moduleName string, unsupportedFields, supportedFields []string) *Diagnostic {
	unsupported := append([]string(nil), unsupportedFields...)
	supported := append([]string(nil), supportedFields...)

	sort.Strings(unsupported)
	sort.Strings(supported)

	diag := NewError(ErrCodeModuleConfig,
		fmt.Sprintf("module '%s' contains unsupported configuration field(s): %s", moduleName, strings.Join(unsupported, ", "))).
		WithHelp(fmt.Sprintf("Remove unsupported fields. Supported fields for module '%s': %s", moduleName, strings.Join(supported, ", "))).
		WithRelatedError(ErrCodeModuleValidation).
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules/%s.md", moduleName))

	for _, field := range unsupported {
		// For nested paths like "packages[0].versin", compare only the leaf
		// key against supported field names so fuzzy matching finds "version".
		matchTarget := field
		if dot := strings.LastIndex(field, "."); dot >= 0 && dot+1 < len(field) {
			matchTarget = field[dot+1:]
		}
		matches := findClosestMatches(matchTarget, supported, 1)
		if len(matches) > 0 {
			diag.WithSuggestedFix(fmt.Sprintf("Replace '%s' with '%s'", field, matches[0]))
		}
	}

	return diag
}

func ModuleMissingFieldError(moduleName, fieldName, stepName string) *Diagnostic {
	return NewError(ErrCodeModuleMissingField, fmt.Sprintf("required field '%s' missing in module '%s'", fieldName, moduleName)).
		WithNote(fmt.Sprintf("Step: %s", stepName)).
		WithHelp(fmt.Sprintf("Add the '%s' field to the module config.", fieldName)).
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules/%s.md", moduleName))
}

func ModuleInvalidStateError(moduleName, state string, validStates []string) *Diagnostic {
	return NewError(ErrCodeModuleInvalidState, fmt.Sprintf("invalid state '%s' for module '%s'", state, moduleName)).
		WithHelp(fmt.Sprintf("Valid states: %v", validStates)).
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules/%s.md", moduleName))
}

// Connection Errors

func ConnectionAuthError(hostID, authMethod string, err error) *Diagnostic {
	msg := fmt.Sprintf("authentication failed for host '%s'", hostID)
	if err != nil {
		msg = fmt.Sprintf("authentication failed for host '%s': %v", hostID, err)
	}

	d := NewError(ErrCodeConnectionAuth, msg).
		WithNote(fmt.Sprintf("Authentication method: %s", authMethod)).
		WithHelp("Check your credentials:\n  - For SSH key: Verify key file path and permissions (should be 600)\n  - For password: Verify the password is correct\n  - Ensure the user has login permissions on the remote host").
		WithSuggestedFix("For SSH key: chmod 600 ~/.ssh/id_rsa && ssh-add ~/.ssh/id_rsa").
		WithSuggestedFix("For password auth: Verify with manual SSH login first").
		WithSimilarIssue("'Permission denied (publickey)' means SSH key auth failed - check key file path").
		WithSimilarIssue("'Permission denied (password)' means wrong password or password auth disabled").
		WithDebugInfo("host", hostID).
		WithDebugInfo("auth_method", authMethod).
		WithRelatedError(ErrCodeConnectionFailed).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#host-connection-types")

	errStr := ""
	if err != nil {
		errStr = strings.ToLower(err.Error())
	}

	if strings.Contains(strings.ToLower(authMethod), "password") || strings.Contains(errStr, "password") {
		d.WithHelp("The SSH server may have password authentication disabled or restricted (e.g., PermitRootLogin prohibited-password). Check /etc/ssh/sshd_config on the server.")
		d.WithSimilarIssue("'Permission denied (publickey,password)' might indicate password auth is enabled but the server requires more factors or your password was rejected.")
	}

	if strings.Contains(errStr, "publickey") && !strings.Contains(errStr, "password") && strings.Contains(strings.ToLower(authMethod), "password") {
		d.WithHelp("CRITICAL: The server only accepted 'publickey' but Anthesis is configured for 'password'. Enable PasswordAuthentication in sshd_conf.")
	}

	return d.withCause(err)
}

// ConnectionHostKeyError describes an SSH host key that does not match the one
// recorded in known_hosts (or was revoked). Unknown hosts never reach this
// point: they are trusted on first use and recorded.
func ConnectionHostKeyError(hostID string, err error) *Diagnostic {
	msg := fmt.Sprintf("host key verification failed for host '%s'", hostID)
	if err != nil {
		msg = fmt.Sprintf("host key verification failed for host '%s': %v", hostID, err)
	}

	return NewError(ErrCodeConnectionHostKey, msg).
		WithNote("The key presented by the host differs from the one recorded in known_hosts, or the recorded key was revoked").
		WithHelp("This happens when the host was reinstalled or its SSH keys were regenerated, but it can also mean the connection is being intercepted. Confirm the change is expected, then remove the old entry so the new key is trusted on the next run.").
		WithSuggestedFix(fmt.Sprintf("Remove the stale entry: ssh-keygen -R %s", hostID)).
		WithSuggestedFix("If the host connects by address, remove that entry too: ssh-keygen -R <address>").
		WithSuggestedFix("To skip host key verification for this host (not recommended): set metadata `insecure: \"true\"` in the inventory").
		WithSimilarIssue("'REMOTE HOST IDENTIFICATION HAS CHANGED' is the same problem as reported by the ssh command").
		WithDebugInfo("host", hostID).
		WithRelatedError(ErrCodeConnectionFailed).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#host-key-verification").
		withCause(err)
}

// ConnectionKnownHostsError describes a known_hosts file that could not be
// located, created, or parsed, so SSH host keys could not be verified.
func ConnectionKnownHostsError(hostID string, err error) *Diagnostic {
	msg := fmt.Sprintf("cannot verify SSH host key for host '%s'", hostID)
	if err != nil {
		msg = fmt.Sprintf("cannot verify SSH host key for host '%s': %v", hostID, err)
	}

	return NewError(ErrCodeConnectionFailed, msg).
		WithNote("SSH host keys are checked against the known_hosts file of the user running Anthesis, and that file could not be located, created, or parsed").
		WithHelp("Fix the known_hosts file named in the error (an invalid line or wrong permissions). Hosts that are not listed yet are added to it automatically on first connection.").
		WithSuggestedFix("To skip host key verification for this host (not recommended): set metadata `insecure: \"true\"` in the inventory").
		WithDebugInfo("host", hostID).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#host-key-verification").
		withCause(err)
}

// Execution Errors

func ExecutionFailedError(moduleName, hostID string, err error) *Diagnostic {
	return NewError(ErrCodeExecutionFailed, fmt.Sprintf("execution failed for module '%s' on host '%s'", moduleName, hostID)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Review the module configuration and ensure all required fields are present and valid.").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/modules/%s.md", moduleName)).
		withCause(err)
}

func VariableNotFoundError(varName, context string) *Diagnostic {
	return NewError(ErrCodeVariableNotFound, fmt.Sprintf("variable '%s' not found", varName)).
		WithNote(fmt.Sprintf("Context: %s", context)).
		WithHelp("Variables must be defined before use. Use the 'register' field to save output from a previous step, or check for typos in the variable name.").
		WithSuggestedFix("Define the variable in playbook 'vars:' section").
		WithSuggestedFix("Register it from a previous step using 'register: " + varName + "'").
		WithSuggestedFix("Check if it should be a fact: try 'facts." + varName + "'").
		WithRelatedError(ErrCodeVariableInvalidType).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#using-variables")
}

func VariableReferenceInvalidError(reference string) *Diagnostic {
	return NewError(ErrCodeExecutionVariable, "invalid variable reference").
		WithNote(fmt.Sprintf("Reference: %s", reference)).
		WithHelp("Use '{{ var }}' for a whole value, or '{{ var.field }}' (nesting allowed, e.g. '{{ var.field.subfield }}') for a field. Every part between the dots must be non-empty.").
		WithSuggestedFix("Example: {{ env }}").
		WithSuggestedFix("Example: {{ facts.os }}").
		WithSuggestedFix("Example: {{ facts.tags.env }}").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#using-variables")
}

func VariableInvalidTypeError(varName, expectedType, actualType, context string) *Diagnostic {
	return NewError(ErrCodeVariableInvalidType, fmt.Sprintf("variable '%s' has an invalid type", varName)).
		WithNote(fmt.Sprintf("Context: %s", context)).
		WithNote(fmt.Sprintf("Expected: %s", expectedType)).
		WithNote(fmt.Sprintf("Actual: %s", actualType)).
		WithHelp("Check how the variable is produced (e.g. registered output vs scalar), and reference the appropriate field.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#using-variables")
}

func VariableFieldNotFoundError(varName, field, context string, availableFields []string) *Diagnostic {
	d := NewError(ErrCodeVariableNotFound, fmt.Sprintf("field '%s' not found in variable '%s'", field, varName))
	if context != "" {
		d.WithNote(fmt.Sprintf("Context: %s", context))
	}
	if len(availableFields) > 0 {
		d.WithNote(fmt.Sprintf("Available fields: %s", strings.Join(availableFields, ", ")))
	}
	return d.
		WithHelp("Check the field name for typos, or reference an existing field using '{{ " + varName + ".<field> }}'.").
		WithRelatedError(ErrCodeVariableInvalidType).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#using-variables")
}

func ConditionEvaluationError(condition string, err error) *Diagnostic {
	return NewError(ErrCodeConditionEvaluation, fmt.Sprintf("failed to evaluate condition: %s", condition)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Check your condition syntax. Conditions should be simple expressions like:\n  - 'variable == value'\n  - 'facts.os == \"linux\"'\n  - 'result.changed == true'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#conditional-execution").
		withCause(err)
}

func ConditionSyntaxError(condition string, err error) *Diagnostic {
	return NewError(ErrCodeConditionInvalid, "invalid condition syntax").
		WithNote(fmt.Sprintf("Condition: %s", condition)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Fix the condition expression. Supported operators include: ==, !=, >, <, >=, <=, contains, &&, || and parentheses ().\nExamples:\n  - facts.os == 'Linux'\n  - facts.cpu_count >= 4 && facts.env == 'prod'\n  - facts.hostname contains 'web'").
		WithRelatedError(ErrCodeConditionEvaluation).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/variables.md#conditional-execution").
		withCause(err)
}

// Inventory Errors

func InventoryNotFoundError(inventoryName string) *Diagnostic {
	return NewError(ErrCodeInventoryNotFound, fmt.Sprintf("inventory '%s' not found", inventoryName)).
		WithHelp("Check that the inventory file exists and the path is correct. Use --inventories flag to specify inventory files.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/multi-inventory.md")
}

func InventoryInvalidKindError(filename string, kind string, line int, source string) *Diagnostic {
	return NewError(ErrCodeInventoryInvalidKind, fmt.Sprintf("invalid kind: %s", kind)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("The 'kind' field must be 'Inventory' for inventory files.").
		WithHelp("Change 'kind: " + kind + "' to 'kind: Inventory'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#complete-inventory-structure")
}

func InventoryParseError(filename string, err error, source string) *Diagnostic {
	return NewError(ErrCodeInventoryParse, fmt.Sprintf("failed to parse inventory file: %v", err)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithNote(fmt.Sprintf("Parse error: %v", err)).
		WithHelp("Check your inventory YAML syntax and structure.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#complete-inventory-structure").
		withCause(err)
}

func InventoryValidationError(filename string, reason string, source string) *Diagnostic {
	return NewError(ErrCodeInventoryValidation, fmt.Sprintf("inventory validation failed: %s", reason)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Review inventory metadata and group/host definitions.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#complete-inventory-structure")
}

func InventoryInvalidGroupError(inventoryName, groupName string, source string) *Diagnostic {
	return NewError(ErrCodeInventoryInvalidGroup, fmt.Sprintf("group '%s' not found in inventory '%s'", groupName, inventoryName)).
		WithSource(source).
		WithHelp("Verify that the group exists in the inventory or update the target to a valid group name.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/selectors.md")
}

func ConfigError(message string, err error) *Diagnostic {
	d := NewError(ErrCodeConfigError, message).
		WithHelp("Check your configuration settings and environment variables.")
	if err != nil {
		d = d.WithNote(fmt.Sprintf("Error: %v", err))
	}
	return d.withCause(err)
}

func SystemError(message string, err error) *Diagnostic {
	d := NewError(ErrCodeSystemError, message)
	if err != nil {
		d = d.WithNote(fmt.Sprintf("Error: %v", err))
	}
	return d.withCause(err)
}
