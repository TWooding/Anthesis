package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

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
	cfgMap, err := module.ValidateConfigMap("reboot", config)
	if err != nil {
		return err
	}

	if delay, err := module.ParseOptionalIntField("reboot", cfgMap, "delay"); err != nil {
		return err
	} else if delay != nil && *delay < 0 {
		return diagnostic.ModuleValidationError("reboot", "delay must be non-negative")
	}

	if timeout, err := module.ParseOptionalIntField("reboot", cfgMap, "timeout"); err != nil {
		return err
	} else if timeout != nil && *timeout < 0 {
		return diagnostic.ModuleValidationError("reboot", "timeout must be non-negative")
	}

	if _, err := module.ParseOptionalBoolField("reboot", cfgMap, "force"); err != nil {
		return err
	}

	if waitTimeout, err := module.ParseOptionalIntField("reboot", cfgMap, "wait_timeout"); err != nil {
		return err
	} else if waitTimeout != nil && *waitTimeout < 0 {
		return diagnostic.ModuleValidationError("reboot", "wait_timeout must be non-negative")
	}

	if _, err := module.ParseOptionalStringField("reboot", cfgMap, "message"); err != nil {
		return err
	}

	return nil
}

func (r *RebootModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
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

	return &module.PlanResult{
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

func (r *RebootModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := r.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, r.connManager, r.logger)
	if err != nil {
		return nil, err
	}

	osFamily := strings.ToLower(strings.TrimSpace(hostCtx.OSFamily))
	if osFamily == "" {
		// Auto-detect OS if not provided.
		result, err := hostCtx.Connection.ExecuteCommand(ctx, "uname -s 2>/dev/null || echo Windows")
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
		// Wrap command in sh to ensure PATH is loaded locally before execution (fixes sudo export issue)
		cmd = fmt.Sprintf("sh -c 'export PATH=$PATH:/sbin:/usr/sbin; %s'", cmd)
	}

	// Capture boot id or uptime before executing the reboot command to ensure accurate baseline
	var initialBootID string
	bootIDCmd := "cat /proc/sys/kernel/random/boot_id 2>/dev/null || uptime -s 2>/dev/null || echo unknown"
	if strings.Contains(osFamily, "windows") || strings.Contains(osFamily, "mingw") || strings.Contains(osFamily, "cygwin") {
		bootIDCmd = "powershell -Command \"(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToString()\""
	}

	idRes, idErr := hostCtx.Connection.ExecuteCommand(ctx, bootIDCmd)
	if idErr == nil && idRes.ExitCode == 0 {
		initialBootID = strings.TrimSpace(idRes.Stdout)
	}

	var result *connector.CommandResult
	if strings.Contains(osFamily, "windows") || strings.Contains(osFamily, "mingw") || strings.Contains(osFamily, "cygwin") {
		result, err = hostCtx.Connection.ExecuteEscalatedCommand(ctx, cmd, hostCtx.Escalation)
	} else {
		result, err = hostCtx.Connection.ExecuteEscalatedCommand(ctx, cmd, hostCtx.Escalation)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to execute reboot command: %w", err)
	}

	if result.ExitCode != 0 {
		return nil, fmt.Errorf("reboot command failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	waitStatus := "pending"
	waitDuration := cfg.WaitTimeout
	if waitDuration <= 0 {
		waitDuration = 300 // default 5 minutes
	}

	deadline := time.Now().Add(time.Duration(waitDuration) * time.Second)
	pollInterval := 5 * time.Second

	// Wait a small bit for the OS to actually start shutting down
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		return &module.ApplyResult{
			Changed: true,
			Message: "Context cancelled while waiting for shutdown",
			Details: map[string]interface{}{"wait_time": "0s"},
		}, ctx.Err()
	}

	for time.Now().Before(deadline) {
		// Check for context cancellation
		select {
		case <-ctx.Done():
			return &module.ApplyResult{
				Changed: true,
				Message: "Context cancelled during reboot poll",
				Details: map[string]interface{}{"wait_time": "0s"},
			}, ctx.Err()
		default:
		}

		// Use the existing connection wrapper directly instead of pulling from Manager
		// The SSHConnection wrapper inherently tries to auto-reconnect if the TCP socket was closed
		checkIDCmd := "cat /proc/sys/kernel/random/boot_id 2>/dev/null || uptime -s 2>/dev/null || echo unknown"
		if strings.Contains(osFamily, "windows") || strings.Contains(osFamily, "mingw") || strings.Contains(osFamily, "cygwin") {
			checkIDCmd = "powershell -Command \"(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToString()\""
		}

		checkResult, checkErr := hostCtx.Connection.ExecuteCommand(ctx, checkIDCmd)
		if checkErr == nil && checkResult != nil && checkResult.ExitCode == 0 {
			currentBootID := strings.TrimSpace(checkResult.Stdout)

			// If initialBootID was unknown, we just trust the reachability
			// Otherwise, we ensure the ID has changed (meaning it actually rebooted)
			if initialBootID == "unknown" || initialBootID == "" || (currentBootID != initialBootID && currentBootID != "") {
				waitStatus = "host recovered"
				break
			}
		}

		select {
		case <-time.After(pollInterval):
			// Proceed with next check
		case <-ctx.Done():
			return &module.ApplyResult{
				Changed: true,
				Message: "Context cancelled during reboot poll wait",
				Details: map[string]interface{}{"wait_time": "0s"},
			}, ctx.Err()
		}
	}

	if waitStatus != "host recovered" {
		waitStatus = "timed out waiting for host recovery"
	}

	return &module.ApplyResult{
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
	cfgMap, err := module.ValidateConfigMap("reboot", config)
	if err != nil {
		return nil, err
	}

	cfg := &RebootConfig{}

	if delay, err := module.ParseOptionalIntField("reboot", cfgMap, "delay"); err != nil {
		return nil, err
	} else if delay != nil {
		cfg.Delay = *delay
	}

	if timeout, err := module.ParseOptionalIntField("reboot", cfgMap, "timeout"); err != nil {
		return nil, err
	} else if timeout != nil {
		cfg.Timeout = *timeout
	}

	if message, err := module.ParseOptionalStringField("reboot", cfgMap, "message"); err != nil {
		return nil, err
	} else {
		cfg.Message = message
	}

	if force, err := module.ParseOptionalBoolPtrField("reboot", cfgMap, "force"); err != nil {
		return nil, err
	} else {
		cfg.Force = force
	}

	if waitTimeout, err := module.ParseOptionalIntField("reboot", cfgMap, "wait_timeout"); err != nil {
		return nil, err
	} else if waitTimeout != nil {
		cfg.WaitTimeout = *waitTimeout
	}

	return cfg, nil
}
