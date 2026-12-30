package playbook

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/twooding/anthesis/internal/module"
)

type fuzzStubModule struct {
	name string
}

func (m *fuzzStubModule) Name() string { return m.name }
func (m *fuzzStubModule) Apply(context.Context, any) (*module.ApplyResult, error) {
	return nil, nil
}
func (m *fuzzStubModule) Plan(context.Context, any) (*module.PlanResult, error) {
	return nil, nil
}
func (m *fuzzStubModule) Validate(any) error { return nil }
func (m *fuzzStubModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{Fields: []string{"message"}}
}

// FuzzParseBytes exercises the full YAML parser, static validator, macro
// expansion, and import resolution against arbitrary input.
func FuzzParseBytes(f *testing.F) {
	registry := module.NewRegistry()
	if err := registry.Register("debug", &fuzzStubModule{name: "debug"}); err != nil {
		f.Fatalf("register debug module: %v", err)
	}

	importFS := fstest.MapFS{
		"macros/common.yaml": &fstest.MapFile{Data: []byte(`apiVersion: anthesis/v1
kind: Playbook
macros:
  ping:
    steps:
      - name: ping
        module: debug
        config:
          message: pong
`)},
	}

	seeds := []struct {
		data                []byte
		allowMissingTargets bool
		useImportFS         bool
	}{
		{data: []byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: fuzz
  version: "1.0.0"
targets:
  - localhost
steps:
  - name: echo
    module: debug
    config:
      message: hello
`)},
		{data: []byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: missing-targets
  version: "1.0.0"
steps:
  - module: debug
`), allowMissingTargets: true},
		{data: []byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv
hosts:
  - hostname: web1
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: macros-and-loops
  version: "1.0.0"
vars:
  items: [a, b]
  anchor: &shared
    x: 1
  alias: *shared
targets:
  - web-01
macros:
  greet:
    params: [who]
    expose: [greeting]
    steps:
      - name: "say {{ who }}"
        module: debug
        register: greeting
        config:
          message: "hello {{ who }}"
steps:
  - name: call-greet
    use: greet
    with_items:
      - alice
      - bob
    args:
      who: "{{ item }}"
  - name: looped
    module: debug
    loop:
      items: [a, b]
      label: "{{ item }}"
      index: idx
    config:
      message: "{{ item }}-{{ idx }}"
`)},
		{data: []byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: import-fuzz
  version: "1.0.0"
targets: [localhost]
import_macros:
  - macros/common.yaml
steps:
  - use: ping
`), useImportFS: true},
		{data: []byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: validation-errors
  version: "1.0.0"
  bogus: true
targets:
  - ""
  - web-01
steps:
  - name: dup
    module: debug
    bogus: 1
    when: "invalid ==="
    config:
      message: "{{ vars.x }}"
      extra: [1, 2]
  - name: dup
    use: missing
`)},
		{data: []byte("steps: [unclosed")},
		{data: []byte("   \n\t")},
		{data: []byte{0xff, 0xfe, 0x00, '{', '}'}},
	}

	for _, seed := range seeds {
		f.Add(seed.data, seed.allowMissingTargets, seed.useImportFS)
	}

	f.Fuzz(func(t *testing.T, data []byte, allowMissingTargets, useImportFS bool) {
		opts := ParseOptions{
			SourceName:          "fuzz.yaml",
			AllowMissingTargets: allowMissingTargets,
			Registry:            registry,
		}
		if useImportFS {
			opts.AllowFileImports = true
			opts.ImportFS = importFS
		}

		res := ParseBytes(data, opts)
		if res == nil {
			t.Fatal("ParseBytes returned a nil result")
		}
		if got, want := res.Valid(), res.Playbook != nil; got != want {
			t.Fatalf("Valid()=%v but Playbook!=nil is %v; diagnostics=%v", got, want, res.Diagnostics)
		}
		if got, want := res.FirstError() == nil, res.Valid(); got != want {
			t.Fatalf("FirstError()==nil is %v but Valid() is %v", got, want)
		}
		if res.Valid() {
			if len(res.Playbook.Steps) == 0 {
				t.Fatal("valid playbook has no steps")
			}
			if res.Playbook.Metadata.Name == "" || res.Playbook.Metadata.Version == "" {
				t.Fatalf("valid playbook missing metadata: %+v", res.Playbook.Metadata)
			}
		}
	})
}
