package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"fmt"
	"path"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// CopyModule handles remote-to-remote file copying on the target host.
// Unlike the transfer module (local-to-remote via SCP), copy operates
// entirely on the remote filesystem. It reuses posixFileHandler and
// windowsFileHandler from file.go for escalation, glob resolution, and
// cross-platform command execution.
type CopyModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// CopyConfig represents configuration for copy operations
type CopyConfig struct {
	Src       string `yaml:"src" json:"src"`
	Dest      string `yaml:"dest" json:"dest"`
	Mode      string `yaml:"mode,omitempty" json:"mode,omitempty"`
	Owner     string `yaml:"owner,omitempty" json:"owner,omitempty"`
	Group     string `yaml:"group,omitempty" json:"group,omitempty"`
	Recursive bool   `yaml:"recursive,omitempty" json:"recursive,omitempty"`
	Force     bool   `yaml:"force,omitempty" json:"force,omitempty"` // Overwrite even if dest exists and matches
}

func NewCopyModule(connManager connector.Manager, logger logger.Logger) *CopyModule {
	return &CopyModule{connManager: connManager, logger: logger}
}

func (c *CopyModule) Name() string {
	return "copy"
}

func (c *CopyModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"src", "dest", "mode", "owner", "group", "recursive", "force"},
	}
}

func (c *CopyModule) Validate(config any) error {
	cfgMap, err := module.ValidateConfigMap("copy", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("copy", cfgMap, c.ConfigSchema()); err != nil {
		return err
	}
	if _, err := module.ParseRequiredStringField("copy", cfgMap, "src"); err != nil {
		return err
	}
	if _, err := module.ParseRequiredStringField("copy", cfgMap, "dest"); err != nil {
		return err
	}
	if _, err := module.ParseOptionalStringField("copy", cfgMap, "mode"); err != nil {
		return err
	}
	if _, err := module.ParseOptionalStringField("copy", cfgMap, "owner"); err != nil {
		return err
	}
	if _, err := module.ParseOptionalStringField("copy", cfgMap, "group"); err != nil {
		return err
	}
	if _, err := module.ParseOptionalBoolField("copy", cfgMap, "recursive"); err != nil {
		return err
	}
	if _, err := module.ParseOptionalBoolField("copy", cfgMap, "force"); err != nil {
		return err
	}
	return nil
}

// copyHandler abstracts platform-specific copy operations.
// Each implementation handles idempotency checking, file copying,
// permission setting, and ownership — following the same handler
// pattern used by the file module.
type copyHandler interface {
	resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error)
	fileExists(ctx context.Context, conn connector.Connection, path string) (bool, error)
	copyFile(ctx context.Context, conn connector.Connection, src, dest string, recursive, force bool) (bool, error)
	setPermissions(ctx context.Context, conn connector.Connection, dest, mode string, recursive bool) (bool, error)
	setOwnership(ctx context.Context, conn connector.Connection, dest, owner, group string, recursive bool) (bool, error)
	getCurrentMode(ctx context.Context, conn connector.Connection, path string) (string, error)
	getCurrentOwner(ctx context.Context, conn connector.Connection, path string) (string, string, error)
}

func (c *CopyModule) getHandler(ctx context.Context, config any) copyHandler {
	configMap, ok := config.(map[string]any)
	if !ok {
		return &posixCopyHandler{logger: c.logger}
	}

	escConfig := module.HandlerEscalation(ctx)

	osFamily, _ := configMap["_host_os_family"].(string)
	if strings.ToLower(osFamily) == "windows" {
		return &windowsCopyHandler{logger: c.logger, escConfig: escConfig}
	}

	return &posixCopyHandler{logger: c.logger, escConfig: escConfig}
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

	h := c.getHandler(ctx, config)
	sources, err := h.resolveGlobs(ctx, hostCtx.Connection, cfg.Src)
	if err != nil {
		// Plan is best-effort and read-only: fall back to the literal pattern
		// and assume a change rather than failing the plan.
		c.logger.Warn("Failed to resolve source glob during plan; assuming change", "src", cfg.Src, "error", err)
		sources = []string{cfg.Src}
	}

	// Windows copy handlers cannot apply octal modes (setPermissions is a
	// no-op there), so only promise permission changes on non-Windows targets.
	// When the OS family is unknown, keep promising them.
	modeApplicable := !isWindows(hostCtx.OSFamily)

	changes := []string{}
	willChange := false

	for _, src := range sources {
		destPath := cfg.Dest
		if strings.HasSuffix(cfg.Dest, "/") {
			destPath = cfg.Dest + path.Base(src)
		}

		exists, _ := h.fileExists(ctx, hostCtx.Connection, destPath)
		if !exists || cfg.Force {
			changes = append(changes, fmt.Sprintf("Copy %s to %s", src, destPath))
			willChange = true
			if cfg.Mode != "" && modeApplicable {
				changes = append(changes, fmt.Sprintf("Set permissions to %s on %s", cfg.Mode, destPath))
				willChange = true
			}
			if cfg.Owner != "" {
				changes = append(changes, fmt.Sprintf("Set owner to %s:%s on %s", cfg.Owner, cfg.Group, destPath))
				willChange = true
			}
			continue
		}

		// Dest exists and force is false: mirror Apply's idempotency check so
		// plan and apply agree on whether mode/owner work is needed.
		modeNeedsUpdate := false
		if cfg.Mode != "" && modeApplicable {
			currentMode, _ := h.getCurrentMode(ctx, hostCtx.Connection, destPath)
			normalizedCurrent, _ := normalizeModeForCompare(currentMode)
			normalizedDesired, _ := normalizeModeForCompare(cfg.Mode)
			if normalizedCurrent != normalizedDesired {
				modeNeedsUpdate = true
			}
		}

		ownerNeedsUpdate := false
		if cfg.Owner != "" {
			currentOwner, currentGroup, _ := h.getCurrentOwner(ctx, hostCtx.Connection, destPath)
			if cfg.Owner != currentOwner || (cfg.Group != "" && cfg.Group != currentGroup) {
				ownerNeedsUpdate = true
			}
		}

		if modeNeedsUpdate {
			changes = append(changes, fmt.Sprintf("Set permissions to %s on %s", cfg.Mode, destPath))
			willChange = true
		}
		if ownerNeedsUpdate {
			changes = append(changes, fmt.Sprintf("Set owner to %s:%s on %s", cfg.Owner, cfg.Group, destPath))
			willChange = true
		}
		if !modeNeedsUpdate && !ownerNeedsUpdate {
			changes = append(changes, fmt.Sprintf("Copy %s to %s (already exists)", src, destPath))
		}
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]any{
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

	h := c.getHandler(ctx, config)

	sources, err := h.resolveGlobs(ctx, hostCtx.Connection, cfg.Src)
	if err != nil {
		// A glob-resolution failure is a real error: proceeding with the
		// literal pattern would report a clean no-change for broken sources.
		return nil, fmt.Errorf("failed to resolve source glob: %w", err)
	}

	if len(sources) == 0 {
		return &module.ApplyResult{
			Changed: false,
			Message: fmt.Sprintf("No files matched pattern: %s", cfg.Src),
			Details: map[string]any{
				"sources": []string{},
				"dest":    cfg.Dest,
			},
		}, nil
	}

	changed := false
	var results []string
	// Windows copy handlers cannot apply octal modes (setPermissions is a
	// no-op there); mirror Plan and never treat mode as pending work there.
	modeApplicable := !isWindows(hostCtx.OSFamily)

	for _, src := range sources {
		destPath := cfg.Dest
		if strings.HasSuffix(cfg.Dest, "/") {
			destPath = cfg.Dest + path.Base(src)
		}

		// Idempotency check: when dest exists and force is false, reconcile
		// mode/owner only (mirroring Plan) and skip the copy itself.
		applyPerms := false
		applyOwner := false
		exists, _ := h.fileExists(ctx, hostCtx.Connection, destPath)
		if exists && !cfg.Force {
			// Check if mode needs updating
			modeNeedsUpdate := false
			if cfg.Mode != "" && modeApplicable {
				currentMode, _ := h.getCurrentMode(ctx, hostCtx.Connection, destPath)
				normalizedCurrent, _ := normalizeModeForCompare(currentMode)
				normalizedDesired, _ := normalizeModeForCompare(cfg.Mode)
				if normalizedCurrent != normalizedDesired {
					modeNeedsUpdate = true
				}
			}

			// Check if owner needs updating
			ownerNeedsUpdate := false
			if cfg.Owner != "" {
				currentOwner, currentGroup, _ := h.getCurrentOwner(ctx, hostCtx.Connection, destPath)
				if cfg.Owner != currentOwner || (cfg.Group != "" && cfg.Group != currentGroup) {
					ownerNeedsUpdate = true
				}
			}

			if !modeNeedsUpdate && !ownerNeedsUpdate {
				results = append(results, fmt.Sprintf("%s already exists at %s", src, destPath))
				continue
			}
			applyPerms = modeNeedsUpdate
			applyOwner = ownerNeedsUpdate
		} else {
			// Perform the copy
			copyChanged, err := h.copyFile(ctx, hostCtx.Connection, src, destPath, cfg.Recursive, cfg.Force)
			if err != nil {
				return nil, fmt.Errorf("failed to copy %s to %s: %w", src, destPath, err)
			}
			if copyChanged {
				changed = true
				results = append(results, fmt.Sprintf("Copied %s to %s", src, destPath))
			}
			applyPerms = cfg.Mode != "" && modeApplicable
			applyOwner = cfg.Owner != ""
		}

		// Apply permissions if needed
		if applyPerms {
			modeChanged, err := h.setPermissions(ctx, hostCtx.Connection, destPath, cfg.Mode, cfg.Recursive)
			if err != nil {
				return nil, fmt.Errorf("failed to set permissions on %s: %w", destPath, err)
			}
			if modeChanged {
				changed = true
				results = append(results, fmt.Sprintf("Set permissions to %s on %s", cfg.Mode, destPath))
			}
		}

		// Apply ownership if needed
		if applyOwner {
			ownerChanged, err := h.setOwnership(ctx, hostCtx.Connection, destPath, cfg.Owner, cfg.Group, cfg.Recursive)
			if err != nil {
				return nil, fmt.Errorf("failed to set ownership on %s: %w", destPath, err)
			}
			if ownerChanged {
				changed = true
				results = append(results, fmt.Sprintf("Set owner to %s:%s on %s", cfg.Owner, cfg.Group, destPath))
			}
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(results, "; ")
	}

	return &module.ApplyResult{
		Changed: changed,
		Message: message,
		Changes: results,
		Details: map[string]any{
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
