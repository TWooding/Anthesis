package executor

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
		// These tests currently fail with the original implementation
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
