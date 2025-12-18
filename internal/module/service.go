package module

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/ssh"
)

// ServiceModule handles service management across different operating systems
type ServiceModule struct {
	sshManager *ssh.ConnectionManager
	logger     logger.Logger
}

// ServiceConfig represents configuration for service operations
type ServiceConfig struct {
	Name    string `yaml:"name" json:"name"`
	State   string `yaml:"state" json:"state"`                         // started, stopped, restarted, reloaded
	Enabled *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"` // true, false, nil for no change
}

// NewServiceModule creates a new service module
func NewServiceModule(sshManager *ssh.ConnectionManager, logger logger.Logger) *ServiceModule {
	return &ServiceModule{
		sshManager: sshManager,
		logger:     logger,
	}
}

func (s *ServiceModule) Name() string {
	return "service"
}

func (s *ServiceModule) Version() string {
	return "1.0.0"
}

func (s *ServiceModule) Validate(config interface{}) error {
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
	valid := false
	for _, validState := range validStates {
		if state == validState {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	return nil
}

func (s *ServiceModule) Plan(ctx context.Context, config interface{}) (*PlanResult, error) {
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

func (s *ServiceModule) Apply(ctx context.Context, config interface{}) (*ApplyResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	serviceManager, err := s.detectServiceManager()
	if err != nil {
		return nil, fmt.Errorf("failed to detect service manager: %w", err)
	}

	changed := false
	var messages []string

	// Handle service state
	stateChanged, err := s.handleServiceState(serviceManager, cfg)
	if err != nil {
		return nil, err
	}
	if stateChanged {
		changed = true
		messages = append(messages, fmt.Sprintf("Service %s %s", cfg.Name, cfg.State))
	}

	// Handle enable/disable
	if cfg.Enabled != nil {
		enableChanged, err := s.handleServiceEnable(serviceManager, cfg)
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

func (s *ServiceModule) parseConfig(config interface{}) (*ServiceConfig, error) {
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

	return cfg, nil
}

func (s *ServiceModule) detectServiceManager() (string, error) {
	switch runtime.GOOS {
	case "linux":
		// Check for systemd
		if _, err := exec.LookPath("systemctl"); err == nil {
			return "systemd", nil
		}
		// Check for SysV init
		if _, err := exec.LookPath("service"); err == nil {
			return "sysv", nil
		}
		// Check for OpenRC
		if _, err := exec.LookPath("rc-service"); err == nil {
			return "openrc", nil
		}
		return "", fmt.Errorf("no supported service manager found")
	case "darwin":
		// macOS uses launchctl
		if _, err := exec.LookPath("launchctl"); err == nil {
			return "launchctl", nil
		}
		return "", fmt.Errorf("launchctl not found")
	case "windows":
		// Windows uses sc command
		return "windows", nil
	default:
		return "", fmt.Errorf("unsupported operating system: %s", runtime.GOOS)
	}
}

func (s *ServiceModule) handleServiceState(serviceManager string, cfg *ServiceConfig) (bool, error) {
	switch cfg.State {
	case "started":
		return s.startService(serviceManager, cfg.Name)
	case "stopped":
		return s.stopService(serviceManager, cfg.Name)
	case "restarted":
		return s.restartService(serviceManager, cfg.Name)
	case "reloaded":
		return s.reloadService(serviceManager, cfg.Name)
	}
	return false, nil
}

func (s *ServiceModule) handleServiceEnable(serviceManager string, cfg *ServiceConfig) (bool, error) {
	if cfg.Enabled == nil {
		return false, nil
	}

	if *cfg.Enabled {
		return s.enableService(serviceManager, cfg.Name)
	}
	return s.disableService(serviceManager, cfg.Name)
}

func (s *ServiceModule) startService(serviceManager, serviceName string) (bool, error) {
	var cmd *exec.Cmd

	switch serviceManager {
	case "systemd":
		cmd = exec.Command("systemctl", "start", serviceName)
	case "sysv":
		cmd = exec.Command("service", serviceName, "start")
	case "openrc":
		cmd = exec.Command("rc-service", serviceName, "start")
	case "launchctl":
		cmd = exec.Command("launchctl", "start", serviceName)
	case "windows":
		cmd = exec.Command("sc", "start", serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Add sudo for Unix systems if needed
	if runtime.GOOS != "windows" {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		return false, fmt.Errorf("failed to start service %s: %w", serviceName, err)
	}

	return true, nil
}

func (s *ServiceModule) stopService(serviceManager, serviceName string) (bool, error) {
	var cmd *exec.Cmd

	switch serviceManager {
	case "systemd":
		cmd = exec.Command("systemctl", "stop", serviceName)
	case "sysv":
		cmd = exec.Command("service", serviceName, "stop")
	case "openrc":
		cmd = exec.Command("rc-service", serviceName, "stop")
	case "launchctl":
		cmd = exec.Command("launchctl", "stop", serviceName)
	case "windows":
		cmd = exec.Command("sc", "stop", serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Add sudo for Unix systems if needed
	if runtime.GOOS != "windows" {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		return false, fmt.Errorf("failed to stop service %s: %w", serviceName, err)
	}

	return true, nil
}

func (s *ServiceModule) restartService(serviceManager, serviceName string) (bool, error) {
	var cmd *exec.Cmd

	switch serviceManager {
	case "systemd":
		cmd = exec.Command("systemctl", "restart", serviceName)
	case "sysv":
		cmd = exec.Command("service", serviceName, "restart")
	case "openrc":
		cmd = exec.Command("rc-service", serviceName, "restart")
	case "launchctl":
		// For launchctl, we need to stop and start
		stopCmd := exec.Command("sudo", "launchctl", "stop", serviceName)
		stopCmd.Run() // Ignore error, service might not be running
		cmd = exec.Command("launchctl", "start", serviceName)
	case "windows":
		// For Windows, restart via stop and start
		stopCmd := exec.Command("sc", "stop", serviceName)
		stopCmd.Run() // Ignore error, service might not be running
		cmd = exec.Command("sc", "start", serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Add sudo for Unix systems if needed
	if runtime.GOOS != "windows" {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		return false, fmt.Errorf("failed to restart service %s: %w", serviceName, err)
	}

	return true, nil
}

func (s *ServiceModule) reloadService(serviceManager, serviceName string) (bool, error) {
	var cmd *exec.Cmd

	switch serviceManager {
	case "systemd":
		cmd = exec.Command("systemctl", "reload", serviceName)
	case "sysv":
		cmd = exec.Command("service", serviceName, "reload")
	case "openrc":
		cmd = exec.Command("rc-service", serviceName, "reload")
	case "launchctl":
		// launchctl doesn't have reload, use restart
		return s.restartService(serviceManager, serviceName)
	case "windows":
		// Windows doesn't have reload, use restart
		return s.restartService(serviceManager, serviceName)
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Add sudo for Unix systems if needed
	if runtime.GOOS != "windows" {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		// If reload fails, try restart as fallback
		return s.restartService(serviceManager, serviceName)
	}

	return true, nil
}

func (s *ServiceModule) enableService(serviceManager, serviceName string) (bool, error) {
	var cmd *exec.Cmd

	switch serviceManager {
	case "systemd":
		cmd = exec.Command("systemctl", "enable", serviceName)
	case "sysv":
		// For SysV, use chkconfig or update-rc.d depending on distribution
		if _, err := exec.LookPath("chkconfig"); err == nil {
			cmd = exec.Command("chkconfig", serviceName, "on")
		} else if _, err := exec.LookPath("update-rc.d"); err == nil {
			cmd = exec.Command("update-rc.d", serviceName, "enable")
		} else {
			return false, fmt.Errorf("no tool found to enable SysV service")
		}
	case "openrc":
		cmd = exec.Command("rc-update", "add", serviceName)
	case "launchctl":
		cmd = exec.Command("launchctl", "enable", serviceName)
	case "windows":
		cmd = exec.Command("sc", "config", serviceName, "start=", "auto")
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Add sudo for Unix systems if needed
	if runtime.GOOS != "windows" {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		return false, fmt.Errorf("failed to enable service %s: %w", serviceName, err)
	}

	return true, nil
}

func (s *ServiceModule) disableService(serviceManager, serviceName string) (bool, error) {
	var cmd *exec.Cmd

	switch serviceManager {
	case "systemd":
		cmd = exec.Command("systemctl", "disable", serviceName)
	case "sysv":
		// For SysV, use chkconfig or update-rc.d depending on distribution
		if _, err := exec.LookPath("chkconfig"); err == nil {
			cmd = exec.Command("chkconfig", serviceName, "off")
		} else if _, err := exec.LookPath("update-rc.d"); err == nil {
			cmd = exec.Command("update-rc.d", serviceName, "disable")
		} else {
			return false, fmt.Errorf("no tool found to disable SysV service")
		}
	case "openrc":
		cmd = exec.Command("rc-update", "del", serviceName)
	case "launchctl":
		cmd = exec.Command("launchctl", "disable", serviceName)
	case "windows":
		cmd = exec.Command("sc", "config", serviceName, "start=", "disabled")
	default:
		return false, fmt.Errorf("unsupported service manager: %s", serviceManager)
	}

	// Add sudo for Unix systems if needed
	if runtime.GOOS != "windows" {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		return false, fmt.Errorf("failed to disable service %s: %w", serviceName, err)
	}

	return true, nil
}
