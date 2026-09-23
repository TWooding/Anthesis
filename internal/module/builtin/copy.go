package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// CopyModule handles remote-to-remote file copying on the target host.
// Unlike the transfer module (local-to-remote via SCP), copy operates
// entirely on the remote filesystem — cp, chmod, chown.
type CopyModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// CopyConfig represents configuration for copy operations
type CopyConfig struct {
	Src       string `yaml:"src" json:"src"`                             // Source path or glob pattern on the remote host
	Dest      string `yaml:"dest" json:"dest"`                           // Destination path on the remote host
	Mode      string `yaml:"mode,omitempty" json:"mode,omitempty"`       // File permissions (e.g., "755", "0644")
	Owner     string `yaml:"owner,omitempty" json:"owner,omitempty"`     // File owner (Unix only)
	Group     string `yaml:"group,omitempty" json:"group,omitempty"`     // File group (Unix only)
	Recursive bool   `yaml:"recursive,omitempty" json:"recursive,omitempty"` // Copy directories recursively
	Force     bool   `yaml:"force,omitempty" json:"force,omitempty"`     // Overwrite existing files
}

// NewCopyModule creates a new copy module
func NewCopyModule(connManager connector.Manager, logger logger.Logger) *CopyModule {
	return &CopyModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (c *CopyModule) Name() string {
	return "copy"
}

func (c *CopyModule) Validate(config any) error {
	cfgMap, err := module.ValidateConfigMap("copy", config)
	if err != nil {
		return err
	}

	if _, err := module.ParseRequiredStringField("copy", cfgMap, "src"); err != nil {
		return err
	}

	if _, err := module.ParseRequiredStringField("copy", cfgMap, "dest"); err != nil {
		return err
	}

	return nil
}

func (c *CopyModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := c.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, c.connManager, c.logger)
	if err != nil {
		return nil, err
	}

	// Resolve glob patterns to see what files would be copied
	h := &posixFileHandler{logger: c.logger, escConfig: &hostCtx.Escalation}
	sources, err := h.resolveGlobs(ctx, hostCtx.Connection, cfg.Src)
	if err != nil {
		// Glob resolution failed — assume we'll copy what's there
		sources = []string{cfg.Src}
	}

	changes := []string{}
	for _, src := range sources {
		changes = append(changes, fmt.Sprintf("Copy %s to %s", src, cfg.Dest))
	}
	if cfg.Mode != "" {
		changes = append(changes, fmt.Sprintf("Set permissions to %s", cfg.Mode))
	}
	if cfg.Owner != "" {
		changes = append(changes, fmt.Sprintf("Set owner to %s", cfg.Owner))
	}

	willChange := len(sources) > 0

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]interface{}{
			"sources": sources,
			"dest":    cfg.Dest,
		},
	}, nil
}

func (c *CopyModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := c.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, c.connManager, c.logger)
	if err != nil {
		return nil, err
	}

	h := &posixFileHandler{logger: c.logger, escConfig: &hostCtx.Escalation}

	// Resolve glob patterns
	sources, err := h.resolveGlobs(ctx, hostCtx.Connection, cfg.Src)
	if err != nil {
		sources = []string{cfg.Src}
	}

	if len(sources) == 0 {
		return &module.ApplyResult{
			Changed: false,
			Message: fmt.Sprintf("No files matched pattern: %s", cfg.Src),
			Details: map[string]interface{}{
				"sources": []string{},
				"dest":    cfg.Dest,
			},
		}, nil
	}

	changed := false
	var results []string

	for _, src := range sources {
		// Build the cp command
		cpFlags := []string{}
		if cfg.Recursive {
			cpFlags = append(cpFlags, "-r")
		}
		if cfg.Force {
			cpFlags = append(cpFlags, "-f")
		}

		cpCmd := fmt.Sprintf("cp %s %s %s", strings.Join(cpFlags, " "), shellQuote(src), shellQuote(cfg.Dest))
		res, err := h.execute(ctx, hostCtx.Connection, cpCmd)
		if err != nil {
			return nil, fmt.Errorf("failed to copy %s to %s: %w", src, cfg.Dest, err)
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("copy failed: %s", strings.TrimSpace(res.Stderr))
		}

		changed = true
		results = append(results, fmt.Sprintf("Copied %s to %s", src, cfg.Dest))
	}

	// Apply permissions if specified
	if cfg.Mode != "" {
		modeCmd := fmt.Sprintf("chmod %s %s", cfg.Mode, shellQuote(cfg.Dest))
		if cfg.Recursive {
			modeCmd = fmt.Sprintf("chmod -R %s %s", cfg.Mode, shellQuote(cfg.Dest))
		}
		res, err := h.execute(ctx, hostCtx.Connection, modeCmd)
		if err != nil {
			return nil, fmt.Errorf("failed to set permissions: %w", err)
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("chmod failed: %s", strings.TrimSpace(res.Stderr))
		}
		results = append(results, fmt.Sprintf("Set permissions to %s", cfg.Mode))
	}

	// Apply ownership if specified
	if cfg.Owner != "" {
		chownTarget := cfg.Owner
		if cfg.Group != "" {
			chownTarget = fmt.Sprintf("%s:%s", cfg.Owner, cfg.Group)
		}
		chownCmd := fmt.Sprintf("chown %s %s", chownTarget, shellQuote(cfg.Dest))
		if cfg.Recursive {
			chownCmd = fmt.Sprintf("chown -R %s %s", chownTarget, shellQuote(cfg.Dest))
		}
		res, err := h.execute(ctx, hostCtx.Connection, chownCmd)
		if err != nil {
			return nil, fmt.Errorf("failed to set ownership: %w", err)
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("chown failed: %s", strings.TrimSpace(res.Stderr))
		}
		results = append(results, fmt.Sprintf("Set owner to %s", chownTarget))
	}

	message := "No changes required"
	if changed {
		message = strings.Join(results, "; ")
	}

	return &module.ApplyResult{
		Changed: changed,
		Message: message,
		Changes: results,
		Details: map[string]interface{}{
			"sources": sources,
			"dest":    cfg.Dest,
		},
	}, nil
}

func (c *CopyModule) parseConfig(config any) (*CopyConfig, error) {
	cfgMap, err := module.ValidateConfigMap("copy", config)
	if err != nil {
		return nil, err
	}

	cfg := &CopyConfig{}

	cfg.Src, err = module.ParseRequiredStringField("copy", cfgMap, "src")
	if err != nil {
		return nil, err
	}

	cfg.Dest, err = module.ParseRequiredStringField("copy", cfgMap, "dest")
	if err != nil {
		return nil, err
	}

	cfg.Mode, _ = module.ParseOptionalStringField("copy", cfgMap, "mode")
	cfg.Owner, _ = module.ParseOptionalStringField("copy", cfgMap, "owner")
	cfg.Group, _ = module.ParseOptionalStringField("copy", cfgMap, "group")

	if recursiveVal, exists := cfgMap["recursive"]; exists {
		if b, ok := recursiveVal.(bool); ok {
			cfg.Recursive = b
		}
	}

	if forceVal, exists := cfgMap["force"]; exists {
		if b, ok := forceVal.(bool); ok {
			cfg.Force = b
		}
	}

	return cfg, nil
}
