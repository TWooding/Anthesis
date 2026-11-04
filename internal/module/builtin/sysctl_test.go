package builtin

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func TestParseSysctlConfigWithSingleEntry(t *testing.T) {
	cfgMap := map[string]interface{}{
		"name":    "vm.swappiness",
		"value":   10,
		"persist": false,
	}

	cfg, err := parseSysctlConfig(cfgMap)
	if err != nil {
		t.Fatalf("expected config parse to succeed, got error: %v", err)
	}

	if got := cfg.Params["vm.swappiness"]; got != "10" {
		t.Fatalf("expected vm.swappiness value 10, got %q", got)
	}

	if cfg.Persist {
		t.Fatalf("expected persist=false")
	}
}

func TestParseSysctlConfigWithParamsMap(t *testing.T) {
	cfgMap := map[string]interface{}{
		"params": map[string]interface{}{
			"net.ipv4.ip_forward": float64(0),
			"kernel.panic":        "10",
		},
		"reload": true,
	}

	cfg, err := parseSysctlConfig(cfgMap)
	if err != nil {
		t.Fatalf("expected config parse to succeed, got error: %v", err)
	}

	if len(cfg.Params) != 2 {
		t.Fatalf("expected 2 params, got %d", len(cfg.Params))
	}

	if cfg.Params["net.ipv4.ip_forward"] != "0" {
		t.Fatalf("unexpected normalized value for net.ipv4.ip_forward: %q", cfg.Params["net.ipv4.ip_forward"])
	}

	if !cfg.Reload {
		t.Fatalf("expected reload=true")
	}
}

func TestParseSysctlConfigRejectsReloadWithoutPersist(t *testing.T) {
	cfgMap := map[string]interface{}{
		"name":    "vm.swappiness",
		"value":   "10",
		"persist": false,
		"reload":  true,
	}

	_, err := parseSysctlConfig(cfgMap)
	if err == nil {
		t.Fatalf("expected error when reload=true and persist=false")
	}
}

func TestParseSysctlLine(t *testing.T) {
	key, value, ok := parseSysctlLine(" net.ipv4.ip_forward = 1 ")
	if !ok {
		t.Fatalf("expected valid sysctl line")
	}
	if key != "net.ipv4.ip_forward" || value != "1" {
		t.Fatalf("unexpected parse result: %q=%q", key, value)
	}

	_, _, ok = parseSysctlLine("# comment")
	if ok {
		t.Fatalf("expected comment line to be ignored")
	}
}

func TestUpsertSysctlValues(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		params      map[string]string
		wantContent string
		wantChanged []string
	}{
		{
			name:        "updates, keeps, and appends",
			content:     "# existing\nvm.swappiness = 60\nnet.ipv4.ip_forward = 0\n",
			params:      map[string]string{"vm.swappiness": "10", "kernel.panic": "5", "net.ipv4.ip_forward": "0"},
			wantContent: "# existing\nvm.swappiness = 10\nnet.ipv4.ip_forward = 0\n\nkernel.panic = 5",
			wantChanged: []string{"kernel.panic", "vm.swappiness"},
		},
		{
			name:        "matching values need no change",
			content:     "vm.swappiness = 10\n",
			params:      map[string]string{"vm.swappiness": "10"},
			wantContent: "vm.swappiness = 10\n",
			wantChanged: []string{},
		},
		{
			name:        "duplicate key is collapsed and reported",
			content:     "vm.swappiness = 10\nvm.swappiness = 10\n",
			params:      map[string]string{"vm.swappiness": "10"},
			wantContent: "vm.swappiness = 10\n",
			wantChanged: []string{"vm.swappiness"},
		},
		{
			name:        "unmanaged keys are preserved",
			content:     "kernel.panic = 5\n",
			params:      map[string]string{"vm.swappiness": "10"},
			wantContent: "kernel.panic = 5\n\nvm.swappiness = 10",
			wantChanged: []string{"vm.swappiness"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content, changed := upsertSysctlValues(tt.content, tt.params)
			assert.Equal(t, tt.wantContent, content)
			assert.Equal(t, tt.wantChanged, changed)
		})
	}
}

func TestSysctlPlanAndApplyAgreeOnDuplicateKeys(t *testing.T) {
	// Regression: Plan resolved duplicate keys last-wins (no change when
	// the last entry matches) while Apply's upsert dropped duplicates and
	// rewrote the file — plan said no change, apply changed.
	content := "vm.swappiness = 60\nvm.swappiness = 10\n"
	config := func() map[string]any {
		return map[string]any{
			"_host":           "web1",
			"_host_os_family": "linux",
			"name":            "vm.swappiness",
			"value":           "10",
		}
	}

	planConn := &fakeConn{responses: []fakeResponse{
		{contains: "sysctl -n 'vm.swappiness'", result: &connector.CommandResult{ExitCode: 0, Stdout: "10"}},
		{contains: "cat '/etc/sysctl.d/99-anthesis.conf'", result: &connector.CommandResult{ExitCode: 0, Stdout: content}},
	}}
	planRes, err := NewSysctlModule(&fakeManager{conn: planConn}, logger.New()).Plan(context.Background(), config())
	require.NoError(t, err)
	assert.True(t, planRes.WillChange)
	assert.Contains(t, planRes.Changes, "Persist sysctl vm.swappiness=10 in /etc/sysctl.d/99-anthesis.conf")

	applyConn := &fakeConn{responses: []fakeResponse{
		{contains: "sysctl -n 'vm.swappiness'", result: &connector.CommandResult{ExitCode: 0, Stdout: "10"}},
		{contains: "cat '/etc/sysctl.d/99-anthesis.conf'", result: &connector.CommandResult{ExitCode: 0, Stdout: content}},
	}}
	applyRes, err := NewSysctlModule(&fakeManager{conn: applyConn}, logger.New()).Apply(context.Background(), config())
	require.NoError(t, err)
	assert.True(t, applyRes.Changed)
	assert.Contains(t, applyRes.Changes, "Persisted sysctl vm.swappiness=10 in /etc/sysctl.d/99-anthesis.conf")
}

func TestSysctlPlan_PersistFileReadFailureIsError(t *testing.T) {
	// Regression: an unreadable persist file made Plan optimistically
	// predict persist changes while Apply failed on the same read.
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "sysctl -n 'vm.swappiness'", result: &connector.CommandResult{ExitCode: 0, Stdout: "10"}},
		{contains: "cat '/etc/sysctl.d/99-anthesis.conf'", err: errors.New("ssh: connection lost")},
	}}
	m := NewSysctlModule(&fakeManager{conn: conn}, logger.New())

	_, err := m.Plan(context.Background(), map[string]any{
		"_host":           "web1",
		"_host_os_family": "linux",
		"name":            "vm.swappiness",
		"value":           "10",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read sysctl config file")
	assert.Contains(t, err.Error(), "ssh: connection lost")
}

func TestSysctlApply_ReloadFallbackFailureIsError(t *testing.T) {
	// Regression: when the sysctl --system reload failed and the sysctl -p
	// fallback's execution errored, the nil result was dereferenced
	// instead of returning the error.
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "sysctl -n 'vm.swappiness'", result: &connector.CommandResult{ExitCode: 0, Stdout: "60"}},
		{contains: "cat '/etc/sysctl.d/99-anthesis.conf'", result: &connector.CommandResult{ExitCode: 0, Stdout: "vm.swappiness = 60\n"}},
		{contains: "sysctl --system", result: &connector.CommandResult{ExitCode: 1, Stderr: "unsupported option"}},
		{contains: "sysctl -p", err: errors.New("ssh: connection lost")},
	}}
	m := NewSysctlModule(&fakeManager{conn: conn}, logger.New())

	res, err := m.Apply(context.Background(), map[string]any{
		"_host":           "web1",
		"_host_os_family": "linux",
		"name":            "vm.swappiness",
		"value":           "10",
		"reload":          true,
	})

	require.Error(t, err)
	assert.Nil(t, res)
	assert.Contains(t, err.Error(), "failed to reload sysctl settings")
	assert.Contains(t, err.Error(), "ssh: connection lost")
}
