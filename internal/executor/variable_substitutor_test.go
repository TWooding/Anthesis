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
	assert.Equal(t, 8080, nested["listen"])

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

func TestVariableSubstitutor_RegisterSecretsResolvesAndRedacts(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"ghcr_pat": "SUPERSECRET123"})

	res, err := vs.Substitute(map[string]any{"cmd": "echo '{{ secrets.ghcr_pat }}'"})
	require.NoError(t, err)
	assert.Equal(t, "echo 'SUPERSECRET123'", res["cmd"])

	assert.Equal(t, "echo '<redacted:ghcr_pat>'", vs.RedactString("echo 'SUPERSECRET123'"))
	assert.Equal(t, "untouched", vs.RedactString("untouched"), "non-secret text must pass through")
}

func TestVariableSubstitutor_SecretsPlanModePlaceholder(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"ghcr_pat": "SUPERSECRET123"})
	vs.SetPlanMode(true)

	res, err := vs.Substitute(map[string]any{"cmd": "login {{ secrets.ghcr_pat }}"})
	require.NoError(t, err)
	assert.Equal(t, "login <redacted:ghcr_pat>", res["cmd"])
}

func TestVariableSubstitutor_SecretsPlanModeStillValidatesPath(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"ghcr_pat": "x"})
	vs.SetPlanMode(true)

	_, err := vs.Substitute(map[string]any{"cmd": "{{ secrets.ghcr_typo }}"})
	require.Error(t, err, "plan mode must still fail on a missing secret so typos surface early")
	assert.Contains(t, err.Error(), "ghcr_typo")
}

func TestVariableSubstitutor_SecretsWholeNamespaceRejected(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"ghcr_pat": "x"})

	_, err := vs.Substitute(map[string]any{"cmd": "{{ secrets }}"})
	require.Error(t, err, "a bare {{ secrets }} would dump every secret at once")
}

func TestVariableSubstitutor_RedactStringLongestValueFirst(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"short": "secret", "long": "supersecret"})

	out := vs.RedactString("prefix supersecret suffix")
	assert.Equal(t, "prefix <redacted:long> suffix", out)
}

func TestVariableSubstitutor_RegisterSecretsMerges(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"a": "1"})
	vs.RegisterSecrets(map[string]any{"b": "2"})

	res, err := vs.Substitute(map[string]any{"v": "{{ secrets.a }}{{ secrets.b }}"})
	require.NoError(t, err)
	assert.Equal(t, "12", res["v"])
}

func TestVariableSubstitutor_NestedSecretsRedactedAndTypedValuesPreserved(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{
		"nested": map[string]any{
			"token": "TOP_SECRET_NESTED_999",
		},
	})
	vs.RegisterVariable("flag", true)
	vs.RegisterVariable("items", []any{"a", "b"})

	res, err := vs.Substitute(map[string]any{
		"sec":      "Bearer {{ secrets.nested.token }}",
		"bool_val": "{{ flag }}",
		"list_val": "{{ items }}",
		"def_val":  "{{ missing_opt | default('fallback') }}",
	})
	require.NoError(t, err)
	assert.Equal(t, "Bearer TOP_SECRET_NESTED_999", res["sec"])
	assert.Equal(t, true, res["bool_val"])
	assert.Equal(t, []any{"a", "b"}, res["list_val"])
	assert.Equal(t, "fallback", res["def_val"])

	assert.Equal(t, "Bearer <redacted:nested.token>", vs.RedactString("Bearer TOP_SECRET_NESTED_999"))
}
