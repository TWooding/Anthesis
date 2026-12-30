package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolveWebHost(t *testing.T) {
	tests := []struct {
		name      string
		env       string
		flagValue string
		flagSet   bool
		want      string
	}{
		{name: "default when nothing set", env: "", flagValue: "127.0.0.1", flagSet: false, want: "127.0.0.1"},
		{name: "env overrides default", env: "0.0.0.0", flagValue: "127.0.0.1", flagSet: false, want: "0.0.0.0"},
		{name: "explicit flag overrides env", env: "0.0.0.0", flagValue: "::1", flagSet: true, want: "::1"},
		{name: "explicit flag equal to default still wins over env", env: "0.0.0.0", flagValue: "127.0.0.1", flagSet: true, want: "127.0.0.1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ANTHESIS_WEB_HOST", tt.env)
			assert.Equal(t, tt.want, resolveWebHost(tt.flagValue, tt.flagSet))
		})
	}
}

func TestResolveWebPort(t *testing.T) {
	tests := []struct {
		name      string
		env       string
		flagValue string
		flagSet   bool
		want      string
	}{
		{name: "default when nothing set", env: "", flagValue: "8080", flagSet: false, want: "8080"},
		{name: "env overrides default", env: "9090", flagValue: "8080", flagSet: false, want: "9090"},
		{name: "explicit flag overrides env", env: "9090", flagValue: "3000", flagSet: true, want: "3000"},
		{name: "explicit flag equal to default still wins over env", env: "9090", flagValue: "8080", flagSet: true, want: "8080"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ANTHESIS_WEB_PORT", tt.env)
			assert.Equal(t, tt.want, resolveWebPort(tt.flagValue, tt.flagSet))
		})
	}
}
