package builtin

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	_ "github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	module "github.com/twooding/anthesis/internal/module"
)

// ServiceModule handles service management across different operating systems
type ServiceModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// ServiceConfig represents configuration for service operations
type ServiceConfig struct {
	Name    string `yaml:"name" json:"name"`
	State   string `yaml:"state" json:"state"`                         // started, stopped, restarted, reloaded, query
	Enabled *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"` // true, false, nil for no change
	Handler string `yaml:"handler,omitempty" json:"handler,omitempty"` // systemd, sysv, openrc, launchctl, windows (auto-detect if not specified)
	RunAs   string `yaml:"run_as,omitempty" json:"run_as,omitempty"`   // optional user context
}

// NewServiceModule creates a new service module
func NewServiceModule(connManager connector.Manager, logger logger.Logger) *ServiceModule {
	return &ServiceModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (s *ServiceModule) Name() string {
	return "service"
}

func (s *ServiceModule) Validate(config any) error {
	configMap, err := module.ValidateConfigMap("service", config)
	if err != nil {
		return err
	}

	if _, err := module.ParseRequiredStringField("service", configMap, "name"); err != nil {
		return err
	}

	state, err := module.ParseRequiredStringField("service", configMap, "state")
	if err != nil {
		return err
	}

	validStates := []string{"started", "stopped", "restarted", "reloaded", "query"}
	if !slices.Contains(validStates, state) {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	return nil
}

func (s *ServiceModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, s.connManager, s.logger)
	if err != nil {
		return nil, err
	}

	serviceManager, err := s.detectServiceManager(ctx, hostCtx.Connection, cfg.Handler)
	if err != nil {
		return nil, fmt.Errorf("failed to detect service manager: %w", err)
	}

	changes := []string{}
	willChange := false

	// query is read-only — never changes anything, just reports status
	if cfg.State == "query" {
		isActive, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		isEnabled, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")
		status := "stopped"
		if isActive {
			status = "running"
		}
		enableStatus := "disabled"
		if isEnabled {
			enableStatus = "enabled"
		}
		changes = append(changes, fmt.Sprintf("Service %s is %s and %s (query only, no changes)", cfg.Name, status, enableStatus))
		return &module.PlanResult{
			WillChange: false,
			Changes:    changes,
		}, nil
	}

	switch cfg.State {
	case "started":
		isActive, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		if !isActive {
			changes = append(changes, fmt.Sprintf("Service %s will be started", cfg.Name))
			willChange = true
		}
	case "stopped":
		isActive, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		if isActive {
			changes = append(changes, fmt.Sprintf("Service %s will be stopped", cfg.Name))
			willChange = true
		}
	case "restarted":
		changes = append(changes, fmt.Sprintf("Service %s will be restarted", cfg.Name))
		willChange = true
	case "reloaded":
		changes = append(changes, fmt.Sprintf("Service %s will be reloaded", cfg.Name))
		willChange = true
	}

	if cfg.Enabled != nil {
		isEnabled, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")
		if *cfg.Enabled && !isEnabled {
			changes = append(changes, fmt.Sprintf("Service %s will be enabled", cfg.Name))
			willChange = true
		} else if !*cfg.Enabled && isEnabled {
			changes = append(changes, fmt.Sprintf("Service %s will be disabled", cfg.Name))
			willChange = true
		}
	}

	if !willChange {
		changes = append(changes, "No changes required")
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
	}, nil
}

func (s *ServiceModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, s.connManager, s.logger)
	if err != nil {
		return nil, err
	}

	serviceManager, err := s.detectServiceManager(ctx, hostCtx.Connection, cfg.Handler)
	if err != nil {
		return nil, fmt.Errorf("failed to detect service manager: %w", err)
	}

	changed := false
	var messages []string

	// query is read-only — check status and return it in Details without changing anything
	if cfg.State == "query" {
		isActive, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		isEnabled, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")
		status := "stopped"
		if isActive {
			status = "running"
		}
		return &module.ApplyResult{
			Changed: false,
			Message: fmt.Sprintf("Service %s is %s", cfg.Name, status),
			Details: map[string]interface{}{
				"service":         cfg.Name,
				"state":           cfg.State,
				"is_active":       isActive,
				"is_enabled":      isEnabled,
				"enabled":         cfg.Enabled,
				"service_manager": serviceManager,
			},
		}, nil
	}

	// For non-query states, check current status before making changes so
	// Details always reflects the actual state the service was in.
	isActiveBefore, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
	isEnabledBefore, _ := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")

	// Handle service state
	stateChanged, err := s.handleServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation)
	if err != nil {
		return nil, err
	}
	if stateChanged {
		changed = true
		messages = append(messages, fmt.Sprintf("Service %s %s", cfg.Name, cfg.State))
	}

	// Handle enable/disable
	if cfg.Enabled != nil {
		enableChanged, err := s.handleServiceEnable(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation)
		if err != nil {
			return nil, err
		}
		if enableChanged {
			changed = true
			if *cfg.Enabled {
				messages = append(messages, fmt.Sprintf("Service %s enabled", cfg.Name))
			} else {
				messages = append(messages, fmt.Sprintf("Service %s disabled", cfg.Name))
			}
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(messages, "; ")
	}

	return &module.ApplyResult{
		Changed: changed,
		Message: message,
		Details: map[string]interface{}{
			"service":           cfg.Name,
			"state":             cfg.State,
			"is_active":         isActiveBefore,
			"is_active_after":   cfg.State == "started" || cfg.State == "restarted",
			"is_enabled":        isEnabledBefore,
			"enabled":           cfg.Enabled,
			"service_manager":   serviceManager,
		},
	}, nil
}

func (s *ServiceModule) parseConfig(config any) (*ServiceConfig, error) {
	configMap, err := module.ValidateConfigMap("service", config)
	if err != nil {
		return nil, err
	}

	cfg := &ServiceConfig{}

	cfg.Name, err = module.ParseRequiredStringField("service", configMap, "name")
	if err != nil {
		return nil, err
	}

	cfg.State, err = module.ParseRequiredStringField("service", configMap, "state")
	if err != nil {
		return nil, err
	}

	if cfg.Enabled, err = module.ParseOptionalBoolPtrField("service", configMap, "enabled"); err != nil {
		return nil, err
	}

	if cfg.Handler, err = module.ParseOptionalStringField("service", configMap, "handler"); err != nil {
		return nil, err
	}

	if cfg.RunAs, err = module.ParseOptionalStringField("service", configMap, "run_as"); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (s *ServiceModule) detectServiceManager(ctx context.Context, conn connector.Connection, handler string) (string, error) {
	// If handler is explicitly specified, use it
	if handler != "" {
		validHandlers := []string{"systemd", "sysv", "openrc", "launchctl", "windows"}
		if !slices.Contains(validHandlers, handler) {
			return "", fmt.Errorf("invalid handler: %s (must be one of: %s)", handler, strings.Join(validHandlers, ", "))
		}
		return handler, nil
	}

	// Auto-detect OS
	osResult, err := conn.ExecuteCommand(ctx, "uname -s 2>/dev/null || echo Windows")
	if err != nil {
		return "", fmt.Errorf("failed to detect OS: %w", err)
	}

	osName := strings.TrimSpace(osResult.Stdout)
	s.logger.Debug("Detected OS", "os", osName)

	switch {
	case strings.Contains(osName, "Linux"):
		// Default to systemd on Linux (most common modern init system)
		// Check for systemd
		if result, err := conn.ExecuteCommand(ctx, "command -v systemctl >/dev/null 2>&1 && echo found"); err == nil && strings.TrimSpace(result.Stdout) == "found" {
			s.logger.Debug("Detected systemd")
			return "systemd", nil
		}
		// Check for SysV init
		if result, err := conn.ExecuteCommand(ctx, "command -v service >/dev/null 2>&1 && echo found"); err == nil && strings.TrimSpace(result.Stdout) == "found" {
			s.logger.Debug("Detected sysv")
			return "sysv", nil
		}
		// Check for OpenRC
		if result, err := conn.ExecuteCommand(ctx, "command -v rc-service >/dev/null 2>&1 && echo found"); err == nil && strings.TrimSpace(result.Stdout) == "found" {
			s.logger.Debug("Detected openrc")
			return "openrc", nil
		}
		// Default to systemd even if not found (most common)
		s.logger.Info("No service manager detected, defaulting to systemd")
		return "systemd", nil

	case strings.Contains(osName, "Darwin"):
		// macOS uses launchctl
		s.logger.Debug("Detected macOS, using launchctl")
		return "launchctl", nil

	case strings.Contains(osName, "Windows") || strings.Contains(osName, "MINGW") || strings.Contains(osName, "CYGWIN") || strings.Contains(osName, "MSYS"):
		// Windows uses sc command
		s.logger.Debug("Detected Windows")
		return "windows", nil

	default:
		return "", fmt.Errorf("unsupported operating system: %s", osName)
	}
}

func (s *ServiceModule) checkServiceState(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig, action string) (bool, error) {
	cmdStr, err := s.buildCommand(serviceManager, action, cfg.Name, cfg.RunAs)
	if err != nil {
		return false, err
	}

	if serviceManager != "windows" && cfg.RunAs == "" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		// Not returning error here, as exit code is the primary indicator of status
		return false, nil
	}

	return result.ExitCode == 0, nil
}

func (s *ServiceModule) handleServiceState(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	// First check if the service is already in the desired state
	if cfg.State == "started" {
		isActive, _ := s.checkServiceState(ctx, conn, serviceManager, cfg, escConfig, "is-active")
		if isActive {
			return false, nil // Already started
		}
		return s.startService(ctx, conn, serviceManager, cfg, escConfig)
	}

	if cfg.State == "stopped" {
		isActive, _ := s.checkServiceState(ctx, conn, serviceManager, cfg, escConfig, "is-active")
		if !isActive {
			return false, nil // Already stopped
		}
		return s.stopService(ctx, conn, serviceManager, cfg, escConfig)
	}

	switch cfg.State {
	case "restarted":
		return s.restartService(ctx, conn, serviceManager, cfg, escConfig)
	case "reloaded":
		return s.reloadService(ctx, conn, serviceManager, cfg, escConfig)
	}
	return false, nil
}

func (s *ServiceModule) handleServiceEnable(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	if cfg.Enabled == nil {
		return false, nil
	}

	isEnabled, _ := s.checkServiceState(ctx, conn, serviceManager, cfg, escConfig, "is-enabled")

	if *cfg.Enabled {
		if isEnabled {
			return false, nil // Already enabled
		}
		return s.enableService(ctx, conn, serviceManager, cfg, escConfig)
	}

	if !isEnabled {
		return false, nil // Already disabled
	}
	return s.disableService(ctx, conn, serviceManager, cfg, escConfig)
}

func (s *ServiceModule) buildCommand(serviceManager, action, serviceName, runAs string) (string, error) {
	var cmdStr string

	if runAs != "" && serviceManager != "windows" {
		switch serviceManager {
		case "systemd":
			// For systemd user services, we need environment setup
			// We use sudo to switch user and run systemctl --user
			cmdStr = fmt.Sprintf("sudo -u %s bash -c 'XDG_RUNTIME_DIR=/run/user/$(id -u %s) DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$(id -u %s)/bus systemctl --user %s %s'", runAs, runAs, runAs, action, serviceName)
		default:
			return "", fmt.Errorf("run_as is currently only supported with systemd on Linux, not %s", serviceManager)
		}
		return cmdStr, nil
	}

	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl %s %s", action, serviceName)
	case "sysv":
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("service %s status", serviceName)
		case "is-enabled":
			// For SysV, try chkconfig first, then update-rc.d
			cmdStr = fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig --list %s | grep -q ':on') || (command -v update-rc.d >/dev/null 2>&1 && ls /etc/rc[2345].d/S*%s >/dev/null 2>&1) || (echo 'No tool found to check SysV service enabled status' >&2 && exit 1)", serviceName, serviceName)
		default:
			cmdStr = fmt.Sprintf("service %s %s", serviceName, action)
		}
	case "openrc":
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("rc-service %s status", serviceName)
		case "is-enabled":
			cmdStr = fmt.Sprintf("rc-update show | grep -E '^\\s*%s\\s*\\|.*default.*'", serviceName)
		default:
			cmdStr = fmt.Sprintf("rc-service %s %s", serviceName, action)
		}
	case "launchctl":
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("launchctl list | grep -q %s", serviceName)
		case "is-enabled":
			// launchctl doesn't really have an is-enabled separate from loaded
			cmdStr = fmt.Sprintf("launchctl list | grep -q %s", serviceName)
		default:
			cmdStr = fmt.Sprintf("launchctl %s %s", action, serviceName)
		}
	case "windows":
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("sc query %s | findstr RUNNING", serviceName)
		case "is-enabled":
			cmdStr = fmt.Sprintf("sc qc %s | findstr AUTO_START", serviceName)
		default:
			cmdStr = fmt.Sprintf("sc %s %s", action, serviceName)
		}
	default:
		return "", fmt.Errorf("unsupported service manager: %s", serviceManager)
	}
	return cmdStr, nil
}

func (s *ServiceModule) startService(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	cmdStr, err := s.buildCommand(serviceManager, "start", cfg.Name, cfg.RunAs)
	if err != nil {
		return false, err
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" && cfg.RunAs == "" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Starting service", "service", cfg.Name, "manager", serviceManager, "runAs", cfg.RunAs)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to start service %s: %w", cfg.Name, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to start service %s: exit code %d, stderr: %s", cfg.Name, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) stopService(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	cmdStr, err := s.buildCommand(serviceManager, "stop", cfg.Name, cfg.RunAs)
	if err != nil {
		return false, err
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" && cfg.RunAs == "" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Stopping service", "service", cfg.Name, "manager", serviceManager, "runAs", cfg.RunAs)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to stop service %s: %w", cfg.Name, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to stop service %s: exit code %d, stderr: %s", cfg.Name, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) restartService(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string
	var err error

	if cfg.RunAs != "" {
		cmdStr, err = s.buildCommand(serviceManager, "restart", cfg.Name, cfg.RunAs)
	} else {
		switch serviceManager {
		case "systemd":
			cmdStr = fmt.Sprintf("systemctl restart %s", cfg.Name)
		case "sysv":
			cmdStr = fmt.Sprintf("service %s restart", cfg.Name)
		case "openrc":
			cmdStr = fmt.Sprintf("rc-service %s restart", cfg.Name)
		case "launchctl":
			// For launchctl, we need to stop and start
			cmdStr = fmt.Sprintf("launchctl stop %s; launchctl start %s", cfg.Name, cfg.Name)
		case "windows":
			// For Windows, restart via stop and start
			cmdStr = fmt.Sprintf("sc stop %s & sc start %s", cfg.Name, cfg.Name)
		default:
			return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
		}
	}

	if err != nil {
		return false, err
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" && cfg.RunAs == "" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Restarting service", "service", cfg.Name, "manager", serviceManager, "runAs", cfg.RunAs)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to restart service %s: %w", cfg.Name, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to restart service %s: exit code %d, stderr: %s", cfg.Name, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) reloadService(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string
	var err error

	if cfg.RunAs != "" {
		cmdStr, err = s.buildCommand(serviceManager, "reload", cfg.Name, cfg.RunAs)
	} else {
		switch serviceManager {
		case "systemd":
			cmdStr = fmt.Sprintf("systemctl reload %s", cfg.Name)
		case "sysv":
			cmdStr = fmt.Sprintf("service %s reload", cfg.Name)
		case "openrc":
			cmdStr = fmt.Sprintf("rc-service %s reload", cfg.Name)
		case "launchctl":
			// launchctl doesn't have reload, use restart
			return s.restartService(ctx, conn, serviceManager, cfg, escConfig)
		case "windows":
			// Windows doesn't have reload, use restart
			return s.restartService(ctx, conn, serviceManager, cfg, escConfig)
		default:
			return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
		}
	}

	if err != nil {
		return false, err
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" && cfg.RunAs == "" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Reloading service", "service", cfg.Name, "manager", serviceManager, "runAs", cfg.RunAs)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		// If reload fails, try restart as fallback
		s.logger.Debug("Reload failed, trying restart", "service", cfg.Name, "error", err)
		return s.restartService(ctx, conn, serviceManager, cfg, escConfig)
	}

	if result.ExitCode != 0 {
		// If reload fails, try restart as fallback
		s.logger.Debug("Reload failed with non-zero exit code, trying restart", "service", cfg.Name, "exitCode", result.ExitCode)
		return s.restartService(ctx, conn, serviceManager, cfg, escConfig)
	}

	return true, nil
}

func (s *ServiceModule) enableService(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string
	var err error

	if cfg.RunAs != "" {
		cmdStr, err = s.buildCommand(serviceManager, "enable", cfg.Name, cfg.RunAs)
	} else {
		switch serviceManager {
		case "systemd":
			cmdStr = fmt.Sprintf("systemctl enable %s", cfg.Name)
		case "sysv":
			// For SysV, try chkconfig first, then update-rc.d
			cmdStr = fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig %s on) || (command -v update-rc.d >/dev/null 2>&1 && update-rc.d %s enable) || (echo 'No tool found to enable SysV service' >&2 && exit 1)", cfg.Name, cfg.Name)
		case "openrc":
			cmdStr = fmt.Sprintf("rc-update add %s", cfg.Name)
		case "launchctl":
			cmdStr = fmt.Sprintf("launchctl enable %s", cfg.Name)
		case "windows":
			cmdStr = fmt.Sprintf("sc config %s start= auto", cfg.Name)
		default:
			return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
		}
	}

	if err != nil {
		return false, err
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" && cfg.RunAs == "" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Enabling service", "service", cfg.Name, "manager", serviceManager, "runAs", cfg.RunAs)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to enable service %s: %w", cfg.Name, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to enable service %s: exit code %d, stderr: %s", cfg.Name, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) disableService(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string
	var err error

	if cfg.RunAs != "" {
		cmdStr, err = s.buildCommand(serviceManager, "disable", cfg.Name, cfg.RunAs)
	} else {
		switch serviceManager {
		case "systemd":
			cmdStr = fmt.Sprintf("systemctl disable %s", cfg.Name)
		case "sysv":
			// For SysV, try chkconfig first, then update-rc.d
			cmdStr = fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig %s off) || (command -v update-rc.d >/dev/null 2>&1 && update-rc.d %s disable) || (echo 'No tool found to disable SysV service' >&2 && exit 1)", cfg.Name, cfg.Name)
		case "openrc":
			cmdStr = fmt.Sprintf("rc-update del %s", cfg.Name)
		case "launchctl":
			cmdStr = fmt.Sprintf("launchctl disable %s", cfg.Name)
		case "windows":
			cmdStr = fmt.Sprintf("sc config %s start= disabled", cfg.Name)
		default:
			return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
		}
	}

	if err != nil {
		return false, err
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" && cfg.RunAs == "" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Disabling service", "service", cfg.Name, "manager", serviceManager, "runAs", cfg.RunAs)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to disable service %s: %w", cfg.Name, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to disable service %s: exit code %d, stderr: %s", cfg.Name, result.ExitCode, result.Stderr)
	}

	return true, nil
}
