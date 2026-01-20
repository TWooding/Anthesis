package executor

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// ConditionEvaluator handles evaluation of conditional expressions
type ConditionEvaluator struct {
	variables map[string]interface{}
	mutex     sync.RWMutex
	logger    logger.Logger
}

// NewConditionEvaluator creates a new condition evaluator
func NewConditionEvaluator(logger logger.Logger) *ConditionEvaluator {
	return &ConditionEvaluator{
		variables: make(map[string]interface{}),
		logger:    logger,
	}
}

// RegisterVariable registers a variable for use in conditions
func (ce *ConditionEvaluator) RegisterVariable(name string, value interface{}) {
	ce.mutex.Lock()
	defer ce.mutex.Unlock()
	ce.variables[name] = value
	ce.logger.Debug("Registered condition variable", "name", name)
}

// Evaluate evaluates a condition expression
func (ce *ConditionEvaluator) Evaluate(condition string) (bool, error) {
	ce.mutex.RLock()
	defer ce.mutex.RUnlock()
	if condition == "" {
		return true, nil
	}

	// Parse condition: var.field operator value
	parts := strings.Fields(condition)
	if len(parts) < 3 {
		return false, diagnostic.NewError(diagnostic.ErrCodeConditionInvalid,
			fmt.Sprintf("invalid condition format: %s", condition)).
			WithHelp("Conditions should be in the format: 'variable.field operator value'\nExample: 'result.changed == true'")
	}

	varField := parts[0]
	operator := parts[1]
	value := strings.Join(parts[2:], " ")
	value = strings.Trim(value, `"'`) // Remove quotes

	// Parse var.field
	fieldParts := strings.Split(varField, ".")
	if len(fieldParts) != 2 {
		return false, diagnostic.NewError(diagnostic.ErrCodeConditionInvalid,
			fmt.Sprintf("invalid variable reference: %s", varField)).
			WithHelp("Variable references should be in the format: 'variable.field'\nExample: 'facts.os' or 'result.changed'")
	}

	actualValue, err := ce.getVariableField(fieldParts[0], fieldParts[1])
	if err != nil {
		return false, err
	}

	return ce.evaluateOperator(operator, actualValue, value)
}

// getVariableField retrieves a field from a registered variable
func (ce *ConditionEvaluator) getVariableField(varName, field string) (string, error) {
	varData, exists := ce.variables[varName]
	if !exists {
		return "", diagnostic.VariableNotFoundError(varName, "condition evaluation")
	}

	details, ok := varData.(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("variable %s is not a valid result map", varName)
	}

	actualValue, exists := details[field]
	if !exists {
		return "", fmt.Errorf("field %s not found in variable %s", field, varName)
	}

	// Convert to string for comparison
	return ce.valueToString(actualValue), nil
}

// evaluateOperator evaluates an operator expression
func (ce *ConditionEvaluator) evaluateOperator(operator, actual, expected string) (bool, error) {
	switch operator {
	case "==":
		return actual == expected, nil
	case "!=":
		return actual != expected, nil
	case "contains":
		return strings.Contains(actual, expected), nil
	case ">":
		return ce.compareNumeric(actual, expected, func(a, b float64) bool { return a > b })
	case "<":
		return ce.compareNumeric(actual, expected, func(a, b float64) bool { return a < b })
	case ">=":
		return ce.compareNumeric(actual, expected, func(a, b float64) bool { return a >= b })
	case "<=":
		return ce.compareNumeric(actual, expected, func(a, b float64) bool { return a <= b })
	default:
		return false, fmt.Errorf("unsupported operator: %s", operator)
	}
}

// compareNumeric compares two values numerically
func (ce *ConditionEvaluator) compareNumeric(actual, expected string, compare func(float64, float64) bool) (bool, error) {
	actualNum, err := strconv.ParseFloat(actual, 64)
	if err != nil {
		return false, fmt.Errorf("cannot convert '%s' to number: %w", actual, err)
	}

	expectedNum, err := strconv.ParseFloat(expected, 64)
	if err != nil {
		return false, fmt.Errorf("cannot convert '%s' to number: %w", expected, err)
	}

	return compare(actualNum, expectedNum), nil
}

// valueToString converts various types to string
func (ce *ConditionEvaluator) valueToString(value interface{}) string {
	switch v := value.(type) {
	case string:
		return v
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// GetVariable retrieves a variable value
func (ce *ConditionEvaluator) GetVariable(name string) (interface{}, bool) {
	ce.mutex.RLock()
	defer ce.mutex.RUnlock()
	val, exists := ce.variables[name]
	return val, exists
}
