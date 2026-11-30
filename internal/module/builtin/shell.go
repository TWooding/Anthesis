package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"fmt"
	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	"runtime"
	"sort"
	"strings"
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

	if envMap, err := module.ParseOptionalStringMapField("shell", cfg, "environment"); err != nil {
		return err
	} else {
		for k := range envMap {
			if !isValidEnvKey(k) {
				return diagnostic.ModuleValidationError("shell", fmt.Sprintf("invalid environment variable name %q", k))
			}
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
		envKeys := make([]string, 0, len(cfg.Environment))
		for k := range cfg.Environment {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		envStrs := make([]string, 0, len(envKeys))
		for _, k := range envKeys {
			envStrs = append(envStrs, fmt.Sprintf("%s=%s", k, cfg.Environment[k]))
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

	windowsTarget := isWindowsShellTarget(config, hostCtx.Connection)
	winrmTarget := isWinRMConn(hostCtx.Connection)
	lowerShell := strings.ToLower(strings.TrimSpace(cfg.Shell))
	wantsPowerShell := lowerShell == "powershell" || lowerShell == "powershell.exe" || lowerShell == "pwsh" || lowerShell == "pwsh.exe"

	cmd := cfg.Command
	execCtx := ctx

	if windowsTarget {
		if targetUser != "" && !strings.EqualFold(strings.TrimSpace(targetUser), strings.TrimSpace(hostCtx.Connection.User())) {
			return nil, fmt.Errorf("user switching via 'as' is not supported on Windows hosts")
		}

		if winrmTarget && !wantsPowerShell && len(cfg.Environment) == 0 {
			// Pure WinRM cmd.exe execution (supports %ENV% syntax and cd /d)
			if cfg.Chdir != "" {
				chdirArg, qErr := cmdQuote(strings.ReplaceAll(cfg.Chdir, "/", `\`))
				if qErr != nil {
					return nil, qErr
				}
				cmd = fmt.Sprintf("cd /d %s && %s", chdirArg, cmd)
			}
			if cfg.Shell != "" && lowerShell != "cmd" && lowerShell != "cmd.exe" {
				cmdArg, qErr := cmdQuote(cmd)
				if qErr != nil {
					return nil, qErr
				}
				cmd = fmt.Sprintf("%s /c %s", cfg.Shell, cmdArg)
			}
		} else {
			// PowerShell execution (either LocalConnection on Windows, explicit shell: powershell/pwsh,
			// or stdin-backed environment variable delivery over WinRM).
			var psParts []string
			if len(cfg.Environment) > 0 {
				envKeys := make([]string, 0, len(cfg.Environment))
				for k := range cfg.Environment {
					envKeys = append(envKeys, k)
				}
				sort.Strings(envKeys)

				var stdinBuf strings.Builder
				for _, k := range envKeys {
					v := strings.ReplaceAll(cfg.Environment[k], "\r", "")
					v = strings.ReplaceAll(v, "\n", "")
					stdinBuf.WriteString(v)
					stdinBuf.WriteByte('\n')
					psParts = append(psParts, fmt.Sprintf("$env:%s = [Console]::In.ReadLine()", k))
				}
				execCtx = connector.WithStdin(ctx, []byte(stdinBuf.String()))
			}
			if cfg.Chdir != "" {
				psParts = append(psParts, fmt.Sprintf("Set-Location -LiteralPath %s", psQuote(cfg.Chdir)))
			}
			if winrmTarget && !wantsPowerShell {
				// User didn't request PowerShell (e.g. wrote `echo %MY_VAR%`), so after setting
				// $env:* via stdin in PowerShell, invoke cmd.exe /c so cmd syntax still works!
				psParts = append(psParts, fmt.Sprintf("& cmd.exe /c %s", psQuote(cmd)))
			} else {
				psParts = append(psParts, cmd)
			}
			psScript := strings.Join(psParts, "; ")
			if winrmTarget {
				psBin := "powershell"
				if strings.HasPrefix(lowerShell, "pwsh") {
					psBin = "pwsh"
				}
				encoded := encodePowerShellCommand(psScript)
				if psBin == "pwsh" {
					encoded = strings.Replace(encoded, "powershell ", "pwsh ", 1)
				}
				cmd = encoded
			} else if strings.HasPrefix(lowerShell, "pwsh") {
				encoded := strings.Replace(encodePowerShellCommand(psScript), "powershell ", "pwsh ", 1)
				cmd = encoded
			} else {
				cmd = psScript
			}
		}

		s.logger.Debug("Executing Windows shell command", "command", cmd)
		var execErr error
		result, execErr := hostCtx.Connection.ExecuteCommand(execCtx, cmd)
		if execErr != nil {
			s.logger.Error("Command execution failed", "command", cmd, "error", execErr)
			return nil, fmt.Errorf("failed to execute command: %w", execErr)
		}
		return s.finalizeShellResult(cfg, result)
	}

	// POSIX execution path
	if cfg.Chdir != "" {
		cmd = fmt.Sprintf("cd %s && %s", shellQuote(cfg.Chdir), cmd)
	} else if targetUser != "" {
		if strings.ContainsAny(targetUser, " \t\r\n;|&`$()<>'\"\\#*?[]{}") || strings.HasPrefix(targetUser, "-") {
			return nil, fmt.Errorf("invalid escalation target user %q", targetUser)
		}
		cmd = fmt.Sprintf("(cd ~%s 2>/dev/null || cd) && %s", targetUser, cmd)
	}

	if len(cfg.Environment) > 0 {
		envKeys := make([]string, 0, len(cfg.Environment))
		for k := range cfg.Environment {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)

		var stdinBuf strings.Builder
		readParts := make([]string, 0, len(envKeys))
		for _, k := range envKeys {
			v := strings.ReplaceAll(cfg.Environment[k], "\r", "")
			v = strings.ReplaceAll(v, "\n", "")
			stdinBuf.WriteString(v)
			stdinBuf.WriteByte('\n')
			readParts = append(readParts, fmt.Sprintf("IFS= read -r %s && export %s", k, k))
		}
		cmd = fmt.Sprintf("%s && %s", strings.Join(readParts, " && "), cmd)
		execCtx = connector.WithStdin(ctx, []byte(stdinBuf.String()))
	}

	logCommand := cmd
	var result *connector.CommandResult

	if targetUser != "" {
		osCheckCmd := "uname -s"
		var osResult *connector.CommandResult
		osResult, err = hostCtx.Connection.ExecuteCommand(ctx, osCheckCmd)
		if err != nil {
			s.logger.Error("Failed to detect OS for user switching", "error", err)
			return nil, fmt.Errorf("failed to detect OS for user switching: %w", err)
		}
		osName := strings.TrimSpace(osResult.Stdout)

		if strings.Contains(osName, "MINGW") || strings.Contains(osName, "CYGWIN") || strings.Contains(osName, "MSYS") || strings.Contains(strings.ToLower(osName), "windows") {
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
		result, err = hostCtx.Connection.ExecuteEscalatedCommand(execCtx, cmd, escalationCfg)
	} else {
		if cfg.Shell != "" {
			escapedCmd := strings.ReplaceAll(cmd, "'", "'\\''")
			cmd = fmt.Sprintf("%s -c '%s'", cfg.Shell, escapedCmd)
			logCommand = cmd
		}

		s.logger.Debug("Executing command", "command", logCommand)
		result, err = hostCtx.Connection.ExecuteCommand(execCtx, cmd)
	}
	if err != nil {
		s.logger.Error("Command execution failed", "command", logCommand, "error", err)
		return nil, fmt.Errorf("failed to execute command: %w", err)
	}

	return s.finalizeShellResult(cfg, result)
}

func (s *ShellModule) finalizeShellResult(cfg *ShellConfig, result *connector.CommandResult) (*module.ApplyResult, error) {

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
	for k := range cfg.Environment {
		if !isValidEnvKey(k) {
			return nil, diagnostic.ModuleValidationError("shell", fmt.Sprintf("invalid environment variable name %q", k))
		}
	}

	return cfg, nil
}

func isValidEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		if i == 0 {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '_' {
				return false
			}
		} else {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
				return false
			}
		}
	}
	return true
}

func isWindowsShellTarget(config any, conn connector.Connection) bool {
	if isWinRMConn(conn) {
		return true
	}
	if cfgMap, ok := config.(map[string]any); ok {
		if osFamily, ok := cfgMap["_host_os_family"].(string); ok && osFamily != "" {
			return strings.EqualFold(osFamily, "windows")
		}
	}
	if _, isLocal := conn.(*connector.LocalConnection); isLocal && runtime.GOOS == "windows" {
		return true
	}
	return false
}
