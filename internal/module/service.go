package module

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	_ "github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// ServiceModule handles service management across different operating systems
type ServiceModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// ServiceConfig represents configuration for service operations
type ServiceConfig struct {
	Name    string `yaml:"name" json:"name"`
	State   string `yaml:"state" json:"state"`                         // started, stopped, restarted, reloaded
	Enabled *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"` // true, false, nil for no change
	Handler string `yaml:"handler,omitempty" json:"handler,omitempty"` // systemd, sysv, openrc, launchctl, windows (auto-detect if not specified)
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

func (s *ServiceModule) Version() string {
	return "1.0.0"
}

func (s *ServiceModule) Validate(config any) error {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return fmt.Errorf("configuration must be a map")
	}

	name, ok := configMap["name"].(string)
	if !ok || name == "" {
		return fmt.Errorf("service name is required")
	}

	state, ok := configMap["state"].(string)
	if !ok {
		return fmt.Errorf("service state is required")
	}

	validStates := []string{"started", "stopped", "restarted", "reloaded"}
	if !slices.Contains(validStates, state) {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	return nil
}

func (s *ServiceModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	changes := []string{}
	willChange := true

	switch cfg.State {
	case "started":
		changes = append(changes, fmt.Sprintf("Ensure service %s is started", cfg.Name))
	case "stopped":
		changes = append(changes, fmt.Sprintf("Ensure service %s is stopped", cfg.Name))
	case "restarted":
		changes = append(changes, fmt.Sprintf("Restart service %s", cfg.Name))
	case "reloaded":
		changes = append(changes, fmt.Sprintf("Reload service %s", cfg.Name))
	}

	if cfg.Enabled != nil {
		if *cfg.Enabled {
			changes = append(changes, fmt.Sprintf("Enable service %s", cfg.Name))
		} else {
			changes = append(changes, fmt.Sprintf("Disable service %s", cfg.Name))
		}
	}

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
	}, nil
}

func (s *ServiceModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	// Get host information from config
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	hostID, ok := configMap["_host"].(string)
	if !ok {
		return nil, fmt.Errorf("host information not available in config")
	}

	hostPassword, _ := configMap["_host_password"].(string)

	// Get connection
	if s.connManager == nil {
		return nil, fmt.Errorf("connection manager not initialized")
	}

	conn, err := s.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	escConfig := connector.EscalationConfig{
		Method:   "sudo",
		Password: hostPassword,
	}

	serviceManager, err := s.detectServiceManager(ctx, conn, cfg.Handler)
	if err != nil {
		return nil, fmt.Errorf("failed to detect service manager: %w", err)
	}

	changed := false
	var messages []string

	// Handle service state
	stateChanged, err := s.handleServiceState(ctx, conn, serviceManager, cfg, escConfig)
	if err != nil {
		return nil, err
	}
	if stateChanged {
		changed = true
		messages = append(messages, fmt.Sprintf("Service %s %s", cfg.Name, cfg.State))
	}

	// Handle enable/disable
	if cfg.Enabled != nil {
		enableChanged, err := s.handleServiceEnable(ctx, conn, serviceManager, cfg, escConfig)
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

	return &ApplyResult{
		Changed: changed,
		Message: message,
		Details: map[string]interface{}{
			"service":         cfg.Name,
			"state":           cfg.State,
			"enabled":         cfg.Enabled,
			"service_manager": serviceManager,
		},
	}, nil
}

func (s *ServiceModule) parseConfig(config any) (*ServiceConfig, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	cfg := &ServiceConfig{
		Name:  configMap["name"].(string),
		State: configMap["state"].(string),
	}

	if enabled, exists := configMap["enabled"]; exists {
		if enabledBool, ok := enabled.(bool); ok {
			cfg.Enabled = &enabledBool
		}
	}

	if handler, exists := configMap["handler"]; exists {
		if handlerStr, ok := handler.(string); ok {
			cfg.Handler = handlerStr
		}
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

func (s *ServiceModule) handleServiceState(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	switch cfg.State {
	case "started":
		return s.startService(ctx, conn, serviceManager, cfg.Name, escConfig)
	case "stopped":
		return s.stopService(ctx, conn, serviceManager, cfg.Name, escConfig)
	case "restarted":
		return s.restartService(ctx, conn, serviceManager, cfg.Name, escConfig)
	case "reloaded":
		return s.reloadService(ctx, conn, serviceManager, cfg.Name, escConfig)
	}
	return false, nil
}

func (s *ServiceModule) handleServiceEnable(ctx context.Context, conn connector.Connection, serviceManager string, cfg *ServiceConfig, escConfig connector.EscalationConfig) (bool, error) {
	if cfg.Enabled == nil {
		return false, nil
	}

	if *cfg.Enabled {
		return s.enableService(ctx, conn, serviceManager, cfg.Name, escConfig)
	}
	return s.disableService(ctx, conn, serviceManager, cfg.Name, escConfig)
}

func (s *ServiceModule) startService(ctx context.Context, conn connector.Connection, serviceManager, serviceName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string

	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl start %s", serviceName)
	case "sysv":
		cmdStr = fmt.Sprintf("service %s start", serviceName)
	case "openrc":
		cmdStr = fmt.Sprintf("rc-service %s start", serviceName)
	case "launchctl":
		cmdStr = fmt.Sprintf("launchctl start %s", serviceName)
	case "windows":
		cmdStr = fmt.Sprintf("sc start %s", serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Starting service", "service", serviceName, "manager", serviceManager)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to start service %s: %w", serviceName, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to start service %s: exit code %d, stderr: %s", serviceName, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) stopService(ctx context.Context, conn connector.Connection, serviceManager, serviceName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string

	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl stop %s", serviceName)
	case "sysv":
		cmdStr = fmt.Sprintf("service %s stop", serviceName)
	case "openrc":
		cmdStr = fmt.Sprintf("rc-service %s stop", serviceName)
	case "launchctl":
		cmdStr = fmt.Sprintf("launchctl stop %s", serviceName)
	case "windows":
		cmdStr = fmt.Sprintf("sc stop %s", serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Stopping service", "service", serviceName, "manager", serviceManager)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to stop service %s: %w", serviceName, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to stop service %s: exit code %d, stderr: %s", serviceName, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) restartService(ctx context.Context, conn connector.Connection, serviceManager, serviceName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string

	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl restart %s", serviceName)
	case "sysv":
		cmdStr = fmt.Sprintf("service %s restart", serviceName)
	case "openrc":
		cmdStr = fmt.Sprintf("rc-service %s restart", serviceName)
	case "launchctl":
		// For launchctl, we need to stop and start
		cmdStr = fmt.Sprintf("launchctl stop %s; launchctl start %s", serviceName, serviceName)
	case "windows":
		// For Windows, restart via stop and start
		cmdStr = fmt.Sprintf("sc stop %s & sc start %s", serviceName, serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Restarting service", "service", serviceName, "manager", serviceManager)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to restart service %s: %w", serviceName, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to restart service %s: exit code %d, stderr: %s", serviceName, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) reloadService(ctx context.Context, conn connector.Connection, serviceManager, serviceName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string

	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl reload %s", serviceName)
	case "sysv":
		cmdStr = fmt.Sprintf("service %s reload", serviceName)
	case "openrc":
		cmdStr = fmt.Sprintf("rc-service %s reload", serviceName)
	case "launchctl":
		// launchctl doesn't have reload, use restart
		return s.restartService(ctx, conn, serviceManager, serviceName, escConfig)
	case "windows":
		// Windows doesn't have reload, use restart
		return s.restartService(ctx, conn, serviceManager, serviceName, escConfig)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Reloading service", "service", serviceName, "manager", serviceManager)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		// If reload fails, try restart as fallback
		s.logger.Debug("Reload failed, trying restart", "service", serviceName, "error", err)
		return s.restartService(ctx, conn, serviceManager, serviceName, escConfig)
	}

	if result.ExitCode != 0 {
		// If reload fails, try restart as fallback
		s.logger.Debug("Reload failed with non-zero exit code, trying restart", "service", serviceName, "exitCode", result.ExitCode)
		return s.restartService(ctx, conn, serviceManager, serviceName, escConfig)
	}

	return true, nil
}

func (s *ServiceModule) enableService(ctx context.Context, conn connector.Connection, serviceManager, serviceName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string

	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl enable %s", serviceName)
	case "sysv":
		// For SysV, try chkconfig first, then update-rc.d
		cmdStr = fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig %s on) || (command -v update-rc.d >/dev/null 2>&1 && update-rc.d %s enable) || (echo 'No tool found to enable SysV service' >&2 && exit 1)", serviceName, serviceName)
	case "openrc":
		cmdStr = fmt.Sprintf("rc-update add %s", serviceName)
	case "launchctl":
		cmdStr = fmt.Sprintf("launchctl enable %s", serviceName)
	case "windows":
		cmdStr = fmt.Sprintf("sc config %s start= auto", serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Enabling service", "service", serviceName, "manager", serviceManager)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to enable service %s: %w", serviceName, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to enable service %s: exit code %d, stderr: %s", serviceName, result.ExitCode, result.Stderr)
	}

	return true, nil
}

func (s *ServiceModule) disableService(ctx context.Context, conn connector.Connection, serviceManager, serviceName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmdStr string

	switch serviceManager {
	case "systemd":
		cmdStr = fmt.Sprintf("systemctl disable %s", serviceName)
	case "sysv":
		// For SysV, try chkconfig first, then update-rc.d
		cmdStr = fmt.Sprintf("(command -v chkconfig >/dev/null 2>&1 && chkconfig %s off) || (command -v update-rc.d >/dev/null 2>&1 && update-rc.d %s disable) || (echo 'No tool found to disable SysV service' >&2 && exit 1)", serviceName, serviceName)
	case "openrc":
		cmdStr = fmt.Sprintf("rc-update del %s", serviceName)
	case "launchctl":
		cmdStr = fmt.Sprintf("launchctl disable %s", serviceName)
	case "windows":
		cmdStr = fmt.Sprintf("sc config %s start= disabled", serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Execute with login shell to ensure proper environment (PATH, etc.)
	if serviceManager != "windows" {
		cmdStr = fmt.Sprintf("bash -l -c '%s'", strings.ReplaceAll(cmdStr, "'", "'\\''"))
	}

	s.logger.Debug("Disabling service", "service", serviceName, "manager", serviceManager)
	result, err := conn.ExecuteEscalatedCommand(ctx, cmdStr, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to disable service %s: %w", serviceName, err)
	}

	if result.ExitCode != 0 {
		return false, fmt.Errorf("failed to disable service %s: exit code %d, stderr: %s", serviceName, result.ExitCode, result.Stderr)
	}

	return true, nil
}
