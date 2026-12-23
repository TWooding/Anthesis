package builtin

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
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

func (s *ServiceModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"name", "state", "enabled", "handler", "run_as"},
	}
}

func (s *ServiceModule) Validate(config any) error {
	configMap, err := module.ValidateConfigMap("service", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("service", configMap, s.ConfigSchema()); err != nil {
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
		return diagnostic.ModuleInvalidStateError("service", state, validStates)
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
		isActive, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		if err != nil {
			return nil, err
		}
		isEnabled, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")
		if err != nil {
			return nil, err
		}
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
		isActive, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		if err != nil {
			return nil, err
		}
		if !isActive {
			changes = append(changes, fmt.Sprintf("Service %s will be started", cfg.Name))
			willChange = true
		}
	case "stopped":
		isActive, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		if err != nil {
			return nil, err
		}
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
		isEnabled, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")
		if err != nil {
			return nil, err
		}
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
		Details: map[string]any{
			"service":         cfg.Name,
			"state":           cfg.State,
			"service_manager": serviceManager,
		},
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
		isActive, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
		if err != nil {
			return nil, err
		}
		isEnabled, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")
		if err != nil {
			return nil, err
		}
		status := "stopped"
		if isActive {
			status = "running"
		}
		return &module.ApplyResult{
			Changed: false,
			Message: fmt.Sprintf("Service %s is %s", cfg.Name, status),
			Details: map[string]any{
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
	isActiveBefore, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
	if err != nil {
		return nil, fmt.Errorf("failed to check service %s state: %w", cfg.Name, err)
	}
	isEnabledBefore, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-enabled")
	if err != nil {
		return nil, fmt.Errorf("failed to check service %s enabled state: %w", cfg.Name, err)
	}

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

	// Verify the actual post-action state instead of assuming it from intent.
	isActiveAfter, err := s.checkServiceState(ctx, hostCtx.Connection, serviceManager, cfg, hostCtx.Escalation, "is-active")
	if err != nil {
		return nil, fmt.Errorf("failed to verify service %s state after action: %w", cfg.Name, err)
	}

	message := "No changes required"
	if changed {
		message = strings.Join(messages, "; ")
	}

	return &module.ApplyResult{
		Changed: changed,
		Message: message,
		Details: map[string]any{
			"service":         cfg.Name,
			"state":           cfg.State,
			"is_active":       isActiveBefore,
			"is_active_after": isActiveAfter,
			"is_enabled":      isEnabledBefore,
			"enabled":         cfg.Enabled,
			"service_manager": serviceManager,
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

	// Auto-detect OS using the shared helper
	osName := detectOS(ctx, conn, "")
	s.logger.Debug("Detected OS", "os", osName)

	switch {
	case strings.Contains(osName, "linux"):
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

	case strings.Contains(osName, "darwin"):
		// macOS uses launchctl
		s.logger.Debug("Detected macOS, using launchctl")
		return "launchctl", nil

	case strings.Contains(osName, "windows") || strings.Contains(osName, "mingw") || strings.Contains(osName, "cygwin") || strings.Contains(osName, "msys"):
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

	result, err := escalatedExecuteLogin(ctx, conn, cmdStr, &escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to check service %s state: %w", cfg.Name, err)
	}
	if result == nil {
		return false, fmt.Errorf("failed to check service %s state: no result", cfg.Name)
	}

	return result.ExitCode == 0, nil
}

func (s *ServiceModule) handleServiceState(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	// First check if the service is already in the desired state
	if cfg.State == "started" {
		isActive, err := s.checkServiceState(ctx, conn, serviceManager, cfg, escConfig, "is-active")
		if err != nil {
			return false, err
		}
		if isActive {
			return false, nil // Already started
		}
		return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "start")
	}

	if cfg.State == "stopped" {
		isActive, err := s.checkServiceState(ctx, conn, serviceManager, cfg, escConfig, "is-active")
		if err != nil {
			return false, err
		}
		if !isActive {
			return false, nil // Already stopped
		}
		return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "stop")
	}

	switch cfg.State {
	case "restarted":
		return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "restart")
	case "reloaded":
		return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "reload")
	}
	return false, nil
}

func (s *ServiceModule) handleServiceEnable(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	if cfg.Enabled == nil {
		return false, nil
	}

	isEnabled, err := s.checkServiceState(ctx, conn, serviceManager, cfg, escConfig, "is-enabled")
	if err != nil {
		return false, err
	}

	if *cfg.Enabled {
		if isEnabled {
			return false, nil // Already enabled
		}
		return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "enable")
	}

	if !isEnabled {
		return false, nil // Already disabled
	}
	return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "disable")
}

func (s *ServiceModule) buildCommand(serviceManager, action, serviceName, runAs string) (string, error) {
	var cmdStr string

	if runAs != "" && serviceManager != "windows" {
		switch serviceManager {
		case "systemd":
			// For systemd user services, we need environment setup
			// We use sudo to switch user and run systemctl --user
			inner := fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/$(id -u %s) DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$(id -u %s)/bus systemctl --user %s %s",
				shellQuote(runAs), shellQuote(runAs), action, shellQuote(serviceName))
			cmdStr = fmt.Sprintf("sudo -u %s bash -c %s", shellQuote(runAs), shellQuote(inner))
		default:
			return "", fmt.Errorf("run_as is currently only supported with systemd on Linux, not %s", serviceManager)
		}
		return cmdStr, nil
	}

	name := shellQuote(serviceName)
	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl %s %s", action, name)
	case "sysv":
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("service %s status", name)
		case "is-enabled":
			// For SysV, try chkconfig first, then update-rc.d
			cmdStr = fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig --list %s | grep -q ':on') || (command -v update-rc.d >/dev/null 2>&1 && ls /etc/rc[2345].d/S*%s >/dev/null 2>&1) || (echo 'No tool found to check SysV service enabled status' >&2 && exit 1)", name, name)
		default:
			cmdStr = fmt.Sprintf("service %s %s", name, action)
		}
	case "openrc":
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("rc-service %s status", name)
		case "is-enabled":
			cmdStr = fmt.Sprintf("rc-update show | grep -E %s", shellQuote(fmt.Sprintf(`^\s*%s\s*\|.*default.*`, serviceName)))
		default:
			cmdStr = fmt.Sprintf("rc-service %s %s", name, action)
		}
	case "launchctl":
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("launchctl list | grep -q %s", name)
		case "is-enabled":
			// launchctl doesn't really have an is-enabled separate from loaded
			cmdStr = fmt.Sprintf("launchctl list | grep -q %s", name)
		default:
			cmdStr = fmt.Sprintf("launchctl %s %s", action, name)
		}
	case "windows":
		nameArg, err := cmdQuote(serviceName)
		if err != nil {
			return "", err
		}
		switch action {
		case "is-active":
			cmdStr = fmt.Sprintf("sc query %s | findstr RUNNING", nameArg)
		case "is-enabled":
			cmdStr = fmt.Sprintf("sc qc %s | findstr AUTO_START", nameArg)
		default:
			cmdStr = fmt.Sprintf("sc %s %s", action, nameArg)
		}
	default:
		return "", fmt.Errorf("unsupported service manager: %s", serviceManager)
	}
	return cmdStr, nil
}

// serviceActionLogMessages maps a service action to the gerund used in its
// debug log line.
var serviceActionLogMessages = map[string]string{
	"start":   "Starting service",
	"stop":    "Stopping service",
	"restart": "Restarting service",
	"reload":  "Reloading service",
	"enable":  "Enabling service",
	"disable": "Disabling service",
}

// buildActionCommand builds the command for a mutating service action. When
// run_as is set it defers to buildCommand (sudo to a user); otherwise it
// reproduces each service manager's action-specific form, including the
// managers whose restart/enable semantics differ from the generic forms.
func (s *ServiceModule) buildActionCommand(serviceManager, action string, cfg *ServiceConfig) (string, error) {
	if cfg.RunAs != "" {
		return s.buildCommand(serviceManager, action, cfg.Name, cfg.RunAs)
	}

	name := shellQuote(cfg.Name)
	switch serviceManager {
	case "systemd":
		return fmt.Sprintf("systemctl %s %s", action, name), nil
	case "sysv":
		switch action {
		case "enable":
			// For SysV, try chkconfig first, then update-rc.d
			return fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig %s on) || (command -v update-rc.d >/dev/null 2>&1 && update-rc.d %s enable) || (echo 'No tool found to enable SysV service' >&2 && exit 1)", name, name), nil
		case "disable":
			// For SysV, try chkconfig first, then update-rc.d
			return fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig %s off) || (command -v update-rc.d >/dev/null 2>&1 && update-rc.d %s disable) || (echo 'No tool found to disable SysV service' >&2 && exit 1)", name, name), nil
		default:
			return fmt.Sprintf("service %s %s", name, action), nil
		}
	case "openrc":
		switch action {
		case "enable":
			return fmt.Sprintf("rc-update add %s", name), nil
		case "disable":
			return fmt.Sprintf("rc-update del %s", name), nil
		default:
			return fmt.Sprintf("rc-service %s %s", name, action), nil
		}
	case "launchctl":
		switch action {
		case "restart", "reload":
			// For launchctl, restart/reload means stop then start
			return fmt.Sprintf("launchctl stop %s; launchctl start %s", name, name), nil
		default:
			return fmt.Sprintf("launchctl %s %s", action, name), nil
		}
	case "windows":
		nameArg, err := cmdQuote(cfg.Name)
		if err != nil {
			return "", err
		}
		switch action {
		case "restart", "reload":
			// For Windows, restart/reload via stop and start
			return fmt.Sprintf("sc stop %s & sc start %s", nameArg, nameArg), nil
		case "enable":
			return fmt.Sprintf("sc config %s start= auto", nameArg), nil
		case "disable":
			return fmt.Sprintf("sc config %s start= disabled", nameArg), nil
		default:
			return fmt.Sprintf("sc %s %s", action, nameArg), nil
		}
	default:
		return "", fmt.Errorf("unsupported service manager: %s", serviceManager)
	}
}

// applyServiceAction runs a single mutating service action (start, stop,
// restart, reload, enable, or disable) over the login shell and reports
// whether anything changed. A failed reload falls back to a restart.
func (s *ServiceModule) applyServiceAction(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig, action string) (bool, error) {
	// launchctl and Windows sc have no reload primitive; restart instead.
	if action == "reload" && (serviceManager == "launchctl" || serviceManager == "windows") {
		action = "restart"
	}

	cmdStr, err := s.buildActionCommand(serviceManager, action, cfg)
	if err != nil {
		return false, err
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	s.logger.Debug(serviceActionLogMessages[action], "service", cfg.Name, "manager", serviceManager, "runAs", cfg.RunAs)
	result, err := escalatedExecuteLogin(ctx, conn, cmdStr, &escConfig)
	if err != nil {
		if action == "reload" {
			// If reload fails, try restart as fallback
			s.logger.Debug("Reload failed, trying restart", "service", cfg.Name, "error", err)
			return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "restart")
		}
		return false, fmt.Errorf("failed to %s service %s: %w", action, cfg.Name, err)
	}
	if result == nil {
		return false, fmt.Errorf("failed to %s service %s: no result", action, cfg.Name)
	}

	if result.ExitCode != 0 {
		if action == "reload" {
			// If reload fails, try restart as fallback
			s.logger.Debug("Reload failed with non-zero exit code, trying restart", "service", cfg.Name, "exitCode", result.ExitCode)
			return s.applyServiceAction(ctx, conn, serviceManager, cfg, escConfig, "restart")
		}
		return false, fmt.Errorf("failed to %s service %s: exit code %d, stderr: %s", action, cfg.Name, result.ExitCode, result.Stderr)
	}

	return true, nil
}
