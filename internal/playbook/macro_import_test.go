package playbook

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/module"
)

func TestImportMacros(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "macro_import_test")
	require.NoError(t, err)
	defer os.RemoveAll(tempDir)

	// Create shared library
	libYAML := `
apiVersion: anthesis/v1
kind: Playbook
macros:
  shared_install:
    params: [pkg]
    steps:
      - name: "Install {{ pkg }}"
        module: package
        config:
          name: "{{ pkg }}"
          state: present
`
	libFile := filepath.Join(tempDir, "shared.yaml")
	err = os.WriteFile(libFile, []byte(libYAML), 0644)
	require.NoError(t, err)

	// Create caller playbook
	callerYAML := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-import
  version: "1.0.0"
targets:
  - localhost
import_macros:
  - "./shared.yaml"
steps:
  - use: shared_install
    args:
      pkg: "nginx"
`
	callerFile := filepath.Join(tempDir, "main.yaml")
	err = os.WriteFile(callerFile, []byte(callerYAML), 0644)
	require.NoError(t, err)

	// Parse caller and assert
	pb, err := LoadFromFile(callerFile)
	require.NoError(t, err)
	require.NotNil(t, pb)

	assert.Len(t, pb.Macros, 1)
	assert.Contains(t, pb.Macros, "shared_install")

	assert.Len(t, pb.Steps, 1)
	assert.Equal(t, "package", pb.Steps[0].Module)
	assert.Equal(t, "nginx", pb.Steps[0].Config["name"])
	assert.Equal(t, "Install nginx (shared_install invocation 1 step 0)", pb.Steps[0].Name)
}

func TestImportMacrosOverride(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "macro_override_test")
	require.NoError(t, err)
	defer os.RemoveAll(tempDir)

	libYAML := `
apiVersion: anthesis/v1
macros:
  my_macro:
    steps:
      - name: "Library step"
        module: debug
`
	libFile := filepath.Join(tempDir, "shared.yaml")
	err = os.WriteFile(libFile, []byte(libYAML), 0644)
	require.NoError(t, err)

	callerYAML := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: test-override
  version: "1.0.0"
targets:
  - localhost
import_macros:
  - "./shared.yaml"
macros:
  my_macro:
    steps:
      - name: "Local step overrides library"
        module: debug
steps:
  - use: my_macro
`
	callerFile := filepath.Join(tempDir, "main.yaml")
	err = os.WriteFile(callerFile, []byte(callerYAML), 0644)
	require.NoError(t, err)

	pb, err := LoadFromFile(callerFile)
	require.NoError(t, err)

	assert.Len(t, pb.Steps, 1)
	assert.Contains(t, pb.Steps[0].Name, "Local step overrides library")
}

func TestParseBytes_ImportFSResolvesRelativeImportsWithinRoot(t *testing.T) {
	appData := []byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: fs-import
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ../macros/shared.yaml
steps:
  - use: shared
`)
	fsys := fstest.MapFS{
		"hosts/app.yaml": {Data: appData},
		"macros/shared.yaml": {Data: []byte(`
macros:
  shared:
    steps:
      - name: shared-step
        module: debug
`),
		},
	}
	res := ParseBytes(appData, ParseOptions{SourceName: "hosts/app.yaml", ImportFS: fsys})
	require.NoError(t, res.FirstError())
	require.Len(t, res.Playbook.Steps, 1)
	assert.Contains(t, res.Playbook.Steps[0].Name, "shared-step")
	assert.Empty(t, res.Playbook.Filename)
}

func TestParseBytes_ImportFSRejectsEscapingAndAbsoluteImports(t *testing.T) {
	tests := []struct {
		name       string
		importPath string
	}{
		{"parent escape", "../outside.yaml"},
		{"nested escape", "libs/../../outside.yaml"},
		{"absolute", "/etc/passwd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			appData := []byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: fs-escape
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ` + tt.importPath + `
steps:
  - name: debug
    module: debug
`)
			fsys := fstest.MapFS{
				"app.yaml":     {Data: appData},
				"outside.yaml": {Data: []byte("macros: {}\n")},
			}
			res := ParseBytes(appData, ParseOptions{SourceName: "app.yaml", ImportFS: fsys})
			require.Error(t, res.FirstError())
			assert.Contains(t, res.FirstError().Error(), "escapes the source root")
		})
	}
}

func TestLoadFromBytesRejectsImportMacros(t *testing.T) {
	tempDir := t.TempDir()
	libFile := filepath.Join(tempDir, "shared.yaml")
	require.NoError(t, os.WriteFile(libFile, []byte("apiVersion: anthesis/v1\nmacros:\n  m:\n    steps:\n      - name: s\n        module: debug\n"), 0o644))

	rawYAML := `
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: byte-import
  version: "1.0.0"
targets:
  - localhost
import_macros:
  - "` + filepath.ToSlash(libFile) + `"
steps:
  - name: s1
    module: debug
`
	_, err := LoadFromBytes([]byte(rawYAML))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "import_macros")
}

func TestImportMacros_ASTUnknownFieldsReportedInMacroFile(t *testing.T) {
	tempDir := t.TempDir()
	libYAML := `apiVersion: anthesis/v1
kind: Playbook
bogus_root: true
macros:
  bad_macro:
    bogus_macro_field: true
    steps:
      - name: inner
        module: debug
        bogus_step_field: true
        config:
          message: hi
`
	libFile := filepath.Join(tempDir, "shared.yaml")
	require.NoError(t, os.WriteFile(libFile, []byte(libYAML), 0o644))

	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: imported-macro-validation
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ./shared.yaml
steps:
  - name: local
    module: debug
    config:
      message: hi
`
	callerFile := filepath.Join(tempDir, "main.yaml")
	require.NoError(t, os.WriteFile(callerFile, []byte(callerYAML), 0o644))

	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName:       callerFile,
		AllowFileImports: true,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 3, "expected all unknown fields in the imported macro file: %+v", res.Diagnostics)

	for _, d := range res.Diagnostics {
		assert.Equal(t, diagnostic.ErrCodePlaybookUnknownField, d.Code)
		require.NotNil(t, d.Location)
		assert.Equal(t, libFile, d.Location.File)
		assert.Equal(t, libYAML, d.Source)
	}
	assert.Equal(t, 3, res.Diagnostics[0].Location.Line)
	assert.Equal(t, 6, res.Diagnostics[1].Location.Line)
	assert.Equal(t, 10, res.Diagnostics[2].Location.Line)
	assert.Contains(t, res.Diagnostics[0].Message, "bogus_root")
	assert.Contains(t, res.Diagnostics[1].Message, "bogus_macro_field")
	assert.Contains(t, res.Diagnostics[2].Message, "bogus_step_field")
}

func TestImportMacros_InvalidYAMLReportedInMacroFile(t *testing.T) {
	tempDir := t.TempDir()
	libYAML := `apiVersion: anthesis/v1
macros:
  broken:
    steps:
      - name: inner
        config:
          message: [unclosed
`
	libFile := filepath.Join(tempDir, "shared.yaml")
	require.NoError(t, os.WriteFile(libFile, []byte(libYAML), 0o644))

	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: bad-yaml-macro
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ./shared.yaml
steps:
  - name: local
    module: debug
`
	callerFile := filepath.Join(tempDir, "main.yaml")
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName:       callerFile,
		AllowFileImports: true,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	d := res.Diagnostics[0]
	assert.Equal(t, diagnostic.ErrCodePlaybookParse, d.Code)
	require.NotNil(t, d.Location)
	assert.Equal(t, libFile, d.Location.File)
	assert.GreaterOrEqual(t, d.Location.Line, 7)
	assert.Equal(t, libYAML, d.Source)
}

func TestImportMacros_SemanticValidationReportedInMacroFile(t *testing.T) {
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("debug", &schemaStubModule{
		stubModule: stubModule{
			name:     "debug",
			validate: func(any) error { return nil },
			schema: &module.ConfigSchema{
				Fields: []string{"message"},
			},
		},
	}))

	libYAML := `apiVersion: anthesis/v1
macros:
  missing_steps: {}
  bad_module:
    steps:
      - name: inner
        module: nope
  bad_config:
    steps:
      - name: cfg
        module: debug
        config:
          bogus: 1
  bad_when:
    steps:
      - name: cond
        module: debug
        when: "x ==="
        config:
          message: hi
`
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macro-file-semantics
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ../macros/shared.yaml
steps:
  - name: local
    module: debug
    config:
      message: hi
`
	fsys := fstest.MapFS{
		"hosts/app.yaml":     {Data: []byte(callerYAML)},
		"macros/shared.yaml": {Data: []byte(libYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
		Registry:   reg,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 4, "diagnostics: %+v", res.Diagnostics)

	for _, d := range res.Diagnostics {
		require.NotNil(t, d.Location)
		assert.Equal(t, "macros/shared.yaml", d.Location.File)
		assert.Equal(t, libYAML, d.Source)
	}

	assert.Contains(t, res.Diagnostics[0].Message, "macro 'missing_steps' has no steps defined")
	assert.Equal(t, 3, res.Diagnostics[0].Location.Line)

	var sawModule, sawConfig, sawWhen bool
	for _, d := range res.Diagnostics {
		switch d.Code {
		case diagnostic.ErrCodeModuleNotFound:
			sawModule = true
			assert.Equal(t, 7, d.Location.Line)
		case diagnostic.ErrCodeModuleConfig:
			sawConfig = true
			assert.Equal(t, 13, d.Location.Line)
			assert.Contains(t, d.Message, "bogus")
		case diagnostic.ErrCodePlaybookValidation:
			if d.Location.Line == 18 {
				sawWhen = true
				assert.Contains(t, d.Message, "invalid 'when' condition")
			}
		}
	}
	assert.True(t, sawModule, "expected module-not-found in macro file")
	assert.True(t, sawConfig, "expected unknown config field in macro file")
	assert.True(t, sawWhen, "expected bad when condition in macro file")
}

func TestImportMacros_HeaderValidationInMacroFile(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: header-check
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ../lib/bad.yaml
steps:
  - name: local
    module: debug
`
	libYAML := `apiVersion: anthesis/v99
kind: Inventory
macros:
  ok:
    steps:
      - name: inner
        module: debug
`
	fsys := fstest.MapFS{
		"hosts/app.yaml": {Data: []byte(callerYAML)},
		"lib/bad.yaml":   {Data: []byte(libYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	// Inventory docs are skipped, so a file containing only an Inventory
	// document is not a macro library document at all.
	require.Len(t, res.Diagnostics, 1)
	d := res.Diagnostics[0]
	require.NotNil(t, d.Location)
	assert.Equal(t, "lib/bad.yaml", d.Location.File)
	assert.Contains(t, d.Message, "no macro library document found")

	// A non-Inventory document with an invalid apiVersion is validated normally.
	libYAML2 := `apiVersion: anthesis/v99
kind: Playbook
macros:
  ok:
    steps:
      - name: inner
        module: debug
`
	fsys["lib/bad.yaml"] = &fstest.MapFile{Data: []byte(libYAML2)}
	res = ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	assert.Equal(t, diagnostic.ErrCodePlaybookInvalidAPIVersion, res.Diagnostics[0].Code)
	assert.Equal(t, "lib/bad.yaml", res.Diagnostics[0].Location.File)
	assert.Equal(t, 1, res.Diagnostics[0].Location.Line)
}

func TestImportMacros_CollectsDiagnosticsFromMultipleFiles(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: multi-import-errors
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ./one.yaml
  - ./two.yaml
steps:
  - name: local
    module: debug
`
	fsys := fstest.MapFS{
		"hosts/app.yaml": {Data: []byte(callerYAML)},
		"hosts/one.yaml": {Data: []byte("macros:\n  one:\n    bogus_one: true\n    steps: [{name: s, module: debug}]\n")},
		"hosts/two.yaml": {Data: []byte("macros:\n  two:\n    step: 1\n    steps: [{name: s, module: debug}]\n")},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 2, "diagnostics: %+v", res.Diagnostics)
	files := []string{res.Diagnostics[0].Location.File, res.Diagnostics[1].Location.File}
	assert.ElementsMatch(t, []string{"hosts/one.yaml", "hosts/two.yaml"}, files)
}

func TestImportMacros_TemplatedAsAndPlaybookAllowedBeforeExpansion(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macro-template
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ../lib/macros.yaml
steps:
  - use: invoke
    args:
      app_user: deploy
`
	libYAML := `apiVersion: anthesis/v1
macros:
  invoke:
    params: [app_user]
    steps:
      - name: run
        module: shell
        as: "svc-{{ app_user }}"
        config:
          command: id
      - name: nested
        playbook:
          src: ./child.yaml
          vars:
            user: "{{ app_user }}"
`
	fsys := fstest.MapFS{
		"hosts/app.yaml":  {Data: []byte(callerYAML)},
		"lib/macros.yaml": {Data: []byte(libYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	require.True(t, res.Valid(), "diagnostics: %+v", res.Diagnostics)
	require.NotNil(t, res.Playbook)
	require.Len(t, res.Playbook.Steps, 2)
	assert.Equal(t, "svc-deploy", res.Playbook.Steps[0].As)
	ref, err := res.Playbook.Steps[1].ParsePlaybookRef()
	require.NoError(t, err)
	assert.Equal(t, "deploy", ref.Vars["user"])
}

func TestImportMacros_TemplatedAsValidatedAfterExpansion(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macro-template-invalid
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ../lib/macros.yaml
steps:
  - use: bad_as
    args:
      who: "bad user"
`
	libYAML := `apiVersion: anthesis/v1
macros:
  bad_as:
    params: [who]
    steps:
      - name: run
        module: shell
        as: "{{ who }}"
        config:
          command: id
`
	fsys := fstest.MapFS{
		"hosts/app.yaml":  {Data: []byte(callerYAML)},
		"lib/macros.yaml": {Data: []byte(libYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.NotEmpty(t, res.Diagnostics)
	assert.Contains(t, res.Diagnostics[0].Message, "invalid target user")
}

func TestImportMacros_RejectsUnsupportedRootFields(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macro-root-fields
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ../lib/macros.yaml
steps:
  - use: ok
`
	libYAML := `apiVersion: anthesis/v1
kind: Playbook
vars:
  x: 1
as: none
import_macros:
  - ./other.yaml
steps:
  - name: ignored
    module: debug
macros:
  ok:
    steps:
      - name: inner
        module: debug
`
	fsys := fstest.MapFS{
		"hosts/app.yaml":  {Data: []byte(callerYAML)},
		"lib/macros.yaml": {Data: []byte(libYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 4, "diagnostics: %+v", res.Diagnostics)
	for _, d := range res.Diagnostics {
		assert.Equal(t, diagnostic.ErrCodePlaybookUnknownField, d.Code)
		require.NotNil(t, d.Location)
		assert.Equal(t, "lib/macros.yaml", d.Location.File)
	}
	var msgs []string
	for _, d := range res.Diagnostics {
		msgs = append(msgs, d.Message)
	}
	assert.Contains(t, msgs[0], "vars")
	assert.Contains(t, msgs[1], "as")
	assert.Contains(t, msgs[2], "import_macros")
	assert.Contains(t, msgs[3], "steps")
}

func TestParseBytes_ImportFSHandlesAbsoluteSourceNameAndClearsFilename(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: importfs-absolute
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ./shared.yaml
steps:
  - use: hello
`
	libYAML := `macros:
  hello:
    steps:
      - name: hi
        module: debug
`
	fsys := fstest.MapFS{
		"hosts/app.yaml":    {Data: []byte(callerYAML)},
		"hosts/shared.yaml": {Data: []byte(libYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName:       "/hosts/app.yaml",
		AllowFileImports: true,
		ImportFS:         fsys,
	})
	require.True(t, res.Valid(), "diagnostics: %+v", res.Diagnostics)
	require.NotNil(t, res.Playbook)
	assert.Empty(t, res.Playbook.Filename)
	require.Len(t, res.Playbook.Steps, 1)
}

func TestParseBytes_ImportFSRejectsBackslashImports(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: importfs-backslash
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ..\lib\shared.yaml
steps:
  - name: local
    module: debug
`
	fsys := fstest.MapFS{
		"hosts/app.yaml": {Data: []byte(callerYAML)},
		"lib/shared.yaml": {Data: []byte(`macros:
  hello:
    steps:
      - name: hi
        module: debug
`)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	assert.Contains(t, res.Diagnostics[0].Message, "must use forward slashes")
	assert.Equal(t, "hosts/app.yaml", res.Diagnostics[0].Location.File)
}

func TestParseBytes_DiagnosticsFollowFileOrder(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: sort-files
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ./one.yaml
  - ./two.yaml
steps:
  - name: local
    module: debug
    config:
      message: hi
bogus_main: true
`
	oneYAML := `apiVersion: anthesis/v1
bogus_one: true
macros:
  one:
    steps:
      - name: s
        module: debug
`
	twoYAML := `bogus_two: true
macros:
  two:
    steps:
      - name: s
        module: debug
`
	fsys := fstest.MapFS{
		"hosts/app.yaml": {Data: []byte(callerYAML)},
		"hosts/one.yaml": {Data: []byte(oneYAML)},
		"hosts/two.yaml": {Data: []byte(twoYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 3, "diagnostics: %+v", res.Diagnostics)
	assert.Equal(t, []string{"hosts/app.yaml", "hosts/one.yaml", "hosts/two.yaml"}, []string{
		res.Diagnostics[0].Location.File,
		res.Diagnostics[1].Location.File,
		res.Diagnostics[2].Location.File,
	})
	assert.Contains(t, res.Diagnostics[0].Message, "bogus_main")
	assert.Contains(t, res.Diagnostics[1].Message, "bogus_one")
	assert.Contains(t, res.Diagnostics[2].Message, "bogus_two")
}

func TestImportMacros_MissingImportPointsAtListItem(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: missing-import
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ./present.yaml
  - ./missing.yaml
steps:
  - name: local
    module: debug
    config:
      message: hi
`
	presentYAML := `macros:
  present:
    steps:
      - name: hi
        module: debug
`
	fsys := fstest.MapFS{
		"hosts/app.yaml":     {Data: []byte(callerYAML)},
		"hosts/present.yaml": {Data: []byte(presentYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1)
	d := res.Diagnostics[0]
	require.NotNil(t, d.Location)
	assert.Equal(t, "hosts/app.yaml", d.Location.File)
	assert.Equal(t, 9, d.Location.Line)
	assert.Contains(t, d.Message, "failed to read imported macro file './missing.yaml'")
}

func TestImportMacros_NullMacroBodyReportsKeyLocation(t *testing.T) {
	callerYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: null-macro
  version: "1.0.0"
targets: [localhost]
import_macros:
  - ../lib/macros.yaml
steps:
  - name: local
    module: debug
`
	libYAML := `apiVersion: anthesis/v1
macros:
  missing_steps:
`
	fsys := fstest.MapFS{
		"hosts/app.yaml":  {Data: []byte(callerYAML)},
		"lib/macros.yaml": {Data: []byte(libYAML)},
	}
	res := ParseBytes([]byte(callerYAML), ParseOptions{
		SourceName: "hosts/app.yaml",
		ImportFS:   fsys,
	})
	assert.False(t, res.Valid())
	require.Len(t, res.Diagnostics, 1, "diagnostics: %+v", res.Diagnostics)
	d := res.Diagnostics[0]
	require.NotNil(t, d.Location)
	assert.Equal(t, "lib/macros.yaml", d.Location.File)
	assert.Equal(t, 3, d.Location.Line)
	assert.Equal(t, 3, d.Location.Column)
	assert.Contains(t, d.Message, "macro 'missing_steps' has no steps defined")
}
