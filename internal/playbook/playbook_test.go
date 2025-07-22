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
apiVersion: anthesis.io/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
modules:
  - name: test-module
    type: anthesis.io/debug
    targets: localhost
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
modules:
  - name: test-module
    type: anthesis.io/debug
    targets: localhost
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "apiVersion is required",
		},
		{
			name: "invalid kind",
			yaml: `
apiVersion: anthesis.io/v1
kind: InvalidKind
metadata:
  name: test-playbook
  version: "1.0.0"
modules:
  - name: test-module
    type: anthesis.io/debug
    targets: localhost
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "kind must be 'Playbook'",
		},
		{
			name: "missing modules",
			yaml: `
apiVersion: anthesis.io/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
modules: []
`,
			wantErr: true,
			errMsg:  "at least one module is required",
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
				assert.Equal(t, "anthesis.io/v1", pb.APIVersion)
				assert.Equal(t, "Playbook", pb.Kind)
			}
		})
	}
}

func TestModuleValidation(t *testing.T) {
	tests := []struct {
		name    string
		module  Module
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid module",
			module: Module{
				Name:    "test-module",
				Type:    "anthesis.io/debug",
				Targets: "localhost",
				Config:  map[string]interface{}{"message": "test"},
			},
			wantErr: false,
		},
		{
			name: "missing name",
			module: Module{
				Type:    "anthesis.io/debug",
				Targets: "localhost",
				Config:  map[string]interface{}{"message": "test"},
			},
			wantErr: true,
			errMsg:  "module name is required",
		},
		{
			name: "missing type",
			module: Module{
				Name:    "test-module",
				Targets: "localhost",
				Config:  map[string]interface{}{"message": "test"},
			},
			wantErr: true,
			errMsg:  "module type is required",
		},
		{
			name: "missing targets",
			module: Module{
				Name:   "test-module",
				Type:   "anthesis.io/debug",
				Config: map[string]interface{}{"message": "test"},
			},
			wantErr: true,
			errMsg:  "module targets is required",
		},
		{
			name: "missing config",
			module: Module{
				Name:    "test-module",
				Type:    "anthesis.io/debug",
				Targets: "localhost",
			},
			wantErr: true,
			errMsg:  "module config is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.module.Validate()

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
