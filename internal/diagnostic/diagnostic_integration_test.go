package diagnostic_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/module/builtin"
	"github.com/twooding/anthesis/internal/playbook"
)

func TestPlaybookDiagnosticsFromActualParsing(t *testing.T) {
	tests := []struct {
		name     string
		yaml     string
		wantCode string
		wantText string
	}{
		{
			name: "invalid apiVersion",
			yaml: `apiVersion: anthesis/v2
kind: Playbook
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"`,
			wantCode: diagnostic.ErrCodePlaybookInvalidAPIVersion,
			wantText: "unsupported apiVersion",
		},
		{
			name: "invalid kind",
			yaml: `apiVersion: anthesis/v1
kind: InvalidKind
metadata:
  name: test-playbook
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"`,
			wantCode: diagnostic.ErrCodePlaybookInvalidKind,
			wantText: "invalid kind",
		},
		{
			name: "missing metadata name",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  version: "1.0.0"
targets:
  - localhost
steps:
  - module: debug
    config:
      message: "test"`,
			wantCode: diagnostic.ErrCodePlaybookMissingField,
			wantText: "required field 'metadata.name' is missing",
		},
		{
			name: "invalid yaml",
			yaml: `apiVersion: anthesis/v1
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
      invalid_yaml: [unclosed bracket`,
			wantCode: diagnostic.ErrCodePlaybookParse,
			wantText: "failed to parse playbook YAML",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := playbook.LoadFromBytes([]byte(tt.yaml))
			if err == nil {
				t.Fatal("expected error")
			}

			var diag *diagnostic.Diagnostic
			if !errors.As(err, &diag) {
				t.Fatalf("expected diagnostic error, got %T: %v", err, err)
			}

			if diag.Code != tt.wantCode {
				t.Errorf("expected code %s, got %s", tt.wantCode, diag.Code)
			}
			if !strings.Contains(diag.Message, tt.wantText) {
				t.Errorf("expected message to contain %q, got %q", tt.wantText, diag.Message)
			}
		})
	}
}

func newTestInventoryManager(t *testing.T) *inventory.MultiInventoryManager {
	invMgr := inventory.NewMultiInventoryManager(logger.New())
	cfg := &inventory.InventoryConfig{
		APIVersion: "anthesis/v1",
		Kind:       "Inventory",
		Metadata: inventory.Metadata{
			Name:    "local",
			Version: "1.0.0",
		},
		Hosts: []inventory.Host{{
			ID:            "local",
			Address:       "127.0.0.1",
			ConnectorType: string(connector.ConnectionTypeLocal),
		}},
	}

	if err := invMgr.AddInventoryConfig(cfg); err != nil {
		t.Fatalf("failed to add inventory config: %v", err)
	}
	return invMgr
}

func newTestExecutor(t *testing.T, invMgr *inventory.MultiInventoryManager) *executor.Executor {
	registry := module.NewRegistry()
	log := logger.New()
	if err := registry.Register("debug", builtin.NewDebugModule(nil, log)); err != nil {
		t.Fatalf("failed to register debug module: %v", err)
	}
	if err := registry.Register("file", builtin.NewFileModule(nil, log)); err != nil {
		t.Fatalf("failed to register file module: %v", err)
	}
	return executor.New(log, invMgr, registry, nil, 1, false)
}

func TestExampleErrorFiles(t *testing.T) {
	tests := []struct {
		name  string
		yaml  string
		check func(*testing.T, *playbook.Playbook, *executor.Executor, error)
	}{
		{
			name: "invalid api version",
			yaml: `apiVersion: anthesis/v2
kind: Playbook
metadata:
  name: invalid-version-example
  version: "1.0.0"
  description: This playbook has an invalid API version to demonstrate error E004

targets:
  - local

steps:
  - name: test-step
    module: debug
    config:
      message: "This won't execute due to invalid API version"`,
			check: func(t *testing.T, _ *playbook.Playbook, _ *executor.Executor, err error) {
				var diag *diagnostic.Diagnostic
				if !errors.As(err, &diag) {
					t.Fatalf("expected diagnostic error, got %T: %v", err, err)
				}
				if diag.Code != diagnostic.ErrCodePlaybookInvalidAPIVersion {
					t.Fatalf("expected code %s, got %s", diagnostic.ErrCodePlaybookInvalidAPIVersion, diag.Code)
				}
			},
		},
		{
			name: "malformed yaml",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: malformed-yaml-example
  version: "1.0.0"

targets:
  - local

steps:
  - name: test-step
    module: debug
    config:
      message: "Missing closing quote`,
			check: func(t *testing.T, _ *playbook.Playbook, _ *executor.Executor, err error) {
				var diag *diagnostic.Diagnostic
				if !errors.As(err, &diag) {
					t.Fatalf("expected diagnostic parse error, got %T: %v", err, err)
				}
				if diag.Code != diagnostic.ErrCodePlaybookParse {
					t.Fatalf("expected code %s, got %s", diagnostic.ErrCodePlaybookParse, diag.Code)
				}
			},
		},
		{
			name: "missing fields",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: missing-fields-example
  # Missing version field - will trigger error E003

targets:
  - local

steps:
  - name: test-step
    module: debug
    config:
      message: "This won't execute due to missing version"`,
			check: func(t *testing.T, _ *playbook.Playbook, _ *executor.Executor, err error) {
				var diag *diagnostic.Diagnostic
				if !errors.As(err, &diag) {
					t.Fatalf("expected diagnostic missing field error, got %T: %v", err, err)
				}
				if diag.Code != diagnostic.ErrCodePlaybookMissingField {
					t.Fatalf("expected code %s, got %s", diagnostic.ErrCodePlaybookMissingField, diag.Code)
				}
			},
		},
		{
			name: "invalid targets",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: invalid-targets-test
  version: "1.0.0"
  description: "Test playbook with invalid targets to validate error handling"

# These targets don't exist and should trigger a proper diagnostic error
targets:
  - nonexistent-inventory
  - fake-group
  - invalid-host

steps:
  - name: test-debug
    module: debug
    config:
      message: "This should never run because targets are invalid"`,
			check: func(t *testing.T, _ *playbook.Playbook, _ *executor.Executor, err error) {
				var diag *diagnostic.Diagnostic
				if !errors.As(err, &diag) {
					t.Fatalf("expected diagnostic invalid targets error, got %T: %v", err, err)
				}
				if diag.Code != diagnostic.ErrCodePlaybookInvalidTargets {
					t.Fatalf("expected code %s, got %s", diagnostic.ErrCodePlaybookInvalidTargets, diag.Code)
				}
			},
		},
		{
			name: "invalid targets mixed",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: invalid-targets-mixed-test
  version: "1.0.0"
  description: "Test playbook with mix of valid and invalid targets"

# Mix of valid and invalid targets
targets:
  - localhost  # This should be valid
  - nonexistent-group  # This should fail
  - fake-inventory  # This should fail

steps:
  - name: test-debug
    module: debug
    config:
      message: "Testing mixed targets"`,
			check: func(t *testing.T, _ *playbook.Playbook, _ *executor.Executor, err error) {
				var diag *diagnostic.Diagnostic
				if !errors.As(err, &diag) {
					t.Fatalf("expected diagnostic invalid targets error, got %T: %v", err, err)
				}
				if diag.Code != diagnostic.ErrCodePlaybookInvalidTargets {
					t.Fatalf("expected code %s, got %s", diagnostic.ErrCodePlaybookInvalidTargets, diag.Code)
				}
			},
		},
		{
			name: "invalid module",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: invalid-module-example
  version: "1.0.0"
  description: This playbook references a non-existent module to demonstrate error E100

targets:
  - local

steps:
  - name: install-package
    module: packag  # Typo: should be 'package'
    config:
      name: nginx
      state: present`,
			check: func(t *testing.T, _ *playbook.Playbook, _ *executor.Executor, err error) {
				var diag *diagnostic.Diagnostic
				if !errors.As(err, &diag) {
					t.Fatalf("expected diagnostic module not found error, got %T: %v", err, err)
				}
				if diag.Code != diagnostic.ErrCodeModuleNotFound {
					t.Fatalf("expected code %s, got %s", diagnostic.ErrCodeModuleNotFound, diag.Code)
				}
			},
		},
		{
			name: "invalid state",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: invalid-state-example
  version: "1.0.0"
  description: This playbook uses an invalid state value to demonstrate error E103

targets:
  - local

steps:
  - name: create-file
    module: file
    config:
      path: /tmp/test.txt
      state: installed  # Invalid: should be 'present', 'absent', 'directory', or 'file'`,
			check: func(t *testing.T, _ *playbook.Playbook, _ *executor.Executor, err error) {
				if err != nil {
					t.Fatalf("expected plan to proceed, got err: %v", err)
				}
			},
		},
	}

	invMgr := newTestInventoryManager(t)
	exec := newTestExecutor(t, invMgr)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pb, loadErr := playbook.LoadFromBytes([]byte(tt.yaml))

			if tt.name == "invalid api version" || tt.name == "malformed yaml" || tt.name == "missing fields" {
				if loadErr == nil {
					t.Fatal("expected playbook loading error")
				}
				tt.check(t, nil, exec, loadErr)
				return
			}

			if loadErr != nil {
				t.Fatalf("unexpected load error for test %s: %v", tt.name, loadErr)
			}

			if tt.name == "invalid targets" || tt.name == "invalid targets mixed" {
				resolver := executor.NewTargetResolver(invMgr, logger.New(), false)
				_, err := resolver.Resolve(pb)
				tt.check(t, pb, exec, err)
				return
			}

			if tt.name == "invalid module" {
				_, err := exec.Plan(nil, pb)
				tt.check(t, pb, exec, err)
				return
			}

			if tt.name == "invalid state" {
				plan, err := exec.Plan(nil, pb)
				if err != nil {
					t.Fatalf("expected plan to proceed, got error: %v", err)
				}
				if len(plan.Modules) == 0 {
					t.Fatal("expected at least one module plan")
				}
				hostPlan, ok := plan.Modules[0].HostPlans["local"]
				if !ok {
					t.Fatalf("expected host plan for local host")
				}
				if hostPlan.Error == nil {
					t.Fatal("expected host plan error for invalid state")
				}
				var diag *diagnostic.Diagnostic
				if !errors.As(hostPlan.Error, &diag) {
					t.Fatalf("expected diagnostic error in host plan, got %T: %v", hostPlan.Error, hostPlan.Error)
				}
				if diag.Code != diagnostic.ErrCodeModuleInvalidState {
					t.Fatalf("expected code %s, got %s", diagnostic.ErrCodeModuleInvalidState, diag.Code)
				}
				return
			}

			t.Fatalf("unhandled example case")
		})
	}
}

func TestConditionDiagnosticsFromActualSyntax(t *testing.T) {
	var diag *diagnostic.Diagnostic

	syntaxErr := condition.Validate("facts.os ==")
	if !errors.As(syntaxErr, &diag) {
		t.Fatalf("expected diagnostic error for invalid condition syntax, got %v", syntaxErr)
	}
	if diag.Code != diagnostic.ErrCodeConditionInvalid {
		t.Errorf("expected code %s, got %s", diagnostic.ErrCodeConditionInvalid, diag.Code)
	}
	if !strings.Contains(diag.Message, "invalid condition syntax") {
		t.Errorf("unexpected syntax error message: %s", diag.Message)
	}

	_, evalErr := condition.EvaluateWithVariables("facts.cpu_count > 'many'", map[string]interface{}{"facts": map[string]interface{}{"cpu_count": 4}})
	if evalErr == nil {
		t.Fatal("expected diagnostic error for invalid condition evaluation")
	}
	if !errors.As(evalErr, &diag) {
		t.Fatalf("expected diagnostic error for invalid condition evaluation, got %v", evalErr)
	}
	if diag.Code != diagnostic.ErrCodeConditionEvaluation {
		t.Errorf("expected code %s, got %s", diagnostic.ErrCodeConditionEvaluation, diag.Code)
	}
	if len(diag.Notes) == 0 || !strings.Contains(diag.Notes[0], "Error:") {
		t.Errorf("expected error note in condition evaluation diagnostic, got %v", diag.Notes)
	}
}
