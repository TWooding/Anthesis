package builtin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
)

// TestAllBuiltinModules_ConfigSchemaAndRejectUnknownFields ensures every
// builtin module implements module.ConfigSchemaProvider, accepts its valid
// baseline config (including executor-injected "_" keys), and rejects unknown
// top-level and nested list-item fields with ErrCodeModuleConfig.
func TestAllBuiltinModules_ConfigSchemaAndRejectUnknownFields(t *testing.T) {
	log := logger.New()

	cases := []struct {
		name        string
		mod         module.Module
		validConfig map[string]any
		badKey      string
		nestedList  string
		nestedBad   map[string]any
	}{
		{
			name:        "copy",
			mod:         NewCopyModule(nil, log),
			validConfig: map[string]any{"src": "/a", "dest": "/b", "mode": "0644", "recursive": true, "include_hidden": true},
			badKey:      "source",
		},
		{
			name:        "cron",
			mod:         NewCronModule(nil, log),
			validConfig: map[string]any{"name": "backup", "state": "present", "schedule": "0 2 * * *", "job": "/bin/true"},
			badKey:      "command",
		},
		{
			name:        "debug",
			mod:         NewDebugModule(nil, log),
			validConfig: map[string]any{"message": "hello"},
			badKey:      "msg",
		},
		{
			name: "edit",
			mod:  NewEditModule(nil, log),
			validConfig: map[string]any{
				"path": "/etc/hosts",
				"edits": []any{
					map[string]any{"line": "127.0.0.1 localhost"},
				},
			},
			badKey:     "dest",
			nestedList: "edits",
			nestedBad:  map[string]any{"line": "127.0.0.1 localhost", "mach": "^127"},
		},
		{
			name:        "file",
			mod:         NewFileModule(nil, log),
			validConfig: map[string]any{"path": "/tmp/a", "state": "file", "mode": "0644", "content_file": "templates/app.conf"},
			badKey:      "dest",
		},
		{
			name: "firewall",
			mod:  NewFirewallModule(nil, log),
			validConfig: map[string]any{
				"provider": "ufw",
				"rules": []any{
					map[string]any{"name": "ssh", "state": "present", "action": "allow", "port": "22", "protocol": "tcp"},
				},
			},
			badKey:     "backend",
			nestedList: "rules",
			nestedBad:  map[string]any{"name": "ssh", "state": "present", "action": "allow", "ports": "22"},
		},
		{
			name:        "group",
			mod:         NewGroupModule(nil, log),
			validConfig: map[string]any{"name": "devs", "state": "present", "members": []any{"alice"}},
			badKey:      "users",
		},
		{
			name:        "hostname",
			mod:         NewHostnameModule(nil, log),
			validConfig: map[string]any{"name": "web-01"},
			badKey:      "hostname",
		},
		{
			name: "package",
			mod:  NewPackageModule(nil, log),
			validConfig: map[string]any{
				"packages": []any{
					map[string]any{"name": "nginx", "state": "present"},
				},
				"update_cache": true,
			},
			badKey:     "pkg",
			nestedList: "packages",
			nestedBad:  map[string]any{"name": "nginx", "state": "present", "ver": "1.0"},
		},
		{
			name:        "reboot",
			mod:         NewRebootModule(nil, log),
			validConfig: map[string]any{"delay": 1, "message": "patching"},
			badKey:      "reboot_timeout",
		},
		{
			name:        "service",
			mod:         NewServiceModule(nil, log),
			validConfig: map[string]any{"name": "nginx", "state": "started", "enabled": true},
			badKey:      "status",
		},
		{
			name:        "shell",
			mod:         NewShellModule(nil, log),
			validConfig: map[string]any{"command": "echo hi", "chdir": "/tmp"},
			badKey:      "cmd",
		},
		{
			name:        "stat",
			mod:         NewStatModule(nil, log),
			validConfig: map[string]any{"path": "/etc/hosts", "follow": false},
			badKey:      "dest",
		},
		{
			name:        "sysctl",
			mod:         NewSysctlModule(nil, log),
			validConfig: map[string]any{"name": "vm.swappiness", "value": "10", "persist": true},
			badKey:      "key",
		},
		{
			name:        "transfer",
			mod:         NewTransferModule(nil, log),
			validConfig: map[string]any{"src": "local.txt", "dest": "/tmp/remote.txt"},
			badKey:      "source",
		},
		{
			name:        "user",
			mod:         NewUserModule(nil, log),
			validConfig: map[string]any{"name": "alice", "state": "present", "shell": "/bin/bash"},
			badKey:      "username",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider, ok := tc.mod.(module.ConfigSchemaProvider)
			require.True(t, ok, "module %s must implement ConfigSchemaProvider", tc.name)
			schema := provider.ConfigSchema()
			assert.NotEmpty(t, schema.Fields, "module %s must declare supported top-level fields", tc.name)

			// Valid config + executor-injected "_" metadata must pass.
			withMeta := make(map[string]any, len(tc.validConfig)+4)
			for k, v := range tc.validConfig {
				withMeta[k] = v
			}
			withMeta["_host"] = "web-1"
			withMeta["_host_address"] = "198.51.100.10"
			withMeta["_host_key"] = "ubuntu@web-1:22"
			withMeta["_host_os_family"] = "Linux"
			require.NoError(t, tc.mod.Validate(withMeta))

			// Unknown top-level field must fail with ErrCodeModuleConfig.
			withBad := make(map[string]any, len(tc.validConfig)+1)
			for k, v := range tc.validConfig {
				withBad[k] = v
			}
			withBad[tc.badKey] = "bogus"
			err := tc.mod.Validate(withBad)
			require.Error(t, err)
			diag, isDiag := diagnostic.As(err)
			require.True(t, isDiag, "expected diagnostic error, got %T: %v", err, err)
			assert.Equal(t, diagnostic.ErrCodeModuleConfig, diag.Code)
			assert.Contains(t, diag.Message, tc.badKey)

			// Unknown nested list-item field must also fail with ErrCodeModuleConfig.
			if tc.nestedList != "" {
				withNestedBad := make(map[string]any, len(tc.validConfig))
				for k, v := range tc.validConfig {
					withNestedBad[k] = v
				}
				withNestedBad[tc.nestedList] = []any{tc.nestedBad}
				err := tc.mod.Validate(withNestedBad)
				require.Error(t, err)
				diag, isDiag := diagnostic.As(err)
				require.True(t, isDiag, "expected diagnostic error for nested list item, got %T: %v", err, err)
				assert.Equal(t, diagnostic.ErrCodeModuleConfig, diag.Code)
				assert.Contains(t, diag.Message, tc.nestedList+"[0].")
			}
		})
	}
}
