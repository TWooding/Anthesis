package builtin

import (
	"testing"
)

func TestServiceModule_BuildCommand(t *testing.T) {
	sm := &ServiceModule{}

	tests := []struct {
		name           string
		serviceManager string
		action         string
		serviceName    string
		runAs          string
		expected       string
		expectErr      bool
	}{
		{
			name:           "Systemd start (no run_as)",
			serviceManager: "systemd",
			action:         "start",
			serviceName:    "nginx",
			expected:       "systemctl start 'nginx'",
		},
		{
			name:           "Systemd is-active (with run_as)",
			serviceManager: "systemd",
			action:         "is-active",
			serviceName:    "myservice",
			runAs:          "myuser",
			expected:       "sudo -u 'myuser' bash -c 'XDG_RUNTIME_DIR=/run/user/$(id -u '\\''myuser'\\'') DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$(id -u '\\''myuser'\\'')/bus systemctl --user is-active '\\''myservice'\\'''",
		},
		{
			name:           "Systemd is-enabled (no run_as)",
			serviceManager: "systemd",
			action:         "is-enabled",
			serviceName:    "nginx",
			expected:       "systemctl is-enabled 'nginx'",
		},
		{
			name:           "SysV is-active (no run_as)",
			serviceManager: "sysv",
			action:         "is-active",
			serviceName:    "nginx",
			expected:       "service 'nginx' status",
		},
		{
			name:           "Windows is-active (no run_as)",
			serviceManager: "windows",
			action:         "is-active",
			serviceName:    "nginx",
			expected:       "sc query \"nginx\" | findstr RUNNING",
		},
		{
			name:           "SysV restart (with run_as, error)",
			serviceManager: "sysv",
			action:         "restart",
			serviceName:    "nginx",
			runAs:          "myuser",
			expectErr:      true,
		},
		{
			name:           "Windows start (with run_as, ignored or error)",
			serviceManager: "windows",
			action:         "start",
			serviceName:    "nginx",
			runAs:          "myuser", // currently runAs is ignored for windows, returning standard command
			expected:       "sc start \"nginx\"",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmdStr, err := sm.buildCommand(tt.serviceManager, tt.action, tt.serviceName, tt.runAs)

			if tt.expectErr {
				if err == nil {
					t.Errorf("expected an error, but got nil")
				}
			} else {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				if cmdStr != tt.expected {
					t.Errorf("expected command %q, but got %q", tt.expected, cmdStr)
				}
			}
		})
	}
}
func TestServiceModule_ParseConfig(t *testing.T) {
	sm := &ServiceModule{}

	cfg, err := sm.parseConfig(map[string]interface{}{
		"name":   "test-service",
		"state":  "started",
		"run_as": "testuser",
	})

	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if cfg.RunAs != "testuser" {
		t.Errorf("expected RunAs to be 'testuser', got %q", cfg.RunAs)
	}

	cfg2, err := sm.parseConfig(map[string]interface{}{
		"name":   "test-service2",
		"state":  "stopped",
		"run_as": "anotheruser",
	})

	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if cfg2.RunAs != "anotheruser" {
		t.Errorf("expected RunAs to be 'anotheruser', got %q", cfg2.RunAs)
	}
}

func TestServiceModule_ValidateAcceptsQueryState(t *testing.T) {
	sm := &ServiceModule{}

	// query should be accepted as a valid state
	err := sm.Validate(map[string]interface{}{
		"name":  "test-service",
		"state": "query",
	})
	if err != nil {
		t.Errorf("expected 'query' to be a valid state, got error: %v", err)
	}

	// invalid state should still be rejected
	err = sm.Validate(map[string]interface{}{
		"name":  "test-service",
		"state": "install",
	})
	if err == nil {
		t.Error("expected 'install' to be rejected as invalid state")
	}
}

func TestServiceModule_ParseConfigQueryState(t *testing.T) {
	sm := &ServiceModule{}

	cfg, err := sm.parseConfig(map[string]interface{}{
		"name":  "test-service",
		"state": "query",
	})

	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if cfg.State != "query" {
		t.Errorf("expected State to be 'query', got %q", cfg.State)
	}
	if cfg.Name != "test-service" {
		t.Errorf("expected Name to be 'test-service', got %q", cfg.Name)
	}
}
