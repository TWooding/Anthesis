package diagnostic

import (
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

func TestModuleErrors(t *testing.T) {
	diag := ModuleNotFoundError("nonexistent", "test-step", []string{"debug", "file", "package"})

	if diag.Code != ErrCodeModuleNotFound {
		t.Errorf("Expected code %s, got %s", ErrCodeModuleNotFound, diag.Code)
	}

	if len(diag.Notes) == 0 {
		t.Error("Expected at least one note")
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
