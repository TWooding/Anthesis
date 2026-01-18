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
func (vs *VariableSubstitutor) Substitute(config map[string]interface{}) (map[string]interface{}, error) {
	result := make(map[string]interface{})
	for k, v := range config {
		substituted, err := vs.substituteValue(v)
		if err != nil {
			return nil, err
		}
		result[k] = substituted
	}
	return result, nil
}

// substituteValue substitutes variables in a value
func (vs *VariableSubstitutor) substituteValue(value interface{}) (interface{}, error) {
	switch v := value.(type) {
	case string:
		return vs.substituteString(v)
	case map[string]interface{}:
		substituted, err := vs.Substitute(v)
		if err != nil {
			return nil, err
		}
		return substituted, nil
	case []interface{}:
		substituted, err := vs.substituteSlice(v)
		if err != nil {
			return nil, err
		}
		return substituted, nil
	default:
		return v, nil
	}
}

// substituteSlice substitutes variables in a slice
func (vs *VariableSubstitutor) substituteSlice(slice []interface{}) ([]interface{}, error) {
	result := make([]interface{}, len(slice))
	for i, v := range slice {
		substituted, err := vs.substituteValue(v)
		if err != nil {
			return nil, err
		}
		result[i] = substituted
	}
	return result, nil
}

// substituteString substitutes {{var.field}} patterns in a string
func (vs *VariableSubstitutor) substituteString(s string) (string, error) {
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
		replacement, err := vs.resolveVariable(varRef)
		if err != nil {
			return "", err
		}

		// Replace in string
		result = result[:start] + replacement + result[end:]
	}

	return result, nil
}

// resolveVariable resolves a variable reference like "var.field"
func (vs *VariableSubstitutor) resolveVariable(varRef string) (string, error) {
	parts := strings.Split(varRef, ".")
	if len(parts) != 2 {
		return "", fmt.Errorf("invalid variable reference format: expected 'var.field', got '%s'", varRef)
	}

	varName := parts[0]
	field := parts[1]

	varData, exists := vs.variables[varName]
	if !exists {
		return "", fmt.Errorf("variable not found: %s", varName)
	}

	details, ok := varData.(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("variable is not a map: %s", varName)
	}

	value, exists := details[field]
	if !exists {
		return "", fmt.Errorf("field not found in variable %s: %s", varName, field)
	}

	return fmt.Sprintf("%v", value), nil
}
