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

func TestStepLoopExpansion(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr bool
		errMsg  string
		check   func(t *testing.T, pb *Playbook)
	}{
		{
			name: "loop over scalar list",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-loop
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: create-dir
    module: file
    loop:
      items: ["/opt/app", "/opt/logs", "/opt/data"]
    config:
      path: "{{ item }}"
      state: directory
`,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 3)
				assert.Equal(t, "create-dir (loop 0)", pb.Steps[0].Name)
				assert.Equal(t, "/opt/app", pb.Steps[0].Config["path"])
				assert.Equal(t, "/opt/logs", pb.Steps[1].Config["path"])
				assert.Equal(t, "/opt/data", pb.Steps[2].Config["path"])
				// Loop field should be cleared on expanded steps
				assert.Nil(t, pb.Steps[0].Loop)
			},
		},
		{
			name: "loop over rich objects with field access",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-loop
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: create-user
    module: package
    loop:
      items:
        - name: vim
          state: present
        - name: htop
          state: absent
    config:
      name: "{{ item.name }}"
      state: "{{ item.state }}"
`,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 2)
				assert.Equal(t, "vim", pb.Steps[0].Config["name"])
				assert.Equal(t, "present", pb.Steps[0].Config["state"])
				assert.Equal(t, "htop", pb.Steps[1].Config["name"])
				assert.Equal(t, "absent", pb.Steps[1].Config["state"])
			},
		},
		{
			name: "loop with index variable",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-loop
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: create-file
    module: file
    loop:
      items: ["alpha", "beta", "gamma"]
      index: idx
    config:
      path: "/tmp/file_{{ idx }}"
      state: file
      content: "{{ item }}"
`,
			check: func(t *testing.T, pb *Playbook) {
				assert.Len(t, pb.Steps, 3)
				assert.Equal(t, "/tmp/file_0", pb.Steps[0].Config["path"])
				assert.Equal(t, "alpha", pb.Steps[0].Config["content"])
				assert.Equal(t, "/tmp/file_2", pb.Steps[2].Config["path"])
				assert.Equal(t, "gamma", pb.Steps[2].Config["content"])
			},
		},
		{
			name: "loop without items is an error",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-loop
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: bad-loop
    module: file
    loop:
      index: idx
    config:
      path: "/tmp/test"
      state: file
`,
			wantErr: true,
			errMsg:  "loop requires 'items' field",
		},
		{
			name: "loop and use together is an error",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-loop
  version: "1.0.0"
targets:
  - localhost
macros:
  my_macro:
    steps:
      - module: debug
steps:
  - use: my_macro
    loop:
      items: ["a", "b"]
`,
			wantErr: true,
			errMsg:  "step cannot specify both 'loop' and 'use'",
		},
		{
			name: "loop preserves when and depends_on",
			yaml: `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-loop
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: setup
    module: debug
    config:
      message: "setup"

  - name: create-dir
    module: file
    when: "facts.os == 'Linux'"
    depends_on: [setup]
    loop:
      items: ["/opt/a", "/opt/b"]
    config:
      path: "{{ item }}"
      state: directory
`,
			check: func(t *testing.T, pb *Playbook) {
				// 1 setup step + 2 loop-expanded steps
				assert.Len(t, pb.Steps, 3)
				assert.Equal(t, "facts.os == 'Linux'", pb.Steps[1].When)
				assert.Equal(t, []string{"setup"}, pb.Steps[1].DependsOn)
				assert.Equal(t, "facts.os == 'Linux'", pb.Steps[2].When)
				assert.Equal(t, []string{"setup"}, pb.Steps[2].DependsOn)
			},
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

func TestStepLoopDependsOnRewriting(t *testing.T) {
	yaml := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-loop-deps
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: create-dirs
    module: file
    loop:
      items: ["/tmp/a", "/tmp/b"]
    config:
      path: "{{ item }}"
      state: directory

  - name: after-loop
    module: debug
    depends_on: [create-dirs]
    config:
      message: "done"
`
	pb, err := LoadFromBytes([]byte(yaml))
	require.NoError(t, err)

	// Should have 3 steps: create-dirs (loop 0), create-dirs (loop 1), after-loop
	assert.Len(t, pb.Steps, 3)

	// The after-loop step's depends_on should reference the LAST expanded
	// step name, not the original "create-dirs"
	assert.Equal(t, "create-dirs (loop 1)", pb.Steps[2].DependsOn[0],
		"depends_on should be rewritten to reference the last expanded loop step")
}

func TestMacroAndLoopRobustnessFixes(t *testing.T) {
	yaml := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macro-loop-fixes
  version: "1.0.0"
vars:
  user_list:
    - name: alice
      groups: [admin, docker]
      meta:
        role: sre
targets: [localhost]
macros:
  inner_check:
    params: [who, fallback_val]
    expose: [who_out]
    steps:
      - name: "second-{{who}}"
        module: debug
        depends_on: ["first-{{who}}"]
        config:
          message: "{{ fallback_val | default('present') }}"
      - name: "first-{{who}}"
        module: shell
        register: who_out
        config:
          command: "whoami"
  outer_wrap:
    params: [who]
    steps:
      - use: inner_check
        args:
          who: "{{who}}"
steps:
  - use: outer_wrap
    as: root
    args:
      who: "bob"
  - name: loop-users
    module: user
    loop:
      items: "{{ user_list }}"
    config:
      name: "{{item.name}}"
      groups: "{{ item.groups }}"
      comment: "{{ item.meta.role }}"
      state: absent
`
	pb, err := LoadFromBytes([]byte(yaml))
	require.NoError(t, err)
	require.Len(t, pb.Steps, 3)

	// Check nested macro expansion, internal depends_on rewrite, `as` inheritance, default filter, and exposed register!
	assert.Equal(t, "present", pb.Steps[0].Config["message"])
	assert.Equal(t, []string{pb.Steps[1].Name}, pb.Steps[0].DependsOn)
	assert.Equal(t, "root", pb.Steps[1].As)
	assert.Equal(t, "who_out", pb.Steps[1].Register)

	// Check loop from playbook var, type preservation of slice, no-space {{item.name}}, and deep {{ item.meta.role }}!
	assert.Equal(t, "alice", pb.Steps[2].Config["name"])
	assert.Equal(t, []any{"admin", "docker"}, pb.Steps[2].Config["groups"])
	assert.Equal(t, "sre", pb.Steps[2].Config["comment"])

	// Missing required macro param must fail!
	_, err = LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata: { name: bad, version: "1.0.0" }
targets: [localhost]
macros:
  m:
    params: [req_param]
    steps: [{ module: debug }]
steps:
  - use: m
    args: {}
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing required parameter 'req_param'")
}
