package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// ShellModule handles shell command execution on remote hosts
type ShellModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// ShellConfig represents configuration for shell command execution
type ShellConfig struct {
	Command     string            `yaml:"command" json:"command"`
	Shell       string            `yaml:"shell,omitempty" json:"shell,omitempty"`
	Chdir       string            `yaml:"chdir,omitempty" json:"chdir,omitempty"`
	ChangedWhen string            `yaml:"changed_when,omitempty" json:"changed_when,omitempty"`
	Environment map[string]string `yaml:"environment,omitempty" json:"environment,omitempty"`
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

func (s *ShellModule) Validate(config any) error {
	cfg, err := module.ValidateConfigMap("shell", config)
	if err != nil {
		return err
	}

	allowedFields := map[string]struct{}{
		"command":         {},
		"shell":           {},
		"chdir":           {},
		"changed_when":    {},
		"environment":     {},
		"_host":           {},
		"_host_address":   {},
		"_host_key":       {},
		"_host_os_family": {},
	}

	unsupportedFields := make([]string, 0)
	for key := range cfg {
		if _, allowed := allowedFields[key]; !allowed {
			unsupportedFields = append(unsupportedFields, key)
		}
	}

	if len(unsupportedFields) > 0 {
		sort.Strings(unsupportedFields)
		return diagnostic.ModuleUnsupportedFieldsError(
			"shell",
			unsupportedFields,
			[]string{"command", "shell", "chdir", "changed_when", "environment"},
		)
	}

	if _, err := module.ParseRequiredStringField("shell", cfg, "command"); err != nil {
		return err
	}

	if changedWhen, err := module.ParseOptionalStringField("shell", cfg, "changed_when"); err != nil {
		return err
	} else if strings.TrimSpace(changedWhen) != "" && !strings.EqualFold(changedWhen, "always") && !strings.EqualFold(changedWhen, "never") {
		if err := condition.Validate(changedWhen); err != nil {
			return diagnostic.ModuleValidationError("shell", fmt.Sprintf("invalid changed_when expression: %v", err))
		}
	}

	return nil
}

func (s *ShellModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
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
	if esc, ok := connector.EscalationFromContext(ctx); ok && esc != nil && esc.User != "" {
		changes = append(changes, fmt.Sprintf("Run as user: %s", esc.User))
	}
	if cfg.ChangedWhen != "" {
		changes = append(changes, fmt.Sprintf("Report changed when: %s", cfg.ChangedWhen))
	}
	if len(cfg.Environment) > 0 {
		envStrs := make([]string, 0, len(cfg.Environment))
		for k, v := range cfg.Environment {
			envStrs = append(envStrs, fmt.Sprintf("%s=%s", k, v))
		}
		changes = append(changes, fmt.Sprintf("Environment: %s", strings.Join(envStrs, ", ")))
	}

	return &module.PlanResult{
		WillChange: true,
		Changes:    changes,
		Details: map[string]any{
			"shell":        cfg.Shell,
			"command":      cfg.Command,
			"chdir":        cfg.Chdir,
			"changed_when": cfg.ChangedWhen,
		},
	}, nil
}

func (s *ShellModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, s.connManager, s.logger)
	if err != nil {
		return nil, err
	}

	// Identity for this step comes from the step-level `as` declaration.
	targetUser := hostCtx.Escalation.User

	s.logger.Debug("Applying shell command", "command", cfg.Command, "host", hostCtx.HostID)

	// First, attach environment variables to the core command
	cmd := cfg.Command
	if len(cfg.Environment) > 0 {
		envParts := make([]string, 0, len(cfg.Environment))
		for k, v := range cfg.Environment {
			envParts = append(envParts, fmt.Sprintf("%s=%s", k, shellQuote(v)))
		}
		envStr := strings.Join(envParts, " ")
		cmd = fmt.Sprintf("%s %s", envStr, cmd)
	}

	// Then, handle directory changes
	if cfg.Chdir != "" {
		cmd = fmt.Sprintf("cd %s && %s", shellQuote(cfg.Chdir), cmd)
	} else if targetUser != "" {
		cmd = fmt.Sprintf("cd ~%s 2>/dev/null || cd && %s", targetUser, cmd)
	}

	// Execute the command using the connection
	logCommand := cmd
	var result *connector.CommandResult

	// Handle user switching (as.user) and optional shell wrapping
	if targetUser != "" {
		// Detect OS to handle cross-platform user switching
		osCheckCmd := "uname -s"
		osResult, err := hostCtx.Connection.ExecuteCommand(ctx, osCheckCmd)
		if err != nil {
			s.logger.Error("Failed to detect OS for user switching", "error", err)
			return nil, fmt.Errorf("failed to detect OS for user switching: %w", err)
		}
		osName := strings.TrimSpace(osResult.Stdout)

		if strings.Contains(osName, "MINGW") || strings.Contains(osName, "CYGWIN") || strings.Contains(osName, "MSYS") || strings.Contains(strings.ToLower(osName), "windows") {
			// Windows - user switching is not supported via this module yet
			return nil, fmt.Errorf("user switching via 'as' is not supported on Windows hosts")
		}

		targetShell := cfg.Shell
		if targetShell == "" {
			targetShell = "sh"
		}
		escapedCmd := strings.ReplaceAll(cmd, "'", "'\\''")
		cmd = fmt.Sprintf("%s -c '%s'", targetShell, escapedCmd)
		logCommand = cmd

		escalationCfg := hostCtx.Escalation
		escalationCfg.User = targetUser

		s.logger.Debug("Executing command with escalation", "command", logCommand, "user", targetUser)
		result, err = hostCtx.Connection.ExecuteEscalatedCommand(ctx, cmd, escalationCfg)
	} else {
		if cfg.Shell != "" {
			escapedCmd := strings.ReplaceAll(cmd, "'", "'\\''")
			cmd = fmt.Sprintf("%s -c '%s'", cfg.Shell, escapedCmd)
			logCommand = cmd
		}

		s.logger.Debug("Executing command", "command", logCommand)
		result, err = hostCtx.Connection.ExecuteCommand(ctx, cmd)
	}
	if err != nil {
		s.logger.Error("Command execution failed", "command", logCommand, "error", err)
		return nil, fmt.Errorf("failed to execute command: %w", err)
	}

	message := fmt.Sprintf("Command executed: %s", cfg.Command)
	changed, err := s.evaluateChangedWhen(cfg.ChangedWhen, result)
	if err != nil {
		return nil, fmt.Errorf("failed to evaluate changed_when: %w", err)
	}

	changes := []string{fmt.Sprintf("Executed: %s", cfg.Command)}
	if !changed {
		message = fmt.Sprintf("Command executed with no reported changes: %s", cfg.Command)
		changes = []string{fmt.Sprintf("Executed without reported change: %s", cfg.Command)}
	}

	if result.ExitCode != 0 {
		s.logger.Error("Command failed", "exitCode", result.ExitCode, "stderr", result.Stderr)
		return nil, fmt.Errorf("command failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	s.logger.Debug("Command executed successfully", "exitCode", result.ExitCode, "duration", result.Duration)
	return &module.ApplyResult{
		Changed: changed,
		Message: message,
		Changes: changes,
		Details: map[string]any{
			"command":         cfg.Command,
			"exit_code":       result.ExitCode,
			"stdout":          result.Stdout,
			"stderr":          result.Stderr,
			"duration":        result.Duration.String(),
			"changed_when":    cfg.ChangedWhen,
			"reported_change": changed,
		},
	}, nil
}

func (s *ShellModule) evaluateChangedWhen(changedWhen string, result *connector.CommandResult) (bool, error) {
	trimmed := strings.TrimSpace(changedWhen)
	if trimmed == "" || strings.EqualFold(trimmed, "always") {
		return true, nil
	}

	if strings.EqualFold(trimmed, "never") {
		return false, nil
	}

	resultVars := map[string]any{
		"exit_code":   result.ExitCode,
		"stdout":      result.Stdout,
		"stderr":      result.Stderr,
		"duration_ms": result.Duration.Milliseconds(),
	}

	variables := map[string]any{
		"exit_code":   result.ExitCode,
		"stdout":      result.Stdout,
		"stderr":      result.Stderr,
		"duration_ms": result.Duration.Milliseconds(),
		"result":      resultVars,
	}

	return condition.EvaluateWithVariables(trimmed, variables)
}

func (s *ShellModule) parseConfig(config any) (*ShellConfig, error) {
	cfgMap, err := module.ValidateConfigMap("shell", config)
	if err != nil {
		return nil, err
	}

	cfg := &ShellConfig{}

	cfg.Command, err = module.ParseRequiredStringField("shell", cfgMap, "command")
	if err != nil {
		return nil, err
	}

	if cfg.Shell, err = module.ParseOptionalStringField("shell", cfgMap, "shell"); err != nil {
		return nil, err
	}

	if cfg.Chdir, err = module.ParseOptionalStringField("shell", cfgMap, "chdir"); err != nil {
		return nil, err
	}

	if cfg.ChangedWhen, err = module.ParseOptionalStringField("shell", cfgMap, "changed_when"); err != nil {
		return nil, err
	}


	if cfg.Environment, err = module.ParseOptionalStringMapField("shell", cfgMap, "environment"); err != nil {
		return nil, err
	}

	return cfg, nil
}
