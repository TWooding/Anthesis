package executor

import (
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// VariableSubstitutor handles variable substitution in configuration
type VariableSubstitutor struct {
	variables     map[string]any
	mutex         sync.RWMutex
	logger        logger.Logger
	snapshot      atomic.Value // map[string]any
	secretStrings atomic.Value // map[string]string — resolved secret value → name
	planMode      atomic.Bool  // true: {{ secrets.* }} resolves to placeholders
}

// NewVariableSubstitutor creates a new variable substitutor
func NewVariableSubstitutor(logger logger.Logger) *VariableSubstitutor {
	vs := &VariableSubstitutor{
		variables: make(map[string]any),
		logger:    logger,
	}
	vs.snapshot.Store(make(map[string]any))
	vs.secretStrings.Store(make(map[string]string))
	return vs
}

// RegisterVariable registers a variable for substitution
func (vs *VariableSubstitutor) RegisterVariable(name string, value any) {
	vs.RegisterVariables(map[string]any{name: value})
}

// RegisterVariables registers several variables with a single snapshot copy.
// Use it for per-host batches: one copy per call keeps N hosts at O(N), not O(N²).
func (vs *VariableSubstitutor) RegisterVariables(vars map[string]any) {
	if len(vars) == 0 {
		return
	}
	vs.mutex.Lock()
	maps.Copy(vs.variables, vars)

	// Copy-on-write snapshot to keep reads lock-free and deterministic.
	vs.snapshot.Store(maps.Clone(vs.variables))
	vs.mutex.Unlock()

	for name := range vars {
		vs.logger.Debug("Registered substitution variable", "name", name)
	}
}

// secretsNamespace is the reserved root for secret variables.
const secretsNamespace = "secrets"

// RegisterSecrets registers values under the reserved "secrets" namespace
// ({{ secrets.<name> }}) and records their resolved string forms so output
// sinks can mask them. Secrets must never be registered as plain variables.
// A playbook var literally named "secrets" collides with this namespace.
func (vs *VariableSubstitutor) RegisterSecrets(secrets map[string]any) {
	if len(secrets) == 0 {
		return
	}

	vs.mutex.Lock()
	existing, _ := vs.variables[secretsNamespace].(map[string]any)
	merged := make(map[string]any, len(existing)+len(secrets))
	maps.Copy(merged, existing)
	maps.Copy(merged, secrets)
	vs.variables[secretsNamespace] = merged
	vs.snapshot.Store(maps.Clone(vs.variables))

	prev, _ := vs.secretStrings.Load().(map[string]string)
	redactions := make(map[string]string, len(prev)+len(secrets))
	maps.Copy(redactions, prev)

	// Sort secret names so equal-value secrets map to a deterministic label.
	names := make([]string, 0, len(secrets))
	for name := range secrets {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		vs.collectSecretRedactions(redactions, name, secrets[name])
	}
	vs.secretStrings.Store(redactions)
	vs.mutex.Unlock()

	for _, name := range names {
		vs.logger.Debug("Registered secret", "name", name)
	}
}

// collectSecretRedactions recursively registers leaf secret values (including
// nested maps and slices) under their dotted path so `{{ secrets.a.b }}` is
// masked everywhere.
func (vs *VariableSubstitutor) collectSecretRedactions(redactions map[string]string, path string, value any) {
	if value == nil {
		return
	}
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			vs.collectSecretRedactions(redactions, path+"."+k, v[k])
		}
	case map[string]string:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			vs.collectSecretRedactions(redactions, path+"."+k, v[k])
		}
	case []any:
		for i, item := range v {
			vs.collectSecretRedactions(redactions, fmt.Sprintf("%s[%d]", path, i), item)
		}
	default:
		s := fmt.Sprintf("%v", v)
		// Never add empty or whitespace-only values to the redaction set:
		// replacing " " or "\n" would corrupt every log line.
		if strings.TrimSpace(s) == "" {
			return
		}
		if len(s) < 6 {
			vs.logger.Warn("Registered secret value is very short and may cause collateral substring redaction in logs", "name", path, "length", len(s))
		}
		redactions[s] = path
	}
}

// SetPlanMode toggles placeholder resolution for the secrets namespace.
// Plan output must be safe to share, so {{ secrets.x }} renders as
// <redacted:x> in plan mode while apply resolves real values.
func (vs *VariableSubstitutor) SetPlanMode(enabled bool) {
	vs.planMode.Store(enabled)
}

// RedactString masks every registered secret value as <redacted:name>.
// Every output sink (plan rendering, apply logs, registered-variable
// echoes) passes rendered text through this before writing it anywhere.
func (vs *VariableSubstitutor) RedactString(s string) string {
	redactions, _ := vs.secretStrings.Load().(map[string]string)
	if len(redactions) == 0 {
		return s
	}

	type pair struct{ value, name string }
	pairs := make([]pair, 0, len(redactions))
	for value, name := range redactions {
		pairs = append(pairs, pair{value, name})
	}
	// Longest first so overlapping values never leave partial fragments;
	// break equal-length ties lexical-first for deterministic output.
	sort.Slice(pairs, func(i, j int) bool {
		if len(pairs[i].value) != len(pairs[j].value) {
			return len(pairs[i].value) > len(pairs[j].value)
		}
		return pairs[i].value < pairs[j].value
	})
	for _, p := range pairs {
		if strings.Contains(s, p.value) {
			s = strings.ReplaceAll(s, p.value, "<redacted:"+p.name+">")
		}
	}
	return s
}

// RedactStrings masks every registered secret value in a slice of strings.
func (vs *VariableSubstitutor) RedactStrings(in []string) []string {
	if len(in) == 0 {
		return in
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = vs.RedactString(s)
	}
	return out
}

// GetVariable retrieves a registered variable
func (vs *VariableSubstitutor) GetVariable(name string) (any, bool) {
	variables := vs.getSnapshot()
	val, ok := variables[name]
	return val, ok
}

// Substitute substitutes variables in a configuration map
func (vs *VariableSubstitutor) Substitute(config map[string]any) (map[string]any, error) {
	return vs.substituteWithMaps(config, vs.getSnapshot(), nil, vs.planMode.Load())
}

// SubstituteWithScope substitutes variables using global variables merged with scope
func (vs *VariableSubstitutor) SubstituteWithScope(config map[string]any, scope map[string]any) (map[string]any, error) {
	return vs.substituteWithMaps(config, vs.getSnapshot(), scope, vs.planMode.Load())
}

// SubstituteWithScopeAndPlanMode substitutes variables using an explicit per-call
// planMode flag so concurrent Plan and Apply calls on a shared Executor never
// race on shared planMode state.
func (vs *VariableSubstitutor) SubstituteWithScopeAndPlanMode(config map[string]any, scope map[string]any, planMode bool) (map[string]any, error) {
	return vs.substituteWithMaps(config, vs.getSnapshot(), scope, planMode || vs.planMode.Load())
}

// SubstituteAny substitutes variables in an arbitrary value (string, map, or slice),
// preserving native types for standalone "{{ expr }}" expressions.
func (vs *VariableSubstitutor) SubstituteAny(value any, scope map[string]any, planMode bool) (any, error) {
	return vs.substituteValue(value, vs.getSnapshot(), scope, planMode || vs.planMode.Load())
}

// SubstituteText substitutes variables in a string and coerces the result to string.
func (vs *VariableSubstitutor) SubstituteText(s string, scope map[string]any, planMode bool) (string, error) {
	val, err := vs.substituteValue(s, vs.getSnapshot(), scope, planMode || vs.planMode.Load())
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%v", val), nil
}

func (vs *VariableSubstitutor) getSnapshot() map[string]any {
	v, _ := vs.snapshot.Load().(map[string]any)
	if v == nil {
		return map[string]any{}
	}
	return v
}
// substituteWithMaps substitutes variables using global variables and optional scoped overrides.
func (vs *VariableSubstitutor) substituteWithMaps(config map[string]any, globals map[string]any, scope map[string]any, planMode bool) (map[string]any, error) {
	result := make(map[string]any, len(config))
	for k, v := range config {
		substituted, err := vs.substituteValue(v, globals, scope, planMode)
		if err != nil {
			return nil, err
		}
		result[k] = substituted
	}
	return result, nil
}

// substituteValue substitutes variables in a value
func (vs *VariableSubstitutor) substituteValue(value any, globals map[string]any, scope map[string]any, planMode bool) (any, error) {
	switch v := value.(type) {
	case string:
		if exactExpr, ok := extractExactPlaceholder(v); ok {
			return vs.resolveVariableAny(exactExpr, globals, scope, planMode)
		}
		return vs.substituteString(v, globals, scope, planMode)
	case map[string]any:
		substituted, err := vs.substituteWithMaps(v, globals, scope, planMode)
		if err != nil {
			return nil, err
		}
		return substituted, nil
	case []any:
		substituted, err := vs.substituteSlice(v, globals, scope, planMode)
		if err != nil {
			return nil, err
		}
		return substituted, nil
	default:
		return v, nil
	}
}

// substituteSlice substitutes variables in a slice
func (vs *VariableSubstitutor) substituteSlice(slice []any, globals map[string]any, scope map[string]any, planMode bool) ([]any, error) {
	result := make([]any, len(slice))
	for i, v := range slice {
		substituted, err := vs.substituteValue(v, globals, scope, planMode)
		if err != nil {
			return nil, err
		}
		result[i] = substituted
	}
	return result, nil
}

// substituteString substitutes {{var.field}} patterns in a string.
func (vs *VariableSubstitutor) substituteString(s string, globals map[string]any, scope map[string]any, planMode bool) (string, error) {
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
		replacement, err := vs.resolveVariable(varRef, globals, scope, planMode)
		if err != nil {
			return "", err
		}

		b.WriteString(replacement)
		from = close + 2
	}

	return b.String(), nil
}

// extractExactPlaceholder returns (expr, true) when s is a standalone "{{ expr }}"
// with no surrounding text or additional "{{ ... }}" blocks.
func extractExactPlaceholder(s string) (string, bool) {
	if !strings.HasPrefix(s, "{{") || !strings.HasSuffix(s, "}}") {
		return "", false
	}
	inner := s[2 : len(s)-2]
	if strings.Contains(inner, "{{") || strings.Contains(inner, "}}") {
		return "", false
	}
	return strings.TrimSpace(inner), true
}

// ParseDefaultFilter splits "var.path | default('fallback')" into (varPath, fallback, hasDefault, err).
func ParseDefaultFilter(expr string) (string, any, bool, error) {
	idx := strings.Index(expr, "|")
	if idx == -1 {
		return strings.TrimSpace(expr), nil, false, nil
	}
	varPart := strings.TrimSpace(expr[:idx])
	filterPart := strings.TrimSpace(expr[idx+1:])
	if varPart == "" {
		return "", nil, false, diagnostic.VariableReferenceInvalidError(expr)
	}
	if !strings.HasPrefix(filterPart, "default(") || !strings.HasSuffix(filterPart, ")") {
		return "", nil, false, diagnostic.NewError(diagnostic.ErrCodeExecutionVariable, fmt.Sprintf("unsupported template filter in '{{ %s }}'", expr)).
			WithHelp("Only the '| default(...)' filter is supported (e.g. \"{{ state | default('present') }}\").")
	}
	argStr := strings.TrimSpace(filterPart[len("default(") : len(filterPart)-1])
	if len(argStr) >= 2 && ((argStr[0] == '\'' && argStr[len(argStr)-1] == '\'') || (argStr[0] == '"' && argStr[len(argStr)-1] == '"')) {
		return varPart, argStr[1 : len(argStr)-1], true, nil
	}
	switch argStr {
	case "true":
		return varPart, true, true, nil
	case "false":
		return varPart, false, true, nil
	case "null", "nil", "":
		return varPart, "", true, nil
	}
	// Check integer / float fallback
	if argStr != "" {
		var intVal int
		if _, err := fmt.Sscanf(argStr, "%d", &intVal); err == nil && fmt.Sprintf("%d", intVal) == argStr {
			return varPart, intVal, true, nil
		}
	}
	return varPart, argStr, true, nil
}

// resolveVariable resolves a variable reference to a string for interpolation inside larger strings.
func (vs *VariableSubstitutor) resolveVariable(varRef string, globals map[string]any, scope map[string]any, planMode bool) (string, error) {
	val, err := vs.resolveVariableAny(varRef, globals, scope, planMode)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%v", val), nil
}

// resolveVariableAny resolves a variable reference (optionally with `| default(...)`)
// and preserves its underlying Go type.
func (vs *VariableSubstitutor) resolveVariableAny(rawExpr string, globals map[string]any, scope map[string]any, planMode bool) (any, error) {
	varRef, defaultVal, hasDefault, err := ParseDefaultFilter(rawExpr)
	if err != nil {
		return nil, err
	}
	if varRef == "" {
		return nil, diagnostic.VariableReferenceInvalidError(rawExpr)
	}

	varName, path, hasField := strings.Cut(varRef, ".")
	if varName == "" {
		return nil, diagnostic.VariableReferenceInvalidError(varRef)
	}

	if varName == secretsNamespace {
		// A bare {{ secrets }} would dump every secret at once.
		if !hasField {
			return nil, diagnostic.VariableReferenceInvalidError(varRef)
		}
		val, lookupErr := vs.lookupNested(secretsNamespace, path, globals, scope)
		if lookupErr != nil {
			if hasDefault {
				return defaultVal, nil
			}
			return nil, lookupErr
		}
		// Reject resolving an entire nested map of secrets at once.
		if _, isMap := val.(map[string]any); isMap {
			return nil, diagnostic.VariableReferenceInvalidError(varRef)
		}
		if planMode {
			return "<redacted:" + path + ">", nil
		}
		return val, nil
	}

	if !hasField {
		val, exists := vs.lookupValue(varName, globals, scope)
		if !exists || val == nil {
			if hasDefault {
				return defaultVal, nil
			}
			return nil, diagnostic.VariableNotFoundError(varRef, "variable substitution")
		}
		if strVal, ok := val.(string); ok && strVal == "" && hasDefault {
			return defaultVal, nil
		}
		return val, nil
	}

	current, err := vs.lookupNested(varName, path, globals, scope)
	if err != nil {
		if hasDefault {
			if diag, diagOk := diagnostic.As(err); diagOk && diag.Code == diagnostic.ErrCodeVariableNotFound {
				return defaultVal, nil
			}
		}
		return nil, err
	}
	if current == nil && hasDefault {
		return defaultVal, nil
	}

	return current, nil
}

// lookupNested walks a dotted path from a root variable and returns the
// value it names.
func (vs *VariableSubstitutor) lookupNested(varName, path string, globals map[string]any, scope map[string]any) (any, error) {
	current, exists := vs.lookupValue(varName, globals, scope)
	if !exists {
		return nil, diagnostic.VariableNotFoundError(varName, "variable substitution")
	}

	walked := varName
	for _, field := range strings.Split(path, ".") {
		if field == "" {
			return nil, diagnostic.VariableReferenceInvalidError(varName + "." + path)
		}

		details, ok := current.(map[string]any)
		if !ok {
			return nil, diagnostic.VariableInvalidTypeError(walked, "map/object", fmt.Sprintf("%T", current), "variable substitution")
		}

		value, exists := details[field]
		if !exists {
			available := make([]string, 0, len(details))
			for k := range details {
				available = append(available, k)
			}
			sort.Strings(available)
			return nil, diagnostic.VariableFieldNotFoundError(walked, field, "variable substitution", available)
		}

		current = value
		walked += "." + field
	}

	return current, nil
}

func (vs *VariableSubstitutor) lookupValue(name string, globals map[string]any, scope map[string]any) (any, bool) {
	if scope != nil {
		if val, exists := scope[name]; exists {
			return val, true
		}
	}

	val, exists := globals[name]
	return val, exists
}
