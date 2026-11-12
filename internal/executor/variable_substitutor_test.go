package executor

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

func TestVariableSubstitutor_SubstituteWithScopeOverride(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterVariable("env", "prod")

	config := map[string]interface{}{
		"value": "{{ env }}",
	}

	result, err := vs.SubstituteWithScope(config, map[string]interface{}{"env": "dev"})
	require.NoError(t, err)
	assert.Equal(t, "dev", result["value"])
}

func TestVariableSubstitutor_RegisterVariablesBatch(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterVariable("a", 1)
	before := vs.getSnapshot()

	vs.RegisterVariables(map[string]any{"b": 2, "c": 3})

	result, err := vs.Substitute(map[string]any{"v": "{{ a }}{{ b }}{{ c }}"})
	require.NoError(t, err)
	assert.Equal(t, "123", result["v"])
	assert.Len(t, before, 1, "earlier snapshot must not be mutated")
}

func TestVariableSubstitutor_SubstituteNestedStructure(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterVariable("host", map[string]interface{}{"id": "web-01"})
	vs.RegisterVariable("port", 8080)

	config := map[string]interface{}{
		"name": "svc-{{ host.id }}",
		"nested": map[string]interface{}{
			"listen": "{{ port }}",
		},
		"list": []interface{}{"{{ host.id }}", "ok"},
	}

	result, err := vs.Substitute(config)
	require.NoError(t, err)

	assert.Equal(t, "svc-web-01", result["name"])
	nested, ok := result["nested"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "8080", nested["listen"])

	list, ok := result["list"].([]interface{})
	require.True(t, ok)
	assert.Equal(t, "web-01", list[0])
	assert.Equal(t, "ok", list[1])
}

func TestVariableSubstitutor_UnclosedPlaceholderIsLeftAsIs(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterVariable("env", "prod")

	config := map[string]interface{}{
		"value": "prefix {{ env",
	}

	result, err := vs.Substitute(config)
	require.NoError(t, err)
	assert.Equal(t, "prefix {{ env", result["value"])
}

func newNestedFactsSubstitutor() *VariableSubstitutor {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterVariable("facts", map[string]interface{}{
		"os":   "Linux",
		"tags": map[string]interface{}{"env": "prod", "role": "web"},
	})
	vs.RegisterVariable("result", map[string]interface{}{
		"details": map[string]interface{}{"inner": map[string]interface{}{"value": "deep"}},
	})
	return vs
}

func TestVariableSubstitutor_NestedReferences(t *testing.T) {
	tests := []struct {
		name string
		ref  string
		want string
	}{
		{"single field", "{{ facts.os }}", "Linux"},
		{"host tag", "{{ facts.tags.env }}", "prod"},
		{"inside a larger string", "school-project:{{ facts.tags.env }}-{{ facts.tags.role }}", "school-project:prod-web"},
		{"three levels deep", "{{ result.details.inner.value }}", "deep"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := newNestedFactsSubstitutor().Substitute(map[string]interface{}{"value": tt.ref})

			require.NoError(t, err)
			assert.Equal(t, tt.want, result["value"])
		})
	}
}

func TestVariableSubstitutor_NestedReferenceErrors(t *testing.T) {
	tests := []struct {
		name         string
		ref          string
		wantCode     string
		wantContains []string
	}{
		{
			name:         "missing key lists the available ones",
			ref:          "{{ facts.tags.team }}",
			wantCode:     diagnostic.ErrCodeVariableNotFound,
			wantContains: []string{"'team'", "'facts.tags'", "env, role"},
		},
		{
			name:         "missing intermediate key",
			ref:          "{{ facts.system.os }}",
			wantCode:     diagnostic.ErrCodeVariableNotFound,
			wantContains: []string{"'system'", "'facts'"},
		},
		{
			name:         "descending into a value that is not a map",
			ref:          "{{ facts.os.name }}",
			wantCode:     diagnostic.ErrCodeVariableInvalidType,
			wantContains: []string{"'facts.os'"},
		},
		{
			name:         "empty segment in the middle",
			ref:          "{{ facts..env }}",
			wantCode:     diagnostic.ErrCodeExecutionVariable,
			wantContains: []string{"facts..env"},
		},
		{
			name:         "trailing dot",
			ref:          "{{ facts.tags. }}",
			wantCode:     diagnostic.ErrCodeExecutionVariable,
			wantContains: []string{"facts.tags."},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newNestedFactsSubstitutor().Substitute(map[string]interface{}{"value": tt.ref})

			require.Error(t, err)
			var diag *diagnostic.Diagnostic
			require.True(t, errors.As(err, &diag), "expected diagnostic error, got %T (%v)", err, err)
			assert.Equal(t, tt.wantCode, diag.Code)
			text := diag.Message + "\n" + strings.Join(diag.Notes, "\n")
			for _, want := range tt.wantContains {
				assert.Contains(t, text, want)
			}
		})
	}
}
