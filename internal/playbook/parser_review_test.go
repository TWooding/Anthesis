package playbook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/module"
)

const reviewPlaybookPrefix = `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: review-test
  version: "1.0.0"
targets: [localhost]
`

func TestParseBytes_StepConflicts(t *testing.T) {
	withMacro := reviewPlaybookPrefix + `macros:
  m:
    steps:
      - name: inner
        module: debug
        config:
          message: hi
steps:
`
	tests := []struct {
		name   string
		step   string
		errMsg string
	}{
		{
			name: "use with module",
			step: `  - name: s
    use: m
    module: debug
`,
			errMsg: "step cannot specify both 'use' and 'module'",
		},
		{
			name: "use with playbook",
			step: `  - name: s
    use: m
    playbook: ./child.yaml
`,
			errMsg: "step cannot specify both 'use' and 'playbook'",
		},
		{
			name: "use with config",
			step: `  - name: s
    use: m
    config:
      message: hi
`,
			errMsg: "step with 'use' cannot have a 'config' block",
		},
		{
			name: "module with args",
			step: `  - name: s
    module: debug
    args:
      a: 1
    config:
      message: hi
`,
			errMsg: "step cannot specify 'args' without 'use'",
		},
		{
			name: "module with with_items",
			step: `  - name: s
    module: debug
    with_items: [a, b]
    config:
      message: hi
`,
			errMsg: "step cannot specify 'with_items' without 'use'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := ParseBytes([]byte(withMacro+tt.step), ParseOptions{SourceName: "conflict.yaml"})
			assert.False(t, res.Valid())
			require.NotEmpty(t, res.Diagnostics)
			found := false
			for _, d := range res.Diagnostics {
				if assert.ObjectsAreEqual(true, containsSubstring(d.Message, tt.errMsg)) {
					found = true
				}
			}
			assert.True(t, found, "expected %q in diagnostics: %+v", tt.errMsg, res.Diagnostics)
		})
	}
}

func containsSubstring(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestParseBytes_LoopExpandedStepErrorsPointAtLoopStep(t *testing.T) {
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("debug", &schemaStubModule{
		stubModule: stubModule{
			name:     "debug",
			validate: func(any) error { return nil },
			schema:   &module.ConfigSchema{Fields: []string{"message"}},
		},
	}))

	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: loop-position
  version: "1.0.0"
targets: [localhost]
steps:
  - name: loop-step
    module: nope
    loop:
      items: [a, b]
    config:
      message: "{{ item }}"
  - name: next
    module: debug
    config:
      message: ok
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "loop.yaml", Registry: reg})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 2, "diagnostics: %+v", res.Diagnostics)
	for _, d := range res.Diagnostics {
		assert.Contains(t, d.Message, "module 'nope' not found")
		require.NotNil(t, d.Location)
		assert.Equal(t, 9, d.Location.Line)
	}
}

func TestParseBytes_MacroExpandedStepErrorPointsAtInvocation(t *testing.T) {
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("debug", &schemaStubModule{
		stubModule: stubModule{
			name:     "debug",
			validate: func(any) error { return nil },
			schema:   &module.ConfigSchema{Fields: []string{"message"}},
		},
	}))

	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macro-position
  version: "1.0.0"
targets: [localhost]
macros:
  m:
    steps:
      - name: check
        module: debug
        when: "{{ cond }}"
        config:
          message: hi
steps:
  - name: first
    module: debug
    config:
      message: ok
  - use: m
    args:
      cond: "a ==="
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "macro-pos.yaml", Registry: reg})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1, "diagnostics: %+v", res.Diagnostics)
	d := res.Diagnostics[0]
	assert.Contains(t, d.Message, "invalid 'when' condition")
	require.NotNil(t, d.Location)
	assert.Equal(t, 20, d.Location.Line)
}

func TestParseBytes_InlineMacroValidatedBeforeExpansion(t *testing.T) {
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("debug", &schemaStubModule{
		stubModule: stubModule{
			name:     "debug",
			validate: func(any) error { return nil },
			schema:   &module.ConfigSchema{Fields: []string{"message"}},
		},
	}))

	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: inline-macro
  version: "1.0.0"
targets: [localhost]
macros:
  unused:
    steps:
      - name: bad
        module: nope
        when: "x ==="
steps:
  - name: ok
    module: debug
    config:
      message: hi
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "inline.yaml", Registry: reg})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 2, "diagnostics: %+v", res.Diagnostics)
	assert.Contains(t, res.Diagnostics[0].Message, "module 'nope' not found")
	assert.Equal(t, "inline.yaml", res.Diagnostics[0].Location.File)
	assert.Equal(t, 11, res.Diagnostics[0].Location.Line)
	assert.Contains(t, res.Diagnostics[1].Message, "invalid 'when' condition")
	assert.Equal(t, "inline.yaml", res.Diagnostics[1].Location.File)
	assert.Equal(t, 12, res.Diagnostics[1].Location.Line)
}

func TestStepValidate_DelegatesToParserRules(t *testing.T) {
	require.NoError(t, (&Step{Use: "m"}).Validate())
	err := (&Step{Module: "debug", Args: map[string]any{"a": 1}}).Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "step cannot specify 'args' without 'use'")
}
