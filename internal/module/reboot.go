package module

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// RebootModule handles reboot actions for managed hosts
type RebootModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// RebootConfig represents configuration for reboot operations
type RebootConfig struct {
	Delay       int    `yaml:"delay,omitempty" json:"delay,omitempty"`               // Minutes to delay reboot; 0 means immediately
	Timeout     int    `yaml:"timeout,omitempty" json:"timeout,omitempty"`           // Windows timeout in seconds; if 0 uses delay*60
	Message     string `yaml:"message,omitempty" json:"message,omitempty"`           // optional reboot message
	Force       *bool  `yaml:"force,omitempty" json:"force,omitempty"`               // force immediate reboot where supported
	WaitTimeout int    `yaml:"wait_timeout,omitempty" json:"wait_timeout,omitempty"` // how long to wait (seconds) for host recovery
}

// NewRebootModule creates a new reboot module
func NewRebootModule(connManager connector.Manager, logger logger.Logger) *RebootModule {
	return &RebootModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (r *RebootModule) Name() string {
	return "reboot"
}

func (r *RebootModule) Version() string {
	return "1.0.0"
}

func (r *RebootModule) Validate(config any) error {
	cfgMap, ok := config.(map[string]interface{})
	if !ok {
		return diagnostic.ModuleValidationError("reboot", "configuration must be a map")
	}

	if delay, exists := cfgMap["delay"]; exists {
		if delayFloat, ok := delay.(float64); ok {
			if delayFloat < 0 {
				return diagnostic.ModuleValidationError("reboot", "delay must be non-negative")
			}
		} else if delayInt, ok := delay.(int); ok {
			if delayInt < 0 {
				return diagnostic.ModuleValidationError("reboot", "delay must be non-negative")
			}
		} else {
			return diagnostic.ModuleValidationError("reboot", "delay must be a number")
		}
	}

	if timeout, exists := cfgMap["timeout"]; exists {
		if timeoutFloat, ok := timeout.(float64); ok {
			if timeoutFloat < 0 {
				return diagnostic.ModuleValidationError("reboot", "timeout must be non-negative")
			}
		} else if timeoutInt, ok := timeout.(int); ok {
			if timeoutInt < 0 {
				return diagnostic.ModuleValidationError("reboot", "timeout must be non-negative")
			}
		} else {
			return diagnostic.ModuleValidationError("reboot", "timeout must be a number")
		}
	}

	if force, exists := cfgMap["force"]; exists {
		if _, ok := force.(bool); !ok {
			return diagnostic.ModuleValidationError("reboot", "force must be a boolean")
		}
	}

	if waitTimeout, exists := cfgMap["wait_timeout"]; exists {
		if timeoutFloat, ok := waitTimeout.(float64); ok {
			if timeoutFloat < 0 {
				return diagnostic.ModuleValidationError("reboot", "wait_timeout must be non-negative")
			}
		} else if timeoutInt, ok := waitTimeout.(int); ok {
			if timeoutInt < 0 {
				return diagnostic.ModuleValidationError("reboot", "wait_timeout must be non-negative")
			}
		} else {
			return diagnostic.ModuleValidationError("reboot", "wait_timeout must be a number")
		}
	}

	if message, exists := cfgMap["message"]; exists {
		if _, ok := message.(string); !ok {
			return diagnostic.ModuleValidationError("reboot", "message must be a string")
		}
	}

	return nil
}

func (r *RebootModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfg, err := r.parseConfig(config)
	if err != nil {
		return nil, err
	}

	changes := []string{"Reboot host"}
	if cfg.Delay > 0 {
		changes = append(changes, fmt.Sprintf("Delay: %d minute(s)", cfg.Delay))
	}
	if cfg.Timeout > 0 {
		changes = append(changes, fmt.Sprintf("Timeout: %d second(s)", cfg.Timeout))
	}
	if cfg.Message != "" {
		changes = append(changes, fmt.Sprintf("Message: %s", cfg.Message))
	}
	if cfg.Force != nil && *cfg.Force {
		changes = append(changes, "Force reboot")
	}
	changes = append(changes, "Wait for host recovery")
	if cfg.WaitTimeout > 0 {
		changes = append(changes, fmt.Sprintf("Wait timeout: %d second(s)", cfg.WaitTimeout))
	}

	return &PlanResult{
		WillChange: true,
		Changes:    changes,
		Details: map[string]interface{}{
			"delay":        cfg.Delay,
			"timeout":      cfg.Timeout,
			"message":      cfg.Message,
			"force":        cfg.Force,
			"wait_timeout": cfg.WaitTimeout,
		},
	}, nil
}

func (r *RebootModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := r.parseConfig(config)
	if err != nil {
		return nil, err
	}

	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	hostID, ok := configMap["_host"].(string)
	if !ok || hostID == "" {
		return nil, fmt.Errorf("host information not available in config")
	}

	hostPassword, _ := configMap["_host_password"].(string)
	hostOSFamily, _ := configMap["_host_os_family"].(string)

	if r.connManager == nil {
		return nil, fmt.Errorf("connection manager not initialized")
	}

	conn, err := r.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	escConfig := connector.EscalationConfig{
		Method:   "sudo",
		Password: hostPassword,
	}

	osFamily := strings.ToLower(strings.TrimSpace(hostOSFamily))
	if osFamily == "" {
		// Auto-detect OS if not provided.
		result, err := conn.ExecuteCommand(ctx, "uname -s 2>/dev/null || echo Windows")
		if err == nil {
			osFamily = strings.ToLower(strings.TrimSpace(result.Stdout))
		}
	}

	var cmd string
	if strings.Contains(osFamily, "windows") || strings.Contains(osFamily, "mingw") || strings.Contains(osFamily, "cygwin") {
		// Windows reboot command
		seconds := cfg.Timeout
		if seconds == 0 {
			seconds = cfg.Delay * 60
		}
		if seconds < 0 {
			seconds = 0
		}
		if seconds < 0 {
			seconds = 0
		}

		cmd = fmt.Sprintf("shutdown /r /t %d", seconds)
		if cfg.Force != nil && *cfg.Force {
			cmd += " /f"
		}
		if cfg.Message != "" {
			cmd += fmt.Sprintf(" /c \"%s\"", strings.ReplaceAll(cfg.Message, "\"", "\\\""))
		}
	} else {
		// POSIX reboot command
		// We use sync to ensure all data is written to disk before the reset
		if cfg.Delay > 0 {
			cmd = fmt.Sprintf("sync && shutdown -r +%d", cfg.Delay)
		} else {
			cmd = "sync && shutdown -r now"
		}
		if cfg.Message != "" {
			cmd = fmt.Sprintf("%s '%s'", cmd, strings.ReplaceAll(cfg.Message, "'", "'\\''"))
		}
		if cfg.Force != nil && *cfg.Force {
			// Fallback to SysRq for emergency reboot if standard shutdown -f fails or isn't enough
			// Standard POSIX shutdown -r -n is often used for 'force'
			cmd = fmt.Sprintf("%s -n", cmd)
		}
	}

	var result *connector.CommandResult
	if strings.Contains(osFamily, "windows") || strings.Contains(osFamily, "mingw") || strings.Contains(osFamily, "cygwin") {
		result, err = conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
	} else {
		result, err = conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to execute reboot command: %w", err)
	}

	if result.ExitCode != 0 {
		return nil, fmt.Errorf("reboot command failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	// Capture boot id or uptime to ensure host actually rebooted
	var initialBootID string
	bootIDCmd := "cat /proc/sys/kernel/random/boot_id 2>/dev/null || uptime -s 2>/dev/null || echo unknown"
	if strings.Contains(osFamily, "windows") || strings.Contains(osFamily, "mingw") || strings.Contains(osFamily, "cygwin") {
		bootIDCmd = "powershell -Command \"(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToString()\""
	}

	idRes, idErr := conn.ExecuteCommand(ctx, bootIDCmd)
	if idErr == nil && idRes.ExitCode == 0 {
		initialBootID = strings.TrimSpace(idRes.Stdout)
	}

	waitStatus := "pending"
	waitDuration := cfg.WaitTimeout
	if waitDuration <= 0 {
		waitDuration = 300 // default 5 minutes
	}

	deadline := time.Now().Add(time.Duration(waitDuration) * time.Second)
	pollInterval := 5 * time.Second

	// Close old connection to force reconnection attempts
	_ = r.connManager.CloseConnection(hostID)

	// Wait a small bit for the OS to actually start shutting down
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		return &ApplyResult{
			Changed: true,
			Message: "Context cancelled while waiting for shutdown",
			Details: map[string]interface{}{"wait_time": "0s"},
		}, ctx.Err()
	}

	for time.Now().Before(deadline) {
		// Check for context cancellation
		select {
		case <-ctx.Done():
			return &ApplyResult{
				Changed: true,
				Message: "Context cancelled during reboot poll",
				Details: map[string]interface{}{"wait_time": "0s"},
			}, ctx.Err()
		default:
		}

		checkConn, err := r.connManager.GetConnection(hostID)
		if err == nil {
			if checkConn.IsAlive() {
				// Verify host is available and has a DIFFERENT boot ID/uptime
				checkIDCmd := "cat /proc/sys/kernel/random/boot_id 2>/dev/null || uptime -s 2>/dev/null || echo unknown"
				if strings.Contains(osFamily, "windows") || strings.Contains(osFamily, "mingw") || strings.Contains(osFamily, "cygwin") {
					checkIDCmd = "powershell -Command \"(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToString()\""
				}

				checkResult, checkErr := checkConn.ExecuteCommand(ctx, checkIDCmd)
				if checkErr == nil && checkResult.ExitCode == 0 {
					currentBootID := strings.TrimSpace(checkResult.Stdout)

					// If initialBootID was unknown, we just trust the reachability
					// Otherwise, we ensure the ID has changed (meaning it actually rebooted)
					if initialBootID == "unknown" || initialBootID == "" || currentBootID != initialBootID {
						waitStatus = "host recovered"
						break
					}
				}
			}
		}

		select {
		case <-time.After(pollInterval):
			// Proceed with next check
		case <-ctx.Done():
			return &ApplyResult{
				Changed: true,
				Message: "Context cancelled during reboot poll wait",
				Details: map[string]interface{}{"wait_time": "0s"},
			}, ctx.Err()
		}
	}

	if waitStatus != "host recovered" {
		waitStatus = "timed out waiting for host recovery"
	}

	return &ApplyResult{
		Changed: true,
		Message: fmt.Sprintf("Reboot initiated (%s)", waitStatus),
		Changes: []string{fmt.Sprintf("Reboot command run: %s", cmd)},
		Details: map[string]interface{}{
			"command":      cmd,
			"delay":        cfg.Delay,
			"timeout":      cfg.Timeout,
			"message":      cfg.Message,
			"force":        cfg.Force,
			"wait_timeout": cfg.WaitTimeout,
			"wait_status":  waitStatus,
		},
	}, nil
}

func (r *RebootModule) parseConfig(config any) (*RebootConfig, error) {
	cfg := &RebootConfig{Force: nil}
	mapCfg, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	if delay, exists := mapCfg["delay"]; exists {
		switch v := delay.(type) {
		case int:
			cfg.Delay = v
		case int64:
			cfg.Delay = int(v)
		case float64:
			cfg.Delay = int(v)
		default:
			return nil, fmt.Errorf("delay must be a number")
		}
	}

	if timeout, exists := mapCfg["timeout"]; exists {
		switch v := timeout.(type) {
		case int:
			cfg.Timeout = v
		case int64:
			cfg.Timeout = int(v)
		case float64:
			cfg.Timeout = int(v)
		default:
			return nil, fmt.Errorf("timeout must be a number")
		}
	}

	if message, exists := mapCfg["message"]; exists {
		if msg, ok := message.(string); ok {
			cfg.Message = strings.TrimSpace(msg)
		} else {
			return nil, fmt.Errorf("message must be a string")
		}
	}

	if force, exists := mapCfg["force"]; exists {
		if forceBool, ok := force.(bool); ok {
			cfg.Force = &forceBool
		} else {
			return nil, fmt.Errorf("force must be a boolean")
		}
	}

	return cfg, nil
}
