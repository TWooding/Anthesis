package executor

import (
	"errors"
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

func TestVariableSubstitutor_InvalidReferenceFormat(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterVariable("facts", map[string]interface{}{"os": "Linux"})

	config := map[string]interface{}{
		"value": "{{ facts.system.os }}",
	}

	_, err := vs.Substitute(config)
	require.Error(t, err)
	var diag *diagnostic.Diagnostic
	if assert.True(t, errors.As(err, &diag), "expected diagnostic error, got %T (%v)", err, err) {
		assert.Equal(t, diagnostic.ErrCodeExecutionVariable, diag.Code)
	}
}
