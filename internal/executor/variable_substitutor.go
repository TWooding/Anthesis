package executor

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// VariableSubstitutor handles variable substitution in configuration
type VariableSubstitutor struct {
	variables map[string]interface{}
	mutex     sync.RWMutex
	logger    logger.Logger
	snapshot  atomic.Value // map[string]interface{}
}

// NewVariableSubstitutor creates a new variable substitutor
func NewVariableSubstitutor(logger logger.Logger) *VariableSubstitutor {
	vs := &VariableSubstitutor{
		variables: make(map[string]interface{}),
		logger:    logger,
	}
	vs.snapshot.Store(make(map[string]interface{}))
	return vs
}

// RegisterVariable registers a variable for substitution
func (vs *VariableSubstitutor) RegisterVariable(name string, value interface{}) {
	vs.mutex.Lock()
	vs.variables[name] = value

	// Copy-on-write snapshot to keep reads lock-free and deterministic.
	next := make(map[string]interface{}, len(vs.variables))
	for k, v := range vs.variables {
		next[k] = v
	}
	vs.snapshot.Store(next)
	vs.mutex.Unlock()

	vs.logger.Debug("Registered substitution variable", "name", name)
}

// GetVariable retrieves a registered variable
func (vs *VariableSubstitutor) GetVariable(name string) (interface{}, bool) {
	variables := vs.getSnapshot()
	val, ok := variables[name]
	return val, ok
}

// Substitute substitutes variables in a configuration map
func (vs *VariableSubstitutor) Substitute(config map[string]interface{}) (map[string]interface{}, error) {
	return vs.substituteWithMaps(config, vs.getSnapshot(), nil)
}

// SubstituteWithScope substitutes variables using global variables merged with scope
func (vs *VariableSubstitutor) SubstituteWithScope(config map[string]interface{}, scope map[string]interface{}) (map[string]interface{}, error) {
	return vs.substituteWithMaps(config, vs.getSnapshot(), scope)
}

func (vs *VariableSubstitutor) getSnapshot() map[string]interface{} {
	v, _ := vs.snapshot.Load().(map[string]interface{})
	if v == nil {
		return map[string]interface{}{}
	}
	return v
}

// substituteWithMaps substitutes variables using global variables and optional scoped overrides.
func (vs *VariableSubstitutor) substituteWithMaps(config map[string]interface{}, globals map[string]interface{}, scope map[string]interface{}) (map[string]interface{}, error) {
	result := make(map[string]interface{}, len(config))
	for k, v := range config {
		substituted, err := vs.substituteValue(v, globals, scope)
		if err != nil {
			return nil, err
		}
		result[k] = substituted
	}
	return result, nil
}

// substituteValue substitutes variables in a value
func (vs *VariableSubstitutor) substituteValue(value interface{}, globals map[string]interface{}, scope map[string]interface{}) (interface{}, error) {
	switch v := value.(type) {
	case string:
		return vs.substituteString(v, globals, scope)
	case map[string]interface{}:
		substituted, err := vs.substituteWithMaps(v, globals, scope)
		if err != nil {
			return nil, err
		}
		return substituted, nil
	case []interface{}:
		substituted, err := vs.substituteSlice(v, globals, scope)
		if err != nil {
			return nil, err
		}
		return substituted, nil
	default:
		return v, nil
	}
}

// substituteSlice substitutes variables in a slice
func (vs *VariableSubstitutor) substituteSlice(slice []interface{}, globals map[string]interface{}, scope map[string]interface{}) ([]interface{}, error) {
	result := make([]interface{}, len(slice))
	for i, v := range slice {
		substituted, err := vs.substituteValue(v, globals, scope)
		if err != nil {
			return nil, err
		}
		result[i] = substituted
	}
	return result, nil
}

// substituteString substitutes {{var.field}} patterns in a string.
func (vs *VariableSubstitutor) substituteString(s string, globals map[string]interface{}, scope map[string]interface{}) (string, error) {
	if !strings.Contains(s, "{{") {
		// Warn if the string contains shell-style ${var} syntax, which is
		// likely a mistake — Anthesis uses {{ var }} for variable substitution.
		// Shell variables are passed through literally and may silently expand
		// to empty on the remote host, causing hard-to-debug failures.
		if strings.Contains(s, "${") {
			vs.logger.Warn("String contains shell-style '${var}' syntax which is not an Anthesis variable reference — did you mean '{{ var }}'?", "string", s)
		}
		return s, nil
	}

	var b strings.Builder
	b.Grow(len(s))

	from := 0
	for {
		openRel := strings.Index(s[from:], "{{")
		if openRel == -1 {
			b.WriteString(s[from:])
			break
		}
		open := from + openRel

		b.WriteString(s[from:open])

		closeRel := strings.Index(s[open+2:], "}}")
		if closeRel == -1 {
			// Keep behavior: if expression is not closed, leave remainder unchanged.
			b.WriteString(s[open:])
			break
		}
		close := open + 2 + closeRel

		varRef := strings.TrimSpace(s[open+2 : close])
		replacement, err := vs.resolveVariable(varRef, globals, scope)
		if err != nil {
			return "", err
		}

		b.WriteString(replacement)
		from = close + 2
	}

	return b.String(), nil
}

// resolveVariable resolves a variable reference such as "var", "var.field" or a
// nested path like "facts.tags.env".
func (vs *VariableSubstitutor) resolveVariable(varRef string, globals map[string]interface{}, scope map[string]interface{}) (string, error) {
	varName, path, hasField := strings.Cut(varRef, ".")

	if !hasField {
		val, exists := vs.lookupValue(varRef, globals, scope)
		if !exists {
			return "", diagnostic.VariableNotFoundError(varRef, "variable substitution")
		}
		return fmt.Sprintf("%v", val), nil
	}

	current, exists := vs.lookupValue(varName, globals, scope)
	if !exists {
		return "", diagnostic.VariableNotFoundError(varName, "variable substitution")
	}

	walked := varName
	for _, field := range strings.Split(path, ".") {
		if field == "" {
			return "", diagnostic.VariableReferenceInvalidError(varRef)
		}

		details, ok := current.(map[string]interface{})
		if !ok {
			return "", diagnostic.VariableInvalidTypeError(walked, "map/object", fmt.Sprintf("%T", current), "variable substitution")
		}

		value, exists := details[field]
		if !exists {
			available := make([]string, 0, len(details))
			for k := range details {
				available = append(available, k)
			}
			sort.Strings(available)
			return "", diagnostic.VariableFieldNotFoundError(walked, field, "variable substitution", available)
		}

		current = value
		walked += "." + field
	}

	return fmt.Sprintf("%v", current), nil
}

func (vs *VariableSubstitutor) lookupValue(name string, globals map[string]interface{}, scope map[string]interface{}) (interface{}, bool) {
	if scope != nil {
		if val, exists := scope[name]; exists {
			return val, true
		}
	}

	val, exists := globals[name]
	return val, exists
}
