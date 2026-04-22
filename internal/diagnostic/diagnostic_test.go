package diagnostic

import (
	"fmt"
	"testing"
)

func TestDiagnosticRendering(t *testing.T) {
	// Test basic error rendering
	diag := NewError("E001", "test error message").
		WithLocation(Location{File: "test.yaml", Line: 5, Column: 10}).
		WithHelp("Fix the test error").
		WithNote("This is a test note")

	// Render with color
	output := diag.Render(true)
	if output == "" {
		t.Error("Expected non-empty output")
	}

	// Render without color
	outputNoColor := diag.Render(false)
	if outputNoColor == "" {
		t.Error("Expected non-empty output without color")
	}
}

func TestPlaybookErrors(t *testing.T) {
	source := `apiVersion: anthesis/v2
kind: Playbook
metadata:
  name: test`

	diag := PlaybookInvalidAPIVersionError("test.yaml", "anthesis/v2", 1, source)

	if diag.Code != ErrCodePlaybookInvalidAPIVersion {
		t.Errorf("Expected code %s, got %s", ErrCodePlaybookInvalidAPIVersion, diag.Code)
	}

	if diag.Severity != SeverityError {
		t.Errorf("Expected severity Error, got %s", diag.Severity)
	}

	if diag.Help == "" {
		t.Error("Expected help text")
	}
}

func TestPlaybookExecutionFailedError(t *testing.T) {
	diag := PlaybookExecutionFailedError("child-playbook", "host1", fmt.Errorf("module failure"))

	if diag.Code != ErrCodePlaybookExecutionFailed {
		t.Errorf("Expected code %s, got %s", ErrCodePlaybookExecutionFailed, diag.Code)
	}

	if !contains(diag.Message, "child-playbook") {
		t.Errorf("Expected playbook name in message, got %s", diag.Message)
	}

	if !contains(diag.Message, "host1") {
		t.Errorf("Expected host id in message, got %s", diag.Message)
	}
}

func TestModuleErrors(t *testing.T) {
	diag := ModuleNotFoundError("nonexistent", "test-step", []string{"debug", "file", "package"})

	if diag.Code != ErrCodeModuleNotFound {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleNotFound, diag.Code)
	}

	if len(diag.Notes) == 0 {
		t.Error("Expected at least one note")
	}
}

func TestModuleUnsupportedFieldsError(t *testing.T) {
	diag := ModuleUnsupportedFieldsError("shell", []string{"creates", "commnd"}, []string{"command", "shell", "chdir"})

	if diag.Code != ErrCodeModuleConfig {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleConfig, diag.Code)
	}

	if diag.Help == "" {
		t.Error("Expected help text")
	}

	if len(diag.SuggestedFixes) == 0 {
		t.Error("Expected suggested fix for close match")
	}
}

func TestConnectionErrors(t *testing.T) {
	diag := ConnectionAuthError("test-host", "ssh_key")

	if diag.Code != ErrCodeConnectionAuth {
		t.Errorf("Expected code %s, got %s", ErrCodeConnectionAuth, diag.Code)
	}

	if diag.Help == "" {
		t.Error("Expected help text")
	}
}

func TestErrorInterface(t *testing.T) {
	diag := NewError("TEST", "test error")

	// Should implement error interface
	var err error = diag
	if err.Error() != "test error" {
		t.Errorf("Expected 'test error', got '%s'", err.Error())
	}
}

func TestRenderSimple(t *testing.T) {
	diag := NewError("E001", "simple test").
		WithLocation(Location{File: "file.yaml", Line: 10, Column: 5})

	simple := diag.RenderSimple()
	if simple == "" {
		t.Error("Expected non-empty simple render")
	}

	// Should contain error code
	if !contains(simple, "E001") {
		t.Error("Expected error code in simple render")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) &&
		(s == substr || len(s) > len(substr) && findSubstring(s, substr))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestEnhancedDiagnosticFeatures(t *testing.T) {
	// Test suggested fixes
	diag := NewError("E100", "test error").
		WithSuggestedFix("Try fixing with option A").
		WithSuggestedFix("Or try option B")

	if len(diag.SuggestedFixes) != 2 {
		t.Errorf("Expected 2 suggested fixes, got %d", len(diag.SuggestedFixes))
	}

	// Test similar issues
	diag.WithSimilarIssue("Common mistake: typo in field name")
	if len(diag.SimilarIssues) != 1 {
		t.Errorf("Expected 1 similar issue, got %d", len(diag.SimilarIssues))
	}

	// Test debug info
	diag.WithDebugInfo("module", "test").WithDebugInfo("host", "localhost")
	if len(diag.DebugInfo) != 2 {
		t.Errorf("Expected 2 debug info entries, got %d", len(diag.DebugInfo))
	}

	// Test related errors
	diag.WithRelatedError("E101").WithRelatedError("E102")
	if len(diag.RelatedErrors) != 2 {
		t.Errorf("Expected 2 related errors, got %d", len(diag.RelatedErrors))
	}

	// Test verbose rendering
	output := diag.RenderWithVerbose(false, true)
	if !contains(output, "debug info") {
		t.Error("Expected debug info in verbose output")
	}
}

func TestMigrationHelpers(t *testing.T) {
	// Test package single config error
	diag := PackageSingleConfigError("package", "install-nginx")
	if diag.Code != ErrCodeModuleDeprecated {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleDeprecated, diag.Code)
	}
	if len(diag.SuggestedFixes) == 0 {
		t.Error("Expected suggested fix for migration")
	}

	// Test file source parameter error
	diag2 := FileSourceParameterError("deploy-file")
	if len(diag2.SuggestedFixes) == 0 {
		t.Error("Expected suggested fix for file module migration")
	}

	// Test step target field error
	diag3 := StepTargetFieldError("my-step")
	if len(diag3.SuggestedFixes) == 0 {
		t.Error("Expected suggested fix for target field migration")
	}

	// Test register variable access error
	diag4 := RegisterVariableAccessError("result", "{{ result }}")
	if len(diag4.SuggestedFixes) < 3 {
		t.Error("Expected multiple suggested fixes for variable access")
	}
}

func TestEnhancedConnectionError(t *testing.T) {
	diag := ConnectionFailedError("test-host", "ssh", nil)

	if len(diag.SuggestedFixes) == 0 {
		t.Error("Expected suggested fixes")
	}

	if len(diag.SimilarIssues) == 0 {
		t.Error("Expected similar issues")
	}

	if len(diag.RelatedErrors) == 0 {
		t.Error("Expected related errors")
	}

	if len(diag.DebugInfo) == 0 {
		t.Error("Expected debug info")
	}
}
func TestFuzzyModuleSuggestions(t *testing.T) {
	availableModules := []string{"debug", "file", "package", "service", "shell", "transfer"}

	tests := []struct {
		typo     string
		expected []string
	}{
		{"fle", []string{"file"}},
		{"debg", []string{"debug"}},
		{"pakage", []string{"package"}},
		{"servce", []string{"service"}},
		{"copy", []string{}}, // No close match
		{"transfe", []string{"transfer"}},
	}

	for _, tt := range tests {
		t.Run(tt.typo, func(t *testing.T) {
			diag := ModuleNotFoundError(tt.typo, "test-step", availableModules)

			// Check that suggested fixes contain the expected modules
			if len(tt.expected) > 0 {
				if len(diag.SuggestedFixes) == 0 {
					t.Errorf("Expected suggestions for '%s', got none", tt.typo)
				}

				// Verify at least one expected module is suggested
				found := false
				for _, fix := range diag.SuggestedFixes {
					for _, exp := range tt.expected {
						if contains(fix, exp) {
							found = true
							break
						}
					}
				}

				if !found {
					t.Errorf("Expected suggestion containing '%v' for typo '%s', got: %v",
						tt.expected, tt.typo, diag.SuggestedFixes)
				}
			}
		})
	}
}
