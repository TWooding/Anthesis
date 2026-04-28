package builtin

import (
	"context"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
)

// HostnameModule sets the system hostname.
type HostnameModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// HostnameConfig represents the configuration for the hostname module.
type HostnameConfig struct {
	Name string `yaml:"name" json:"name"`
}

// NewHostnameModule creates a new hostname module.
func NewHostnameModule(connManager connector.Manager, logger logger.Logger) *HostnameModule {
	return &HostnameModule{
		connManager: connManager,
		logger:      logger,
	}
}

// Name returns the module name.
func (h *HostnameModule) Name() string {
	return "hostname"
}

// Version returns the module version.
func (h *HostnameModule) Version() string {
	return "1.0.0"
}

// Validate validates the module configuration.
func (h *HostnameModule) Validate(config any) error {
	cfgMap, ok := config.(map[string]interface{})
	if !ok {
		return diagnostic.ModuleValidationError("hostname", "configuration must be a map")
	}

	name, ok := cfgMap["name"].(string)
	if !ok || name == "" {
		h.logger.Debug("Hostname module validation failed", "name_value", cfgMap["name"], "ok", ok, "is_empty", name == "")
		return diagnostic.ModuleValidationError("hostname", fmt.Sprintf("name is required and must be a string, got %v", cfgMap["name"]))
	}

	return nil
}

// Plan checks if the hostname needs to be changed.
func (h *HostnameModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := h.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, h.connManager, h.logger)
	if err != nil {
		return nil, err
	}

	currentHostname, err := h.getHostname(ctx, hostCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to get current hostname: %w", err)
	}

	needsChange := false
	var changes []string

	if !strings.EqualFold(strings.TrimSpace(currentHostname), strings.TrimSpace(cfg.Name)) {
		needsChange = true
		changes = append(changes, fmt.Sprintf("will change hostname from %q to %q", currentHostname, cfg.Name))
	} else {
		changes = append(changes, "hostname is already correct")
	}

	return &module.PlanResult{
		WillChange: needsChange,
		Changes:    changes,
		Details: map[string]interface{}{
			"current": currentHostname,
			"target":  cfg.Name,
		},
	}, nil
}

// Apply applies the hostname configuration.
func (h *HostnameModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := h.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, h.connManager, h.logger)
	if err != nil {
		return nil, err
	}

	currentHostname, err := h.getHostname(ctx, hostCtx)
	if err != nil {
		return nil, fmt.Errorf("failed to get current hostname: %w", err)
	}

	if strings.EqualFold(strings.TrimSpace(currentHostname), strings.TrimSpace(cfg.Name)) {
		return &module.ApplyResult{
			Changed: false,
			Message: "hostname is already correct",
			Changes: []string{"No changes required"},
			Details: map[string]interface{}{
				"hostname": cfg.Name,
			},
		}, nil
	}

	h.logger.Debug("Changing hostname", "current", currentHostname, "target", cfg.Name, "os", hostCtx.OSFamily)

	var result *connector.CommandResult
	isWindows := strings.ToLower(hostCtx.OSFamily) == "windows"

	if isWindows {
		// On Windows, Rename-Computer requires a restart to take full effect, but it sets it.
		// Use PowerShell command.
		cmd := fmt.Sprintf("Rename-Computer -NewName %q -Force", cfg.Name)
		result, err = hostCtx.Connection.ExecuteCommand(ctx, cmd) // PowerShell or cmd? Wait, ExecuteCommand runs cmd normally? Let's check how winrm connector runs it or just run powershell.exe
		if err == nil && result.ExitCode != 0 {
			// Try powershell.exe wrapper just in case
			cmd = fmt.Sprintf("powershell.exe -NoProfile -NonInteractive -Command \"Rename-Computer -NewName '%s' -Force\"", cfg.Name)
			result, err = hostCtx.Connection.ExecuteCommand(ctx, cmd)
		}
	} else {
		// On Linux
		cmd := fmt.Sprintf("hostnamectl set-hostname %q", cfg.Name)
		result, err = hostCtx.Connection.ExecuteEscalatedCommand(ctx, cmd, hostCtx.Escalation)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to execute hostname command: %w", err)
	}

	if result.ExitCode != 0 {
		return nil, fmt.Errorf("command failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	return &module.ApplyResult{
		Changed: true,
		Message: fmt.Sprintf("Changed hostname to %s", cfg.Name),
		Changes: []string{fmt.Sprintf("Changed hostname from %q to %q", currentHostname, cfg.Name)},
		Details: map[string]interface{}{
			"hostname": cfg.Name,
		},
	}, nil
}

func (h *HostnameModule) parseConfig(config any) (*HostnameConfig, error) {
	cfgMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	name, ok := cfgMap["name"].(string)
	if !ok || name == "" {
		return nil, fmt.Errorf("name is required and must be a string")
	}

	return &HostnameConfig{
		Name: name,
	}, nil
}

func (h *HostnameModule) getHostname(ctx context.Context, hostCtx *module.TargetHostCtx) (string, error) {
	// `hostname` command works on both Linux and Windows
	result, err := hostCtx.Connection.ExecuteCommand(ctx, "hostname")
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("hostname command failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}
	return strings.TrimSpace(result.Stdout), nil
}
