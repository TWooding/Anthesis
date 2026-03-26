package config

import (
	"fmt"
	"strings"
)

// ParseOptionalStringField returns a trimmed string if the key exists.
// If the key exists and is not a string, it returns a type error.
func ParseOptionalStringField(moduleName string, configMap map[string]interface{}, key string) (string, error) {
	value, exists := configMap[key]
	if !exists || value == nil {
		return "", nil
	}

	s, ok := value.(string)
	if !ok {
		moduleName = strings.TrimSpace(moduleName)
		if moduleName == "" {
			moduleName = "module"
		}
		return "", fmt.Errorf("%s %s must be a string", moduleName, key)
	}

	return strings.TrimSpace(s), nil
}
