package logger

import (
	"errors"
	"strings"
	"testing"
)

type capturingLogger struct {
	msg      string
	field    string
	errField string
	diagText string
}

func (c *capturingLogger) Debug(msg string, keysAndValues ...any) {}
func (c *capturingLogger) Info(msg string, keysAndValues ...any) {
	c.msg = msg
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		k, _ := keysAndValues[i].(string)
		switch k {
		case "command":
			if v, ok := keysAndValues[i+1].(string); ok {
				c.field = v
			}
		case "error":
			if errVal, ok := keysAndValues[i+1].(error); ok && errVal != nil {
				c.errField = errVal.Error()
			}
		}
	}
}
func (c *capturingLogger) Warn(msg string, keysAndValues ...any)  {}
func (c *capturingLogger) Error(msg string, keysAndValues ...any) {}
func (c *capturingLogger) Fatal(msg string, keysAndValues ...any) {}
func (c *capturingLogger) ErrorDiagnostic(diag Diagnostic) {
	if diag != nil {
		c.diagText = diag.Render(false) + "|" + diag.RenderSimple() + "|" + diag.Error()
	}
}
func (c *capturingLogger) PrintDiagnostic(diag Diagnostic) {
	c.ErrorDiagnostic(diag)
}

func TestRedactingLoggerMasksMessagesAndFields(t *testing.T) {
	captured := &capturingLogger{}
	l := NewRedactingLogger(captured)
	// Mirror RedactString's substring semantics.
	l.SetRedactor(func(s string) string {
		return strings.ReplaceAll(s, "SUPERSECRET123", "<redacted>")
	})

	l.Info("echo SUPERSECRET123", "command", "login with SUPERSECRET123", "count", 3)

	if captured.msg != "echo <redacted>" {
		t.Fatalf("message not redacted: %q", captured.msg)
	}
	if captured.field != "login with <redacted>" {
		t.Fatalf("field not redacted: %q", captured.field)
	}
}

func TestRedactingLoggerPassThroughUntilBound(t *testing.T) {
	captured := &capturingLogger{}
	l := NewRedactingLogger(captured)

	l.Info("echo SUPERSECRET123", "command", "login with SUPERSECRET123")

	if captured.msg != "echo SUPERSECRET123" {
		t.Fatalf("unbound logger must pass through, got: %q", captured.msg)
	}
	if captured.field != "login with SUPERSECRET123" {
		t.Fatalf("unbound logger must pass fields through, got: %q", captured.field)
	}
}

func TestRedactingLoggerNilRedactorResets(t *testing.T) {
	captured := &capturingLogger{}
	l := NewRedactingLogger(captured)
	l.SetRedactor(func(s string) string { return "MASKED" })
	l.SetRedactor(nil)

	l.Info("raw")
	if captured.msg != "raw" {
		t.Fatalf("nil redactor must reset to pass-through, got: %q", captured.msg)
	}
}

type stubDiagnostic struct{ text string }

func (d stubDiagnostic) Render(useColor bool) string { return "render:" + d.text }
func (d stubDiagnostic) RenderSimple() string        { return "simple:" + d.text }
func (d stubDiagnostic) Error() string               { return "err:" + d.text }

func TestRedactingLoggerMasksDiagnosticsAndErrorFields(t *testing.T) {
	captured := &capturingLogger{}
	l := NewRedactingLogger(captured)
	l.SetRedactor(func(s string) string {
		return strings.ReplaceAll(s, "SUPERSECRET123", "<redacted:pat>")
	})

	l.Info("step failed", "error", errors.New("stderr: SUPERSECRET123"))
	if captured.errField != "stderr: <redacted:pat>" {
		t.Fatalf("error field not redacted: %q", captured.errField)
	}

	l.ErrorDiagnostic(stubDiagnostic{text: "leaked SUPERSECRET123"})
	if strings.Contains(captured.diagText, "SUPERSECRET123") {
		t.Fatalf("diagnostic not redacted: %q", captured.diagText)
	}
	if !strings.Contains(captured.diagText, "<redacted:pat>") {
		t.Fatalf("diagnostic missing redaction placeholder: %q", captured.diagText)
	}
}
