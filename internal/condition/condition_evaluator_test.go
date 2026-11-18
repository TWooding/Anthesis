package condition

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

func TestConditionEvaluator_Evaluate(t *testing.T) {
	tests := []struct {
		name      string
		condition string
		variables map[string]interface{}
		want      bool
		wantErr   bool
	}{
		{
			name:      "Simple equality",
			condition: "facts.os == 'Linux'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"os": "Linux",
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:      "AND condition",
			condition: "facts.os == 'Linux' && facts.env == 'prod'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"os":  "Linux",
					"env": "prod",
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:      "and keyword condition",
			condition: "facts.os == 'Linux' and facts.env == 'prod'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"os":  "Linux",
					"env": "prod",
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:      "or keyword condition",
			condition: "facts.os == 'Linux' or facts.os == 'Windows'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"os": "Windows",
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:      "OR condition",
			condition: "facts.os == 'Linux' || facts.os == 'Windows'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"os": "Windows",
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:      "Deeply nested variable",
			condition: "facts.network.eth0.ip == '10.0.0.1'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"network": map[string]interface{}{
						"eth0": map[string]interface{}{
							"ip": "10.0.0.1",
						},
					},
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:      "Flexible spacing",
			condition: "facts.os=='Linux'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"os": "Linux",
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:      "Complex nested condition",
			condition: "(facts.os == 'Linux' && facts.env == 'prod') || facts.override == 'true'",
			variables: map[string]interface{}{
				"facts": map[string]interface{}{
					"os":       "Darwin",
					"override": "true",
				},
			},
			want:    true,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ce := NewConditionEvaluator(logger.New())
			for k, v := range tt.variables {
				ce.RegisterVariable(k, v)
			}

			got, err := ce.Evaluate(tt.condition)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestConditionEvaluator_EvaluateEdgeCases(t *testing.T) {
	tests := []struct {
		name      string
		condition string
		variables map[string]interface{}
		want      bool
		wantErr   bool
	}{
		{
			name:      "Empty condition is true",
			condition: "   ",
			variables: map[string]interface{}{},
			want:      true,
			wantErr:   false,
		},
		{
			name:      "Boolean literal true",
			condition: "true",
			variables: map[string]interface{}{},
			want:      true,
			wantErr:   false,
		},
		{
			name:      "Boolean literal false",
			condition: "false",
			variables: map[string]interface{}{},
			want:      false,
			wantErr:   false,
		},
		{
			name:      "Contains operator true",
			condition: "facts.hostname contains 'web'",
			variables: map[string]interface{}{"facts": map[string]interface{}{"hostname": "web-01"}},
			want:      true,
			wantErr:   false,
		},
		{
			name:      "Contains operator false",
			condition: "facts.hostname contains 'db'",
			variables: map[string]interface{}{"facts": map[string]interface{}{"hostname": "web-01"}},
			want:      false,
			wantErr:   false,
		},
		{
			name:      "Numeric greater-than",
			condition: "facts.cpu_count > 2",
			variables: map[string]interface{}{"facts": map[string]interface{}{"cpu_count": 4}},
			want:      true,
			wantErr:   false,
		},
		{
			name:      "Numeric less-than-or-equal",
			condition: "facts.cpu_count <= 8",
			variables: map[string]interface{}{"facts": map[string]interface{}{"cpu_count": 8}},
			want:      true,
			wantErr:   false,
		},
		{
			name:      "Numeric compare with string numeric",
			condition: "facts.load < 1",
			variables: map[string]interface{}{"facts": map[string]interface{}{"load": "0.75"}},
			want:      true,
			wantErr:   false,
		},
		{
			name:      "OR short-circuit avoids missing variable",
			condition: "gate || missing.value == 'x'",
			variables: map[string]interface{}{"gate": true},
			want:      true,
			wantErr:   false,
		},
		{
			name:      "AND short-circuit avoids missing variable",
			condition: "gate && missing.value == 'x'",
			variables: map[string]interface{}{"gate": false},
			want:      false,
			wantErr:   false,
		},
		{
			name:      "Nested parenthesis precedence",
			condition: "(facts.env == 'prod' && (facts.os == 'Linux' || facts.os == 'Darwin'))",
			variables: map[string]interface{}{"facts": map[string]interface{}{"env": "prod", "os": "Darwin"}},
			want:      true,
			wantErr:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ce := NewConditionEvaluator(logger.New())
			for k, v := range tt.variables {
				ce.RegisterVariable(k, v)
			}

			got, err := ce.Evaluate(tt.condition)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestConditionEvaluator_EvaluateErrors(t *testing.T) {
	tests := []struct {
		name      string
		condition string
		variables map[string]interface{}
		wantCode  string
	}{
		{
			name:      "Missing dotted variable",
			condition: "facts.missing == 'x'",
			variables: map[string]interface{}{"facts": map[string]interface{}{}},
			wantCode:  diagnostic.ErrCodeVariableNotFound,
		},
		{
			name:      "Non-boolean bare value",
			condition: "facts",
			variables: map[string]interface{}{"facts": map[string]interface{}{"os": "Linux"}},
			wantCode:  diagnostic.ErrCodeConditionEvaluation,
		},
		{
			name:      "Invalid numeric compare",
			condition: "facts.cpu_count > 'many'",
			variables: map[string]interface{}{"facts": map[string]interface{}{"cpu_count": 4}},
			wantCode:  diagnostic.ErrCodeConditionEvaluation,
		},
		{
			name:      "Unterminated string literal",
			condition: "facts.os == 'Linux",
			variables: map[string]interface{}{"facts": map[string]interface{}{"os": "Linux"}},
			wantCode:  diagnostic.ErrCodeConditionInvalid,
		},
		{
			name:      "Missing closing parenthesis",
			condition: "(facts.os == 'Linux'",
			variables: map[string]interface{}{"facts": map[string]interface{}{"os": "Linux"}},
			wantCode:  diagnostic.ErrCodeConditionInvalid,
		},
		{
			name:      "Unexpected character",
			condition: "facts.os == @",
			variables: map[string]interface{}{"facts": map[string]interface{}{"os": "Linux"}},
			wantCode:  diagnostic.ErrCodeConditionInvalid,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ce := NewConditionEvaluator(logger.New())
			for k, v := range tt.variables {
				ce.RegisterVariable(k, v)
			}

			_, err := ce.Evaluate(tt.condition)
			assert.Error(t, err)

			var diag *diagnostic.Diagnostic
			if assert.True(t, errors.As(err, &diag), "expected diagnostic error, got %T (%v)", err, err) {
				assert.Equal(t, tt.wantCode, diag.Code)
			}
		})
	}
}

func TestConditionValidate(t *testing.T) {
	tests := []struct {
		name      string
		condition string
		wantErr   bool
	}{
		{
			name:      "Valid complex expression",
			condition: "(facts.os == 'Linux' && facts.cpu_count >= 4) || facts.hostname contains 'edge'",
			wantErr:   false,
		},
		{
			name:      "Unknown variable should still validate",
			condition: "unknown.deep.value == 'x'",
			wantErr:   false,
		},
		{
			name:      "Empty expression",
			condition: "",
			wantErr:   false,
		},
		{
			name:      "Invalid token",
			condition: "facts.os == @",
			wantErr:   true,
		},
		{
			name:      "Unbalanced parenthesis",
			condition: "(facts.os == 'Linux'",
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.condition)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestEvaluateWithVariables(t *testing.T) {
	got, err := EvaluateWithVariables("result.exit_code == 0", map[string]interface{}{
		"result": map[string]interface{}{
			"exit_code": 0,
		},
	})
	assert.NoError(t, err)
	assert.True(t, got)

	got, err = EvaluateWithVariables("true", nil)
	assert.NoError(t, err)
	assert.True(t, got)
}

func TestConditionEvaluator_FloatsNegativesNotAndUndefinedBareIdent(t *testing.T) {
	vars := map[string]any{
		"facts": map[string]any{
			"os":   "Linux",
			"load": 1.75,
			"code": -2,
		},
	}

	ok, err := EvaluateWithVariables("facts.load > 1.5 && facts.code < -1 && !(facts.os == 'Windows') && not false", vars)
	assert.NoError(t, err)
	assert.True(t, ok)

	ok, err = EvaluateWithVariables("((facts.os == 'Linux')) == true", vars)
	assert.NoError(t, err)
	assert.True(t, ok)

	// Bare undefined identifier must fail rather than silently equal its own name string.
	_, err = EvaluateWithVariables("typo_var == 'typo_var'", vars)
	assert.Error(t, err)

	// Trailing garbage tokens must fail at runtime too.
	_, err = EvaluateWithVariables("facts.os === 'Linux'", vars)
	assert.Error(t, err)
}
