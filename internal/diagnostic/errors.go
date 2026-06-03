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

	// Module errors (E100-E199)
	ErrCodeModuleNotFound     = "E100"
	ErrCodeModuleValidation   = "E101"
	ErrCodeModuleMissingField = "E102"
	ErrCodeModuleInvalidState = "E103"
	ErrCodeModuleExecution    = "E104"
	ErrCodeModuleConfig       = "E105"
	ErrCodeModuleDeprecated   = "E106" // For deprecated features like single package syntax

	// Inventory errors (E200-E299)
	ErrCodeInventoryNotFound     = "E200"
	ErrCodeInventoryParse        = "E201"
	ErrCodeInventoryValidation   = "E202"
	ErrCodeInventoryNoHosts      = "E203"
	ErrCodeInventoryInvalidGroup = "E204"
	ErrCodeInventoryInvalidKind  = "E205"

	// Connection errors (E300-E399)
	ErrCodeConnectionFailed      = "E300"
	ErrCodeConnectionTimeout     = "E301"
	ErrCodeConnectionAuth        = "E302"
	ErrCodeConnectionHostKey     = "E303"
	ErrCodeConnectionClosed      = "E304"
	ErrCodeConnectionUnsupported = "E305"

	// Execution errors (E400-E499)
	ErrCodeExecutionFailed     = "E400"
	ErrCodeExecutionTimeout    = "E401"
	ErrCodeExecutionCondition  = "E402"
	ErrCodeExecutionVariable   = "E403"
	ErrCodeExecutionPermission = "E404"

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
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md")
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

	return d.WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookInvalidAPIVersionError(filename string, version string, line int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookInvalidAPIVersion, fmt.Sprintf("unsupported apiVersion: %s", version)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("Currently, only 'anthesis/v1' is supported.").
		WithHelp("Change 'apiVersion: " + version + "' to 'apiVersion: anthesis/v1'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#minimal-playbook")
}

func PlaybookInvalidKindError(filename string, kind string, line int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookInvalidKind, fmt.Sprintf("invalid kind: %s", kind)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("The 'kind' field must be 'Playbook' for playbook files.").
		WithHelp("Change 'kind: " + kind + "' to 'kind: Playbook'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookNoTargetsError(filename string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookNoTargets, "playbook has no targets defined").
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Add a 'targets' field with at least one inventory group or host. Example:\n  targets:\n    - production\n    - webservers").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookEmptyTargetError(filename string, index int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookEmptyTarget, fmt.Sprintf("target[%d] cannot be empty", index)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Remove blank target entries from the playbook. Targets must be inventory names, groups, host IDs, or 'localhost'.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookValidationError(filename string, reason string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookValidation, fmt.Sprintf("playbook validation failed: %s", reason)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Review the playbook structure and step validation errors. Ensure required fields are present and step names are unique.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#complete-playbook-structure")
}

func PlaybookMacroError(filename string, reason string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookValidation, fmt.Sprintf("macro expansion failed: %s", reason)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Check the macro definition and invocation. Ensure the macro name exists under 'macros:' and that any 'with_items' values are valid lists.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#macros")
}

func PlaybookNoStepsError(filename string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookNoSteps, "playbook has no steps defined").
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Add a 'steps' field with at least one step. Example:\n  steps:\n    - name: example\n      module: debug\n      config:\n        message: Hello").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#step-syntax")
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
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#complete-playbook-structure")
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
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#nested-playbooks")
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

	return diag.WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md")
}

func ModuleValidationError(moduleName, reason string) *Diagnostic {
	return NewError(ErrCodeModuleValidation, fmt.Sprintf("module '%s' validation failed", moduleName)).
		WithNote(reason).
		WithHelp("Review the module documentation for required fields and valid values").
		WithSimilarIssue("Common causes: typos in field names, incorrect data types, missing required fields").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))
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
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))

	for _, field := range unsupported {
		matches := findClosestMatches(field, supported, 1)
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
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))
}

func ModuleInvalidStateError(moduleName, state string, validStates []string) *Diagnostic {
	return NewError(ErrCodeModuleInvalidState, fmt.Sprintf("invalid state '%s' for module '%s'", state, moduleName)).
		WithHelp(fmt.Sprintf("Valid states: %v", validStates)).
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))
}

func ModuleExecutionError(moduleName, hostID string, err error) *Diagnostic {
	message := fmt.Sprintf("execution failed for module '%s' on host '%s'", moduleName, hostID)
	diag := NewError(ErrCodeModuleExecution, message).
		WithHelp("Review module runtime errors and confirm the target host configuration.").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))
	if err != nil {
		diag.WithNote(fmt.Sprintf("Error: %v", err))
	}
	return diag
}

// Connection Errors

func ConnectionFailedError(hostID, connType string, err error) *Diagnostic {
	return NewError(ErrCodeConnectionFailed, fmt.Sprintf("failed to connect to host '%s'", hostID)).
		WithNote(fmt.Sprintf("Connection type: %s", connType)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Check that:\n  - The host is reachable (ping/network)\n  - The port is correct (SSH: 22, WinRM: 5985/5986)\n  - Firewall rules allow the connection\n  - Credentials are correct").
		WithSuggestedFix("Test connection manually: ssh user@host (for SSH) or Test-WSMan -ComputerName host (for WinRM)").
		WithSimilarIssue("'Connection refused' usually means the service isn't running on the target").
		WithSimilarIssue("'No route to host' means network/firewall issue").
		WithSimilarIssue("'Connection timeout' means host is unreachable or firewall blocking").
		WithDebugInfo("host", hostID).
		WithDebugInfo("connector", connType).
		WithRelatedError(ErrCodeConnectionTimeout).
		WithRelatedError(ErrCodeConnectionAuth).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/contributing/connector-architecture.md")
}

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
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/contributing/connector-architecture.md#authentication")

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

	return d
}

func ConnectionHostKeyError(hostID, expectedKey string) *Diagnostic {
	return NewError(ErrCodeConnectionHostKey, fmt.Sprintf("host key mismatch for host '%s'", hostID)).
		WithNote(fmt.Sprintf("Expected host key: %s", expectedKey)).
		WithHelp("Verify the server's SSH host key or update your known_hosts file if the host key has changed.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/contributing/connector-architecture.md#ssh-host-key-verification")
}

func ConnectionClosedError(hostID, context string) *Diagnostic {
	return NewError(ErrCodeConnectionClosed, fmt.Sprintf("connection closed for host '%s'", hostID)).
		WithNote(context).
		WithHelp("Verify network stability and retry the operation.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/contributing/connector-architecture.md")
}

func ConnectionUnsupportedError(connType, hostID string) *Diagnostic {
	return NewError(ErrCodeConnectionUnsupported, fmt.Sprintf("unsupported connection type '%s' for host '%s'", connType, hostID)).
		WithHelp("Use a supported connector type such as SSH or WinRM.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/contributing/connector-architecture.md")
}

func ConnectionTimeoutError(hostID string, timeout string) *Diagnostic {
	return NewError(ErrCodeConnectionTimeout, fmt.Sprintf("connection to host '%s' timed out", hostID)).
		WithNote(fmt.Sprintf("Timeout: %s", timeout)).
		WithHelp("Try:\n  - Increasing the timeout value in configuration\n  - Checking network connectivity\n  - Verifying the host is online and responding").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/usage.md#configuration")
}

// Execution Errors

func ExecutionFailedError(moduleName, hostID string, err error) *Diagnostic {
	return NewError(ErrCodeExecutionFailed, fmt.Sprintf("execution failed for module '%s' on host '%s'", moduleName, hostID)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Review the module configuration and ensure all required fields are present and valid.").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))
}

func ExecutionTimeoutError(moduleName, hostID, duration string) *Diagnostic {
	return NewError(ErrCodeExecutionTimeout, fmt.Sprintf("execution timed out for module '%s' on host '%s'", moduleName, hostID)).
		WithNote(fmt.Sprintf("Timeout: %s", duration)).
		WithHelp("Increase the timeout or confirm the remote operation can finish in the configured time window.").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))
}

func ExecutionPermissionError(moduleName, hostID string) *Diagnostic {
	return NewError(ErrCodeExecutionPermission, fmt.Sprintf("permission denied when executing module '%s' on host '%s'", moduleName, hostID)).
		WithHelp("Ensure the remote account has sufficient privileges to perform the requested action.").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#%s", moduleName))
}

func VariableNotFoundError(varName, context string) *Diagnostic {
	return NewError(ErrCodeVariableNotFound, fmt.Sprintf("variable '%s' not found", varName)).
		WithNote(fmt.Sprintf("Context: %s", context)).
		WithHelp("Variables must be defined before use. Use the 'register' field to save output from a previous step, or check for typos in the variable name.").
		WithSuggestedFix("Define the variable in playbook 'vars:' section").
		WithSuggestedFix("Register it from a previous step using 'register: " + varName + "'").
		WithSuggestedFix("Check if it should be a fact: try 'facts." + varName + "'").
		WithRelatedError(ErrCodeVariableInvalidType).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/variables.md#using-variables")
}

func VariableReferenceInvalidError(reference string) *Diagnostic {
	return NewError(ErrCodeExecutionVariable, "invalid variable reference").
		WithNote(fmt.Sprintf("Reference: %s", reference)).
		WithHelp("Use '{{ var }}' for a whole value, or '{{ var.field }}' for a single field.").
		WithSuggestedFix("Example: {{ env }}").
		WithSuggestedFix("Example: {{ facts.os }}").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/variables.md#using-variables")
}

func VariableInvalidTypeError(varName, expectedType, actualType, context string) *Diagnostic {
	return NewError(ErrCodeVariableInvalidType, fmt.Sprintf("variable '%s' has an invalid type", varName)).
		WithNote(fmt.Sprintf("Context: %s", context)).
		WithNote(fmt.Sprintf("Expected: %s", expectedType)).
		WithNote(fmt.Sprintf("Actual: %s", actualType)).
		WithHelp("Check how the variable is produced (e.g. registered output vs scalar), and reference the appropriate field.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/variables.md#using-variables")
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
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/variables.md#using-variables")
}

func ConditionEvaluationError(condition string, err error) *Diagnostic {
	return NewError(ErrCodeConditionEvaluation, fmt.Sprintf("failed to evaluate condition: %s", condition)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Check your condition syntax. Conditions should be simple expressions like:\n  - 'variable == value'\n  - 'facts.os == \"linux\"'\n  - 'result.changed == true'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/variables.md#conditional-execution")
}

func ConditionSyntaxError(condition string, err error) *Diagnostic {
	return NewError(ErrCodeConditionInvalid, "invalid condition syntax").
		WithNote(fmt.Sprintf("Condition: %s", condition)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Fix the condition expression. Supported operators include: ==, !=, >, <, >=, <=, contains, &&, || and parentheses ().\nExamples:\n  - facts.os == 'Linux'\n  - facts.cpu_count >= 4 && facts.env == 'prod'\n  - facts.hostname contains 'web'").
		WithRelatedError(ErrCodeConditionEvaluation).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/variables.md#conditional-execution")
}

// Inventory Errors

func InventoryNotFoundError(inventoryName string) *Diagnostic {
	return NewError(ErrCodeInventoryNotFound, fmt.Sprintf("inventory '%s' not found", inventoryName)).
		WithHelp("Check that the inventory file exists and the path is correct. Use --inventories flag to specify inventory files.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/multi-inventory.md")
}

func InventoryInvalidKindError(filename string, kind string, line int, source string) *Diagnostic {
	return NewError(ErrCodeInventoryInvalidKind, fmt.Sprintf("invalid kind: %s", kind)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("The 'kind' field must be 'Inventory' for inventory files.").
		WithHelp("Change 'kind: " + kind + "' to 'kind: Inventory'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/multi-inventory.md#inventory-format")
}

func InventoryParseError(filename string, err error, source string) *Diagnostic {
	return NewError(ErrCodeInventoryParse, fmt.Sprintf("failed to parse inventory file: %v", err)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithNote(fmt.Sprintf("Parse error: %v", err)).
		WithHelp("Check your inventory YAML syntax and structure.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/multi-inventory.md#inventory-format")
}

func InventoryValidationError(filename string, reason string, source string) *Diagnostic {
	return NewError(ErrCodeInventoryValidation, fmt.Sprintf("inventory validation failed: %s", reason)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Review inventory metadata and group/host definitions.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/multi-inventory.md#inventory-format")
}

func InventoryInvalidGroupError(inventoryName, groupName string, source string) *Diagnostic {
	return NewError(ErrCodeInventoryInvalidGroup, fmt.Sprintf("group '%s' not found in inventory '%s'", groupName, inventoryName)).
		WithSource(source).
		WithHelp("Verify that the group exists in the inventory or update the target to a valid group name.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/multi-inventory.md#group-selectors")
}

func InventoryNoHostsError(inventoryName string) *Diagnostic {
	return NewError(ErrCodeInventoryNoHosts, fmt.Sprintf("no hosts found in inventory '%s'", inventoryName)).
		WithHelp("Add hosts to your inventory file under 'hosts' or ensure dynamic sources are configured correctly.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/multi-inventory.md#static-hosts")
}

// Syntax Migration Helpers - for breaking changes

// PackageSingleConfigError helps users migrate from old single package syntax
func PackageSingleConfigError(moduleName, stepName string) *Diagnostic {
	return NewError(ErrCodeModuleDeprecated, "single package configuration is no longer supported").
		WithNote(fmt.Sprintf("Step '%s' uses deprecated package module syntax", stepName)).
		WithHelp("The package module now requires array syntax for all configurations.").
		WithSuggestedFix("Change from:\\n  config:\\n    name: nginx\\n    state: present\\n\\nTo:\\n  config:\\n    packages:\\n      - name: nginx\\n        state: present").
		WithSimilarIssue("This change ensures consistency across all package operations").
		WithRelatedError(ErrCodeModuleValidation).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#package-module")
}

// FileSourceParameterError helps users migrate from source parameter to transfer module
func FileSourceParameterError(stepName string) *Diagnostic {
	return NewError(ErrCodeModuleDeprecated, "'source' parameter is no longer supported in file module").
		WithNote(fmt.Sprintf("Step '%s' uses deprecated 'source' parameter", stepName)).
		WithHelp("The file module now only operates on remote files. Use the 'transfer' module to copy files from local to remote.").
		WithSuggestedFix("Change from:\\n  module: file\\n  config:\\n    path: /remote/path\\n    source: ./local/file\\n\\nTo:\\n  module: transfer\\n  config:\\n    src: ./local/file\\n    dest: /remote/path").
		WithSimilarIssue("This separation makes the distinction between local and remote operations clearer").
		WithRelatedError(ErrCodeModuleConfig).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/modules.md#transfer-module")
}

// StepTargetFieldError helps users migrate from step-level target to playbook-level targets
func StepTargetFieldError(stepName string) *Diagnostic {
	return NewError(ErrCodeModuleDeprecated, "'target' field at step level is no longer supported").
		WithNote(fmt.Sprintf("Step '%s' uses deprecated 'target' field", stepName)).
		WithHelp("Use playbook-level 'targets' (plural) instead. Step-level targeting has been removed for consistency.").
		WithSuggestedFix("Remove 'target: specific-group' from the step and use:\\n\\ntargets:\\n  - specific-group\\n\\nat the playbook level instead.").
		WithSimilarIssue("If you need different hosts for different steps, create separate playbooks").
		WithRelatedError(ErrCodePlaybookValidation).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/playbook.md#complete-playbook-structure")
}

// RegisterVariableAccessError helps users with correct variable access syntax
func RegisterVariableAccessError(varName, attemptedAccess string) *Diagnostic {
	return NewError(ErrCodeVariableNotFound, fmt.Sprintf("incorrect access to registered variable '%s'", varName)).
		WithNote(fmt.Sprintf("Attempted access: %s", attemptedAccess)).
		WithHelp("Registered variables contain result data. Access specific fields using dot notation.").
		WithSuggestedFix(fmt.Sprintf("For command output, use: {{ %s.stdout }}", varName)).
		WithSuggestedFix(fmt.Sprintf("For error output, use: {{ %s.stderr }}", varName)).
		WithSuggestedFix(fmt.Sprintf("For exit code, use: {{ %s.exit_code }}", varName)).
		WithSuggestedFix(fmt.Sprintf("To check if changed, use: {{ %s.changed }}", varName)).
		WithSimilarIssue("Variables from 'register' are objects with multiple fields, not simple values").
		WithRelatedError(ErrCodeVariableInvalidType).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage/syntax/variables.md#registered-variables")
}

func ConfigError(message string, err error) *Diagnostic {
	d := NewError(ErrCodeConfigError, message).
		WithHelp("Check your configuration settings and environment variables.")
	if err != nil {
		d = d.WithNote(fmt.Sprintf("Error: %v", err))
	}
	return d
}

func SystemError(message string, err error) *Diagnostic {
	d := NewError(ErrCodeSystemError, message)
	if err != nil {
		d = d.WithNote(fmt.Sprintf("Error: %v", err))
	}
	return d
}
