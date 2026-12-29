package playbook

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
