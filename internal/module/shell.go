package module

import (
	"context"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	_ "github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// ShellModule handles shell command execution on remote hosts
type ShellModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// ShellConfig represents configuration for shell command execution
type ShellConfig struct {
	Command      string            `yaml:"command" json:"command"`
	Shell        string            `yaml:"shell,omitempty" json:"shell,omitempty"`
	Chdir        string            `yaml:"chdir,omitempty" json:"chdir,omitempty"`
	Creates      string            `yaml:"creates,omitempty" json:"creates,omitempty"`
	Removes      string            `yaml:"removes,omitempty" json:"removes,omitempty"`
	Environment  map[string]string `yaml:"environment,omitempty" json:"environment,omitempty"`
	RunAs        string            `yaml:"run_as,omitempty" json:"run_as,omitempty"`
	SudoPassword string            `yaml:"-" json:"-"`
}

// NewShellModule creates a new shell module
func NewShellModule(connManager connector.Manager, logger logger.Logger) *ShellModule {
	return &ShellModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (s *ShellModule) Name() string {
	return "shell"
}

func (s *ShellModule) Version() string {
	return "1.0.0"
}

func (s *ShellModule) Validate(config any) error {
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

func (s *ShellModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	s.logger.Debug("Planning shell command", "command", cfg.Command)

	changes := []string{fmt.Sprintf("Execute command: %s", cfg.Command)}
	if cfg.Shell != "" {
		changes = append(changes, fmt.Sprintf("Using shell: %s", cfg.Shell))
	}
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
		Chshell":   cfg.Shell,
			"anges:    changes,
		Details: map[string]interface{}{
			"command": cfg.Command,
			"chdir":   cfg.Chdir,
			"run_as":  cfg.RunAs,
		},
	}, nil
}

func (s *ShellModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostID, ok := config.(map[string]interface{})["_host"].(string)
	if !ok {
		return nil, fmt.Errorf("host information not available in config")
	}

	s.logger.Debug("Applying shell command", "command", cfg.Command, "host", hostID)

	if s.connManager == nil {
		return nil, fmt.Errorf("connection manager not initialized for remote operation in ShellModule.Apply")
	}

	// Get connection
	conn, err := s.connManager.GetConnection(hostID)
	if err != nil {
		s.logger.Error("Failed to get connection", "host", hostID, "error", err)
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	// Check creates/removes conditions
	if cfg.Creates != "" {
		checkCmd := fmt.Sprintf("test -f %s", cfg.Creates)
		result, err := conn.ExecuteCommand(ctx, checkCmd)
		if err == nil && result.ExitCode == 0 {
			s.logger.Debug("Command skipped, creates file exists", "path", cfg.Creates)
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
			s.logger.Debug("Command skipped, removes file does not exist", "path", cfg.Removes)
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
			s.logger.Error("Failed to detect OS for user switching", "error", err)
			return nil, fmt.Errorf("failed to detect OS for run_as: %w", err)
		}
		osName := strings.TrimSpace(osResult.Stdout)

		if strings.Contains(osName, "MINGW") || strings.Contains(osName, "CYGWIN") || strings.Contains(osName, "MSYS") {
			// Windows - user switching without password is complex, return error for now
			shell := "/bin/sh"
			if cfg.Shell != "" {
				shell = cfg.Shell
			}
			
			escapedCmd := strings.ReplaceAll(cmd, "'", "'\\''")
			wrappedCmd := fmt.Sprintf("%s -c '%s'", shell, escapedCmd)

			if cfg.SudoPassword != "" {
				// Escape single quotes in password for safe echo
				safePass := strings.ReplaceAll(cfg.SudoPassword, "'", "'\\''")
				// Use -S to read password from stdin
				// -k ensures sudo ignores cached credentials and asks for password
				cmd = fmt.Sprintf("echo '%s' | sudo -S -k -u %s %s", safePass, cfg.RunAs, wrappedCmd)
			} else {
				cmd = fmt.Sprintf("sudo -u %s %s", cfg.RunAs, wrappedCmd)
			}
		}
	} else if cfg.Shell != "" {
		// Wrap command in specific shell if provided (and not using RunAs)
		escapedCmd := strings.ReplaceAll(cmd, "'", "'\\''")
		cmd = fmt.Sprintf("%s -c '%s'", cfg.Shell, escapedCmd)	cmd = fmt.Sprintf("echo '%s' | sudo -S -k -u %s %s", safePass, cfg.RunAs, wrappedCmd)
			} else {
				cmd = fmt.Sprintf("sudo -u %s %s", cfg.RunAs, wrappedCmd)
			}
		}
	}

	// Execute the command
	// Redact password from logs if present
	logCommand := cmd
	if cfg.SudoPassword != "" {
		logCommand = strings.ReplaceAll(cmd, cfg.SudoPassword, "******")
	}
	s.logger.Debug("Executing command", "command", logCommand)

	result, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		s.logger.Error("Command execution failed", "command", logCommand, "error", err)
		return nil, fmt.Errorf("failed to execute command: %w", err)
	}

	message := fmt.Sprintf("Command executed: %s", cfg.Command)
	changed := true

	if result.ExitCode != 0 {
		s.logger.Error("Command failed", "exitCode", result.ExitCode, "stderr", result.Stderr)
		return nil, fmt.Errorf("command failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	s.logger.Debug("Command executed successfully", "exitCode", result.ExitCode, "duration", result.Duration)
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

func (s *ShellModule) parseConfig(config any) (*ShellConfig, error) {
	cfg := &ShellConfig{}
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	cfg.Command = configMap["command"].(string)

	if shell, ok := configMap["shell"].(string); ok {
		cfg.Shell = shell
	}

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

	// Internal fields
	if sudoPass, ok := configMap["_host_password"].(string); ok {
		cfg.SudoPassword = sudoPass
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
