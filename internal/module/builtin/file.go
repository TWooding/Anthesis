package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

const (
	DefaultDirMode  os.FileMode = 0755
	DefaultFileMode os.FileMode = 0644
)

// FileModule handles file operations (create, copy, remove, permissions)
type FileModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// FileConfig represents configuration for file operations
type FileConfig struct {
	Path        string            `yaml:"path" json:"path"`
	State       string            `yaml:"state" json:"state"`                   // file, directory, absent, link, hard
	Src         string            `yaml:"src,omitempty" json:"src,omitempty"`   // Source path for link and hard states
	Mode        string            `yaml:"mode,omitempty" json:"mode,omitempty"` // File permissions (e.g., "0644", "755")
	Owner       string            `yaml:"owner,omitempty" json:"owner,omitempty"`
	Group       string            `yaml:"group,omitempty" json:"group,omitempty"`
	Content     string            `yaml:"content,omitempty" json:"content,omitempty"`
	ContentFile string            `yaml:"content_file,omitempty" json:"content_file,omitempty"` // Relative file (disk or SourceFS) or local path used to render content
	Backup      bool              `yaml:"backup,omitempty" json:"backup,omitempty"`
	Recursive   bool              `yaml:"recursive,omitempty" json:"recursive,omitempty"`
	Force       bool              `yaml:"force,omitempty" json:"force,omitempty"`
	Attributes  map[string]string `yaml:"attributes,omitempty" json:"attributes,omitempty"`
}

// NewFileModule creates a new file module
func NewFileModule(connManager connector.Manager, logger logger.Logger) *FileModule {
	return &FileModule{
		connManager: connManager,
		logger:      logger,
	}
}

type fileHandler interface {
	checkCurrentState(ctx context.Context, conn connector.Connection, path string) (exists bool, isDir bool, mode string, owner string, group string, err error)
	resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error)
	ensureFilePresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	inspectSoftLink(ctx context.Context, conn connector.Connection, path string) (kind string, target string, err error)
	inspectHardLink(ctx context.Context, conn connector.Connection, cfg *FileConfig) (kind string, err error)
	ensureSoftLinkPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	ensureHardLinkPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	isContentDifferent(ctx context.Context, conn connector.Connection, path string, desiredContent string) (bool, error)
	ensureDirectoryPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	ensureAbsent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	setPermissions(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
}

func (f *FileModule) getHandler(ctx context.Context, config any) fileHandler {
	configMap, ok := config.(map[string]any)
	if !ok {
		return &posixFileHandler{logger: f.logger}
	}

	escConfig := module.HandlerEscalation(ctx)

	osFamily, _ := configMap["_host_os_family"].(string)
	if strings.ToLower(osFamily) == "windows" {
		return &windowsFileHandler{logger: f.logger, escConfig: escConfig}
	}

	return &posixFileHandler{logger: f.logger, escConfig: escConfig}
}

func (f *FileModule) Name() string {
	return "file"
}

func (f *FileModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"path", "state", "src", "mode", "owner", "group", "content", "content_file", "backup", "recursive", "force"},
	}
}

func (f *FileModule) Validate(config any) error {
	cfg, err := module.ValidateConfigMap("file", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("file", cfg, f.ConfigSchema()); err != nil {
		return err
	}

	if _, err := module.ParseRequiredStringField("file", cfg, "path"); err != nil {
		return err
	}

	state, err := module.ParseRequiredStringField("file", cfg, "state")
	if err != nil {
		return err
	}

	validStates := []string{"absent", "directory", "file", "link", "hard"}
	if !slices.Contains(validStates, state) {
		return diagnostic.ModuleInvalidStateError("file", state, validStates)
	}

	if state == "link" || state == "hard" {
		src, err := module.ParseRequiredStringField("file", cfg, "src")
		if err != nil || strings.TrimSpace(src) == "" {
			return diagnostic.ModuleMissingFieldError("file", "src", fmt.Sprintf("state '%s'", state))
		}
	}

	if mode, err := module.ParseOptionalStringField("file", cfg, "mode"); err != nil {
		return err
	} else if mode != "" {
		if _, err := strconv.ParseUint(mode, 8, 32); err != nil {
			return diagnostic.ModuleValidationError("file",
				fmt.Sprintf("invalid mode format '%s': must be an octal number (e.g., '0644', '0755')", mode))
		}
	}

	if _, err := parseFileContentField(cfg); err != nil {
		return err
	}
	if err := validateFileContentFileField(cfg); err != nil {
		return err
	}

	return nil
}

func (f *FileModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := f.parseConfig(config)
	if err != nil {
		return nil, err
	}
	if err := resolveFileContent(ctx, cfg); err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, f.connManager, f.logger)
	if err != nil {
		return nil, err
	}

	if err := expandHomePaths(ctx, hostCtx.Connection, hostCtx.OSFamily, &cfg.Path, &cfg.Src); err != nil {
		return nil, err
	}

	handler := f.getHandler(ctx, config)

	paths, err := handler.resolveGlobs(ctx, hostCtx.Connection, cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path glob: %w", err)
	}
	if len(paths) == 0 {
		return &module.PlanResult{
			WillChange: false,
			Changes:    []string{fmt.Sprintf("Path %s didn't match any files", cfg.Path)},
			Details: map[string]any{
				"path":  cfg.Path,
				"state": cfg.State,
			},
		}, nil
	}

	changes := []string{}
	willChange := false

	// Precompute constant comparison values to reduce per-path repeated parsing.
	desiredModeNormalized := ""
	if cfg.Mode != "" {
		desiredModeNormalized, _ = normalizeModeForCompare(cfg.Mode)
	}
	desiredOwner := cfg.Owner
	desiredGroup := cfg.Group

	for _, resolvedPath := range paths {
		cfgCopy := *cfg
		cfgCopy.Path = resolvedPath

		// Check current state
		exists, isDir, currentMode, currentOwner, currentGroup, err := handler.checkCurrentState(ctx, hostCtx.Connection, cfgCopy.Path)
		if err != nil {
			f.logger.Debug("Failed to check current state", "path", cfgCopy.Path, "error", err)
			// If we can't check, assume we need to change
			willChange = true
			switch cfgCopy.State {
			case "file":
				changes = append(changes, fmt.Sprintf("Ensure file %s exists", cfgCopy.Path))
			case "directory":
				changes = append(changes, fmt.Sprintf("Ensure directory %s exists", cfgCopy.Path))
			case "absent":
				changes = append(changes, fmt.Sprintf("Remove %s if it exists", cfgCopy.Path))
			case "link":
				changes = append(changes, fmt.Sprintf("Ensure symlink %s -> %s", cfgCopy.Path, cfgCopy.Src))
			case "hard":
				changes = append(changes, fmt.Sprintf("Ensure hard link %s => %s", cfgCopy.Path, cfgCopy.Src))
			}
		} else {
			switch cfgCopy.State {
			case "file":
				if !exists {
					changes = append(changes, fmt.Sprintf("Create file %s", cfgCopy.Path))
					willChange = true
				} else if isDir {
					changes = append(changes, fmt.Sprintf("Convert directory %s to file", cfgCopy.Path))
					willChange = true
				}
				if cfgCopy.Content != "" {
					contentDifferent, cmpErr := handler.isContentDifferent(ctx, hostCtx.Connection, cfgCopy.Path, cfgCopy.Content)
					if cmpErr != nil {
						f.logger.Debug("Failed to compare file content", "path", cfgCopy.Path, "error", cmpErr)
						changes = append(changes, fmt.Sprintf("Set file content for %s", cfgCopy.Path))
						willChange = true
					} else if contentDifferent {
						changes = append(changes, fmt.Sprintf("Set file content for %s", cfgCopy.Path))
						willChange = true
					}
				}
			case "directory":
				if !exists {
					changes = append(changes, fmt.Sprintf("Create directory %s", cfgCopy.Path))
					willChange = true
				} else if !isDir {
					changes = append(changes, fmt.Sprintf("Convert file %s to directory", cfgCopy.Path))
					willChange = true
				}
			case "absent":
				if exists {
					changes = append(changes, fmt.Sprintf("Remove %s", cfgCopy.Path))
					willChange = true
				}
			case "link":
				kind, currentTarget, inspErr := handler.inspectSoftLink(ctx, hostCtx.Connection, cfgCopy.Path)
				if inspErr == nil && kind == "link" && currentTarget == cfgCopy.Src {
					changes = append(changes, fmt.Sprintf("Symlink %s -> %s already in desired state", cfgCopy.Path, cfgCopy.Src))
				} else {
					changes = append(changes, fmt.Sprintf("Ensure symlink %s -> %s", cfgCopy.Path, cfgCopy.Src))
					willChange = true
				}
			case "hard":
				kind, inspErr := handler.inspectHardLink(ctx, hostCtx.Connection, &cfgCopy)
				if inspErr == nil && kind == "linked" {
					changes = append(changes, fmt.Sprintf("Hard link %s => %s already in desired state", cfgCopy.Path, cfgCopy.Src))
				} else {
					changes = append(changes, fmt.Sprintf("Ensure hard link %s => %s", cfgCopy.Path, cfgCopy.Src))
					willChange = true
				}
			}
		}

		// Permissions and ownership are only meaningful when the path should exist;
		// Apply skips them for state=absent, so Plan must too.
		if cfgCopy.State != "absent" {
			// Check permissions
			if cfgCopy.Mode != "" {
				currentNormalized, currentErr := normalizeModeForCompare(currentMode)

				if currentErr != nil || desiredModeNormalized == "" || currentNormalized == "" || desiredModeNormalized != currentNormalized {
					changes = append(changes, fmt.Sprintf("Set permissions to %s on %s", cfgCopy.Mode, cfgCopy.Path))
					willChange = true
				}
			}

			// Check ownership — only compare fields the user specified, matching
			// Apply's setPermissions semantics (an unspecified owner/group is a wildcard).
			if desiredOwner != "" || desiredGroup != "" {
				ownerMatch := desiredOwner == "" || currentOwner == desiredOwner
				groupMatch := desiredGroup == "" || currentGroup == desiredGroup
				if !ownerMatch || !groupMatch {
					changes = append(changes, fmt.Sprintf("Set ownership to %s:%s on %s", desiredOwner, desiredGroup, cfgCopy.Path))
					willChange = true
				}
			}
		}
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]any{
			"path":  cfg.Path,
			"state": cfg.State,
		},
	}, nil
}

func (f *FileModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := f.parseConfig(config)
	if err != nil {
		return nil, err
	}
	if err := resolveFileContent(ctx, cfg); err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, f.connManager, f.logger)
	if err != nil {
		return nil, err
	}

	if err := expandHomePaths(ctx, hostCtx.Connection, hostCtx.OSFamily, &cfg.Path, &cfg.Src); err != nil {
		return nil, err
	}

	handler := f.getHandler(ctx, config)

	paths, err := handler.resolveGlobs(ctx, hostCtx.Connection, cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path glob: %w", err)
	}

	if len(paths) == 0 {
		return &module.ApplyResult{
			Changed: false,
			Message: fmt.Sprintf("Path %s didn't match any files", cfg.Path),
			Details: map[string]any{
				"path":  cfg.Path,
				"state": cfg.State,
			},
		}, nil
	}

	anyChanged := false
	messages := []string{}

	for _, resolvedPath := range paths {
		cfgCopy := *cfg
		cfgCopy.Path = resolvedPath

		changed := false
		var message strings.Builder

		switch cfgCopy.State {
		case "file":
			changed, err = handler.ensureFilePresent(ctx, hostCtx.Connection, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("File %s ensured present", cfgCopy.Path))

		case "link":
			changed, err = handler.ensureSoftLinkPresent(ctx, hostCtx.Connection, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("Symlink %s -> %s ensured present", cfgCopy.Path, cfgCopy.Src))

		case "hard":
			changed, err = handler.ensureHardLinkPresent(ctx, hostCtx.Connection, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("Hard link %s => %s ensured present", cfgCopy.Path, cfgCopy.Src))

		case "directory":
			changed, err = handler.ensureDirectoryPresent(ctx, hostCtx.Connection, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("Directory %s ensured present", cfgCopy.Path))

		case "absent":
			changed, err = handler.ensureAbsent(ctx, hostCtx.Connection, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("Path %s ensured absent", cfgCopy.Path))
		}

		// Set permissions and ownership — skipped for state=absent: the path was
		// just removed, so chmod/chown on it can only fail.
		if cfgCopy.State != "absent" && (cfgCopy.Mode != "" || cfgCopy.Owner != "" || cfgCopy.Group != "") {
			permChanged, err := handler.setPermissions(ctx, hostCtx.Connection, &cfgCopy)
			if err != nil {
				return nil, err
			}
			if permChanged {
				changed = true
				message.WriteString("; permissions updated")
			}
		}

		if changed {
			anyChanged = true
			messages = append(messages, message.String())
		}
	}

	finalMessage := "No changes made"
	if anyChanged {
		finalMessage = strings.Join(messages, "\n")
	}

	return &module.ApplyResult{
		Changed: anyChanged,
		Message: finalMessage,
		Details: map[string]any{
			"path":  cfg.Path,
			"state": cfg.State,
			"mode":  cfg.Mode,
		},
	}, nil
}

func (f *FileModule) parseConfig(config any) (*FileConfig, error) {
	configMap, err := module.ValidateConfigMap("file", config)
	if err != nil {
		return nil, err
	}

	cfg := &FileConfig{}

	cfg.Path, err = module.ParseRequiredStringField("file", configMap, "path")
	if err != nil {
		return nil, err
	}

	cfg.State, err = module.ParseRequiredStringField("file", configMap, "state")
	if err != nil {
		return nil, err
	}

	if cfg.Mode, err = module.ParseOptionalStringField("file", configMap, "mode"); err != nil {
		return nil, err
	}

	if cfg.Owner, err = module.ParseOptionalStringField("file", configMap, "owner"); err != nil {
		return nil, err
	}

	if cfg.Group, err = module.ParseOptionalStringField("file", configMap, "group"); err != nil {
		return nil, err
	}

	if cfg.Content, err = parseFileContentField(configMap); err != nil {
		return nil, err
	}

	if err := validateFileContentFileField(configMap); err != nil {
		return nil, err
	}
	if cfg.ContentFile, err = module.ParseOptionalStringField("file", configMap, "content_file"); err != nil {
		return nil, err
	}

	if cfg.Src, err = module.ParseOptionalStringField("file", configMap, "src"); err != nil {
		return nil, err
	}

	if cfg.Backup, err = module.ParseOptionalBoolField("file", configMap, "backup"); err != nil {
		return nil, err
	}

	if cfg.Recursive, err = module.ParseOptionalBoolField("file", configMap, "recursive"); err != nil {
		return nil, err
	}

	if cfg.Force, err = module.ParseOptionalBoolField("file", configMap, "force"); err != nil {
		return nil, err
	}

	return cfg, nil
}

// parseFileContentField accepts a string, scalar, or list of lines. Lists
// are joined with newlines so a variable resolved to a list of lines can be
// used directly as file content by the executor.
func parseFileContentField(configMap map[string]any) (string, error) {
	raw, exists := configMap["content"]
	if !exists || raw == nil {
		return "", nil
	}
	switch v := raw.(type) {
	case string:
		return v, nil
	case []string:
		return strings.Join(v, "\n"), nil
	case []any:
		lines := make([]string, len(v))
		for i, item := range v {
			line, err := fileContentScalar(item)
			if err != nil {
				return "", diagnostic.ModuleValidationError("file", fmt.Sprintf("content[%d] %v", i, err))
			}
			lines[i] = line
		}
		return strings.Join(lines, "\n"), nil
	default:
		line, err := fileContentScalar(raw)
		if err != nil {
			return "", diagnostic.ModuleValidationError("file",
				"content must be a string, scalar, or list of strings")
		}
		return line, nil
	}
}

func fileContentScalar(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case bool, int, int64, uint64, float64:
		return fmt.Sprintf("%v", v), nil
	default:
		return "", fmt.Errorf("must be a string or scalar, got %T", value)
	}
}

func validateFileContentFileField(configMap map[string]any) error {
	raw, exists := configMap["content_file"]
	if !exists || raw == nil {
		return nil
	}
	value, err := module.ParseOptionalStringField("file", configMap, "content_file")
	if err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" {
		return diagnostic.ModuleValidationError("file", "content_file must not be empty")
	}
	if rawContent, hasContent := configMap["content"]; hasContent && rawContent != nil {
		return diagnostic.ModuleValidationError("file", "specify only one of 'content' or 'content_file'")
	}
	return nil
}

// resolveFileContent reads content_file from SourceFS (for non-disk playbooks
// such as Web UI templates or Git Agent Mode) or the controller filesystem,
// then renders any Anthesis variables per host.
func resolveFileContent(ctx context.Context, cfg *FileConfig) error {
	if cfg.ContentFile == "" {
		return nil
	}
	filePath := cfg.ContentFile
	fileCtx, ok := module.ContentFileContextFromContext(ctx)
	if ok && fileCtx.SourceFS != nil && !module.IsAbsContentPath(filePath) {
		relPath, err := module.CleanSourceFSPath(fileCtx.SourceDir, filePath)
		if err != nil {
			return fmt.Errorf("failed to read content_file %q: %w", cfg.ContentFile, err)
		}
		data, err := fs.ReadFile(fileCtx.SourceFS, relPath)
		if err != nil {
			return fmt.Errorf("failed to read content_file %q: %w", cfg.ContentFile, err)
		}
		rendered, err := renderContent(ctx, string(data))
		if err != nil {
			return fmt.Errorf("failed to render content_file %q: %w", cfg.ContentFile, err)
		}
		cfg.Content = rendered
		return nil
	}
	if ok {
		if fileCtx.DisallowLocalFiles {
			return fmt.Errorf("failed to read content_file %q: local controller files cannot be read from a remote playbook source", cfg.ContentFile)
		}
		if !module.IsAbsContentPath(filePath) {
			if fileCtx.PlaybookDir == "" {
				return fmt.Errorf("failed to read content_file %q: relative content_file requires a local playbook file", cfg.ContentFile)
			}
			filePath = filepath.Join(fileCtx.PlaybookDir, filePath)
		}
	}
	if err := checkSingleTransferPath(filePath); err != nil {
		return err
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("failed to read content_file %q: %w", cfg.ContentFile, err)
	}
	rendered, err := renderContent(ctx, string(data))
	if err != nil {
		return fmt.Errorf("failed to render content_file %q: %w", cfg.ContentFile, err)
	}
	cfg.Content = rendered
	return nil
}

func renderContent(ctx context.Context, content string) (string, error) {
	fileCtx, ok := module.ContentFileContextFromContext(ctx)
	if !ok || fileCtx.Render == nil {
		return content, nil
	}
	return fileCtx.Render(content)
}

type posixFileHandler struct {
	logger    logger.Logger
	escConfig *connector.EscalationConfig
}

func (h *posixFileHandler) execute(ctx context.Context, conn connector.Connection, cmd string) (*connector.CommandResult, error) {
	return escalatedExecute(ctx, conn, cmd, h.escConfig)
}

func (h *posixFileHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error) {
	return resolvePosixGlobs(ctx, conn, pattern, h.escConfig)
}

func (h *posixFileHandler) ensureFilePresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Check if file exists
	cmd := fmt.Sprintf("test -e %s", shellQuote(cfg.Path))
	res, _ := h.execute(ctx, conn, cmd) // Ignore error, check exit code
	fileExists := res != nil && res.ExitCode == 0

	changed := false

	if !fileExists {
		// Create directory structure
		dir := path.Dir(cfg.Path)
		cmd := fmt.Sprintf("mkdir -p %s", shellQuote(dir))
		if res, err := h.execute(ctx, conn, cmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to create directory %s: %s", dir, getErrorMsg(res, err))
		}

		// Create empty file if no content
		if cfg.Content == "" {
			cmd := fmt.Sprintf("touch %s", shellQuote(cfg.Path))
			if res, err := h.execute(ctx, conn, cmd); err != nil || (res != nil && res.ExitCode != 0) {
				return false, fmt.Errorf("failed to execute touch %s: %s", cfg.Path, getErrorMsg(res, err))
			}
			changed = true
		}
	} else if cfg.Force && cfg.Content != "" {
		// If file exists and force is true, we will overwrite it with content below
		// We don't need to do anything here, just proceed to write content
		changed = true
	}

	if cfg.Content != "" {
		// If it exists but not force, check if content is already there
		if fileExists && !cfg.Force {
			contentDifferent, err := h.isContentDifferent(ctx, conn, cfg.Path, cfg.Content)
			if err != nil {
				return false, fmt.Errorf("failed to compare file content for %s: %s", cfg.Path, err)
			}
			if !contentDifferent {
				return changed, nil
			}
		}

		desiredB64 := base64.StdEncoding.EncodeToString([]byte(cfg.Content))
		cmd := fmt.Sprintf("(printf '%%s' %s | base64 -d > %s) || (printf '%%s' %s | base64 --decode > %s)", shellQuote(desiredB64), shellQuote(cfg.Path), shellQuote(desiredB64), shellQuote(cfg.Path))
		res, err := h.execute(ctx, conn, cmd)
		if err != nil || (res != nil && res.ExitCode != 0) {
			errMsg := "unknown error"
			if res != nil && res.Stderr != "" {
				errMsg = strings.TrimSpace(res.Stderr)
			} else if err != nil {
				errMsg = err.Error()
			}
			return false, fmt.Errorf("failed to write file content to %s: %s", cfg.Path, errMsg)
		}
		changed = true
	}

	return changed, nil
}

func (h *posixFileHandler) isContentDifferent(ctx context.Context, conn connector.Connection, path string, desiredContent string) (bool, error) {
	desiredB64 := base64.StdEncoding.EncodeToString([]byte(desiredContent))
	quotedPath := shellQuote(path)

	cmd := fmt.Sprintf("if [ -f %s ]; then if base64 -w 0 %s >/dev/null 2>&1; then base64 -w 0 %s; else base64 %s | tr -d '\\n'; fi; else echo '__NOT_FILE__'; fi", quotedPath, quotedPath, quotedPath, quotedPath)
	res, err := h.execute(ctx, conn, cmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return true, fmt.Errorf("failed to read remote file content: %s", getErrorMsg(res, err))
	}

	actualB64 := strings.TrimSpace(res.Stdout)
	if actualB64 == "__NOT_FILE__" {
		return true, nil
	}

	return actualB64 != desiredB64, nil
}

// inspectSoftLink reports the current symlink state without modifying it, so
// Plan and Apply share the same view. kind is "missing", "link", or "exists";
// target is the current link target, populated only for "link".
func (h *posixFileHandler) inspectSoftLink(ctx context.Context, conn connector.Connection, path string) (string, string, error) {
	inspectCmd := fmt.Sprintf("if [ -L %s ]; then echo '__LINK__'; readlink %s; elif [ -e %s ]; then echo '__EXISTS__'; else echo '__MISSING__'; fi", shellQuote(path), shellQuote(path), shellQuote(path))
	res, err := h.execute(ctx, conn, inspectCmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return "", "", fmt.Errorf("failed to inspect symlink state for %s: %s", path, getErrorMsg(res, err))
	}

	output := strings.TrimSpace(res.Stdout)
	switch {
	case output == "__MISSING__":
		return "missing", "", nil
	case strings.HasPrefix(output, "__LINK__"):
		parts := strings.SplitN(output, "\n", 2)
		if len(parts) == 2 {
			return "link", strings.TrimSpace(parts[1]), nil
		}
		return "link", "", nil
	default:
		return "exists", "", nil
	}
}

func (h *posixFileHandler) ensureSoftLinkPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	if strings.TrimSpace(cfg.Src) == "" {
		return false, fmt.Errorf("src is required when state is 'link'")
	}

	kind, currentTarget, err := h.inspectSoftLink(ctx, conn, cfg.Path)
	if err != nil {
		return false, err
	}

	if kind == "missing" {
		dir := path.Dir(cfg.Path)
		mkdirCmd := fmt.Sprintf("mkdir -p %s", shellQuote(dir))
		if res, err := h.execute(ctx, conn, mkdirCmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to create directory %s: %s", dir, getErrorMsg(res, err))
		}
		lnCmd := fmt.Sprintf("ln -s %s %s", shellQuote(cfg.Src), shellQuote(cfg.Path))
		if res, err := h.execute(ctx, conn, lnCmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to create symlink %s -> %s: %s", cfg.Path, cfg.Src, getErrorMsg(res, err))
		}
		return true, nil
	}

	if kind == "link" {
		if currentTarget == cfg.Src {
			return false, nil
		}
		updateCmd := fmt.Sprintf("ln -sfn %s %s", shellQuote(cfg.Src), shellQuote(cfg.Path))
		if res, err := h.execute(ctx, conn, updateCmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to update symlink %s -> %s: %s", cfg.Path, cfg.Src, getErrorMsg(res, err))
		}
		return true, nil
	}

	if !cfg.Force {
		return false, fmt.Errorf("path %s exists and is not a symlink; set force: true to replace", cfg.Path)
	}

	replaceCmd := fmt.Sprintf("rm -rf %s && ln -s %s %s", shellQuote(cfg.Path), shellQuote(cfg.Src), shellQuote(cfg.Path))
	if res, err := h.execute(ctx, conn, replaceCmd); err != nil || (res != nil && res.ExitCode != 0) {
		return false, fmt.Errorf("failed to replace %s with symlink to %s: %s", cfg.Path, cfg.Src, getErrorMsg(res, err))
	}

	return true, nil
}

// inspectHardLink reports the current hard-link state without modifying it,
// so Plan and Apply share the same view. kind is "missing", "dir", "linked"
// (path already hard-linked to cfg.Src), or "file" (exists, not linked).
func (h *posixFileHandler) inspectHardLink(ctx context.Context, conn connector.Connection, cfg *FileConfig) (string, error) {
	inspectCmd := fmt.Sprintf("if [ ! -e %s ]; then echo '__MISSING__'; elif [ -d %s ]; then echo '__DIR__'; else stat -c '%%d:%%i' %s; stat -c '%%d:%%i' %s; fi", shellQuote(cfg.Path), shellQuote(cfg.Path), shellQuote(cfg.Src), shellQuote(cfg.Path))
	res, err := h.execute(ctx, conn, inspectCmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return "", fmt.Errorf("failed to inspect hard link state for %s: %s", cfg.Path, getErrorMsg(res, err))
	}

	output := strings.TrimSpace(res.Stdout)
	switch output {
	case "__MISSING__":
		return "missing", nil
	case "__DIR__":
		return "dir", nil
	}

	lines := strings.Split(output, "\n")
	if len(lines) >= 2 && strings.TrimSpace(lines[0]) == strings.TrimSpace(lines[1]) {
		return "linked", nil
	}
	return "file", nil
}

func (h *posixFileHandler) ensureHardLinkPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	if strings.TrimSpace(cfg.Src) == "" {
		return false, fmt.Errorf("src is required when state is 'hard'")
	}

	checkSrcCmd := fmt.Sprintf("test -e %s", shellQuote(cfg.Src))
	if res, err := h.execute(ctx, conn, checkSrcCmd); err != nil || res == nil || res.ExitCode != 0 {
		return false, fmt.Errorf("source path %s does not exist", cfg.Src)
	}

	kind, err := h.inspectHardLink(ctx, conn, cfg)
	if err != nil {
		return false, err
	}

	if kind == "missing" {
		dir := path.Dir(cfg.Path)
		mkdirCmd := fmt.Sprintf("mkdir -p %s", shellQuote(dir))
		if res, err := h.execute(ctx, conn, mkdirCmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to create directory %s: %s", dir, getErrorMsg(res, err))
		}
		createCmd := fmt.Sprintf("ln %s %s", shellQuote(cfg.Src), shellQuote(cfg.Path))
		if res, err := h.execute(ctx, conn, createCmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to create hard link %s => %s: %s", cfg.Path, cfg.Src, getErrorMsg(res, err))
		}
		return true, nil
	}

	if kind == "dir" {
		if !cfg.Force {
			return false, fmt.Errorf("path %s is a directory; set force: true to replace", cfg.Path)
		}
		replaceCmd := fmt.Sprintf("rm -rf %s && ln %s %s", shellQuote(cfg.Path), shellQuote(cfg.Src), shellQuote(cfg.Path))
		if res, err := h.execute(ctx, conn, replaceCmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to replace directory %s with hard link to %s: %s", cfg.Path, cfg.Src, getErrorMsg(res, err))
		}
		return true, nil
	}

	if kind == "linked" {
		return false, nil
	}

	if !cfg.Force {
		return false, fmt.Errorf("path %s exists but is not a hard link to %s; set force: true to replace", cfg.Path, cfg.Src)
	}

	replaceCmd := fmt.Sprintf("rm -f %s && ln %s %s", shellQuote(cfg.Path), shellQuote(cfg.Src), shellQuote(cfg.Path))
	if res, err := h.execute(ctx, conn, replaceCmd); err != nil || (res != nil && res.ExitCode != 0) {
		return false, fmt.Errorf("failed to replace %s with hard link to %s: %s", cfg.Path, cfg.Src, getErrorMsg(res, err))
	}

	return true, nil
}

func (h *posixFileHandler) ensureDirectoryPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Check if directory exists
	cmd := fmt.Sprintf("test -d %s", shellQuote(cfg.Path))
	res, _ := h.execute(ctx, conn, cmd)
	dirExists := res != nil && res.ExitCode == 0

	if !dirExists {
		cmd := fmt.Sprintf("mkdir -p %s", shellQuote(cfg.Path))
		if res, err := h.execute(ctx, conn, cmd); err != nil || (res != nil && res.ExitCode != 0) {
			return false, fmt.Errorf("failed to create directory %s: %s", cfg.Path, getErrorMsg(res, err))
		}
		return true, nil
	}
	return false, nil
}

func (h *posixFileHandler) ensureAbsent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Check if path exists
	exists, isDir, _, _, _, err := h.checkCurrentState(ctx, conn, cfg.Path)
	if err != nil {
		h.logger.Debug("Failed to check current state for removal", "path", cfg.Path, "error", err)
		// Fallback to simple check if state check fails
		cmd := fmt.Sprintf("test -e %s", shellQuote(cfg.Path))
		res, err := h.execute(ctx, conn, cmd)
		if err != nil || res == nil {
			return false, fmt.Errorf("failed to check whether %s exists: %s", cfg.Path, getErrorMsg(res, err))
		}
		exists = res.ExitCode == 0
	}

	if !exists {
		return false, nil
	}

	// Remove
	rmCmd := "rm -f"
	if isDir || cfg.Recursive {
		rmCmd = "rm -rf"
	}
	fullCmd := fmt.Sprintf("%s %s", rmCmd, shellQuote(cfg.Path))

	if res, err := h.execute(ctx, conn, fullCmd); err != nil || (res != nil && res.ExitCode != 0) {
		return false, fmt.Errorf("failed to remove %s: %s", cfg.Path, getErrorMsg(res, err))
	}

	return true, nil
}

func (h *posixFileHandler) setPermissions(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	changed := false

	currentMode := ""
	currentOwner := ""
	currentGroup := ""
	if cfg.Mode != "" || cfg.Owner != "" || cfg.Group != "" {
		_, _, currentMode, currentOwner, currentGroup, _ = h.checkCurrentState(ctx, conn, cfg.Path)
	}

	// Set file mode (permissions)
	if cfg.Mode != "" {
		modeNeedsUpdate := true
		desiredMode, desiredErr := normalizeModeForCompare(cfg.Mode)
		if desiredErr != nil {
			return false, fmt.Errorf("invalid mode %s: %w", cfg.Mode, desiredErr)
		}

		if !cfg.Recursive && currentMode != "" {
			currentNormalized, currentErr := normalizeModeForCompare(currentMode)
			if currentErr == nil && currentNormalized == desiredMode {
				modeNeedsUpdate = false
			}
		}

		if modeNeedsUpdate {
			chmodArgs := ""
			if cfg.Recursive {
				chmodArgs = "-R "
			}
			if cfg.Recursive {
				cmd := fmt.Sprintf("chmod %s-c %s %s", chmodArgs, cfg.Mode, shellQuote(cfg.Path))
				res, err := h.execute(ctx, conn, cmd)
				if err != nil || res == nil || res.ExitCode != 0 {
					h.logger.Debug("Failed to set permissions", "path", cfg.Path, "error", err)
					return false, fmt.Errorf("failed to set permissions on %s: %s", cfg.Path, getErrorMsg(res, err))
				}
				if strings.TrimSpace(res.Stdout) != "" {
					changed = true
				}
			} else {
				cmd := fmt.Sprintf("chmod %s %s", cfg.Mode, shellQuote(cfg.Path))
				res, err := h.execute(ctx, conn, cmd)
				if err != nil || res == nil || res.ExitCode != 0 {
					h.logger.Debug("Failed to set permissions", "path", cfg.Path, "error", err)
					return false, fmt.Errorf("failed to set permissions on %s: %s", cfg.Path, getErrorMsg(res, err))
				}
				changed = true
			}
		}
	}

	// Set ownership (Unix only)
	if cfg.Owner != "" || cfg.Group != "" {
		ownerNeedsUpdate := true
		if !cfg.Recursive && (currentOwner != "" || currentGroup != "") {
			ownerMatch := cfg.Owner == "" || currentOwner == cfg.Owner
			groupMatch := cfg.Group == "" || currentGroup == cfg.Group
			if ownerMatch && groupMatch {
				ownerNeedsUpdate = false
			}
		}

		if ownerNeedsUpdate {
			chownArgs := ""
			if cfg.Recursive {
				chownArgs = "-R "
			}
			ownerDetail := cfg.Owner
			if cfg.Group != "" {
				if cfg.Owner != "" {
					ownerDetail = fmt.Sprintf("%s:%s", cfg.Owner, cfg.Group)
				} else {
					ownerDetail = fmt.Sprintf(":%s", cfg.Group)
				}
			}

			if cfg.Recursive {
				cmd := fmt.Sprintf("chown %s-c %s %s", chownArgs, ownerDetail, shellQuote(cfg.Path))
				res, err := h.execute(ctx, conn, cmd)
				if err != nil || res == nil || res.ExitCode != 0 {
					return false, fmt.Errorf("failed to set ownership on %s: %s", cfg.Path, getErrorMsg(res, err))
				}
				if strings.TrimSpace(res.Stdout) != "" {
					changed = true
				}
			} else {
				cmd := fmt.Sprintf("chown %s %s", ownerDetail, shellQuote(cfg.Path))
				res, err := h.execute(ctx, conn, cmd)
				if err != nil || res == nil || res.ExitCode != 0 {
					return false, fmt.Errorf("failed to set ownership on %s: %s", cfg.Path, getErrorMsg(res, err))
				}
				changed = true
			}
		}
	}

	return changed, nil
}

func (h *posixFileHandler) checkCurrentState(ctx context.Context, conn connector.Connection, path string) (exists bool, isDir bool, mode string, owner string, group string, err error) {
	// Check if path exists
	cmd := fmt.Sprintf("test -e %s", shellQuote(path))
	res, _ := h.execute(ctx, conn, cmd)
	exists = res != nil && res.ExitCode == 0

	if !exists {
		return false, false, "", "", "", nil
	}

	// Check if it's a directory
	cmd = fmt.Sprintf("test -d %s", shellQuote(path))
	res, _ = h.execute(ctx, conn, cmd)
	isDir = res != nil && res.ExitCode == 0

	// Get permissions, owner, group using stat
	cmd = fmt.Sprintf("stat -c '%%a %%U %%G' %s 2>/dev/null || ls -ld %s | awk '{print substr($1,2,3), $3, $4}'", shellQuote(path), shellQuote(path))
	res, err = h.execute(ctx, conn, cmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		h.logger.Debug("Failed to get file metadata", "path", path, "error", getErrorMsg(res, err))
		return exists, isDir, "", "", "", nil // Return what we have
	}

	// Parse output like "644 user group"
	parts := strings.Fields(res.Stdout)
	if len(parts) >= 3 {
		mode = parts[0]
		owner = parts[1]
		group = parts[2]
	}

	return exists, isDir, mode, owner, group, nil
}

type windowsFileHandler struct {
	logger    logger.Logger
	escConfig *connector.EscalationConfig
}

func (h *windowsFileHandler) execute(ctx context.Context, conn connector.Connection, cmd string) (*connector.CommandResult, error) {
	return executePowerShell(ctx, conn, cmd, h.escConfig)
}

func (h *windowsFileHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error) {
	return resolveWindowsGlobs(ctx, conn, pattern, h.escConfig)
}

func windowsParentDir(p string) string {
	normalized := strings.ReplaceAll(p, `\`, "/")
	dir := path.Dir(normalized)
	if strings.Contains(p, `\`) && !strings.Contains(p, "/") {
		return strings.ReplaceAll(dir, "/", `\`)
	}
	return dir
}

func (h *windowsFileHandler) ensureFilePresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	checkCmd := fmt.Sprintf("Test-Path -Path %s -PathType Leaf", psQuote(cfg.Path))
	res, err := h.execute(ctx, conn, checkCmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return false, fmt.Errorf("failed to check file %s on Windows: %s", cfg.Path, getErrorMsg(res, err))
	}
	fileExists := strings.TrimSpace(res.Stdout) == "True"

	changed := false
	if !fileExists {
		dir := windowsParentDir(cfg.Path)
		if dir != "." && dir != "/" && dir != `\` {
			mkdirCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType Directory -Force -Path %s | Out-Null", psQuote(dir))
			if mRes, mErr := h.execute(ctx, conn, mkdirCmd); mErr != nil || mRes == nil || mRes.ExitCode != 0 {
				return false, fmt.Errorf("failed to create parent directory %s on Windows: %s", dir, getErrorMsg(mRes, mErr))
			}
		}

		createCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType File -Force -Path %s | Out-Null", psQuote(cfg.Path))
		if cRes, cErr := h.execute(ctx, conn, createCmd); cErr != nil || cRes == nil || cRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to create file %s on Windows: %s", cfg.Path, getErrorMsg(cRes, cErr))
		}
		changed = true
	} else if cfg.Force && cfg.Content != "" {
		changed = true
	}

	if cfg.Content != "" {
		if fileExists && !cfg.Force {
			contentDifferent, err := h.isContentDifferent(ctx, conn, cfg.Path, cfg.Content)
			if err != nil {
				return false, fmt.Errorf("failed to compare file content for %s: %w", cfg.Path, err)
			}
			if !contentDifferent {
				return changed, nil
			}
		}

		desiredB64 := base64.StdEncoding.EncodeToString([]byte(cfg.Content))
		contentCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; $bytes = [Convert]::FromBase64String('%s'); [System.IO.File]::WriteAllBytes(%s, $bytes)", desiredB64, psQuote(cfg.Path))
		if wRes, wErr := h.execute(ctx, conn, contentCmd); wErr != nil || wRes == nil || wRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to write content to %s on Windows: %s", cfg.Path, getErrorMsg(wRes, wErr))
		}
		changed = true
	}

	return changed, nil
}

func (h *windowsFileHandler) isContentDifferent(ctx context.Context, conn connector.Connection, filePath string, desiredContent string) (bool, error) {
	desiredB64 := base64.StdEncoding.EncodeToString([]byte(desiredContent))
	cmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; $p = %s; if (Test-Path -Path $p -PathType Leaf) { $bytes = [System.IO.File]::ReadAllBytes($p); [Convert]::ToBase64String($bytes) } else { Write-Output '__NOT_FILE__' }", psQuote(filePath))

	res, err := h.execute(ctx, conn, cmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return true, fmt.Errorf("failed to read remote file content: %s", getErrorMsg(res, err))
	}

	actualB64 := strings.TrimSpace(res.Stdout)
	if actualB64 == "__NOT_FILE__" {
		return true, nil
	}

	return actualB64 != desiredB64, nil
}

func (h *windowsFileHandler) inspectSoftLink(ctx context.Context, conn connector.Connection, filePath string) (string, string, error) {
	qp := psQuote(filePath)
	checkCmd := fmt.Sprintf("if (Test-Path -Path %s) { $item = Get-Item -Path %s -Force; if ($item.LinkType -eq 'SymbolicLink') { Write-Output ('LINK|' + $item.Target) } else { Write-Output 'EXISTS' } } else { Write-Output 'MISSING' }", qp, qp)
	res, err := h.execute(ctx, conn, checkCmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return "", "", fmt.Errorf("failed to inspect symlink state on Windows: %s", getErrorMsg(res, err))
	}

	output := strings.TrimSpace(res.Stdout)
	switch {
	case output == "MISSING":
		return "missing", "", nil
	case strings.HasPrefix(output, "LINK|"):
		return "link", strings.TrimPrefix(output, "LINK|"), nil
	default:
		return "exists", "", nil
	}
}

func (h *windowsFileHandler) ensureSoftLinkPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	if strings.TrimSpace(cfg.Src) == "" {
		return false, fmt.Errorf("src is required when state is 'link'")
	}

	kind, currentTarget, err := h.inspectSoftLink(ctx, conn, cfg.Path)
	if err != nil {
		return false, err
	}

	qp := psQuote(cfg.Path)
	qs := psQuote(cfg.Src)

	if kind == "missing" {
		dir := windowsParentDir(cfg.Path)
		mkdirCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType Directory -Force -Path %s | Out-Null", psQuote(dir))
		if mRes, mErr := h.execute(ctx, conn, mkdirCmd); mErr != nil || mRes == nil || mRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to create directory on Windows: %s", getErrorMsg(mRes, mErr))
		}
		createCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType SymbolicLink -Path %s -Target %s -Force | Out-Null", qp, qs)
		if cRes, cErr := h.execute(ctx, conn, createCmd); cErr != nil || cRes == nil || cRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to create symlink on Windows: %s", getErrorMsg(cRes, cErr))
		}
		return true, nil
	}

	if kind == "link" {
		if currentTarget == cfg.Src {
			return false, nil
		}
		updateCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; Remove-Item -Path %s -Force; New-Item -ItemType SymbolicLink -Path %s -Target %s -Force | Out-Null", qp, qp, qs)
		if uRes, uErr := h.execute(ctx, conn, updateCmd); uErr != nil || uRes == nil || uRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to update symlink on Windows: %s", getErrorMsg(uRes, uErr))
		}
		return true, nil
	}

	if !cfg.Force {
		return false, fmt.Errorf("path %s exists and is not a symbolic link; set force: true to replace", cfg.Path)
	}

	replaceCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; Remove-Item -Path %s -Force -Recurse; New-Item -ItemType SymbolicLink -Path %s -Target %s -Force | Out-Null", qp, qp, qs)
	if rRes, rErr := h.execute(ctx, conn, replaceCmd); rErr != nil || rRes == nil || rRes.ExitCode != 0 {
		return false, fmt.Errorf("failed to replace path with symlink on Windows: %s", getErrorMsg(rRes, rErr))
	}

	return true, nil
}

func (h *windowsFileHandler) inspectHardLink(ctx context.Context, conn connector.Connection, cfg *FileConfig) (string, error) {
	qp := psQuote(cfg.Path)
	checkCmd := fmt.Sprintf("if (Test-Path -Path %s) { $item = Get-Item -Path %s -Force; if ($item.PSIsContainer) { Write-Output 'DIR' } else { if ($item.LinkType -eq 'HardLink') { Write-Output 'HARD' } else { Write-Output 'FILE' } } } else { Write-Output 'MISSING' }", qp, qp)
	res, err := h.execute(ctx, conn, checkCmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return "", fmt.Errorf("failed to inspect hard link state on Windows: %s", getErrorMsg(res, err))
	}

	switch strings.TrimSpace(res.Stdout) {
	case "MISSING":
		return "missing", nil
	case "DIR":
		return "dir", nil
	case "HARD":
		return "linked", nil
	default:
		return "file", nil
	}
}

func (h *windowsFileHandler) ensureHardLinkPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	if strings.TrimSpace(cfg.Src) == "" {
		return false, fmt.Errorf("src is required when state is 'hard'")
	}

	qp := psQuote(cfg.Path)
	qs := psQuote(cfg.Src)

	checkSrcCmd := fmt.Sprintf("Test-Path -Path %s -PathType Leaf", qs)
	res, err := h.execute(ctx, conn, checkSrcCmd)
	if err != nil || res == nil || res.ExitCode != 0 || strings.TrimSpace(res.Stdout) != "True" {
		return false, fmt.Errorf("source path %s does not exist or is not a file", cfg.Src)
	}

	kind, err := h.inspectHardLink(ctx, conn, cfg)
	if err != nil {
		return false, err
	}

	if kind == "missing" {
		dir := windowsParentDir(cfg.Path)
		mkdirCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType Directory -Force -Path %s | Out-Null", psQuote(dir))
		if mRes, mErr := h.execute(ctx, conn, mkdirCmd); mErr != nil || mRes == nil || mRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to create directory on Windows: %s", getErrorMsg(mRes, mErr))
		}
		createCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType HardLink -Path %s -Target %s -Force | Out-Null", qp, qs)
		if cRes, cErr := h.execute(ctx, conn, createCmd); cErr != nil || cRes == nil || cRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to create hard link on Windows: %s", getErrorMsg(cRes, cErr))
		}
		return true, nil
	}

	if kind == "linked" {
		return false, nil
	}

	if !cfg.Force {
		return false, fmt.Errorf("path %s exists and is not a hard link; set force: true to replace", cfg.Path)
	}

	replaceCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; Remove-Item -Path %s -Force -Recurse; New-Item -ItemType HardLink -Path %s -Target %s -Force | Out-Null", qp, qp, qs)
	if rRes, rErr := h.execute(ctx, conn, replaceCmd); rErr != nil || rRes == nil || rRes.ExitCode != 0 {
		return false, fmt.Errorf("failed to replace path with hard link on Windows: %s", getErrorMsg(rRes, rErr))
	}

	return true, nil
}

func (h *windowsFileHandler) ensureDirectoryPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	qp := psQuote(cfg.Path)
	checkCmd := fmt.Sprintf("Test-Path -Path %s -PathType Container", qp)
	res, err := h.execute(ctx, conn, checkCmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return false, fmt.Errorf("failed to check directory %s on Windows: %s", cfg.Path, getErrorMsg(res, err))
	}
	dirExists := strings.TrimSpace(res.Stdout) == "True"

	if !dirExists {
		createCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType Directory -Force -Path %s | Out-Null", qp)
		if cRes, cErr := h.execute(ctx, conn, createCmd); cErr != nil || cRes == nil || cRes.ExitCode != 0 {
			return false, fmt.Errorf("failed to create directory %s on Windows: %s", cfg.Path, getErrorMsg(cRes, cErr))
		}
		return true, nil
	}
	return false, nil
}

func (h *windowsFileHandler) ensureAbsent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	qp := psQuote(cfg.Path)
	checkCmd := fmt.Sprintf("Test-Path -Path %s", qp)
	res, err := h.execute(ctx, conn, checkCmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return false, fmt.Errorf("failed to check whether %s exists on Windows: %s", cfg.Path, getErrorMsg(res, err))
	}
	exists := strings.TrimSpace(res.Stdout) == "True"

	if !exists {
		return false, nil
	}

	rmCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; Remove-Item -Path %s -Force", qp)
	if cfg.Recursive {
		rmCmd += " -Recurse"
	}

	if rRes, rErr := h.execute(ctx, conn, rmCmd); rErr != nil || rRes == nil || rRes.ExitCode != 0 {
		return false, fmt.Errorf("failed to remove %s on Windows: %s", cfg.Path, getErrorMsg(rRes, rErr))
	}
	return true, nil
}

func (h *windowsFileHandler) setPermissions(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	if cfg.Mode != "" {
		h.logger.Warn("Octal mode permissions are not supported on Windows", "path", cfg.Path, "mode", cfg.Mode)
	}

	changed := false
	if cfg.Owner != "" {
		qp := psQuote(cfg.Path)
		qo := psQuote(cfg.Owner)
		ownerCmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; $acl = Get-Acl %s; $owner = New-Object System.Security.Principal.NTAccount(%s); $acl.SetOwner($owner); Set-Acl %s $acl", qp, qo, qp)
		res, err := h.execute(ctx, conn, ownerCmd)
		if err != nil || res == nil || res.ExitCode != 0 {
			return false, fmt.Errorf("failed to set owner %s on %s: %s", cfg.Owner, cfg.Path, getErrorMsg(res, err))
		}
		changed = true
	}

	return changed, nil
}

func (h *windowsFileHandler) checkCurrentState(ctx context.Context, conn connector.Connection, filePath string) (exists bool, isDir bool, mode string, owner string, group string, err error) {
	script := fmt.Sprintf(`
$path = %s
if (Test-Path -LiteralPath $path) {
    $item = Get-Item -LiteralPath $path -Force
    $isDir = $item.PSIsContainer
    $owner = (Get-Acl -LiteralPath $path).Owner
    Write-Output "True|$isDir|$owner"
} else {
    Write-Output "False"
}
`, psQuote(filePath))

	res, err := h.execute(ctx, conn, script)
	if err != nil || res == nil || res.ExitCode != 0 {
		return false, false, "", "", "", fmt.Errorf("failed to check Windows file state: %s", getErrorMsg(res, err))
	}

	output := strings.TrimSpace(res.Stdout)
	if output == "False" || output == "" {
		return false, false, "", "", "", nil
	}

	parts := strings.Split(output, "|")
	if len(parts) >= 3 {
		exists = true
		isDir = strings.EqualFold(parts[1], "True")
		owner = parts[2]
		return exists, isDir, "", owner, "", nil
	}

	return false, false, "", "", "", nil
}
