package builtin

import (
	"context"
	"fmt"
	"sort"
	"strings"

	module "github.com/twooding/anthesis/internal/module"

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
	Src           string `yaml:"src" json:"src"`
	Dest          string `yaml:"dest" json:"dest"`
	Mode          string `yaml:"mode,omitempty" json:"mode,omitempty"`
	Owner         string `yaml:"owner,omitempty" json:"owner,omitempty"`
	Group         string `yaml:"group,omitempty" json:"group,omitempty"`
	Recursive     bool   `yaml:"recursive,omitempty" json:"recursive,omitempty"`
	Force         bool   `yaml:"force,omitempty" json:"force,omitempty"`
	IncludeHidden bool   `yaml:"include_hidden,omitempty" json:"include_hidden,omitempty"`
}

// copyEntryKind identifies the filesystem type of a source or destination path.
type copyEntryKind int

const (
	copyEntryMissing copyEntryKind = iota
	copyEntryFile
	copyEntryDir
	copyEntryLink
	copyEntryOther
)

// copyEntryInfo is the minimal metadata needed for copy planning.
type copyEntryInfo struct {
	Kind   copyEntryKind
	Target string // link target when Kind == copyEntryLink
}

type copyActionKind int

const (
	copyActionMkdir copyActionKind = iota
	copyActionCopy
	copyActionLink
)

type copyAction struct {
	Kind   copyActionKind
	Src    string
	Dest   string
	Target string
}

func NewCopyModule(connManager connector.Manager, logger logger.Logger) *CopyModule {
	return &CopyModule{connManager: connManager, logger: logger}
}

func (c *CopyModule) Name() string {
	return "copy"
}

func (c *CopyModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"src", "dest", "mode", "owner", "group", "recursive", "force", "include_hidden"},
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
	if _, err := module.ParseOptionalBoolField("copy", cfgMap, "include_hidden"); err != nil {
		return err
	}
	return nil
}

// copyHandler abstracts platform-specific copy operations.
// Each implementation handles idempotency checking, file copying,
// permission setting, and ownership — following the same handler
// pattern used by the file module.
type copyHandler interface {
	resolveGlobs(ctx context.Context, conn connector.Connection, pattern string, includeHidden bool) ([]string, error)
	fileExists(ctx context.Context, conn connector.Connection, path string) (bool, error)
	statEntry(ctx context.Context, conn connector.Connection, path string) (*copyEntryInfo, error)
	listDir(ctx context.Context, conn connector.Connection, path string) ([]string, error)
	sameContent(ctx context.Context, conn connector.Connection, src, dest string) (bool, error)
	copyFile(ctx context.Context, conn connector.Connection, src, dest string, recursive, force bool) (bool, error)
	copySymlink(ctx context.Context, conn connector.Connection, target, dest string) error
	makeDir(ctx context.Context, conn connector.Connection, path string) error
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
	sources, err := h.resolveGlobs(ctx, hostCtx.Connection, cfg.Src, cfg.IncludeHidden)
	if err != nil {
		// Plan is best-effort and read-only: fall back to the literal pattern
		// and assume a change rather than failing the plan.
		c.logger.Warn("Failed to resolve source glob during plan; assuming change", "src", cfg.Src, "error", err)
		sources = []string{cfg.Src}
	}
	sort.Strings(sources)

	return c.planSources(ctx, hostCtx, h, cfg, sources)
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

	sources, err := h.resolveGlobs(ctx, hostCtx.Connection, cfg.Src, cfg.IncludeHidden)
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
	sort.Strings(sources)

	return c.applySources(ctx, hostCtx, h, cfg, sources)
}

func (c *CopyModule) planSources(ctx context.Context, hostCtx *module.TargetHostCtx, h copyHandler, cfg *CopyConfig, sources []string) (*module.PlanResult, error) {
	// Windows copy handlers cannot apply octal modes (setPermissions is a
	// no-op there), so only promise permission changes on non-Windows targets.
	// When the OS family is unknown, keep promising them.
	modeApplicable := !isWindows(hostCtx.OSFamily)

	changes := []string{}
	willChange := false

	for _, src := range sources {
		destPath := copyDestPath(cfg, src)

		srcInfo, err := h.statEntry(ctx, hostCtx.Connection, src)
		if err != nil {
			return nil, fmt.Errorf("failed to stat source %s: %w", src, err)
		}
		switch srcInfo.Kind {
		case copyEntryMissing:
			return nil, fmt.Errorf("source path %s does not exist", src)
		case copyEntryDir:
			if !cfg.Recursive {
				return nil, fmt.Errorf("source path %s is a directory; set recursive: true to copy directories", src)
			}
			actions, rootExisted, err := syncDirectoryTree(ctx, hostCtx.Connection, h, src, destPath, cfg.Force, false)
			if err != nil {
				return nil, fmt.Errorf("failed to plan copy of directory %s: %w", src, err)
			}
			changes = append(changes, formatPlanActions(actions)...)
			treeChanged := len(actions) > 0
			if treeChanged {
				willChange = true
			}

			modeNeeds, ownerNeeds := metadataNeeds(ctx, hostCtx.Connection, h, cfg, destPath, modeApplicable, !rootExisted || treeChanged)
			metaChanges := formatMetadataChanges(cfg, destPath, modeNeeds, ownerNeeds)
			if len(metaChanges) > 0 {
				changes = append(changes, metaChanges...)
				willChange = true
			}
			if !treeChanged && len(metaChanges) == 0 {
				changes = append(changes, fmt.Sprintf("Copy %s to %s (already exists)", src, destPath))
			}
		case copyEntryLink:
			linkChanges, linkChanged, err := planSymlinkPath(ctx, hostCtx.Connection, h, cfg, src, srcInfo, destPath, modeApplicable)
			if err != nil {
				return nil, err
			}
			changes = append(changes, linkChanges...)
			if linkChanged {
				willChange = true
			}
		case copyEntryFile:
			singleChanges, singleChanged, err := planSinglePath(ctx, hostCtx.Connection, h, cfg, destPath, src, modeApplicable)
			if err != nil {
				return nil, err
			}
			changes = append(changes, singleChanges...)
			if singleChanged {
				willChange = true
			}
		default:
			return nil, fmt.Errorf("unsupported source entry type at %s", src)
		}
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]any{
			"sources":        sources,
			"dest":           cfg.Dest,
			"include_hidden": cfg.IncludeHidden,
		},
	}, nil
}

func planSinglePath(ctx context.Context, conn connector.Connection, h copyHandler, cfg *CopyConfig, destPath, src string, modeApplicable bool) ([]string, bool, error) {
	exists, _ := h.fileExists(ctx, conn, destPath)
	if !exists {
		changes := []string{fmt.Sprintf("Copy %s to %s", src, destPath)}
		modeNeeds := cfg.Mode != "" && modeApplicable
		ownerNeeds := cfg.Owner != ""
		changes = append(changes, formatMetadataChanges(cfg, destPath, modeNeeds, ownerNeeds)...)
		return changes, true, nil
	}

	if cfg.Force {
		same, err := h.sameContent(ctx, conn, src, destPath)
		if err != nil {
			return nil, false, fmt.Errorf("failed to compare %s and %s: %w", src, destPath, err)
		}
		if !same {
			changes := []string{fmt.Sprintf("Copy %s to %s", src, destPath)}
			modeNeeds := cfg.Mode != "" && modeApplicable
			ownerNeeds := cfg.Owner != ""
			changes = append(changes, formatMetadataChanges(cfg, destPath, modeNeeds, ownerNeeds)...)
			return changes, true, nil
		}
	}

	// Dest exists and is either not forced or already identical: mirror Apply's
	// metadata-only check.
	modeNeeds, ownerNeeds := metadataNeeds(ctx, conn, h, cfg, destPath, modeApplicable, false)
	changes := formatMetadataChanges(cfg, destPath, modeNeeds, ownerNeeds)
	if len(changes) == 0 {
		changes = append(changes, fmt.Sprintf("Copy %s to %s (already exists)", src, destPath))
	}
	return changes, len(changes) > 0 && (modeNeeds || ownerNeeds), nil
}

func planSymlinkPath(ctx context.Context, conn connector.Connection, h copyHandler, cfg *CopyConfig, src string, srcInfo *copyEntryInfo, destPath string, modeApplicable bool) ([]string, bool, error) {
	destInfo, err := h.statEntry(ctx, conn, destPath)
	if err != nil {
		return nil, false, fmt.Errorf("failed to stat destination %s: %w", destPath, err)
	}
	needsCopy := false
	switch destInfo.Kind {
	case copyEntryMissing:
		needsCopy = true
	case copyEntryLink:
		needsCopy = destInfo.Target != srcInfo.Target && cfg.Force
	case copyEntryDir:
		if cfg.Force {
			return nil, false, fmt.Errorf("cannot overwrite directory %s with symlink %s", destPath, src)
		}
	default:
		needsCopy = cfg.Force
	}
	if needsCopy {
		changes := []string{fmt.Sprintf("Copy %s to %s", src, destPath)}
		modeNeeds := cfg.Mode != "" && modeApplicable
		ownerNeeds := cfg.Owner != ""
		changes = append(changes, formatMetadataChanges(cfg, destPath, modeNeeds, ownerNeeds)...)
		return changes, true, nil
	}

	modeNeeds, ownerNeeds := metadataNeeds(ctx, conn, h, cfg, destPath, modeApplicable, false)
	changes := formatMetadataChanges(cfg, destPath, modeNeeds, ownerNeeds)
	if len(changes) == 0 {
		changes = append(changes, fmt.Sprintf("Copy %s to %s (already exists)", src, destPath))
	}
	return changes, modeNeeds || ownerNeeds, nil
}

func applySymlinkPath(ctx context.Context, conn connector.Connection, h copyHandler, cfg *CopyConfig, src string, srcInfo *copyEntryInfo, destPath string, modeApplicable bool) ([]string, bool, error) {
	destInfo, err := h.statEntry(ctx, conn, destPath)
	if err != nil {
		return nil, false, fmt.Errorf("failed to stat destination %s: %w", destPath, err)
	}
	needsCopy := false
	switch destInfo.Kind {
	case copyEntryMissing:
		needsCopy = true
	case copyEntryLink:
		needsCopy = destInfo.Target != srcInfo.Target && cfg.Force
	case copyEntryDir:
		if cfg.Force {
			return nil, false, fmt.Errorf("cannot overwrite directory %s with symlink %s", destPath, src)
		}
	default:
		needsCopy = cfg.Force
	}

	changed := false
	var results []string
	if needsCopy {
		if err := h.copySymlink(ctx, conn, srcInfo.Target, destPath); err != nil {
			return nil, false, fmt.Errorf("failed to copy symlink %s to %s: %w", src, destPath, err)
		}
		changed = true
		results = append(results, fmt.Sprintf("Copied %s to %s", src, destPath))
	}

	modeNeeds := needsCopy && cfg.Mode != "" && modeApplicable
	ownerNeeds := needsCopy && cfg.Owner != ""
	if !needsCopy {
		modeNeeds, ownerNeeds = metadataNeeds(ctx, conn, h, cfg, destPath, modeApplicable, false)
	}
	metaChanged, err := applyMetadata(ctx, conn, h, cfg, destPath, modeNeeds, ownerNeeds)
	if err != nil {
		return nil, false, err
	}
	if modeNeeds {
		results = append(results, fmt.Sprintf("Set permissions to %s on %s", cfg.Mode, destPath))
	}
	if ownerNeeds {
		results = append(results, fmt.Sprintf("Set owner to %s:%s on %s", cfg.Owner, cfg.Group, destPath))
	}
	if metaChanged {
		changed = true
	}
	if !needsCopy && !metaChanged {
		results = append(results, fmt.Sprintf("%s already exists at %s", src, destPath))
	}
	return results, changed, nil
}

func (c *CopyModule) applySources(ctx context.Context, hostCtx *module.TargetHostCtx, h copyHandler, cfg *CopyConfig, sources []string) (*module.ApplyResult, error) {
	changed := false
	var results []string
	// Windows copy handlers cannot apply octal modes (setPermissions is a
	// no-op there); mirror Plan and never treat mode as pending work there.
	modeApplicable := !isWindows(hostCtx.OSFamily)

	for _, src := range sources {
		destPath := copyDestPath(cfg, src)

		srcInfo, err := h.statEntry(ctx, hostCtx.Connection, src)
		if err != nil {
			return nil, fmt.Errorf("failed to stat source %s: %w", src, err)
		}
		switch srcInfo.Kind {
		case copyEntryMissing:
			return nil, fmt.Errorf("source path %s does not exist", src)
		case copyEntryDir:
			if !cfg.Recursive {
				return nil, fmt.Errorf("source path %s is a directory; set recursive: true to copy directories", src)
			}
			actions, rootExisted, err := syncDirectoryTree(ctx, hostCtx.Connection, h, src, destPath, cfg.Force, true)
			if err != nil {
				return nil, fmt.Errorf("failed to copy directory %s to %s: %w", src, destPath, err)
			}
			results = append(results, formatApplyActions(actions)...)
			treeChanged := len(actions) > 0
			if treeChanged {
				changed = true
			}

			modeNeeds, ownerNeeds := metadataNeeds(ctx, hostCtx.Connection, h, cfg, destPath, modeApplicable, !rootExisted || treeChanged)
			metaChanged, err := applyMetadata(ctx, hostCtx.Connection, h, cfg, destPath, modeNeeds, ownerNeeds)
			if err != nil {
				return nil, err
			}
			if modeNeeds {
				results = append(results, fmt.Sprintf("Set permissions to %s on %s", cfg.Mode, destPath))
			}
			if ownerNeeds {
				results = append(results, fmt.Sprintf("Set owner to %s:%s on %s", cfg.Owner, cfg.Group, destPath))
			}
			if metaChanged {
				changed = true
			}
			if !treeChanged && !metaChanged {
				results = append(results, fmt.Sprintf("%s already exists at %s", src, destPath))
			}
		case copyEntryLink:
			linkResults, linkChanged, err := applySymlinkPath(ctx, hostCtx.Connection, h, cfg, src, srcInfo, destPath, modeApplicable)
			if err != nil {
				return nil, err
			}
			results = append(results, linkResults...)
			if linkChanged {
				changed = true
			}
		case copyEntryFile:
			singleResults, singleChanged, err := applySinglePath(ctx, hostCtx.Connection, h, cfg, destPath, src, modeApplicable)
			if err != nil {
				return nil, err
			}
			results = append(results, singleResults...)
			if singleChanged {
				changed = true
			}
		default:
			return nil, fmt.Errorf("unsupported source entry type at %s", src)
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
			"sources":        sources,
			"dest":           cfg.Dest,
			"include_hidden": cfg.IncludeHidden,
		},
	}, nil
}

func applySinglePath(ctx context.Context, conn connector.Connection, h copyHandler, cfg *CopyConfig, destPath, src string, modeApplicable bool) ([]string, bool, error) {
	exists, _ := h.fileExists(ctx, conn, destPath)
	shouldCopy := !exists

	if exists && cfg.Force {
		same, err := h.sameContent(ctx, conn, src, destPath)
		if err != nil {
			return nil, false, fmt.Errorf("failed to compare %s and %s: %w", src, destPath, err)
		}
		shouldCopy = !same
	}

	if !shouldCopy {
		// Idempotency check: when dest exists, reconcile mode/owner only and
		// skip the copy itself.
		modeNeeds, ownerNeeds := metadataNeeds(ctx, conn, h, cfg, destPath, modeApplicable, false)
		if !modeNeeds && !ownerNeeds {
			return []string{fmt.Sprintf("%s already exists at %s", src, destPath)}, false, nil
		}
		changed, err := applyMetadata(ctx, conn, h, cfg, destPath, modeNeeds, ownerNeeds)
		if err != nil {
			return nil, false, err
		}
		results := formatMetadataChanges(cfg, destPath, modeNeeds, ownerNeeds)
		return results, changed, nil
	}

	copyChanged, err := h.copyFile(ctx, conn, src, destPath, false, cfg.Force)
	if err != nil {
		return nil, false, fmt.Errorf("failed to copy %s to %s: %w", src, destPath, err)
	}
	changed := false
	var results []string
	if copyChanged {
		changed = true
		results = append(results, fmt.Sprintf("Copied %s to %s", src, destPath))
	}
	modeNeeds := cfg.Mode != "" && modeApplicable
	ownerNeeds := cfg.Owner != ""
	metaChanged, err := applyMetadata(ctx, conn, h, cfg, destPath, modeNeeds, ownerNeeds)
	if err != nil {
		return nil, false, err
	}
	if modeNeeds {
		results = append(results, fmt.Sprintf("Set permissions to %s on %s", cfg.Mode, destPath))
	}
	if ownerNeeds {
		results = append(results, fmt.Sprintf("Set owner to %s:%s on %s", cfg.Owner, cfg.Group, destPath))
	}
	if metaChanged {
		changed = true
	}
	return results, changed, nil
}

func metadataNeeds(ctx context.Context, conn connector.Connection, h copyHandler, cfg *CopyConfig, destPath string, modeApplicable, force bool) (modeNeeds, ownerNeeds bool) {
	if cfg.Mode != "" && modeApplicable {
		modeNeeds = force
		if !modeNeeds {
			currentMode, _ := h.getCurrentMode(ctx, conn, destPath)
			normalizedCurrent, _ := normalizeModeForCompare(currentMode)
			normalizedDesired, _ := normalizeModeForCompare(cfg.Mode)
			modeNeeds = normalizedCurrent != normalizedDesired
		}
	}
	if cfg.Owner != "" {
		ownerNeeds = force
		if !ownerNeeds {
			currentOwner, currentGroup, _ := h.getCurrentOwner(ctx, conn, destPath)
			ownerNeeds = cfg.Owner != currentOwner || (cfg.Group != "" && cfg.Group != currentGroup)
		}
	}
	return modeNeeds, ownerNeeds
}

func formatMetadataChanges(cfg *CopyConfig, destPath string, modeNeeds, ownerNeeds bool) []string {
	var changes []string
	if modeNeeds && cfg.Mode != "" {
		changes = append(changes, fmt.Sprintf("Set permissions to %s on %s", cfg.Mode, destPath))
	}
	if ownerNeeds && cfg.Owner != "" {
		changes = append(changes, fmt.Sprintf("Set owner to %s:%s on %s", cfg.Owner, cfg.Group, destPath))
	}
	return changes
}

func applyMetadata(ctx context.Context, conn connector.Connection, h copyHandler, cfg *CopyConfig, destPath string, modeNeeds, ownerNeeds bool) (bool, error) {
	changed := false
	if modeNeeds && cfg.Mode != "" {
		modeChanged, err := h.setPermissions(ctx, conn, destPath, cfg.Mode, cfg.Recursive)
		if err != nil {
			return false, fmt.Errorf("failed to set permissions on %s: %w", destPath, err)
		}
		if modeChanged {
			changed = true
		}
	}
	if ownerNeeds && cfg.Owner != "" {
		ownerChanged, err := h.setOwnership(ctx, conn, destPath, cfg.Owner, cfg.Group, cfg.Recursive)
		if err != nil {
			return false, fmt.Errorf("failed to set ownership on %s: %w", destPath, err)
		}
		if ownerChanged {
			changed = true
		}
	}
	return changed, nil
}

func formatPlanActions(actions []copyAction) []string {
	changes := make([]string, 0, len(actions))
	for _, action := range actions {
		switch action.Kind {
		case copyActionMkdir:
			changes = append(changes, fmt.Sprintf("Create directory %s", action.Dest))
		case copyActionLink:
			changes = append(changes, fmt.Sprintf("Copy %s to %s", action.Src, action.Dest))
		default:
			changes = append(changes, fmt.Sprintf("Copy %s to %s", action.Src, action.Dest))
		}
	}
	return changes
}

func formatApplyActions(actions []copyAction) []string {
	results := make([]string, 0, len(actions))
	for _, action := range actions {
		switch action.Kind {
		case copyActionMkdir:
			results = append(results, fmt.Sprintf("Created directory %s", action.Dest))
		case copyActionLink:
			results = append(results, fmt.Sprintf("Copied %s to %s", action.Src, action.Dest))
		default:
			results = append(results, fmt.Sprintf("Copied %s to %s", action.Src, action.Dest))
		}
	}
	return results
}

// syncDirectoryTree copies the contents of srcDir into destDir. When perform
// is false it only computes the actions; when true it executes them. Actions
// are returned in deterministic sorted order so Plan and Apply stay aligned.
func syncDirectoryTree(ctx context.Context, conn connector.Connection, h copyHandler, srcDir, destDir string, force, perform bool) ([]copyAction, bool, error) {
	destInfo, err := h.statEntry(ctx, conn, destDir)
	if err != nil {
		return nil, false, fmt.Errorf("failed to stat destination %s: %w", destDir, err)
	}
	rootExisted := destInfo.Kind != copyEntryMissing
	var actions []copyAction
	switch destInfo.Kind {
	case copyEntryDir:
		// Merge into existing directory.
	case copyEntryMissing:
		if perform {
			if err := h.makeDir(ctx, conn, destDir); err != nil {
				return nil, false, fmt.Errorf("failed to create directory %s: %w", destDir, err)
			}
		}
		actions = append(actions, copyAction{Kind: copyActionMkdir, Src: srcDir, Dest: destDir})
	default:
		return nil, rootExisted, fmt.Errorf("destination path %s exists and is not a directory", destDir)
	}

	childActions, err := syncDirContents(ctx, conn, h, srcDir, destDir, force, perform)
	if err != nil {
		return nil, rootExisted, err
	}
	actions = append(actions, childActions...)
	return actions, rootExisted, nil
}

func syncDirContents(ctx context.Context, conn connector.Connection, h copyHandler, srcDir, destDir string, force, perform bool) ([]copyAction, error) {
	names, err := h.listDir(ctx, conn, srcDir)
	if err != nil {
		return nil, fmt.Errorf("failed to list source directory %s: %w", srcDir, err)
	}
	sort.Strings(names)

	var actions []copyAction
	for _, name := range names {
		srcPath := joinCopyPath(srcDir, name)
		destPath := joinCopyPath(destDir, name)

		srcInfo, err := h.statEntry(ctx, conn, srcPath)
		if err != nil {
			return nil, fmt.Errorf("failed to stat source %s: %w", srcPath, err)
		}
		destInfo, err := h.statEntry(ctx, conn, destPath)
		if err != nil {
			return nil, fmt.Errorf("failed to stat destination %s: %w", destPath, err)
		}

		switch srcInfo.Kind {
		case copyEntryDir:
			switch destInfo.Kind {
			case copyEntryDir:
				// Recurse into existing directory.
			case copyEntryMissing:
				if perform {
					if err := h.makeDir(ctx, conn, destPath); err != nil {
						return nil, fmt.Errorf("failed to create directory %s: %w", destPath, err)
					}
				}
				actions = append(actions, copyAction{Kind: copyActionMkdir, Src: srcPath, Dest: destPath})
			default:
				return nil, fmt.Errorf("cannot overwrite non-directory %s with directory %s", destPath, srcPath)
			}
			childActions, err := syncDirContents(ctx, conn, h, srcPath, destPath, force, perform)
			if err != nil {
				return nil, err
			}
			actions = append(actions, childActions...)

		case copyEntryFile:
			switch destInfo.Kind {
			case copyEntryMissing:
				if perform {
					if _, err := h.copyFile(ctx, conn, srcPath, destPath, false, false); err != nil {
						return nil, fmt.Errorf("failed to copy %s to %s: %w", srcPath, destPath, err)
					}
				}
				actions = append(actions, copyAction{Kind: copyActionCopy, Src: srcPath, Dest: destPath})
			case copyEntryFile:
				if !force {
					continue
				}
				same, err := h.sameContent(ctx, conn, srcPath, destPath)
				if err != nil {
					return nil, fmt.Errorf("failed to compare %s and %s: %w", srcPath, destPath, err)
				}
				if same {
					continue
				}
				if perform {
					if _, err := h.copyFile(ctx, conn, srcPath, destPath, false, true); err != nil {
						return nil, fmt.Errorf("failed to copy %s to %s: %w", srcPath, destPath, err)
					}
				}
				actions = append(actions, copyAction{Kind: copyActionCopy, Src: srcPath, Dest: destPath})
			case copyEntryLink:
				if !force {
					continue
				}
				if perform {
					if _, err := h.copyFile(ctx, conn, srcPath, destPath, false, true); err != nil {
						return nil, fmt.Errorf("failed to copy %s to %s: %w", srcPath, destPath, err)
					}
				}
				actions = append(actions, copyAction{Kind: copyActionCopy, Src: srcPath, Dest: destPath})
			case copyEntryDir:
				return nil, fmt.Errorf("cannot overwrite directory %s with file %s", destPath, srcPath)
			default:
				if !force {
					continue
				}
				return nil, fmt.Errorf("cannot overwrite unsupported destination type at %s", destPath)
			}

		case copyEntryLink:
			switch destInfo.Kind {
			case copyEntryMissing:
				if perform {
					if err := h.copySymlink(ctx, conn, srcInfo.Target, destPath); err != nil {
						return nil, fmt.Errorf("failed to copy symlink %s to %s: %w", srcPath, destPath, err)
					}
				}
				actions = append(actions, copyAction{Kind: copyActionLink, Src: srcPath, Dest: destPath, Target: srcInfo.Target})
			case copyEntryLink:
				if srcInfo.Target == destInfo.Target {
					continue
				}
				if !force {
					continue
				}
				if perform {
					if err := h.copySymlink(ctx, conn, srcInfo.Target, destPath); err != nil {
						return nil, fmt.Errorf("failed to copy symlink %s to %s: %w", srcPath, destPath, err)
					}
				}
				actions = append(actions, copyAction{Kind: copyActionLink, Src: srcPath, Dest: destPath, Target: srcInfo.Target})
			case copyEntryFile:
				if !force {
					continue
				}
				if perform {
					if err := h.copySymlink(ctx, conn, srcInfo.Target, destPath); err != nil {
						return nil, fmt.Errorf("failed to copy symlink %s to %s: %w", srcPath, destPath, err)
					}
				}
				actions = append(actions, copyAction{Kind: copyActionLink, Src: srcPath, Dest: destPath, Target: srcInfo.Target})
			default:
				return nil, fmt.Errorf("cannot overwrite directory or unsupported path %s with symlink %s", destPath, srcPath)
			}

		case copyEntryMissing:
			return nil, fmt.Errorf("source path %s disappeared during copy", srcPath)
		default:
			return nil, fmt.Errorf("unsupported source entry type at %s", srcPath)
		}
	}

	return actions, nil
}

func copyDestPath(cfg *CopyConfig, src string) string {
	if strings.HasSuffix(cfg.Dest, "/") || strings.HasSuffix(cfg.Dest, "\\") {
		return joinCopyPath(cfg.Dest, copyBase(src))
	}
	return cfg.Dest
}

func copyBase(p string) string {
	trimmed := strings.TrimRight(p, `/\`)
	if trimmed == "" {
		return p
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

func joinCopyPath(base, elem string) string {
	trimmed := strings.TrimRight(base, `/\`)
	if trimmed == "" {
		if strings.HasPrefix(base, "/") {
			return "/" + elem
		}
		return elem
	}
	if strings.Contains(trimmed, `\`) && !strings.Contains(trimmed, "/") {
		return trimmed + `\` + elem
	}
	return trimmed + "/" + elem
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
	if cfg.Mode, err = module.ParseOptionalStringField("copy", cfgMap, "mode"); err != nil {
		return nil, err
	}
	if cfg.Owner, err = module.ParseOptionalStringField("copy", cfgMap, "owner"); err != nil {
		return nil, err
	}
	if cfg.Group, err = module.ParseOptionalStringField("copy", cfgMap, "group"); err != nil {
		return nil, err
	}
	if cfg.Recursive, err = module.ParseOptionalBoolField("copy", cfgMap, "recursive"); err != nil {
		return nil, err
	}
	if cfg.Force, err = module.ParseOptionalBoolField("copy", cfgMap, "force"); err != nil {
		return nil, err
	}
	if cfg.IncludeHidden, err = module.ParseOptionalBoolField("copy", cfgMap, "include_hidden"); err != nil {
		return nil, err
	}

	return cfg, nil
}
