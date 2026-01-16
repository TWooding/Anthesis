package executor

import (
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/logger"
)

// VariableSubstitutor handles variable substitution in configuration
type VariableSubstitutor struct {
	variables map[string]interface{}
	logger    logger.Logger
}

// NewVariableSubstitutor creates a new variable substitutor
func NewVariableSubstitutor(logger logger.Logger) *VariableSubstitutor {
	return &VariableSubstitutor{
		variables: make(map[string]interface{}),
		logger:    logger,
	}
}

// RegisterVariable registers a variable for substitution
func (vs *VariableSubstitutor) RegisterVariable(name string, value interface{}) {
	vs.variables[name] = value
	vs.logger.Debug("Registered substitution variable", "name", name)
}

// Substitute substitutes variables in a configuration map
func (vs *VariableSubstitutor) Substitute(config map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{})
	for k, v := range config {
		result[k] = vs.substituteValue(v)
	}
	return result
}

// substituteValue substitutes variables in a value
func (vs *VariableSubstitutor) substituteValue(value interface{}) interface{} {
	switch v := value.(type) {
	case string:
		return vs.substituteString(v)
	case map[string]interface{}:
		return vs.Substitute(v)
	case []interface{}:
		return vs.substituteSlice(v)
	default:
		return v
	}
}

// substituteSlice substitutes variables in a slice
func (vs *VariableSubstitutor) substituteSlice(slice []interface{}) []interface{} {
	result := make([]interface{}, len(slice))
	for i, v := range slice {
		result[i] = vs.substituteValue(v)
	}
	return result
}

// substituteString substitutes {{var.field}} patterns in a string
func (vs *VariableSubstitutor) substituteString(s string) string {
	result := s

	// Find and replace all {{var.field}} patterns
	for {
		start := strings.Index(result, "{{")
		if start == -1 {
			break
		}

		end := strings.Index(result[start:], "}}")
		if end == -1 {
			break
		}
		end += start + 2

		// Extract variable reference
		varRef := strings.TrimSpace(result[start+2 : end-2])
		replacement := vs.resolveVariable(varRef)

		// Replace in string
		result = result[:start] + replacement + result[end:]
	}

	return result
}

// resolveVariable resolves a variable reference like "var.field"
func (vs *VariableSubstitutor) resolveVariable(varRef string) string {
	parts := strings.Split(varRef, ".")
	if len(parts) != 2 {
		vs.logger.Warn("Invalid variable reference", "ref", varRef)
		return "{{" + varRef + "}}" // Return as-is if invalid
	}

	varName := parts[0]
	field := parts[1]

	varData, exists := vs.variables[varName]
	if !exists {
		vs.logger.Debug("Variable not found", "name", varName)
		return "{{" + varRef + "}}" // Return as-is if not found
	}

	details, ok := varData.(map[string]interface{})
	if !ok {
		vs.logger.Warn("Variable is not a map", "name", varName)
		return "{{" + varRef + "}}"
	}

	value, exists := details[field]
	if !exists {
		vs.logger.Debug("Field not found in variable", "variable", varName, "field", field)
		return "{{" + varRef + "}}"
	}

	return fmt.Sprintf("%v", value)
}
