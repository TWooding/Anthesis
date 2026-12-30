package executor

import (
	"testing"

	"github.com/twooding/anthesis/internal/logger"
)

// FuzzSubstituteVariables exercises template parsing, variable lookup, default
// filters, and secret redaction against arbitrary template strings.
func FuzzSubstituteVariables(f *testing.F) {
	vs := NewVariableSubstitutor(logger.NewWithLevel("error"))
	vs.RegisterVariables(map[string]any{
		"host": map[string]any{
			"id":   "web-01",
			"tags": map[string]any{"env": "prod"},
		},
		"state": "present",
		"list":  []any{"a", "b"},
	})
	vs.RegisterSecrets(map[string]any{
		"api":      map[string]any{"token": "s3cr3t"},
		"password": "hunter2",
	})
	scope := map[string]any{"item": "x"}

	seeds := []string{
		"",
		"plain text",
		"{{ state }}",
		"{{ host.id }}",
		"web-{{ host.tags.env }}",
		"{{ missing }}",
		"{{ missing | default('fallback') }}",
		"{{ missing | default(true) }}",
		"{{ missing | default(42) }}",
		"{{ state | default('fallback') }}",
		"{{ host.tags.env | default('dev') }}",
		"{{ secrets.api.token }}",
		"{{ secrets }}",
		"{{ item }}",
		"prefix {{ state",
		"{{}}",
		"{{ | default() }}",
		"{{ state | unsupported('x') }}",
		"${SHELL_VAR}",
		"{{ list }}",
		"{{ host.missing }}",
		"{{ host.id }}{{ state }}{{ secrets.password }}",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		if _, err := vs.SubstituteText(text, scope, false); err != nil {
			_ = err
		}
		if _, err := vs.SubstituteAny(text, scope, true); err != nil {
			_ = err
		}
		if _, _, _, err := ParseDefaultFilter(text); err != nil {
			_ = err
		}
		_ = vs.RedactString(text)
	})
}
