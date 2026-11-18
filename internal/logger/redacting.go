package logger

import "sync/atomic"

// RedactingLogger wraps a Logger and masks registered secret values in every
// message and string field before they reach the underlying sink. Modules,
// connectors and the executor log through it, so no call site needs to
// remember to redact.
//
// The active masking function is bound after the executor exists (its
// variable substitutor owns the secret registry); until then the logger is a
// pass-through.
type RedactingLogger struct {
	inner    Logger
	redactor atomic.Value // func(string) string
}

// NewRedactingLogger wraps inner with a pass-through redaction layer; call
// SetRedactor once the substitutor that owns the secret values exists.
func NewRedactingLogger(inner Logger) *RedactingLogger {
	l := &RedactingLogger{inner: inner}
	l.redactor.Store(identityRedactor)
	return l
}

// SetRedactor binds the active masking function. A nil function resets to the
// pass-through.
func (l *RedactingLogger) SetRedactor(fn func(string) string) {
	if fn == nil {
		fn = identityRedactor
	}
	l.redactor.Store(fn)
}

func (l *RedactingLogger) redact(s string) string {
	if fn, ok := l.redactor.Load().(func(string) string); ok && fn != nil {
		return fn(s)
	}
	return s
}

func (l *RedactingLogger) redactFields(keysAndValues []any) []any {
	out := make([]any, len(keysAndValues))
	copy(out, keysAndValues)
	for i := 1; i < len(out); i += 2 {
		switch v := out[i].(type) {
		case string:
			out[i] = l.redact(v)
		case error:
			if v != nil {
				out[i] = redactedError{msg: l.redact(v.Error())}
			}
		}
	}
	return out
}

type redactedError struct{ msg string }

func (e redactedError) Error() string { return e.msg }

func (l *RedactingLogger) Debug(msg string, keysAndValues ...any) {
	l.inner.Debug(l.redact(msg), l.redactFields(keysAndValues)...)
}

func (l *RedactingLogger) Info(msg string, keysAndValues ...any) {
	l.inner.Info(l.redact(msg), l.redactFields(keysAndValues)...)
}

func (l *RedactingLogger) Warn(msg string, keysAndValues ...any) {
	l.inner.Warn(l.redact(msg), l.redactFields(keysAndValues)...)
}

func (l *RedactingLogger) Error(msg string, keysAndValues ...any) {
	l.inner.Error(l.redact(msg), l.redactFields(keysAndValues)...)
}

func (l *RedactingLogger) Fatal(msg string, keysAndValues ...any) {
	l.inner.Fatal(l.redact(msg), l.redactFields(keysAndValues)...)
}

func (l *RedactingLogger) ErrorDiagnostic(diag Diagnostic) {
	if diag == nil {
		return
	}
	l.inner.ErrorDiagnostic(redactingDiagnostic{inner: diag, redact: l.redact})
}

func (l *RedactingLogger) PrintDiagnostic(diag Diagnostic) {
	if diag == nil {
		return
	}
	l.inner.PrintDiagnostic(redactingDiagnostic{inner: diag, redact: l.redact})
}

type redactingDiagnostic struct {
	inner  Diagnostic
	redact func(string) string
}

func (d redactingDiagnostic) Render(useColor bool) string {
	return d.redact(d.inner.Render(useColor))
}

func (d redactingDiagnostic) RenderSimple() string {
	return d.redact(d.inner.RenderSimple())
}

func (d redactingDiagnostic) Error() string {
	return d.redact(d.inner.Error())
}

func identityRedactor(s string) string { return s }
