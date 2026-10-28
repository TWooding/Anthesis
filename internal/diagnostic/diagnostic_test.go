package diagnostic

import (
	"errors"
	"fmt"
	"io"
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

func TestModuleValidationAndConfigurationErrors(t *testing.T) {
	validation := ModuleValidationError("file", "configuration must be a map")
	if validation.Code != ErrCodeModuleValidation {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleValidation, validation.Code)
	}
	if !contains(validation.Message, "file") || !contains(validation.Message, "validation failed") {
		t.Errorf("Unexpected message: %s", validation.Message)
	}

	missing := ModuleMissingFieldError("file", "path", "file operation")
	if missing.Code != ErrCodeModuleMissingField {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleMissingField, missing.Code)
	}
	if !contains(missing.Notes[0], "file operation") {
		t.Errorf("Expected step context in note, got %v", missing.Notes)
	}

	invalidState := ModuleInvalidStateError("package", "install", []string{"present", "absent", "latest"})
	if invalidState.Code != ErrCodeModuleInvalidState {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleInvalidState, invalidState.Code)
	}
	if !contains(invalidState.Help, "present") || !contains(invalidState.Help, "latest") {
		t.Errorf("Expected valid states in help text, got %s", invalidState.Help)
	}
}

func TestVariableAndConditionErrors(t *testing.T) {
	notFound := VariableNotFoundError("result", "condition evaluation")
	if notFound.Code != ErrCodeVariableNotFound {
		t.Errorf("Expected code %s, got %s", ErrCodeVariableNotFound, notFound.Code)
	}
	if !contains(notFound.Help, "register") {
		t.Errorf("Expected variable help text, got %s", notFound.Help)
	}

	invalidType := VariableInvalidTypeError("myvar", "map/object", "string", "variable substitution")
	if invalidType.Code != ErrCodeVariableInvalidType {
		t.Errorf("Expected code %s, got %s", ErrCodeVariableInvalidType, invalidType.Code)
	}
	if len(invalidType.Notes) != 3 {
		t.Errorf("Expected 3 notes for context/expected/actual types, got %d", len(invalidType.Notes))
	}
	if !contains(invalidType.Notes[1], "Expected") || !contains(invalidType.Notes[2], "Actual") {
		t.Errorf("Expected type details in notes, got %v", invalidType.Notes)
	}

	fieldNotFound := VariableFieldNotFoundError("result", "stdout", "variable substitution", []string{"stdout", "stderr", "exit_code"})
	if fieldNotFound.Code != ErrCodeVariableNotFound {
		t.Errorf("Expected code %s, got %s", ErrCodeVariableNotFound, fieldNotFound.Code)
	}
	availableFound := false
	for _, note := range fieldNotFound.Notes {
		if contains(note, "Available fields") {
			availableFound = true
		}
	}
	if !availableFound {
		t.Errorf("Expected available fields note, got %v", fieldNotFound.Notes)
	}

	syntax := ConditionSyntaxError("facts.os ==", fmt.Errorf("unexpected end of expression"))
	if syntax.Code != ErrCodeConditionInvalid {
		t.Errorf("Expected code %s, got %s", ErrCodeConditionInvalid, syntax.Code)
	}
	if !contains(syntax.Message, "invalid condition syntax") {
		t.Errorf("Unexpected syntax error message: %s", syntax.Message)
	}

	evaluation := ConditionEvaluationError("facts.os == 'linux'", fmt.Errorf("undefined variable 'facts.os'"))
	if evaluation.Code != ErrCodeConditionEvaluation {
		t.Errorf("Expected code %s, got %s", ErrCodeConditionEvaluation, evaluation.Code)
	}
	if len(evaluation.Notes) == 0 || !contains(evaluation.Notes[0], "Error:") {
		t.Errorf("Expected error note in condition evaluation diagnostic, got %v", evaluation.Notes)
	}
}

func TestDiagnosticEdgeCases(t *testing.T) {
	// Empty module list should not panic and should produce no suggestions
	noModules := ModuleNotFoundError("unknown", "", nil)
	if noModules.Code != ErrCodeModuleNotFound {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleNotFound, noModules.Code)
	}
	if len(noModules.SuggestedFixes) != 0 {
		t.Errorf("Expected no suggested fixes for empty available modules, got %v", noModules.SuggestedFixes)
	}

	// Unsupported fields error with no supported fields should still build help text
	noSupported := ModuleUnsupportedFieldsError("shell", []string{"creates"}, []string{})
	if noSupported.Code != ErrCodeModuleConfig {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleConfig, noSupported.Code)
	}
	if !contains(noSupported.Help, "Supported fields") {
		t.Errorf("Expected supported fields hint, got %s", noSupported.Help)
	}

	// Variable field not found with no available fields should still provide help
	missingField := VariableFieldNotFoundError("result", "stdout", "", nil)
	if missingField.Code != ErrCodeVariableNotFound {
		t.Errorf("Expected code %s, got %s", ErrCodeVariableNotFound, missingField.Code)
	}
	if missingField.Help == "" {
		t.Error("Expected help text for field not found error")
	}

	// Condition errors should tolerate nil underlying errors
	nilSyntax := ConditionSyntaxError("facts.os ==", nil)
	if nilSyntax.Code != ErrCodeConditionInvalid {
		t.Errorf("Expected code %s, got %s", ErrCodeConditionInvalid, nilSyntax.Code)
	}
	if len(nilSyntax.Notes) == 0 || !contains(nilSyntax.Notes[1], "Error:") {
		t.Errorf("Expected error note even when err is nil, got %v", nilSyntax.Notes)
	}

	nilEvaluation := ConditionEvaluationError("facts.os == 'linux'", nil)
	if nilEvaluation.Code != ErrCodeConditionEvaluation {
		t.Errorf("Expected code %s, got %s", ErrCodeConditionEvaluation, nilEvaluation.Code)
	}
	if len(nilEvaluation.Notes) == 0 || !contains(nilEvaluation.Notes[0], "Error:") {
		t.Errorf("Expected error note even when err is nil, got %v", nilEvaluation.Notes)
	}

	// Variable invalid type with empty expected/actual type labels still records notes
	emptyTypes := VariableInvalidTypeError("x", "", "", "substitution")
	if emptyTypes.Code != ErrCodeVariableInvalidType {
		t.Errorf("Expected code %s, got %s", ErrCodeVariableInvalidType, emptyTypes.Code)
	}
	if len(emptyTypes.Notes) != 3 {
		t.Errorf("Expected 3 notes for empty type values, got %d", len(emptyTypes.Notes))
	}
}

func TestMissingDiagnosticBuilders(t *testing.T) {
	playbookValidation := PlaybookValidationError("playbook.yaml", "duplicate step name", "source")
	if playbookValidation.Code != ErrCodePlaybookValidation {
		t.Errorf("Expected code %s, got %s", ErrCodePlaybookValidation, playbookValidation.Code)
	}
	if !contains(playbookValidation.Message, "duplicate step name") {
		t.Errorf("Unexpected playbook validation message: %s", playbookValidation.Message)
	}

	emptyTarget := PlaybookEmptyTargetError("playbook.yaml", 2, "source")
	if emptyTarget.Code != ErrCodePlaybookEmptyTarget {
		t.Errorf("Expected code %s, got %s", ErrCodePlaybookEmptyTarget, emptyTarget.Code)
	}
	if !contains(emptyTarget.Message, "target[2] cannot be empty") {
		t.Errorf("Unexpected empty target message: %s", emptyTarget.Message)
	}

	inventoryValidation := InventoryValidationError("inventory.yaml", "inventory metadata.name is required", "source")
	if inventoryValidation.Code != ErrCodeInventoryValidation {
		t.Errorf("Expected code %s, got %s", ErrCodeInventoryValidation, inventoryValidation.Code)
	}

	inventoryGroup := InventoryInvalidGroupError("prod", "web", "source")
	if inventoryGroup.Code != ErrCodeInventoryInvalidGroup {
		t.Errorf("Expected code %s, got %s", ErrCodeInventoryInvalidGroup, inventoryGroup.Code)
	}
	if !contains(inventoryGroup.Message, "group 'web' not found") {
		t.Errorf("Unexpected inventory invalid group message: %s", inventoryGroup.Message)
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
	diag := ConnectionAuthError("test-host", "ssh_key", fmt.Errorf("authentication failed"))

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

type authFailureError struct{ msg string }

func (a authFailureError) Error() string { return a.msg }

func TestUnwrapCause(t *testing.T) {
	// Builders that take an error must preserve it as the diagnostic's cause.
	if !errors.Is(SystemError("read failed", io.EOF), io.EOF) {
		t.Error("expected errors.Is(SystemError, io.EOF) to be true")
	}
	if !errors.Is(ConfigError("read failed", io.EOF), io.EOF) {
		t.Error("expected errors.Is(ConfigError, io.EOF) to be true")
	}
	if !errors.Is(ExecutionFailedError("file", "host1", io.ErrUnexpectedEOF), io.ErrUnexpectedEOF) {
		t.Error("expected errors.Is(ExecutionFailedError, io.ErrUnexpectedEOF) to be true")
	}

	// The cause must remain reachable when the diagnostic is wrapped again.
	wrapped := fmt.Errorf("playbook failed: %w", PlaybookExecutionFailedError("child", "host1", io.EOF))
	if !errors.Is(wrapped, io.EOF) {
		t.Error("expected errors.Is through a wrapped diagnostic to be true")
	}

	// Builders without an error parameter must not match unrelated sentinels.
	if errors.Is(ModuleNotFoundError("shell", "step1", nil), io.EOF) {
		t.Error("expected errors.Is on a causeless diagnostic to be false")
	}
	if errors.Is(NewError("E001", "no cause"), io.EOF) {
		t.Error("expected errors.Is on NewError to be false")
	}

	// Unwrap must be nil when no cause was recorded.
	if err := NewError("E001", "no cause").Unwrap(); err != nil {
		t.Errorf("expected Unwrap() to be nil, got %v", err)
	}
	if err := SystemError("no cause", nil).Unwrap(); err != nil {
		t.Errorf("expected Unwrap() to be nil for nil cause, got %v", err)
	}

	// A typed error must be recoverable with errors.As through a builder.
	cause := authFailureError{"permission denied"}
	diag := ConnectionAuthError("host1", "password", cause)

	var got authFailureError
	if !errors.As(diag, &got) {
		t.Fatal("expected errors.As to recover the typed cause")
	}
	if got.msg != cause.msg {
		t.Errorf("expected recovered cause %q, got %q", cause.msg, got.msg)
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
