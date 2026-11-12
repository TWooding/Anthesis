package web

import (
	"strings"
	"testing"
)

func TestSanitizeAndFormatJSONRedactsNestedSecrets(t *testing.T) {
	in := map[string]any{
		"Results": []any{
			map[string]any{"Details": map[string]any{"sudo_password": "hunter2", "stdout": "ok"}},
		},
		"api_token": "abc123",
	}

	out := sanitizeAndFormatJSON(in)

	for _, secret := range []string{"hunter2", "abc123"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked: %s", secret, out)
		}
	}
	if !strings.Contains(out, `"stdout": "ok"`) {
		t.Fatalf("non-secret field lost: %s", out)
	}
}
