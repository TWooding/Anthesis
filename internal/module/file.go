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

type fileHandler interface {
	checkCurrentState(ctx context.Context, conn connector.Connection, path string) (exists bool, isDir bool, mode string, owner string, group string, err error)
	resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error)
	ensureFilePresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	ensureDirectoryPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	ensureAbsent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
	setPermissions(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error)
}

func (f *FileModule) getHandler(config any) fileHandler {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return &posixFileHandler{logger: f.logger}
	}

	osFamily, _ := configMap["_host_os_family"].(string)
	if strings.ToLower(osFamily) == "windows" {
		return &windowsFileHandler{logger: f.logger}
	}

	return &posixFileHandler{logger: f.logger}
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

	handler := f.getHandler(config)

	paths, err := handler.resolveGlobs(ctx, conn, cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path glob: %w", err)
	}
	if len(paths) == 0 {
		return &PlanResult{
			WillChange: false,
			Changes:    []string{fmt.Sprintf("Path %s didn't match any files", cfg.Path)},
			Details: map[string]interface{}{
				"path":  cfg.Path,
				"state": cfg.State,
			},
		}, nil
	}

	changes := []string{}
	willChange := false

	for _, resolvedPath := range paths {
		cfgCopy := *cfg
		cfgCopy.Path = resolvedPath

		// Check current state
		exists, isDir, currentMode, currentOwner, currentGroup, err := handler.checkCurrentState(ctx, conn, cfgCopy.Path)
		if err != nil {
			f.logger.Debug("Failed to check current state", "path", cfgCopy.Path, "error", err)
			// If we can't check, assume we need to change
			willChange = true
			switch cfgCopy.State {
			case "present", "file":
				changes = append(changes, fmt.Sprintf("Ensure file %s exists", cfgCopy.Path))
			case "directory":
				changes = append(changes, fmt.Sprintf("Ensure directory %s exists", cfgCopy.Path))
			case "absent":
				changes = append(changes, fmt.Sprintf("Remove %s if it exists", cfgCopy.Path))
			}
		} else {
			switch cfgCopy.State {
			case "present", "file":
				if !exists {
					changes = append(changes, fmt.Sprintf("Create file %s", cfgCopy.Path))
					willChange = true
				} else if isDir {
					changes = append(changes, fmt.Sprintf("Convert directory %s to file", cfgCopy.Path))
					willChange = true
				} else {
					changes = append(changes, fmt.Sprintf("Ensure file %s exists", cfgCopy.Path))
				}
				if cfgCopy.Content != "" {
					changes = append(changes, fmt.Sprintf("Set file content for %s", cfgCopy.Path))
					// For simplicity, assume content needs to be set if specified
					willChange = true
				}
			case "directory":
				if !exists {
					changes = append(changes, fmt.Sprintf("Create directory %s", cfgCopy.Path))
					willChange = true
				} else if !isDir {
					changes = append(changes, fmt.Sprintf("Convert file %s to directory", cfgCopy.Path))
					willChange = true
				} else {
					changes = append(changes, fmt.Sprintf("Ensure directory %s exists", cfgCopy.Path))
				}
			case "absent":
				if exists {
					changes = append(changes, fmt.Sprintf("Remove %s", cfgCopy.Path))
					willChange = true
				} else {
					changes = append(changes, fmt.Sprintf("Ensure %s is absent", cfgCopy.Path))
				}
			}
		}

		// Check permissions
		if cfgCopy.Mode != "" {
			if currentMode != cfgCopy.Mode {
				changes = append(changes, fmt.Sprintf("Set permissions to %s on %s", cfgCopy.Mode, cfgCopy.Path))
				willChange = true
			}
		}

		// Check ownership
		if cfgCopy.Owner != "" || cfgCopy.Group != "" {
			desiredOwner := cfgCopy.Owner
			desiredGroup := cfgCopy.Group
			if currentOwner != desiredOwner || currentGroup != desiredGroup {
				changes = append(changes, fmt.Sprintf("Set ownership to %s:%s on %s", cfgCopy.Owner, cfgCopy.Group, cfgCopy.Path))
				willChange = true
			}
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

	handler := f.getHandler(config)

	paths, err := handler.resolveGlobs(ctx, conn, cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path glob: %w", err)
	}

	if len(paths) == 0 {
		return &ApplyResult{
			Changed: false,
			Message: fmt.Sprintf("Path %s didn't match any files", cfg.Path),
			Details: map[string]interface{}{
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
		case "present", "file":
			changed, err = handler.ensureFilePresent(ctx, conn, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("File %s ensured present", cfgCopy.Path))

		case "directory":
			changed, err = handler.ensureDirectoryPresent(ctx, conn, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("Directory %s ensured present", cfgCopy.Path))

		case "absent":
			changed, err = handler.ensureAbsent(ctx, conn, &cfgCopy)
			if err != nil {
				return nil, err
			}
			message.WriteString(fmt.Sprintf("Path %s ensured absent", cfgCopy.Path))
		}

		// Set permissions and ownership
		if cfgCopy.Mode != "" || cfgCopy.Owner != "" || cfgCopy.Group != "" {
			permChanged, err := handler.setPermissions(ctx, conn, &cfgCopy)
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

	return &ApplyResult{
		Changed: anyChanged,
		Message: finalMessage,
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

type posixFileHandler struct {
	logger logger.Logger
}

func (h *posixFileHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}
	cmd := fmt.Sprintf("for f in %s; do [ -e \"$f\" ] && echo \"$f\"; done", pattern)
	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve glob: %w", err)
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return []string{}, nil
	}
	return strings.Split(output, "\n"), nil
}

func (h *posixFileHandler) ensureFilePresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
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

func (h *posixFileHandler) ensureDirectoryPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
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

func (h *posixFileHandler) ensureAbsent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Check if path exists
	exists, isDir, _, _, _, err := h.checkCurrentState(ctx, conn, cfg.Path)
	if err != nil {
		h.logger.Debug("Failed to check current state for removal", "path", cfg.Path, "error", err)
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

func (h *posixFileHandler) setPermissions(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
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
			h.logger.Debug("Failed to set permissions", "path", cfg.Path, "error", err)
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

func (h *posixFileHandler) checkCurrentState(ctx context.Context, conn connector.Connection, path string) (exists bool, isDir bool, mode string, owner string, group string, err error) {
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
		h.logger.Debug("Failed to get file metadata", "path", path, "error", err)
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
	logger logger.Logger
}

func (h *windowsFileHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}
	cmd := fmt.Sprintf("Resolve-Path '%s' | Select-Object -ExpandProperty Path -ErrorAction SilentlyContinue", pattern)
	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve glob on Windows: %w", err)
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return []string{}, nil
	}
	// PowerShell outputs lines with \r\n
	lines := strings.Split(output, "\r\n")
	result := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" {
			result = append(result, l)
		}
	}
	return result, nil
}

func (h *windowsFileHandler) ensureFilePresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Use PowerShell for Windows file operations
	// Check if file exists
	checkCmd := fmt.Sprintf("Test-Path -Path '%s' -PathType Leaf", cfg.Path)
	res, _ := conn.ExecuteCommand(ctx, checkCmd)
	fileExists := res != nil && strings.TrimSpace(res.Stdout) == "True"

	changed := false
	if !fileExists {
		// Create directory if it doesn't exist
		dir := path.Dir(cfg.Path)
		if dir != "." && dir != "/" {
			mkdirCmd := fmt.Sprintf("New-Item -ItemType Directory -Force -Path '%s'", dir)
			if _, err := conn.ExecuteCommand(ctx, mkdirCmd); err != nil {
				h.logger.Debug("Failed to create directory on Windows", "path", dir, "error", err)
			}
		}

		// Create file
		createCmd := fmt.Sprintf("New-Item -ItemType File -Force -Path '%s'", cfg.Path)
		if _, err := conn.ExecuteCommand(ctx, createCmd); err != nil {
			return false, fmt.Errorf("failed to create file on Windows: %w", err)
		}
		changed = true
	}

	if cfg.Content != "" {
		// Writing content using Set-Content
		// We use -NoNewline if specified or appropriate
		contentCmd := fmt.Sprintf("Set-Content -Path '%s' -Value '%s' -NoNewline", cfg.Path, cfg.Content)
		if _, err := conn.ExecuteCommand(ctx, contentCmd); err != nil {
			return false, fmt.Errorf("failed to write content on Windows: %w", err)
		}
		changed = true
	}

	return changed, nil
}

func (h *windowsFileHandler) ensureDirectoryPresent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	checkCmd := fmt.Sprintf("Test-Path -Path '%s' -PathType Container", cfg.Path)
	res, _ := conn.ExecuteCommand(ctx, checkCmd)
	dirExists := res != nil && strings.TrimSpace(res.Stdout) == "True"

	if !dirExists {
		createCmd := fmt.Sprintf("New-Item -ItemType Directory -Force -Path '%s'", cfg.Path)
		if _, err := conn.ExecuteCommand(ctx, createCmd); err != nil {
			return false, fmt.Errorf("failed to create directory on Windows: %w", err)
		}
		return true, nil
	}
	return false, nil
}

func (h *windowsFileHandler) ensureAbsent(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	checkCmd := fmt.Sprintf("Test-Path -Path '%s'", cfg.Path)
	res, _ := conn.ExecuteCommand(ctx, checkCmd)
	exists := res != nil && strings.TrimSpace(res.Stdout) == "True"

	if !exists {
		return false, nil
	}

	rmCmd := fmt.Sprintf("Remove-Item -Path '%s' -Force", cfg.Path)
	if cfg.Recursive {
		rmCmd += " -Recurse"
	}

	if _, err := conn.ExecuteCommand(ctx, rmCmd); err != nil {
		return false, fmt.Errorf("failed to remove path on Windows: %w", err)
	}
	return true, nil
}

func (h *windowsFileHandler) setPermissions(ctx context.Context, conn connector.Connection, cfg *FileConfig) (bool, error) {
	// Windows permissions (ACLs) are complex and don't map well to octal modes.
	// For now, we'll log that this is not fully supported via octal modes.
	if cfg.Mode != "" {
		h.logger.Warn("Octal mode permissions are not supported on Windows", "path", cfg.Path, "mode", cfg.Mode)
	}

	changed := false
	if cfg.Owner != "" {
		// Very basic ownership change using PowerShell
		ownerCmd := fmt.Sprintf("$acl = Get-Acl '%s'; $owner = New-Object System.Security.Principal.NTAccount('%s'); $acl.SetOwner($owner); Set-Acl '%s' $acl", cfg.Path, cfg.Owner, cfg.Path)
		if _, err := conn.ExecuteCommand(ctx, ownerCmd); err == nil {
			changed = true
		} else {
			h.logger.Debug("Failed to set owner on Windows", "path", cfg.Path, "owner", cfg.Owner, "error", err)
		}
	}

	return changed, nil
}

func (h *windowsFileHandler) checkCurrentState(ctx context.Context, conn connector.Connection, path string) (exists bool, isDir bool, mode string, owner string, group string, err error) {
	script := fmt.Sprintf(`
$path = '%s'
if (Test-Path $path) {
    $item = Get-Item $path
    $isDir = $item.PSIsContainer
    $owner = (Get-Acl $path).Owner
    Write-Host "True|$isDir|$owner"
} else {
    Write-Host "False"
}
`, path)

	res, err := conn.ExecuteCommand(ctx, script)
	if err != nil || res == nil {
		return false, false, "", "", "", err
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
		// mode and group are harder to map directly from Windows
		return exists, isDir, "", owner, "", nil
	}

	return false, false, "", "", "", nil
}
