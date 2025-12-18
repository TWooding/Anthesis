package module

import (
	"context"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/ssh"
)

// ShellModule handles shell command execution on remote hosts
type ShellModule struct {
	sshManager *ssh.ConnectionManager
	logger     logger.Logger
}

// ShellConfig represents configuration for shell command execution
type ShellConfig struct {
	Command     string            `yaml:"command" json:"command"`
	Chdir       string            `yaml:"chdir,omitempty" json:"chdir,omitempty"`
	Creates     string            `yaml:"creates,omitempty" json:"creates,omitempty"`
	Removes     string            `yaml:"removes,omitempty" json:"removes,omitempty"`
	Environment map[string]string `yaml:"environment,omitempty" json:"environment,omitempty"`
	RunAs       string            `yaml:"run_as,omitempty" json:"run_as,omitempty"`
}

// NewShellModule creates a new shell module
func NewShellModule(sshManager *ssh.ConnectionManager, logger logger.Logger) *ShellModule {
	return &ShellModule{
		sshManager: sshManager,
		logger:     logger,
	}
}

func (s *ShellModule) Name() string {
	return "shell"
}

func (s *ShellModule) Version() string {
	return "1.0.0"
}

func (s *ShellModule) Validate(config interface{}) error {
	cfg, ok := config.(map[string]interface{})
	if !ok {
		return fmt.Errorf("configuration must be a map")
	}

	command, ok := cfg["command"].(string)
	if !ok || command == "" {
		return fmt.Errorf("command is required")
	}

	return nil
}

func (s *ShellModule) Plan(ctx context.Context, config interface{}) (*PlanResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	s.logger.WithField("command", cfg.Command).Debug("Planning shell command execution")

	changes := []string{fmt.Sprintf("Execute command: %s", cfg.Command)}
	if cfg.Chdir != "" {
		changes = append(changes, fmt.Sprintf("Working directory: %s", cfg.Chdir))
	}
	if cfg.RunAs != "" {
		changes = append(changes, fmt.Sprintf("Run as user: %s", cfg.RunAs))
	}
	if len(cfg.Environment) > 0 {
		envStrs := make([]string, 0, len(cfg.Environment))
		for k, v := range cfg.Environment {
			envStrs = append(envStrs, fmt.Sprintf("%s=%s", k, v))
		}
		changes = append(changes, fmt.Sprintf("Environment: %s", strings.Join(envStrs, ", ")))
	}

	return &PlanResult{
		WillChange: true,
		Changes:    changes,
		Details: map[string]interface{}{
			"command": cfg.Command,
			"chdir":   cfg.Chdir,
			"run_as":  cfg.RunAs,
		},
	}, nil
}

func (s *ShellModule) Apply(ctx context.Context, config interface{}) (*ApplyResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostID, ok := config.(map[string]interface{})["_host"].(string)
	if !ok {
		return nil, fmt.Errorf("host information not available in config")
	}

	s.logger.WithField("command", cfg.Command).WithField("hostID", hostID).Debug("Applying shell command")

	if s.sshManager == nil {
		return nil, fmt.Errorf("SSH manager not initialized for remote operation in ShellModule.Apply")
	}

	// Get SSH connection
	conn, err := s.sshManager.GetConnection(hostID)
	if err != nil {
		s.logger.WithError(err).WithField("hostID", hostID).Error("Failed to get SSH connection")
		return nil, fmt.Errorf("failed to get SSH connection: %w", err)
	}

	// Check creates/removes conditions
	if cfg.Creates != "" {
		checkCmd := fmt.Sprintf("test -f %s", cfg.Creates)
		result, err := conn.ExecuteCommand(ctx, checkCmd)
		if err == nil && result.ExitCode == 0 {
			s.logger.WithField("creates", cfg.Creates).Debug("Command skipped because creates file exists")
			return &ApplyResult{
				Changed: false,
				Message: fmt.Sprintf("Command skipped because %s exists", cfg.Creates),
				Details: map[string]interface{}{
					"command": cfg.Command,
					"skipped": true,
					"reason":  "creates file exists",
					"run_as":  cfg.RunAs,
				},
			}, nil
		}
	}

	if cfg.Removes != "" {
		checkCmd := fmt.Sprintf("test -f %s", cfg.Removes)
		result, err := conn.ExecuteCommand(ctx, checkCmd)
		if err == nil && result.ExitCode == 0 {
			// File exists, so we should run the command to remove it
		} else {
			s.logger.WithField("removes", cfg.Removes).Debug("Command skipped because removes file does not exist")
			return &ApplyResult{
				Changed: false,
				Message: fmt.Sprintf("Command skipped because %s does not exist", cfg.Removes),
				Details: map[string]interface{}{
					"command": cfg.Command,
					"skipped": true,
					"reason":  "removes file does not exist",
					"run_as":  cfg.RunAs,
				},
			}, nil
		}
	}

	// Build the command with environment variables and chdir
	cmd := cfg.Command
	if cfg.Chdir != "" {
		cmd = fmt.Sprintf("cd %s && %s", cfg.Chdir, cmd)
	}

	if len(cfg.Environment) > 0 {
		envParts := make([]string, 0, len(cfg.Environment))
		for k, v := range cfg.Environment {
			envParts = append(envParts, fmt.Sprintf("%s=%s", k, v))
		}
		envStr := strings.Join(envParts, " ")
		cmd = fmt.Sprintf("%s %s", envStr, cmd)
	}

	// Handle run_as for user switching
	if cfg.RunAs != "" {
		// Detect OS to handle cross-platform user switching
		osCheckCmd := "uname -s"
		osResult, err := conn.ExecuteCommand(ctx, osCheckCmd)
		if err != nil {
			s.logger.WithError(err).Error("Failed to detect OS for user switching")
			return nil, fmt.Errorf("failed to detect OS for run_as: %w", err)
		}
		osName := strings.TrimSpace(osResult.Stdout)

		if strings.Contains(osName, "MINGW") || strings.Contains(osName, "CYGWIN") || strings.Contains(osName, "MSYS") {
			// Windows - user switching without password is complex, return error for now
			return nil, fmt.Errorf("run_as is not supported on Windows yet")
		} else {
			// Unix-like systems: use sudo -u
			cmd = fmt.Sprintf("sudo -u %s %s", cfg.RunAs, cmd)
		}
	}

	// Execute the command
	s.logger.WithField("command", cmd).Debug("Executing shell command")
	result, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		s.logger.WithError(err).WithField("command", cmd).Error("Failed to execute command")
		return nil, fmt.Errorf("failed to execute command: %w", err)
	}

	message := fmt.Sprintf("Command executed: %s", cfg.Command)
	changed := true

	if result.ExitCode != 0 {
		s.logger.WithField("exitCode", result.ExitCode).WithField("stderr", result.Stderr).Error("Command failed with non-zero exit code")
		return nil, fmt.Errorf("command failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	s.logger.WithField("exitCode", result.ExitCode).WithField("duration", result.Duration).Info("Command executed successfully")
	return &ApplyResult{
		Changed: changed,
		Message: message,
		Changes: []string{fmt.Sprintf("Executed: %s", cfg.Command)},
		Details: map[string]interface{}{
			"command":   cfg.Command,
			"exit_code": result.ExitCode,
			"stdout":    result.Stdout,
			"stderr":    result.Stderr,
			"duration":  result.Duration.String(),
			"run_as":    cfg.RunAs,
		},
	}, nil
}

func (s *ShellModule) parseConfig(config interface{}) (*ShellConfig, error) {
	cfg := &ShellConfig{}
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	cfg.Command = configMap["command"].(string)

	if chdir, ok := configMap["chdir"].(string); ok {
		cfg.Chdir = chdir
	}

	if creates, ok := configMap["creates"].(string); ok {
		cfg.Creates = creates
	}

	if removes, ok := configMap["removes"].(string); ok {
		cfg.Removes = removes
	}

	if runAs, ok := configMap["run_as"].(string); ok {
		cfg.RunAs = runAs
	}

	if env, ok := configMap["environment"].(map[string]interface{}); ok {
		cfg.Environment = make(map[string]string)
		for k, v := range env {
			if strVal, ok := v.(string); ok {
				cfg.Environment[k] = strVal
			}
		}
	}

	return cfg, nil
}
