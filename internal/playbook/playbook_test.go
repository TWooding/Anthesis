package playbook

import (
	"fmt"
	"os"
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
			name: "valid minimal playbook",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: false,
		},
		{
			name: "valid minimal playbook without apiVersion and kind",
			yaml: `
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: false,
		},
		{
			name: "valid full playbook",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
  description: "A test playbook"
  labels:
    environment: test
targets:
  - localhost
  - production
steps:
  - module: debug
    targets: 
      - localhost
    depends_on: []
    when: "true"
    config:
      message: "test"
  - module: file
    config:
      path: "/tmp/test"
      state: file
      content: "test content"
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
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: false,
		},
		{
			name: "missing kind",
			yaml: `
apiVersion: anthesis/v1
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: false,
		},
		{
			name: "invalid kind",
			yaml: `
apiVersion: anthesis/v1
kind: InvalidKind
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "invalid kind: InvalidKind",
		},
		{
			name: "missing metadata name",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "required field 'metadata.name' is missing",
		},
		{
			name: "missing metadata version",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "required field 'metadata.version' is missing",
		},
		{
			name: "missing targets",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "playbook has no targets defined",
		},
		{
			name: "empty targets",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
targets: []
steps:
  - module: debug
    config:
      message: "test"
`,
			wantErr: true,
			errMsg:  "playbook has no targets defined",
		},
		{
			name: "missing steps",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
`,
			wantErr: true,
			errMsg:  "playbook has no steps defined",
		},
		{
			name: "empty steps",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps: []
`,
			wantErr: true,
			errMsg:  "playbook has no steps defined",
		},
		{
			name: "invalid YAML",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
      invalid_yaml: [unclosed bracket
`,
			wantErr: true,
			errMsg:  "failed to parse playbook YAML",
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
				if pb.APIVersion != "" {
					assert.Equal(t, "anthesis/v1", pb.APIVersion)
				}
				if pb.Kind != "" {
					assert.Equal(t, "Playbook", pb.Kind)
				}
				assert.NotEmpty(t, pb.Metadata.Name)
				assert.NotEmpty(t, pb.Metadata.Version)
				assert.NotEmpty(t, pb.Targets)
				assert.NotEmpty(t, pb.Steps)
			}
		})
	}
}

func TestLoadFromFileAllowMissingTargets(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "playbook_test_allow_targets_*.yaml")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	yaml := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
steps:
  - module: debug
    config:
      message: "test"
`

	_, err = tmpFile.WriteString(yaml)
	require.NoError(t, err)
	require.NoError(t, tmpFile.Close())

	pb, err := LoadFromFileAllowMissingTargets(tmpFile.Name())
	require.NoError(t, err)
	require.NotNil(t, pb)
	assert.Nil(t, pb.Targets)

	// explicit empty targets must still be invalid
	tmpFile2, err := os.CreateTemp("", "playbook_test_empty_targets_*.yaml")
	require.NoError(t, err)
	defer os.Remove(tmpFile2.Name())

	yamlEmptyTargets := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
targets: []
steps:
  - module: debug
    config:
      message: "test"
`

	_, err = tmpFile2.WriteString(yamlEmptyTargets)
	require.NoError(t, err)
	require.NoError(t, tmpFile2.Close())

	pb2, err := LoadFromFileAllowMissingTargets(tmpFile2.Name())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "playbook has no targets defined")
	assert.Nil(t, pb2)
}

func TestStepValidation(t *testing.T) {
	tests := []struct {
		name    string
		step    Step
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid minimal step",
			step: Step{
				Module: "debug",
			},
			wantErr: false,
		},
		{
			name: "valid full step",
			step: Step{
				Module:    "debug",
				DependsOn: []string{"other-step"},
				When:      "condition == true",
				Config:    map[string]interface{}{"message": "test"},
			},
			wantErr: false,
		},
		{
			name: "missing module",
			step: Step{
				Config: map[string]interface{}{"message": "test"},
			},
			wantErr: true,
			errMsg:  "step must specify either 'module' or 'playbook'",
		},
		{
			name: "empty module",
			step: Step{
				Module: "",
				Config: map[string]interface{}{"message": "test"},
			},
			wantErr: true,
			errMsg:  "step must specify either 'module' or 'playbook'",
		},
		{
			name: "step with all optional fields",
			step: Step{
				Module:    "file",
				DependsOn: []string{"setup"},
				When:      "ansible_os_family == 'Debian'",
				Config: map[string]interface{}{
					"path":    "/etc/config",
					"state":   "file",
					"content": "config data",
				},
			},
			wantErr: false,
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

func TestLoadFromFile(t *testing.T) {
	// Create a temporary file
	validYAML := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
  description: "Test playbook from file"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "Hello from file"
  - module: file
    config:
      path: "/tmp/test.txt"
      state: file
      content: "test content"
`

	invalidYAML := `
invalid: yaml: content:
  - missing required fields
`

	tests := []struct {
		name    string
		content string
		wantErr bool
		errMsg  string
	}{
		{
			name:    "valid file",
			content: validYAML,
			wantErr: false,
		},
		{
			name:    "invalid YAML",
			content: invalidYAML,
			wantErr: true,
			errMsg:  "failed to parse playbook YAML",
		},
		{
			name:    "nonexistent file",
			content: "",
			wantErr: true,
			errMsg:  "failed to read file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var filename string
			if tt.name != "nonexistent file" {
				// Create temp file
				tmpFile, err := os.CreateTemp("", "playbook_test_*.yaml")
				require.NoError(t, err)
				defer os.Remove(tmpFile.Name())

				_, err = tmpFile.WriteString(tt.content)
				require.NoError(t, err)
				tmpFile.Close()

				filename = tmpFile.Name()
			} else {
				filename = "/nonexistent/file.yaml"
			}

			pb, err := LoadFromFile(filename)

			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
				assert.Nil(t, pb)
			} else {
				require.NoError(t, err)
				assert.NotNil(t, pb)
				assert.Equal(t, "test-playbook", pb.Metadata.Name)
				assert.Equal(t, "1.0.0", pb.Metadata.Version)
				assert.Equal(t, "Test playbook from file", pb.Metadata.Description)
				assert.Len(t, pb.Steps, 2)
			}
		})
	}
}

func TestPlaybookWithRealModules(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{
			name: "debug module",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: debug-test
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "Debug test message"
`,
		},
		{
			name: "file module create directory",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: file-dir-test
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: file
    config:
      path: "/tmp/anthesis-test"
      state: directory
      mode: "755"
`,
		},
		{
			name: "file module create file",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: file-create-test
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: file
    config:
      path: "/tmp/test.txt"
      state: file
      mode: "644"
      content: "Hello, Anthesis!"
`,
		},
		{
			name: "package module",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: package-test
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: package
    config:
      packages:
        - name: curl
          state: present
        - name: wget
          state: absent
`,
		},
		{
			name: "service module",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: service-test
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: service
    config:
      name: nginx
      state: started
      enabled: true
`,
		},
		{
			name: "complex playbook",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: complex-test
  version: "1.0.0"
  description: "Complex playbook with multiple modules"
  labels:
    environment: test
    type: integration
targets:
  - localhost
  - remote-host
steps:
  - module: debug
    config:
      message: "Starting complex playbook"
  - module: package
    config:
      packages:
        - name: nginx
          state: present
      update_cache: true
  - module: file
    config:
      path: "/etc/nginx/sites-available/default"
      state: file
      content: |
        server {
            listen 80;
            server_name localhost;
            root /var/www/html;
        }
  - module: service
    config:
      name: nginx
      state: restarted
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pb, err := LoadFromBytes([]byte(tt.yaml))
			require.NoError(t, err)
			assert.NotNil(t, pb)

			// Validate basic structure
			assert.Equal(t, "anthesis/v1", pb.APIVersion)
			assert.Equal(t, "Playbook", pb.Kind)
			assert.NotEmpty(t, pb.Metadata.Name)
			assert.NotEmpty(t, pb.Metadata.Version)
			assert.NotEmpty(t, pb.Targets)
			assert.NotEmpty(t, pb.Steps)

			// Validate each step
			for i, step := range pb.Steps {
				assert.NotEmpty(t, step.Module, "Step %d missing module", i)
				// Config can be nil for some modules
			}
		})
	}
}

func TestPlaybookMetadata(t *testing.T) {
	yaml := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: metadata-test
  version: "2.1.0"
  description: "Test metadata fields"
  labels:
    env: test
    team: devops
    project: anthesis
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"
`

	pb, err := LoadFromBytes([]byte(yaml))
	require.NoError(t, err)
	assert.NotNil(t, pb)

	assert.Equal(t, "metadata-test", pb.Metadata.Name)
	assert.Equal(t, "2.1.0", pb.Metadata.Version)
	assert.Equal(t, "Test metadata fields", pb.Metadata.Description)
	assert.Equal(t, map[string]string{
		"env":     "test",
		"team":    "devops",
		"project": "anthesis",
	}, pb.Metadata.Labels)
}

func TestPlaybookTargets(t *testing.T) {
	tests := []struct {
		name    string
		targets []string
		valid   bool
	}{
		{
			name:    "single target",
			targets: []string{"localhost"},
			valid:   true,
		},
		{
			name:    "multiple targets",
			targets: []string{"web-01", "web-02", "db-01"},
			valid:   true,
		},
		{
			name:    "inventory names",
			targets: []string{"production", "staging"},
			valid:   true,
		},
		{
			name:    "mixed targets",
			targets: []string{"localhost", "production"},
			valid:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yaml := fmt.Sprintf(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: target-test
  version: "1.0.0"
targets:
%s
steps:
  - module: debug
    config:
      message: "test"
`, formatTargets(tt.targets))

			pb, err := LoadFromBytes([]byte(yaml))

			if tt.valid {
				require.NoError(t, err)
				assert.NotNil(t, pb)
				assert.Equal(t, tt.targets, pb.Targets)
			} else {
				require.Error(t, err)
			}
		})
	}
}

// Helper function to format targets for YAML
func formatTargets(targets []string) string {
	result := ""
	for _, target := range targets {
		result += fmt.Sprintf("  - %s\n", target)
	}
	return result
}

func TestFailFastAndMaxFailPercentageValidationAndPolicy(t *testing.T) {
	t.Run("parses playbook and step failure policies including macro inheritance", func(t *testing.T) {
		src := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: fail-policy
  version: "1.0.0"
fail_fast: true
max_fail_percentage: 25
targets: [localhost]
macros:
  deploy:
    steps:
      - name: m1
        module: debug
        config:
          message: hi
steps:
  - name: s1
    module: debug
    fail_fast: false
    max_fail_percentage: 50
    config:
      message: s1
  - use: deploy
    max_fail_percentage: 10
`
		pb, err := LoadFromBytes([]byte(src))
		require.NoError(t, err)
		assert.True(t, pb.FailFast)
		require.NotNil(t, pb.MaxFailPercentage)
		assert.InDelta(t, 25.0, *pb.MaxFailPercentage, 1e-9)

		require.Len(t, pb.Steps, 2)
		require.NotNil(t, pb.Steps[0].FailFast)
		assert.False(t, *pb.Steps[0].FailFast)
		require.NotNil(t, pb.Steps[0].MaxFailPercentage)
		assert.InDelta(t, 50.0, *pb.Steps[0].MaxFailPercentage, 1e-9)

		require.NotNil(t, pb.Steps[1].MaxFailPercentage)
		assert.InDelta(t, 10.0, *pb.Steps[1].MaxFailPercentage, 1e-9)

		// Playbook fail_fast=true triggers on 1/4 failures when step has no override
		exceeded, _ := FailureThresholdExceeded(pb, &Step{}, 1, 4)
		assert.True(t, exceeded)

		// Step 0 overrides playbook fail_fast with fail_fast=false, max_fail_percentage=50:
		// 2/4 (50%) allowed, 3/4 (75%) exceeded
		exceeded, _ = FailureThresholdExceeded(pb, &pb.Steps[0], 2, 4)
		assert.False(t, exceeded)
		exceeded, _ = FailureThresholdExceeded(pb, &pb.Steps[0], 3, 4)
		assert.True(t, exceeded)
	})

	for _, bad := range []struct {
		name string
		yaml string
	}{
		{
			name: "playbook negative max_fail_percentage",
			yaml: "metadata:\n  name: x\n  version: '1.0.0'\nmax_fail_percentage: -1\ntargets: [localhost]\nsteps:\n  - module: debug\n",
		},
		{
			name: "playbook max_fail_percentage above 100",
			yaml: "metadata:\n  name: x\n  version: '1.0.0'\nmax_fail_percentage: 100.5\ntargets: [localhost]\nsteps:\n  - module: debug\n",
		},
		{
			name: "step max_fail_percentage above 100",
			yaml: "metadata:\n  name: x\n  version: '1.0.0'\ntargets: [localhost]\nsteps:\n  - module: debug\n    max_fail_percentage: 101\n",
		},
	} {
		t.Run(bad.name, func(t *testing.T) {
			_, err := LoadFromBytes([]byte(bad.yaml))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "max_fail_percentage")
		})
	}
}
