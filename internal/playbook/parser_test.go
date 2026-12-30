package playbook

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/module"
)

type stubModule struct {
	name     string
	validate func(any) error
	schema   *module.ConfigSchema
}

func (m *stubModule) Name() string                                            { return m.name }
func (m *stubModule) Apply(context.Context, any) (*module.ApplyResult, error) { return nil, nil }
func (m *stubModule) Plan(context.Context, any) (*module.PlanResult, error)   { return nil, nil }
func (m *stubModule) Validate(cfg any) error                                  { return m.validate(cfg) }

type schemaStubModule struct {
	stubModule
}

func (m *schemaStubModule) ConfigSchema() module.ConfigSchema {
	if m.schema == nil {
		return module.ConfigSchema{}
	}
	return *m.schema
}

func TestParseBytes_ExactLineAndColumnNumbers(t *testing.T) {
	// Leading comments and blank lines must not shift line numbers.
	src := `# Header comment
# Second comment

apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: line-test
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: first
    module: debug
    run_as: root
    config:
      message: hello
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "editor.yaml"})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)

	d := res.Diagnostics[0]
	assert.Equal(t, diagnostic.ErrCodePlaybookUnknownField, d.Code)
	require.NotNil(t, d.Location)
	assert.Equal(t, "editor.yaml", d.Location.File)
	assert.Equal(t, 14, d.Location.Line, "unknown field 'run_as' is on line 14")
	assert.Equal(t, 5, d.Location.Column, "unknown field 'run_as' starts at column 5")
}

func TestParseBytes_CollectsMultipleDiagnosticsInOnePass(t *testing.T) {
	src := `apiVersion: anthesis/v99
kind: Playbook
metadata:
  description: missing name and version
targets:
  - ""
steps:
  - name: dup
    module: debug
    bogus_field: 123
    when: "invalid ==="
  - name: dup
    config:
      message: missing module and playbook
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "multi.yaml"})
	assert.False(t, res.Valid())
	assert.Nil(t, res.Playbook)

	// Expect at least: unknown field bogus_field, invalid apiVersion, missing metadata.name,
	// missing metadata.version, empty target, invalid when, duplicate step name, missing module/playbook.
	assert.GreaterOrEqual(t, len(res.Diagnostics), 7, "should collect all errors rather than failing fast: %+v", res.Diagnostics)

	var codes []string
	var lines []int
	for _, d := range res.Diagnostics {
		codes = append(codes, d.Code)
		if d.Location != nil {
			lines = append(lines, d.Location.Line)
		}
	}

	assert.Contains(t, codes, diagnostic.ErrCodePlaybookUnknownField)
	assert.Contains(t, codes, diagnostic.ErrCodePlaybookInvalidAPIVersion)
	assert.Contains(t, codes, diagnostic.ErrCodePlaybookMissingField)
	assert.Contains(t, codes, diagnostic.ErrCodePlaybookEmptyTarget)
	assert.Contains(t, codes, diagnostic.ErrCodePlaybookValidation)
	// Ensure errors point to distinct non-1 lines in the file.
	assert.Contains(t, lines, 10) // bogus_field
	assert.Contains(t, lines, 11) // when
	assert.Contains(t, lines, 12) // duplicate name
}

func TestParseBytes_StaticModuleValidation(t *testing.T) {
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("debug", &stubModule{
		name: "debug",
		validate: func(cfg any) error {
			m, _ := cfg.(map[string]any)
			if _, ok := m["message"]; !ok {
				return diagnostic.ModuleMissingFieldError("debug", "message", "debug step")
			}
			return nil
		},
	}))

	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: mod-check
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: bad-mod
    module: debugg
    config:
      message: hi
  - name: bad-cfg
    module: debug
    config: {}
  - name: templated-cfg
    module: debug
    config:
      dynamic: "{{ vars.something }}"
`
	res := ParseBytes([]byte(src), ParseOptions{
		SourceName: "mods.yaml",
		Registry:   reg,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 2, "expected unknown module + invalid static config, skipping templated config")

	assert.Equal(t, diagnostic.ErrCodeModuleNotFound, res.Diagnostics[0].Code)
	require.NotNil(t, res.Diagnostics[0].Location)
	assert.Equal(t, 10, res.Diagnostics[0].Location.Line)
	assert.NotEmpty(t, res.Diagnostics[0].SuggestedFixes)

	assert.Equal(t, diagnostic.ErrCodeModuleMissingField, res.Diagnostics[1].Code)
	require.NotNil(t, res.Diagnostics[1].Location)
	assert.Equal(t, 15, res.Diagnostics[1].Location.Line)
}

func TestParseBytes_DependsOnWarningsAndCycleDetection(t *testing.T) {
	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: deps-test
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: a
    module: debug
    depends_on: [b]
    config:
      message: a
  - name: b
    module: debug
    depends_on: [a, ghost]
    config:
      message: b
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "deps.yaml"})
	assert.True(t, res.Valid(), "depends_on issues are warnings, not hard parse errors")
	require.NotNil(t, res.Playbook)
	require.Len(t, res.Warnings, 2)

	var msgs []string
	for _, w := range res.Warnings {
		assert.Equal(t, diagnostic.SeverityWarning, w.Severity)
		msgs = append(msgs, w.Message)
	}
	assert.True(t, containsAny(msgs, "depends_on unknown step 'ghost'"), "expected unknown dep warning, got %v", msgs)
	assert.True(t, containsAny(msgs, "cyclic depends_on detected"), "expected cycle warning, got %v", msgs)
}

func TestParseBytes_MultiDocumentSkipsInventoryAndPreservesLineNumbers(t *testing.T) {
	src := `apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv
hosts:
  - id: web1
    address: 10.0.0.1
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: multi-doc
  version: "1.0.0"
targets:
  - inv
steps:
  - name: bad
    module: debug
    unknown_opt: true
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "mixed.yaml"})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	require.NotNil(t, res.Diagnostics[0].Location)
	assert.Equal(t, 19, res.Diagnostics[0].Location.Line)
}

func TestParseBytes_InvalidYAMLReportsPosition(t *testing.T) {
	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: broken
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: [unclosed
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "broken.yaml"})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	assert.Equal(t, diagnostic.ErrCodePlaybookParse, res.Diagnostics[0].Code)
	require.NotNil(t, res.Diagnostics[0].Location)
	assert.GreaterOrEqual(t, res.Diagnostics[0].Location.Line, 10)
}

func TestParseBytes_EmptyYAML(t *testing.T) {
	res := ParseBytes([]byte("   \n\t\n"), ParseOptions{SourceName: "empty.yaml"})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	assert.Equal(t, diagnostic.ErrCodePlaybookParse, res.Diagnostics[0].Code)
}

func TestParseBytes_TaggedScalarForSequenceReportsParseError(t *testing.T) {
	// Regression: goccy/go-yaml panicked when a tagged scalar was decoded into
	// a sequence field (TagNode.ArrayRange returned nil). ParseBytes must
	// surface a diagnostic instead.
	src := "metadata:\nimport_macros:\n ! 000000000000000000\nsteps:\n000008000000"
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "tagged.yaml"})
	assert.False(t, res.Valid())
	require.NotEmpty(t, res.Diagnostics)
	assert.Equal(t, diagnostic.ErrCodePlaybookParse, res.Diagnostics[0].Code)
}

func TestParseBytes_ModuleValidateErrorWrappedWithLocation(t *testing.T) {
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("custom", &stubModule{
		name: "custom",
		validate: func(any) error {
			return fmt.Errorf("plain validation error")
		},
	}))

	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: plain-err
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: step1
    module: custom
    config:
      foo: bar
`
	res := ParseBytes([]byte(src), ParseOptions{SourceName: "plain.yaml", Registry: reg})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	require.NotNil(t, res.Diagnostics[0].Location)
	assert.Equal(t, 11, res.Diagnostics[0].Location.Line)
	assert.Contains(t, res.Diagnostics[0].Message, "plain validation error")
}

func TestParseBytes_ModuleConfigSchemaValidation_ExactLinesAndTemplatedValues(t *testing.T) {
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("file", &schemaStubModule{
		stubModule: stubModule{
			name:     "file",
			validate: func(any) error { return nil },
			schema: &module.ConfigSchema{
				Fields: []string{"path", "state", "mode", "owner"},
			},
		},
	}))
	require.NoError(t, reg.Register("package", &schemaStubModule{
		stubModule: stubModule{
			name:     "package",
			validate: func(any) error { return nil },
			schema: &module.ConfigSchema{
				Fields: []string{"packages", "state", "update_cache"},
				ListItemFields: map[string][]string{
					"packages": {"name", "state", "version"},
				},
			},
		},
	}))

	src := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: schema-check
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: templated-file-with-typo
    module: file
    config:
      path: "{{ target_path }}"
      state: file
      dest: /tmp/wrong
      ownr: root
  - name: package-with-nested-typo
    module: package
    config:
      packages:
        - name: "{{ pkg_name }}"
          state: present
          versin: "1.2.3"
      unknown_top: true
`
	res := ParseBytes([]byte(src), ParseOptions{
		SourceName: "schema.yaml",
		Registry:   reg,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 4, "expected 2 file typos + 2 package typos (even with templated values): %+v", res.Diagnostics)

	// Ordered by exact YAML line of each offending key:
	// line 14: dest, line 15: ownr, line 22: versin, line 23: unknown_top
	assert.Equal(t, diagnostic.ErrCodeModuleConfig, res.Diagnostics[0].Code)
	assert.Equal(t, 14, res.Diagnostics[0].Location.Line)
	assert.Contains(t, res.Diagnostics[0].Message, "dest")

	assert.Equal(t, diagnostic.ErrCodeModuleConfig, res.Diagnostics[1].Code)
	assert.Equal(t, 15, res.Diagnostics[1].Location.Line)
	assert.Contains(t, res.Diagnostics[1].Message, "ownr")
	assert.NotEmpty(t, res.Diagnostics[1].SuggestedFixes)

	assert.Equal(t, diagnostic.ErrCodeModuleConfig, res.Diagnostics[2].Code)
	assert.Equal(t, 22, res.Diagnostics[2].Location.Line)
	assert.Contains(t, res.Diagnostics[2].Message, "packages[0].versin")
	assert.Contains(t, res.Diagnostics[2].SuggestedFixes, "Replace 'packages[0].versin' with 'version'")

	assert.Equal(t, diagnostic.ErrCodeModuleConfig, res.Diagnostics[3].Code)
	assert.Equal(t, 23, res.Diagnostics[3].Location.Line)
	assert.Contains(t, res.Diagnostics[3].Message, "unknown_top")
}

func containsAny(items []string, substr string) bool {
	for _, s := range items {
		if assert.ObjectsAreEqual(true, len(s) >= len(substr) && containsSubstr(s, substr)) {
			return true
		}
	}
	return false
}

func containsSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
