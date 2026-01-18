package diagnostic

import (
	"fmt"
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

	// Module errors (E100-E199)
	ErrCodeModuleNotFound     = "E100"
	ErrCodeModuleValidation   = "E101"
	ErrCodeModuleMissingField = "E102"
	ErrCodeModuleInvalidState = "E103"
	ErrCodeModuleExecution    = "E104"
	ErrCodeModuleConfig       = "E105"

	// Inventory errors (E200-E299)
	ErrCodeInventoryNotFound     = "E200"
	ErrCodeInventoryParse        = "E201"
	ErrCodeInventoryValidation   = "E202"
	ErrCodeInventoryNoHosts      = "E203"
	ErrCodeInventoryInvalidGroup = "E204"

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
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#yaml-basics")
}

func PlaybookMissingFieldError(filename string, fieldName string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookMissingField, fmt.Sprintf("required field '%s' is missing", fieldName)).
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp(fmt.Sprintf("Add the required field '%s' to your playbook.", fieldName)).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#playbook-structure")
}

func PlaybookInvalidAPIVersionError(filename string, version string, line int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookInvalidAPIVersion, fmt.Sprintf("unsupported apiVersion: %s", version)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("Currently, only 'anthesis/v1' is supported.").
		WithHelp("Change 'apiVersion: " + version + "' to 'apiVersion: anthesis/v1'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#api-version")
}

func PlaybookInvalidKindError(filename string, kind string, line int, source string) *Diagnostic {
	return NewError(ErrCodePlaybookInvalidKind, fmt.Sprintf("invalid kind: %s", kind)).
		WithLocation(Location{File: filename, Line: line, Column: 1}).
		WithSource(source).
		WithNote("The 'kind' field must be 'Playbook' for playbook files.").
		WithHelp("Change 'kind: " + kind + "' to 'kind: Playbook'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#playbook-structure")
}

func PlaybookNoTargetsError(filename string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookNoTargets, "playbook has no targets defined").
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Add a 'targets' field with at least one inventory group or host. Example:\n  targets:\n    - production\n    - webservers").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#targets")
}

func PlaybookNoStepsError(filename string, source string) *Diagnostic {
	return NewError(ErrCodePlaybookNoSteps, "playbook has no steps defined").
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithHelp("Add a 'steps' field with at least one step. Example:\n  steps:\n    - name: example\n      module: debug\n      config:\n        message: Hello").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#steps")
}

// Module Errors

func ModuleNotFoundError(moduleName, stepName string, availableModules []string) *Diagnostic {
	modulesList := strings.Join(availableModules, ", ")
	return NewError(ErrCodeModuleNotFound, fmt.Sprintf("module '%s' not found", moduleName)).
		WithNote(fmt.Sprintf("Referenced in step: %s", stepName)).
		WithHelp(fmt.Sprintf("Available modules: %s\nCheck the module name for typos.", modulesList)).
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/modules.md")
}

func ModuleValidationError(moduleName, reason string) *Diagnostic {
	return NewError(ErrCodeModuleValidation, fmt.Sprintf("module '%s' validation failed", moduleName)).
		WithNote(reason).
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/modules.md#%s", moduleName))
}

func ModuleMissingFieldError(moduleName, fieldName, stepName string) *Diagnostic {
	return NewError(ErrCodeModuleMissingField, fmt.Sprintf("required field '%s' missing in module '%s'", fieldName, moduleName)).
		WithNote(fmt.Sprintf("Step: %s", stepName)).
		WithHelp(fmt.Sprintf("Add the '%s' field to the module config.", fieldName)).
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/modules.md#%s", moduleName))
}

func ModuleInvalidStateError(moduleName, state string, validStates []string) *Diagnostic {
	return NewError(ErrCodeModuleInvalidState, fmt.Sprintf("invalid state '%s' for module '%s'", state, moduleName)).
		WithHelp(fmt.Sprintf("Valid states: %v", validStates)).
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/modules.md#%s", moduleName))
}

// Connection Errors

func ConnectionFailedError(hostID, connType string, err error) *Diagnostic {
	return NewError(ErrCodeConnectionFailed, fmt.Sprintf("failed to connect to host '%s'", hostID)).
		WithNote(fmt.Sprintf("Connection type: %s", connType)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Check that:\n  - The host is reachable (ping/network)\n  - The port is correct (SSH: 22, WinRM: 5985/5986)\n  - Firewall rules allow the connection\n  - Credentials are correct").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/connector-architecture.md")
}

func ConnectionAuthError(hostID, authMethod string) *Diagnostic {
	return NewError(ErrCodeConnectionAuth, fmt.Sprintf("authentication failed for host '%s'", hostID)).
		WithNote(fmt.Sprintf("Authentication method: %s", authMethod)).
		WithHelp("Check your credentials:\n  - For SSH key: Verify key file path and permissions (should be 600)\n  - For password: Verify the password is correct\n  - Ensure the user has login permissions on the remote host").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/connector-architecture.md#authentication")
}

func ConnectionTimeoutError(hostID string, timeout string) *Diagnostic {
	return NewError(ErrCodeConnectionTimeout, fmt.Sprintf("connection to host '%s' timed out", hostID)).
		WithNote(fmt.Sprintf("Timeout: %s", timeout)).
		WithHelp("Try:\n  - Increasing the timeout value in configuration\n  - Checking network connectivity\n  - Verifying the host is online and responding").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/usage.md#configuration")
}

// Execution Errors

func ExecutionFailedError(moduleName, hostID string, err error) *Diagnostic {
	return NewError(ErrCodeExecutionFailed, fmt.Sprintf("execution failed for module '%s' on host '%s'", moduleName, hostID)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Review the module configuration and ensure all required fields are present and valid.").
		WithDocs(fmt.Sprintf("https://github.com/TWooding/Anthesis/blob/dev/docs/modules.md#%s", moduleName))
}

func VariableNotFoundError(varName, context string) *Diagnostic {
	return NewError(ErrCodeVariableNotFound, fmt.Sprintf("variable '%s' not found", varName)).
		WithNote(fmt.Sprintf("Context: %s", context)).
		WithHelp("Variables must be defined before use. Use the 'register' field to save output from a previous step, or check for typos in the variable name.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#variables")
}

func ConditionEvaluationError(condition string, err error) *Diagnostic {
	return NewError(ErrCodeConditionEvaluation, fmt.Sprintf("failed to evaluate condition: %s", condition)).
		WithNote(fmt.Sprintf("Error: %v", err)).
		WithHelp("Check your condition syntax. Conditions should be simple expressions like:\n  - 'variable == value'\n  - 'facts.os == \"linux\"'\n  - 'result.changed == true'").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/syntax-guide.md#conditional-execution")
}

// Inventory Errors

func InventoryNotFoundError(inventoryName string) *Diagnostic {
	return NewError(ErrCodeInventoryNotFound, fmt.Sprintf("inventory '%s' not found", inventoryName)).
		WithHelp("Check that the inventory file exists and the path is correct. Use --inventories flag to specify inventory files.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/multi-inventory.md")
}

func InventoryParseError(filename string, err error, source string) *Diagnostic {
	return NewError(ErrCodeInventoryParse, "failed to parse inventory file").
		WithLocation(Location{File: filename, Line: 1, Column: 1}).
		WithSource(source).
		WithNote(fmt.Sprintf("Parse error: %v", err)).
		WithHelp("Check your inventory YAML syntax and structure.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/multi-inventory.md#inventory-format")
}

func InventoryNoHostsError(inventoryName string) *Diagnostic {
	return NewError(ErrCodeInventoryNoHosts, fmt.Sprintf("no hosts found in inventory '%s'", inventoryName)).
		WithHelp("Add hosts to your inventory file under 'static_hosts' or ensure dynamic sources are configured correctly.").
		WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/multi-inventory.md#static-hosts")
}
