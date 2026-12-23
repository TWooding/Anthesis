package module

import (
	"fmt"
	"slices"
	"strings"

	"github.com/twooding/anthesis/internal/diagnostic"
)

// ValidateConfigMap checks if the provided configuration is a map[string]any.
// It returns the map if valid, or a diagnostic error if invalid.
func ValidateConfigMap(moduleName string, config any) (map[string]any, error) {
	cfgMap, ok := config.(map[string]any)
	if !ok {
		return nil, diagnostic.ModuleValidationError(moduleName, "configuration must be a map")
	}
	return cfgMap, nil
}

// UnknownFieldFinding describes an unsupported key discovered in a module's
// configuration map (either at the top level or inside a list item).
type UnknownFieldFinding struct {
	// Key is the raw unknown key name in its containing map.
	Key string
	// Path is either Key (for top-level fields) or "<listField>[<index>].<key>"
	// for nested list-item fields.
	Path string
	// ListField is non-empty when the finding came from a list item.
	ListField string
	// ListIndex is the 0-based index within ListField when ListField != "".
	ListIndex int
	// Supported lists the valid keys for the scope where Key appeared.
	Supported []string
}

// FindUnknownFields inspects cfgMap against schema and returns every
// unrecognized key (ignoring executor-injected keys starting with "_").
// Results are sorted deterministically by scope and key name.
func FindUnknownFields(cfgMap map[string]any, schema ConfigSchema) []UnknownFieldFinding {
	if len(cfgMap) == 0 {
		return nil
	}

	var findings []UnknownFieldFinding

	if len(schema.Fields) > 0 {
		var topUnknown []string
		for k := range cfgMap {
			if strings.HasPrefix(k, "_") {
				continue
			}
			if !slices.Contains(schema.Fields, k) {
				topUnknown = append(topUnknown, k)
			}
		}
		slices.Sort(topUnknown)
		for _, k := range topUnknown {
			findings = append(findings, UnknownFieldFinding{
				Key:       k,
				Path:      k,
				Supported: schema.Fields,
			})
		}
	}

	// Collect list field names in deterministic order.
	listFields := make([]string, 0, len(schema.ListItemFields)+len(schema.ListItemFieldsFunc))
	for name := range schema.ListItemFields {
		listFields = append(listFields, name)
	}
	for name := range schema.ListItemFieldsFunc {
		if !slices.Contains(listFields, name) {
			listFields = append(listFields, name)
		}
	}
	slices.Sort(listFields)

	for _, listField := range listFields {
		rawList, exists := cfgMap[listField]
		if !exists || rawList == nil {
			continue
		}
		items, ok := rawList.([]any)
		if !ok {
			continue
		}
		staticAllowed := schema.ListItemFields[listField]
		dynamicAllowed := schema.ListItemFieldsFunc[listField]

		for idx, rawItem := range items {
			itemMap, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			allowed := staticAllowed
			if dynamicAllowed != nil {
				dyn, ok := dynamicAllowed(itemMap)
				if !ok {
					continue
				}
				allowed = dyn
			}
			if len(allowed) == 0 {
				continue
			}

			var itemUnknown []string
			for k := range itemMap {
				if strings.HasPrefix(k, "_") {
					continue
				}
				if !slices.Contains(allowed, k) {
					itemUnknown = append(itemUnknown, k)
				}
			}
			slices.Sort(itemUnknown)
			for _, k := range itemUnknown {
				findings = append(findings, UnknownFieldFinding{
					Key:       k,
					Path:      fmt.Sprintf("%s[%d].%s", listField, idx, k),
					ListField: listField,
					ListIndex: idx,
					Supported: allowed,
				})
			}
		}
	}

	return findings
}

// ValidateConfigSchema checks that cfgMap contains only keys allowed by schema
// (ignoring executor-injected keys starting with "_"). On mismatch it returns a
// diagnostic.ModuleUnsupportedFieldsError pointing to the offending keys and
// suggesting the closest valid field names.
func ValidateConfigSchema(moduleName string, cfgMap map[string]any, schema ConfigSchema) error {
	findings := FindUnknownFields(cfgMap, schema)
	if len(findings) == 0 {
		return nil
	}

	// Group by first failing scope so the reported "supported fields" list
	// always matches the exact scope of the offending keys.
	first := findings[0]
	var unsupported []string
	for _, f := range findings {
		if f.ListField == first.ListField && f.ListIndex == first.ListIndex {
			unsupported = append(unsupported, f.Path)
		}
	}
	return diagnostic.ModuleUnsupportedFieldsError(moduleName, unsupported, first.Supported)
}

// ValidateModuleConfigFields validates config against a module's declared
// ConfigSchema if the module implements ConfigSchemaProvider. Modules without
// a ConfigSchemaProvider are skipped (returns nil).
func ValidateModuleConfigFields(mod Module, config any) error {
	provider, ok := mod.(ConfigSchemaProvider)
	if !ok {
		return nil
	}
	cfgMap, err := ValidateConfigMap(mod.Name(), config)
	if err != nil {
		return err
	}
	return ValidateConfigSchema(mod.Name(), cfgMap, provider.ConfigSchema())
}

// ParseRequiredStringField parses a required string field from the config map.
func ParseRequiredStringField(moduleName string, config map[string]any, fieldName string) (string, error) {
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
func ParseOptionalStringField(moduleName string, config map[string]any, fieldName string) (string, error) {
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
func ParseOptionalBoolField(moduleName string, config map[string]any, fieldName string) (bool, error) {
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
func ParseOptionalBoolPtrField(moduleName string, config map[string]any, fieldName string) (*bool, error) {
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
func ParseOptionalIntField(moduleName string, config map[string]any, fieldName string) (*int, error) {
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
	case uint64:
		intValue = int(v)
	case float64:
		intValue = int(v)
	default:
		return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be an integer", fieldName))
	}
	return &intValue, nil
}

// ParseOptionalInt64Field parses an optional integer field as int64.
func ParseOptionalInt64Field(moduleName string, config map[string]any, fieldName string) (*int64, error) {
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
	case uint64:
		intValue = int64(v)
	case float64:
		intValue = int64(v)
	default:
		return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be an integer", fieldName))
	}
	return &intValue, nil
}

// ParseOptionalStringSliceField parses an optional string slice field from the config map.
func ParseOptionalStringSliceField(moduleName string, config map[string]any, fieldName string) ([]string, error) {
	value, exists := config[fieldName]
	if !exists || value == nil {
		return nil, nil
	}
	switch v := value.(type) {
	case []string:
		return v, nil
	case []any:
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
func ParseOptionalStringMapField(moduleName string, config map[string]any, fieldName string) (map[string]string, error) {
	value, exists := config[fieldName]
	if !exists || value == nil {
		return nil, nil
	}
	result := make(map[string]string)
	switch v := value.(type) {
	case map[string]string:
		return v, nil
	case map[string]any:
		for key, item := range v {
			strItem, ok := item.(string)
			if !ok {
				return nil, diagnostic.ModuleValidationError(moduleName, fmt.Sprintf("%s must be a map of strings", fieldName))
			}
			result[key] = strItem
		}
		return result, nil
	case map[any]any:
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
