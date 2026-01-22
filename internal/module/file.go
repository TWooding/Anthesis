package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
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
	Path       string            `yaml:"path" json:"path"`
	State      string            `yaml:"state" json:"state"`                   // present, absent, directory, file
	Mode       string            `yaml:"mode,omitempty" json:"mode,omitempty"` // File permissions (e.g., "0644", "755")
	Owner      string            `yaml:"owner,omitempty" json:"owner,omitempty"`
	Group      string            `yaml:"group,omitempty" json:"group,omitempty"`
	Content    string            `yaml:"content,omitempty" json:"content,omitempty"`
	Backup     bool              `yaml:"backup,omitempty" json:"backup,omitempty"`
	Recursive  bool              `yaml:"recursive,omitempty" json:"recursive,omitempty"`
	Force      bool              `yaml:"force,omitempty" json:"force,omitempty"`
	Attributes map[string]string `yaml:"attributes,omitempty" json:"attributes,omitempty"`
}

// NewFileModule creates a new file module
func NewFileModule(connManager connector.Manager, logger logger.Logger) *FileModule {
	return &FileModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (f *FileModule) Name() string {
	return "file"
}

func (f *FileModule) Version() string {
	return "1.0.0"
}

func (f *FileModule) Validate(config any) error {
	cfg, ok := config.(map[string]interface{})
	if !ok {
		return diagnostic.ModuleValidationError("file", "configuration must be a map")
	}

	path, ok := cfg["path"].(string)
	if !ok || path == "" {
		return diagnostic.ModuleMissingFieldError("file", "path", "file operation")
	}

	state, ok := cfg["state"].(string)
	if !ok {
		return diagnostic.ModuleMissingFieldError("file", "state", "file operation")
	}

	validStates := []string{"present", "absent", "directory", "file"}
	if !slices.Contains(validStates, state) {
		return diagnostic.ModuleInvalidStateError("file", state, validStates)
	}

	// Validate mode if provided
	if mode, exists := cfg["mode"]; exists {
		if modeStr, ok := mode.(string); ok {
			if _, err := strconv.ParseUint(modeStr, 8, 32); err != nil {
				return diagnostic.ModuleValidationError("file",
					fmt.Sprintf("invalid mode format '%s': must be an octal number (e.g., '0644', '0755')", modeStr))
			}
		}
	}

	return nil
}

func (f *FileModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfg, err := f.parseConfig(config)
	if err != nil {
		return nil, err
	}

	// Get host information
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	hostID, ok := configMap["_host"].(string)
	if !ok {
		return nil, fmt.Errorf("host information not available in config")
	}

	// Get connection
	conn, err := f.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection for host %s: %w", hostID, err)
	}

	changes := []string{}
	willChange := false

	// Check current state
	exists, isDir, currentMode, currentOwner, currentGroup, err := f.checkCurrentState(ctx, conn, cfg.Path)
	if err != nil {
		f.logger.Debug("Failed to check current state", "path", cfg.Path, "error", err)
		// If we can't check, assume we need to change
		willChange = true
		switch cfg.State {
		case "present", "file":
			changes = append(changes, fmt.Sprintf("Ensure file %s exists", cfg.Path))
		case "directory":
			changes = append(changes, fmt.Sprintf("Ensure directory %s exists", cfg.Path))
		case "absent":
			changes = append(changes, fmt.Sprintf("Remove %s if it exists", cfg.Path))
		}
	} else {
		switch cfg.State {
		case "present", "file":
			if !exists {
				changes = append(changes, fmt.Sprintf("Create file %s", cfg.Path))
				willChange = true
			} else if isDir {
				changes = append(changes, fmt.Sprintf("Convert directory %s to file", cfg.Path))
				willChange = true
			} else {
				changes = append(changes, fmt.Sprintf("Ensure file %s exists", cfg.Path))
			}
			if cfg.Content != "" {
				changes = append(changes, "Set file content")
				// For simplicity, assume content needs to be set if specified
				willChange = true
			}
		case "directory":
			if !exists {
				changes = append(changes, fmt.Sprintf("Create directory %s", cfg.Path))
				willChange = true
			} else if !isDir {
				changes = append(changes, fmt.Sprintf("Convert file %s to directory", cfg.Path))
				willChange = true
			} else {
				changes = append(changes, fmt.Sprintf("Ensure directory %s exists", cfg.Path))
			}
		case "absent":
			if exists {
				changes = append(changes, fmt.Sprintf("Remove %s", cfg.Path))
				willChange = true
			} else {
				changes = append(changes, fmt.Sprintf("Ensure %s is absent", cfg.Path))
			}
		}
	}

	// Check permissions
	if cfg.Mode != "" {
		if currentMode != cfg.Mode {
			changes = append(changes, fmt.Sprintf("Set permissions to %s", cfg.Mode))
			willChange = true
		}
	}

	// Check ownership
	if cfg.Owner != "" || cfg.Group != "" {
		desiredOwner := cfg.Owner
		desiredGroup := cfg.Group
		if currentOwner != desiredOwner || currentGroup != desiredGroup {
			changes = append(changes, fmt.Sprintf("Set ownership to %s:%s", cfg.Owner, cfg.Group))
			willChange = true
		}
	}

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]interface{}{
			"path":  cfg.Path,
			"state": cfg.State,
		},
	}, nil
}

func (f *FileModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := f.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostID, ok := config.(map[string]interface{})["_host"].(string)
	if !ok {
		return nil, fmt.Errorf("host information not available in config")
	}

	conn, err := f.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection for host %s: %w", hostID, err)
	}

	changed := false
	var message strings.Builder

	switch cfg.State {
	case "present", "file":
		changed, err = f.ensureFilePresent(ctx, conn, cfg)
		if err != nil {
			return nil, err
		}
		message.WriteString(fmt.Sprintf("File %s ensured present", cfg.Path))

	case "directory":
		changed, err = f.ensureDirectoryPresent(ctx, conn, cfg)
		if err != nil {
			return nil, err
		}
		message.WriteString(fmt.Sprintf("Directory %s ensured present", cfg.Path))

	case "absent":
		changed, err = f.ensureAbsent(ctx, conn, cfg)
		if err != nil {
			return nil, err
		}
		message.WriteString(fmt.Sprintf("Path %s ensured absent", cfg.Path))
	}

	// Set permissions and ownership
	if cfg.Mode != "" || cfg.Owner != "" || cfg.Group != "" {
		permChanged, err := f.setPermissions(ctx, conn, cfg)
		if err != nil {
			return nil, err
		}
		if permChanged {
			changed = true
			message.WriteString("; permissions updated")
		}
	}

	return &ApplyResult{
		Changed: changed,
		Message: message.String(),
		Details: map[string]interface{}{
			"path":  cfg.Path,
			"state": cfg.State,
			"mode":  cfg.Mode,
		},
	}, nil
}

func (f *FileModule) parseConfig(config any) (*FileConfig, error) {
	cfg := &FileConfig{}
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	// Safe type assertions with validation
	path, ok := configMap["path"].(string)
	if !ok || path == "" {
		return nil, errors.New("path is required and must be a string")
	}
	cfg.Path = path

	state, ok := configMap["state"].(string)
	if !ok || state == "" {
		return nil, errors.New("state is required and must be a string")
	}
	cfg.State = state

	if mode, ok := configMap["mode"].(string); ok {
		cfg.Mode = mode
	}
	if owner, ok := configMap["owner"].(string); ok {
		cfg.Owner = owner
	}
	if group, ok := configMap["group"].(string); ok {
		cfg.Group = group
	}
	if content, ok := configMap["content"].(string); ok {
		cfg.Content = content
	}
	if backup, ok := configMap["backup"].(bool); ok {
		cfg.Backup = backup
	}
	if recursive, ok := configMap["recursive"].(bool); ok {
		cfg.Recursive = recursive
	}
	if force, ok := configMap["force"].(bool); ok {
		cfg.Force = force
	}

	return cfg, nil
}

func (f *FileModule) ensureFilePresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Check if file exists
	cmd := fmt.Sprintf("test -e '%s'", cfg.Path)
	res, _ := conn.ExecuteCommand(ctx, cmd) // Ignore error, check exit code
	fileExists := res != nil && res.ExitCode == 0

	changed := false

	if !fileExists {
		// Create directory structure
		dir := path.Dir(cfg.Path)
		cmd := fmt.Sprintf("mkdir -p '%s'", dir)
		if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
			return false, fmt.Errorf("failed to create directory %s: %w", dir, err)
		}

		// Create empty file if no content
		if cfg.Content == "" {
			cmd := fmt.Sprintf("touch '%s'", cfg.Path)
			if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
				return false, fmt.Errorf("failed to execute touch %s: %w", cfg.Path, err)
			}
			changed = true
		}
	}

	if cfg.Content != "" {
		// Use echo to write content
		cmd := fmt.Sprintf("echo -n '%s' > '%s'", cfg.Content, cfg.Path)
		if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
			return false, fmt.Errorf("failed to write file content to %s: %w", cfg.Path, err)
		}
		changed = true
	}

	return changed, nil
}

func (f *FileModule) ensureDirectoryPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Check if directory exists
	cmd := fmt.Sprintf("test -d '%s'", cfg.Path)
	res, _ := conn.ExecuteCommand(ctx, cmd)
	dirExists := res != nil && res.ExitCode == 0

	if !dirExists {
		cmd := fmt.Sprintf("mkdir -p '%s'", cfg.Path)
		if res, err := conn.ExecuteCommand(ctx, cmd); err != nil || res.ExitCode != 0 {
			return false, fmt.Errorf("failed to create directory %s", cfg.Path)
		}
		return true, nil
	}
	return false, nil
}

func (f *FileModule) ensureAbsent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Check if path exists
	exists, isDir, _, _, _, err := f.checkCurrentState(ctx, conn, cfg.Path)
	if err != nil {
		f.logger.Debug("Failed to check current state for removal", "path", cfg.Path, "error", err)
		// Fallback to simple check if state check fails
		cmd := fmt.Sprintf("test -e '%s'", cfg.Path)
		res, _ := conn.ExecuteCommand(ctx, cmd)
		exists = res != nil && res.ExitCode == 0
	}

	if !exists {
		return false, nil
	}

	// Remove
	rmCmd := "rm -f"
	if isDir || cfg.Recursive {
		rmCmd = "rm -rf"
	}
	fullCmd := fmt.Sprintf("%s '%s'", rmCmd, cfg.Path)

	if res, err := conn.ExecuteCommand(ctx, fullCmd); err != nil || res.ExitCode != 0 {
		return false, fmt.Errorf("failed to remove %s", cfg.Path)
	}

	return true, nil
}

func (f *FileModule) setPermissions(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	changed := false

	// Set file mode (permissions)
	if cfg.Mode != "" {
		chmodArgs := ""
		if cfg.Recursive {
			chmodArgs = "-R "
		}
		cmd := fmt.Sprintf("chmod %s%s '%s'", chmodArgs, cfg.Mode, cfg.Path)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if err == nil && res.ExitCode == 0 {
			changed = true
		} else {
			f.logger.Debug("Failed to set permissions", "path", cfg.Path, "error", err)
		}
	}

	// Set ownership (Unix only)
	if cfg.Owner != "" || cfg.Group != "" {
		chownArgs := ""
		if cfg.Recursive {
			chownArgs = "-R "
		}
		ownerDetail := cfg.Owner
		if cfg.Group != "" {
			ownerDetail = fmt.Sprintf("%s:%s", cfg.Owner, cfg.Group)
		}
		cmd := fmt.Sprintf("chown %s%s '%s'", chownArgs, ownerDetail, cfg.Path)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if err == nil && res.ExitCode == 0 {
			changed = true
		}
	}

	return changed, nil
}

func (f *FileModule) checkCurrentState(ctx context.Context, conn connector.Connection, path string) (exists bool, isDir bool, mode string, owner string, group string, err error) {
	// Check if path exists
	cmd := fmt.Sprintf("test -e '%s'", path)
	res, _ := conn.ExecuteCommand(ctx, cmd)
	exists = res != nil && res.ExitCode == 0

	if !exists {
		return false, false, "", "", "", nil
	}

	// Check if it's a directory
	cmd = fmt.Sprintf("test -d '%s'", path)
	res, _ = conn.ExecuteCommand(ctx, cmd)
	isDir = res != nil && res.ExitCode == 0

	// Get permissions, owner, group using stat
	cmd = fmt.Sprintf("stat -c '%%a %%U %%G' '%s' 2>/dev/null || ls -ld '%s' | awk '{print substr($1,2,3), $3, $4}'", path, path)
	res, err = conn.ExecuteCommand(ctx, cmd)
	if err != nil || res.ExitCode != 0 {
		f.logger.Debug("Failed to get file metadata", "path", path, "error", err)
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
