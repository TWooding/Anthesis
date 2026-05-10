package module

import (
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/diagnostic"
)

// ValidateConfigMap checks if the provided configuration is a map[string]interface{}.
// It returns the map if valid, or a diagnostic error if invalid.
func ValidateConfigMap(moduleName string, config any) (map[string]interface{}, error) {
	cfgMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, diagnostic.ModuleValidationError(moduleName, "configuration must be a map")
	}
	return cfgMap, nil
}

// ParseRequiredStringField parses a required string field from the config map.
func ParseRequiredStringField(moduleName string, config map[string]interface{}, fieldName string) (string, error) {
	value, exists := config[fieldName]
	if !exists {
		return "", diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s is required", fieldName))
	}
	strValue, ok := value.(string)
	if !ok || strings.TrimSpace(strValue) == "" {
		return "", diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s is required and must be a string", fieldName))
	}
	return strValue, nil
}

// ParseOptionalStringField parses an optional string field from the config map.
func ParseOptionalStringField(moduleName string, config map[string]interface{}, fieldName string) (string, error) {
	value, exists := config[fieldName]
	if !exists {
		return "", nil
	}
	if value == nil {
		return "", nil
	}
	strValue, ok := value.(string)
	if !ok {
		return "", diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a string", fieldName))
	}
	return strValue, nil
}

// ParseOptionalBoolField parses an optional boolean field from the config map.
func ParseOptionalBoolField(moduleName string, config map[string]interface{}, fieldName string) (bool, error) {
	value, exists := config[fieldName]
	if !exists {
		return false, nil
	}
	if value == nil {
		return false, nil
	}
	boolValue, ok := value.(bool)
	if !ok {
		return false, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a boolean", fieldName))
	}
	return boolValue, nil
}

// ParseOptionalBoolPtrField parses an optional boolean field and returns a pointer.
func ParseOptionalBoolPtrField(moduleName string, config map[string]interface{}, fieldName string) (*bool, error) {
	value, exists := config[fieldName]
	if !exists || value == nil {
		return nil, nil
	}
	boolValue, ok := value.(bool)
	if !ok {
		return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a boolean", fieldName))
	}
	return &boolValue, nil
}

// ParseOptionalIntField parses an optional integer field from the config map.
func ParseOptionalIntField(moduleName string, config map[string]interface{}, fieldName string) (*int, error) {
	value, exists := config[fieldName]
	if !exists || value == nil {
		return nil, nil
	}
	var intValue int
	switch v := value.(type) {
	case int:
		intValue = v
	case int64:
		intValue = int(v)
	case float64:
		intValue = int(v)
	default:
		return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be an integer", fieldName))
	}
	return &intValue, nil
}

// ParseOptionalInt64Field parses an optional integer field as int64.
func ParseOptionalInt64Field(moduleName string, config map[string]interface{}, fieldName string) (*int64, error) {
	value, exists := config[fieldName]
	if !exists || value == nil {
		return nil, nil
	}
	var intValue int64
	switch v := value.(type) {
	case int:
		intValue = int64(v)
	case int64:
		intValue = v
	case float64:
		intValue = int64(v)
	default:
		return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be an integer", fieldName))
	}
	return &intValue, nil
}

// ParseOptionalStringSliceField parses an optional string slice field from the config map.
func ParseOptionalStringSliceField(moduleName string, config map[string]interface{}, fieldName string) ([]string, error) {
	value, exists := config[fieldName]
	if !exists || value == nil {
		return nil, nil
	}
	switch v := value.(type) {
	case []string:
		return v, nil
	case []interface{}:
		result := make([]string, 0, len(v))
		for _, item := range v {
			strItem, ok := item.(string)
			if !ok {
				return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a list of strings", fieldName))
			}
			result = append(result, strItem)
		}
		return result, nil
	default:
		return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a list of strings", fieldName))
	}
}

// ParseOptionalStringMapField parses an optional map[string]string field from the config map.
func ParseOptionalStringMapField(moduleName string, config map[string]interface{}, fieldName string) (map[string]string, error) {
	value, exists := config[fieldName]
	if !exists || value == nil {
		return nil, nil
	}
	result := make(map[string]string)
	switch v := value.(type) {
	case map[string]string:
		return v, nil
	case map[string]interface{}:
		for key, item := range v {
			strItem, ok := item.(string)
			if !ok {
				return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a map of strings", fieldName))
			}
			result[key] = strItem
		}
		return result, nil
	case map[interface{}]interface{}:
		for key, item := range v {
			strKey, ok := key.(string)
			if !ok {
				return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a map of strings", fieldName))
			}
			strItem, ok := item.(string)
			if !ok {
				return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a map of strings", fieldName))
			}
			result[strKey] = strItem
		}
		return result, nil
	default:
		return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a map of strings", fieldName))
	}
}
