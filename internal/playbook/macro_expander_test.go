package playbook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMacroExpansion(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr bool
		errMsg  string
		check   func(t *testing.T, pb *Playbook)
	}{
		{
			name: "single macro invocation",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-macro
  version: "1.0.0"
targets:
  - localhost
macros:
  ensure_package:
    params: [pkg, state]
    steps:
      - name: "Ensure {{ pkg }}"
        module: package
        config:
          name: "{{ pkg }}"
          state: "{{ state }}"
steps:
  - use: ensure_package
    args: 
      pkg: "vim"
      state: "present"
`,
			wantErr: false,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 1)
				assert.Equal(t, "package", pb.Steps[0].Module)
				assert.Equal(t, "Ensure vim (ensure_package invocation 1 step 0)", pb.Steps[0].Name)
				assert.Equal(t, "vim", pb.Steps[0].Config["name"])
				assert.Equal(t, "present", pb.Steps[0].Config["state"])
			},
		},
		{
			name: "macro missing definition",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-macro
  version: "1.0.0"
targets:
  - localhost
steps:
  - use: undefined_macro
    args: 
      pkg: "vim"
`,
			wantErr: true,
			errMsg:  "macro 'undefined_macro' used but not defined",
		},
		{
			name: "macro with items string list",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-macro
  version: "1.0.0"
targets:
  - localhost
macros:
  install_pkg:
    steps:
      - name: "Install {{ item }}"
        module: package
        config:
          name: "{{ item }}"
          state: present
steps:
  - use: install_pkg
    with_items: ["vim", "htop"]
`,
			wantErr: false,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 2)
				assert.Equal(t, "Install vim (install_pkg invocation 1 step 0)", pb.Steps[0].Name)
				assert.Equal(t, "vim", pb.Steps[0].Config["name"])
				assert.Equal(t, "Install htop (install_pkg invocation 1 step 0)", pb.Steps[1].Name)
				assert.Equal(t, "htop", pb.Steps[1].Config["name"])
			},
		},
		{
			name: "macro with items map list and base args",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-macro
  version: "1.0.0"
targets:
  - localhost
macros:
  ensure_package:
    steps:
      - name: "pkg {{ pkg }} state {{ state }}"
        module: package
        config:
          name: "{{ pkg }}"
          state: "{{ state }}"
steps:
  - use: ensure_package
    args:
      state: present
    with_items:
      - { pkg: "vim" }
      - { pkg: "nano", state: "absent" }
`,
			wantErr: false,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 2)
				assert.Equal(t, "vim", pb.Steps[0].Config["name"])
				assert.Equal(t, "present", pb.Steps[0].Config["state"]) // Inherited from base arg

				assert.Equal(t, "nano", pb.Steps[1].Config["name"])
				assert.Equal(t, "absent", pb.Steps[1].Config["state"]) // Overridden in item
			},
		},
		{
			name: "macro inherits invocation metadata",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-macro
  version: "1.0.0"
targets:
  - localhost
macros:
  my_macro:
    steps:
      - module: debug
        when: "inventory.os == 'linux'"
steps:
  - use: my_macro
    when: "inventory.env == 'prod'"
    depends_on: ["setup"]
    targets: ["prod-servers"]
`,
			wantErr: false,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 1)
				assert.Equal(t, "(inventory.env == 'prod') && (inventory.os == 'linux')", pb.Steps[0].When)
				assert.Equal(t, []string{"setup"}, pb.Steps[0].DependsOn)
				assert.Equal(t, []string{"prod-servers"}, pb.Steps[0].Targets)
			},
		},
		{
			name: "macro with multiline string arg",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-macro
  version: "1.0.0"
targets:
  - localhost
macros:
  create_file:
    params: [content]
    steps:
      - name: "Write file"
        module: file
        config:
          path: /tmp/test.txt
          state: file
          content: "{{ content }}"
steps:
  - use: create_file
    args:
      content: |
        line1
        line2
        line3
`,
			wantErr: false,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 1)
				assert.Equal(t, "line1\nline2\nline3\n", pb.Steps[0].Config["content"])
			},
		},
		{
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-macro
  version: "1.0.0"
targets:
  - localhost
macros:
  my_macro:
    steps:
      - module: debug
steps:
  - use: my_macro
    with_items: "not_an_array"
`,
			wantErr: true,
			errMsg:  "with_items on macro 'my_macro' must be an array",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pb, err := LoadFromBytes([]byte(tt.yaml))
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				require.NoError(t, err)
				if tt.check != nil {
					tt.check(t, pb)
				}
			}
		})
	}
}
