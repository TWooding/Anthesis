package playbook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadFromBytes(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid playbook",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
steps:
  - module: test-module
    target: localhost
    config:
      message: "test"
`,
			wantErr: false,
		},
		{
			name: "missing apiVersion",
			yaml: `
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
steps:
  - module: test-module
    target: localhost
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "apiVersion is required",
		},
		{
			name: "invalid kind",
			yaml: `
apiVersion: anthesis/v1
kind: InvalidKind
metadata:
  name: test-playbook
  version: "1.0.0"
steps:
  - module: test-module
    target: localhost
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "kind must be 'Playbook'",
		},
		{
			name: "missing steps",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
steps: []
`,
			wantErr: true,
			errMsg:  "at least one step is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pb, err := LoadFromBytes([]byte(tt.yaml))

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
				assert.Nil(t, pb)
			} else {
				require.NoError(t, err)
				assert.NotNil(t, pb)
				assert.Equal(t, "anthesis/v1", pb.APIVersion)
				assert.Equal(t, "Playbook", pb.Kind)
			}
		})
	}
}

func TestStepValidation(t *testing.T) {
	tests := []struct {
		name    string
		step    Step
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid step",
			step: Step{
				Module: "test-module",
				Target: "localhost",
				Config: map[string]interface{}{"message": "test"},
			},
			wantErr: false,
		},
		{
			name: "missing module",
			step: Step{
				Target: "localhost",
				Config: map[string]interface{}{"message": "test"},
			},
			wantErr: true,
			errMsg:  "step module is required",
		},
		{
			name: "missing target",
			step: Step{
				Module: "test-module",
				Config: map[string]interface{}{"message": "test"},
			},
			wantErr: true,
			errMsg:  "step target is required",
		},
		{
			name: "missing config",
			step: Step{
				Module: "test-module",
				Target: "localhost",
			},
			wantErr: true,
			errMsg:  "step config is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.step.Validate()

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
