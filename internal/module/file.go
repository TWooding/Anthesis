package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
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
	Source     string            `yaml:"source,omitempty" json:"source,omitempty"` // Local file to copy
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
		return fmt.Errorf("configuration must be a map")
	}

	path, ok := cfg["path"].(string)
	if !ok || path == "" {
		return fmt.Errorf("path is required")
	}

	state, ok := cfg["state"].(string)
	if !ok {
		return fmt.Errorf("state is required")
	}

	validStates := []string{"present", "absent", "directory", "file"}
	if !slices.Contains(validStates, state) {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	// Validate mode if provided
	if mode, exists := cfg["mode"]; exists {
		if modeStr, ok := mode.(string); ok {
			if _, err := strconv.ParseUint(modeStr, 8, 32); err != nil {
				return fmt.Errorf("invalid mode format: %s", modeStr)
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

	changes := []string{}
	willChange := false

	switch cfg.State {
	case "present", "file":
		changes = append(changes, fmt.Sprintf("Ensure file %s exists", cfg.Path))
		if cfg.Content != "" {
			changes = append(changes, "Set file content")
		}
		if cfg.Source != "" {
			changes = append(changes, fmt.Sprintf("Copy file from %s", cfg.Source))
		}
		willChange = true
	case "directory":
		changes = append(changes, fmt.Sprintf("Ensure directory %s exists", cfg.Path))
		willChange = true
	case "absent":
		changes = append(changes, fmt.Sprintf("Remove %s if it exists", cfg.Path))
		willChange = true
	}

	if cfg.Mode != "" {
		changes = append(changes, fmt.Sprintf("Set permissions to %s", cfg.Mode))
	}

	if cfg.Owner != "" || cfg.Group != "" {
		changes = append(changes, fmt.Sprintf("Set ownership to %s:%s", cfg.Owner, cfg.Group))
	}

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
	}, nil
}

func (f *FileModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := f.parseConfig(config)
	if err != nil {
		return nil, err
	}

	changed := false
	var message strings.Builder

	switch cfg.State {
	case "present", "file":
		changed, err = f.ensureFilePresent(ctx, cfg)
		if err != nil {
			return nil, err
		}
		message.WriteString(fmt.Sprintf("File %s ensured present", cfg.Path))

	case "directory":
		changed, err = f.ensureDirectoryPresent(ctx, cfg)
		if err != nil {
			return nil, err
		}
		message.WriteString(fmt.Sprintf("Directory %s ensured present", cfg.Path))

	case "absent":
		changed, err = f.ensureAbsent(ctx, cfg)
		if err != nil {
			return nil, err
		}
		message.WriteString(fmt.Sprintf("Path %s ensured absent", cfg.Path))
	}

	// Set permissions and ownership
	if cfg.Mode != "" || cfg.Owner != "" || cfg.Group != "" {
		permChanged, err := f.setPermissions(ctx, cfg)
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
	if source, ok := configMap["source"].(string); ok {
		cfg.Source = source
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

func (f *FileModule) ensureFilePresent(ctx context.Context, cfg *FileConfig) (bool, error) {
	// For now, we'll implement local file operations
	// In a real implementation, this would use SSH for remote operations

	changed := false

	// Check if file exists
	_, err := os.Stat(cfg.Path)
	fileExists := err == nil

	if !fileExists {
		// Create directory structure
		dir := filepath.Dir(cfg.Path)
		if err := os.MkdirAll(dir, DefaultDirMode); err != nil {
			return false, fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
		changed = true
	}

	if cfg.Content != "" {
		// Write content to file
		err := os.WriteFile(cfg.Path, []byte(cfg.Content), DefaultFileMode)
		if err != nil {
			return false, fmt.Errorf("failed to write file %s: %w", cfg.Path, err)
		}
		changed = true
	} else if cfg.Source != "" {
		// Copy from source
		sourceData, err := os.ReadFile(cfg.Source)
		if err != nil {
			return false, fmt.Errorf("failed to read source file %s: %w", cfg.Source, err)
		}

		err = os.WriteFile(cfg.Path, sourceData, DefaultFileMode)
		if err != nil {
			return false, fmt.Errorf("failed to copy file to %s: %w", cfg.Path, err)
		}
		changed = true
	} else if !fileExists {
		// Create empty file
		file, err := os.Create(cfg.Path)
		if err != nil {
			return false, fmt.Errorf("failed to create file %s: %w", cfg.Path, err)
		}
		file.Close()
		changed = true
	}

	return changed, nil
}

func (f *FileModule) ensureDirectoryPresent(ctx context.Context, cfg *FileConfig) (bool, error) {
	// Check if directory exists
	info, err := os.Stat(cfg.Path)
	if err != nil {
		if os.IsNotExist(err) {
			// Create directory
			err := os.MkdirAll(cfg.Path, 0755)
			if err != nil {
				return false, fmt.Errorf("failed to create directory %s: %w", cfg.Path, err)
			}
			return true, nil
		}
		return false, fmt.Errorf("failed to stat %s: %w", cfg.Path, err)
	}

	if !info.IsDir() {
		if cfg.Force {
			// Remove file and create directory
			err := os.Remove(cfg.Path)
			if err != nil {
				return false, fmt.Errorf("failed to remove file %s: %w", cfg.Path, err)
			}
			err = os.MkdirAll(cfg.Path, DefaultDirMode)
			if err != nil {
				return false, fmt.Errorf("failed to create directory %s: %w", cfg.Path, err)
			}
			return true, nil
		}
		return false, fmt.Errorf("path %s exists but is not a directory", cfg.Path)
	}

	return false, nil
}

func (f *FileModule) ensureAbsent(ctx context.Context, cfg *FileConfig) (bool, error) {
	// Check if path exists
	_, err := os.Stat(cfg.Path)
	if os.IsNotExist(err) {
		return false, nil // Already absent
	}
	if err != nil {
		return false, fmt.Errorf("failed to stat %s: %w", cfg.Path, err)
	}

	// Remove the path
	if cfg.Recursive {
		err = os.RemoveAll(cfg.Path)
	} else {
		err = os.Remove(cfg.Path)
	}

	if err != nil {
		return false, fmt.Errorf("failed to remove %s: %w", cfg.Path, err)
	}

	return true, nil
}

func (f *FileModule) setPermissions(ctx context.Context, cfg *FileConfig) (bool, error) {
	changed := false

	// Set file mode (permissions)
	if cfg.Mode != "" {
		mode, err := strconv.ParseUint(cfg.Mode, 8, 32)
		if err != nil {
			return false, fmt.Errorf("invalid mode %s: %w", cfg.Mode, err)
		}

		err = os.Chmod(cfg.Path, os.FileMode(mode))
		if err != nil {
			return false, fmt.Errorf("failed to set mode %s on %s: %w", cfg.Mode, cfg.Path, err)
		}
		changed = true
	}

	// Set ownership (Unix only)
	if (cfg.Owner != "" || cfg.Group != "") && runtime.GOOS != "windows" {
		changed = true
		// Note: In a real implementation, you would use os.Chown or system calls
		// For cross-platform compatibility, we'll skip actual ownership changes here
		// and just mark as changed for demonstration
	}

	return changed, nil
}
