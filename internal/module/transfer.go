package module

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/winrm"
)

// TransferModule handles file transfer from host to remote machine
type TransferModule struct {
	connManager connector.Manager
	logger      logger.Logger
	hashCache   sync.Map // map[string]cachedHash
}

type cachedHash struct {
	modTime time.Time
	size    int64
	hash    string
}

type remoteFileMetadata struct {
	mode  string
	owner string
	group string
}

// TransferConfig represents configuration for file transfer
type TransferConfig struct {
	Src       string `yaml:"src" json:"src"`                                 // Source file path on the host
	Dest      string `yaml:"dest" json:"dest"`                               // Destination file path on the remote machine
	Mode      string `yaml:"mode,omitempty" json:"mode,omitempty"`           // File permissions (e.g., "0644", "0755")
	Owner     string `yaml:"owner,omitempty" json:"owner,omitempty"`         // File owner (Unix only)
	Group     string `yaml:"group,omitempty" json:"group,omitempty"`         // File group (Unix only)
	Recursive bool   `yaml:"recursive,omitempty" json:"recursive,omitempty"` // Recursive permissions/ownership
}

// NewTransferModule creates a new transfer module
func NewTransferModule(connManager connector.Manager, logger logger.Logger) *TransferModule {
	return &TransferModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (t *TransferModule) Name() string {
	return "transfer"
}

func (t *TransferModule) Version() string {
	return "1.0.0"
}

func (t *TransferModule) Validate(config any) error {
	cfg, ok := config.(map[string]interface{})
	if !ok {
		return diagnostic.ModuleValidationError("transfer", "configuration must be a map")
	}

	src, ok := cfg["src"].(string)
	if !ok || src == "" {
		return diagnostic.ModuleMissingFieldError("transfer", "src", "file transfer")
	}

	dest, ok := cfg["dest"].(string)
	if !ok || dest == "" {
		return diagnostic.ModuleMissingFieldError("transfer", "dest", "file transfer")
	}

	// Validate mode if provided
	if mode, exists := cfg["mode"]; exists {
		if modeStr, ok := mode.(string); ok {
			if _, err := parseMode(modeStr); err != nil {
				return diagnostic.ModuleValidationError("transfer",
					fmt.Sprintf("invalid mode format '%s': %v", modeStr, err))
			}
		}
	}

	return nil
}

func (t *TransferModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfg, err := t.parseConfig(config)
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

	conn, err := t.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection for host %s: %w", hostID, err)
	}

	changes := []string{}
	willChange := false

	src := cfg.Src
	copyContentsOnly := false
	if strings.HasSuffix(src, "/*") || strings.HasSuffix(src, "\\*") {
		src = src[:len(src)-2]
		copyContentsOnly = true
	}

	// Check if source file exists locally
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("failed to access source file %s: %w", src, err)
	}

	effectiveDest := cfg.Dest
	// If src is a directory and dest ends with a slash, we should copy the directory INTO the destination
	// UNLESS it's a "contents only" copy (e.g. dir/*)
	if info.IsDir() && !copyContentsOnly && (strings.HasSuffix(cfg.Dest, "/") || strings.HasSuffix(cfg.Dest, "\\")) {
		effectiveDest = fmt.Sprintf("%s/%s", strings.TrimRight(cfg.Dest, "/\\"), info.Name())
	}

	// Get remote metadata for idempotency check
	remoteMetadata, _ := t.getRemoteMetadata(ctx, conn, effectiveDest)

	upToDate := false
	var localEntries map[string]int64
	if !info.IsDir() {
		// Calculate local hash
		localHash, err := t.calculateLocalHash(src)
		if err != nil {
			t.logger.Debug("Failed to calculate local hash", "src", src, "error", err)
			willChange = true // Assume we need to transfer if we can't check
		} else {
			// Get remote hash
			remoteHash, err := t.getRemoteHash(ctx, conn, effectiveDest)
			if err != nil {
				t.logger.Debug("Failed to get remote hash", "dest", effectiveDest, "error", err)
				willChange = true // Assume we need to transfer if we can't check
			} else if localHash == remoteHash {
				upToDate = true
			}
		}
	} else {
		// Directory comparison (Overlay check)
		var err error
		localEntries, err = t.getLocalDirEntries(src)
		if err != nil {
			t.logger.Debug("Failed to get local dir entries", "src", src, "error", err)
			willChange = true
		} else {
			remoteEntries, err := t.getRemoteDirEntries(ctx, conn, effectiveDest)
			if err != nil {
				// Likely directory doesn't exist or error
				t.logger.Debug("Failed to get remote dir entries", "dest", effectiveDest, "error", err)
				willChange = true
			} else {
				// Check if all local entries exist in remote with same size
				allMatch := true
				for name, size := range localEntries {
					if rSize, ok := remoteEntries[name]; !ok || rSize != size {
						allMatch = false
						break
					}
				}
				if allMatch {
					upToDate = true
				}
			}
		}
	}

	if !upToDate && !willChange {
		msg := fmt.Sprintf("Transfer file %s to %s", src, effectiveDest)
		if info.IsDir() {
			if copyContentsOnly {
				msg = fmt.Sprintf("Sync contents of directory %s to %s", src, effectiveDest)
			} else {
				msg = fmt.Sprintf("Sync directory %s to %s", src, effectiveDest)
			}
		}
		changes = append(changes, msg)
		willChange = true
	}

	if cfg.Mode != "" {
		if !copyContentsOnly {
			currentMode := ""
			if remoteMetadata != nil {
				currentMode = remoteMetadata.mode
			}

			// Normalize desired mode for comparison (octal, no leading zero or matching length)
			desired := strings.TrimPrefix(cfg.Mode, "0")
			actual := strings.TrimPrefix(currentMode, "0")

			if actual != desired {
				msg := fmt.Sprintf("Set permissions to %s", cfg.Mode)
				if cfg.Recursive && info.IsDir() {
					msg = fmt.Sprintf("Set permissions to %s recursively", cfg.Mode)
				}
				changes = append(changes, msg)
				if !willChange {
					willChange = true
				}
			}
		} else if localEntries != nil {
			// Check permissions for each file in the glob
			var names []string
			for n := range localEntries {
				names = append(names, n)
			}
			sort.Strings(names)

			for _, name := range names {
				childDest := fmt.Sprintf("%s/%s", strings.TrimRight(effectiveDest, "/\\"), name)
				childMeta, _ := t.getRemoteMetadata(ctx, conn, childDest)
				currentMode := ""
				if childMeta != nil {
					currentMode = childMeta.mode
				}
				desired := strings.TrimPrefix(cfg.Mode, "0")
				actual := strings.TrimPrefix(currentMode, "0")

				if actual != desired {
					changes = append(changes, fmt.Sprintf("Set permissions for %s to %s", childDest, cfg.Mode))
					willChange = true
				}
			}
		}
	}

	if cfg.Owner != "" || cfg.Group != "" {
		if !copyContentsOnly {
			currentOwner := ""
			currentGroup := ""
			if remoteMetadata != nil {
				currentOwner = remoteMetadata.owner
				currentGroup = remoteMetadata.group
			}

			ownerChanged := cfg.Owner != "" && currentOwner != cfg.Owner
			groupChanged := cfg.Group != "" && currentGroup != cfg.Group

			if ownerChanged || groupChanged {
				ownerDetail := cfg.Owner
				if cfg.Group != "" {
					if cfg.Owner != "" {
						ownerDetail = fmt.Sprintf("%s:%s", cfg.Owner, cfg.Group)
					} else {
						ownerDetail = fmt.Sprintf(":%s", cfg.Group)
					}
				}
				msg := fmt.Sprintf("Set ownership to %s", ownerDetail)
				if cfg.Recursive && info.IsDir() {
					msg = fmt.Sprintf("Set ownership to %s recursively", ownerDetail)
				}
				changes = append(changes, msg)
				if !willChange {
					willChange = true
				}
			}
		} else if localEntries != nil {
			// Check ownership for each file in the glob
			var names []string
			for n := range localEntries {
				names = append(names, n)
			}
			sort.Strings(names)

			for _, name := range names {
				childDest := fmt.Sprintf("%s/%s", strings.TrimRight(effectiveDest, "/\\"), name)
				childMeta, _ := t.getRemoteMetadata(ctx, conn, childDest)
				currentOwner := ""
				currentGroup := ""
				if childMeta != nil {
					currentOwner = childMeta.owner
					currentGroup = childMeta.group
				}

				ownerChanged := cfg.Owner != "" && currentOwner != cfg.Owner
				groupChanged := cfg.Group != "" && currentGroup != cfg.Group

				if ownerChanged || groupChanged {
					ownerDetail := cfg.Owner
					if cfg.Group != "" {
						if cfg.Owner != "" {
							ownerDetail = fmt.Sprintf("%s:%s", cfg.Owner, cfg.Group)
						} else {
							ownerDetail = fmt.Sprintf(":%s", cfg.Group)
						}
					}
					changes = append(changes, fmt.Sprintf("Set ownership for %s to %s", childDest, ownerDetail))
					willChange = true
				}
			}
		}
	}

	if !willChange {
		msg := fmt.Sprintf("File %s is up to date at %s", src, effectiveDest)
		if info.IsDir() {
			if copyContentsOnly {
				msg = fmt.Sprintf("Directory contents of %s are up to date at %s", src, effectiveDest)
			} else {
				msg = fmt.Sprintf("Directory %s is up to date at %s", src, effectiveDest)
			}
		}
		changes = append(changes, msg)
	}

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]interface{}{
			"src":            cfg.Src,
			"dest":           effectiveDest,
			"mode":           cfg.Mode,
			"owner":          cfg.Owner,
			"group":          cfg.Group,
			"recursive_meta": cfg.Recursive,
		},
	}, nil
}

func (t *TransferModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := t.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostID, ok := config.(map[string]interface{})["_host"].(string)
	if !ok {
		return nil, fmt.Errorf("host information not available in config")
	}

	conn, err := t.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection for host %s: %w", hostID, err)
	}

	src := cfg.Src
	copyContentsOnly := false
	if strings.HasSuffix(src, "/*") || strings.HasSuffix(src, "\\*") {
		src = src[:len(src)-2]
		copyContentsOnly = true
	}

	// Check if source file exists locally
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("failed to access source file %s: %w", src, err)
	}

	effectiveDest := cfg.Dest
	// If src is a directory and dest ends with a slash, we should copy the directory INTO the destination
	// UNLESS it's a "contents only" copy (e.g. dir/*)
	if info.IsDir() && !copyContentsOnly && (strings.HasSuffix(cfg.Dest, "/") || strings.HasSuffix(cfg.Dest, "\\")) {
		effectiveDest = fmt.Sprintf("%s/%s", strings.TrimRight(cfg.Dest, "/\\"), info.Name())
	}

	t.logger.Debug("Starting file transfer check", "host", hostID, "src", src, "dest", effectiveDest)

	transferred := false
	upToDate := false
	var localEntries map[string]int64

	if !info.IsDir() {
		// Calculate local hash
		localHash, err := t.calculateLocalHash(src)
		if err != nil {
			return nil, fmt.Errorf("failed to calculate local hash: %w", err)
		}

		// Try to get remote hash
		remoteHash, _ := t.getRemoteHash(ctx, conn, effectiveDest)

		if localHash != "" && localHash == remoteHash {
			upToDate = true
		}
	} else {
		// Directory check
		var err error
		localEntries, err = t.getLocalDirEntries(src)
		if err == nil {
			remoteEntries, err := t.getRemoteDirEntries(ctx, conn, effectiveDest)
			if err == nil {
				allMatch := true
				for name, size := range localEntries {
					if rSize, ok := remoteEntries[name]; !ok || rSize != size {
						allMatch = false
						break
					}
				}
				if allMatch {
					upToDate = true
				}
			}
		}
	}

	if upToDate {
		t.logger.Info("Resource up to date, skipping transfer", "src", src, "dest", effectiveDest)
	} else {
		// Parse mode
		mode := os.FileMode(0644) // default
		if cfg.Mode != "" {
			if parsedMode, err := parseMode(cfg.Mode); err == nil {
				mode = parsedMode
			}
		}

		if err := conn.CopyFile(ctx, src, effectiveDest, mode); err != nil {
			return nil, fmt.Errorf("failed to transfer file: %w", err)
		}
		transferred = true
	}

	metadataChanged := false
	// Set permissions and ownership if specified (Unix only)
	if _, isWinRM := conn.(*winrm.Connection); !isWinRM {
		if cfg.Mode != "" || cfg.Owner != "" || cfg.Group != "" || cfg.Recursive {
			if !copyContentsOnly {
				// Create a temporary config for metadata update with adjusted dest
				metaCfg := *cfg
				metaCfg.Dest = effectiveDest

				changed, err := t.setPermissionsAndOwnership(ctx, conn, &metaCfg)
				if err != nil {
					return nil, fmt.Errorf("failed to set permissions/ownership: %w", err)
				}
				metadataChanged = changed
			} else if localEntries != nil {
				// Iterate and set permissions/ownership for each synced file
				var filenames []string
				for n := range localEntries {
					filenames = append(filenames, n)
				}
				sort.Strings(filenames)

				for _, name := range filenames {
					childDest := fmt.Sprintf("%s/%s", strings.TrimRight(effectiveDest, "/\\"), name)
					childCfg := *cfg
					childCfg.Dest = childDest
					// Pass recursive flag through if set, it will apply to the child if it's a dir

					cChanged, err := t.setPermissionsAndOwnership(ctx, conn, &childCfg)
					if err != nil {
						return nil, fmt.Errorf("failed to set permissions/ownership for %s: %w", name, err)
					}
					if cChanged {
						metadataChanged = true
					}
				}
			} else if copyContentsOnly {
				// Should not happen if localEntries populated via IsDir check (implied by copyContentsOnly)
				// But just in case localEntries failed to populate
				t.logger.Debug("Skipping metadata update for content files, local entry list missing", "src", src)
			}
		}
	}

	message := fmt.Sprintf("Transferred file %s to %s", src, effectiveDest)
	if info.IsDir() {
		if copyContentsOnly {
			message = fmt.Sprintf("Synced contents of directory %s to %s", src, effectiveDest)
		} else {
			message = fmt.Sprintf("Synced directory %s to %s", src, effectiveDest)
		}
	}

	if !transferred && !metadataChanged {
		message = fmt.Sprintf("File %s is up to date at %s", src, effectiveDest)
		if info.IsDir() {
			if copyContentsOnly {
				message = fmt.Sprintf("Directory contents of %s are up to date at %s", src, effectiveDest)
			} else {
				message = fmt.Sprintf("Directory %s is up to date at %s", src, effectiveDest)
			}
		}
	} else if !transferred && metadataChanged {
		message = fmt.Sprintf("Updated permissions/ownership for %s", effectiveDest)
	}

	return &ApplyResult{
		Changed: transferred || metadataChanged,
		Message: message,
		Details: map[string]interface{}{
			"src":   cfg.Src,
			"dest":  effectiveDest,
			"mode":  cfg.Mode,
			"owner": cfg.Owner,
			"group": cfg.Group,
		},
	}, nil
}

func (t *TransferModule) parseConfig(config any) (*TransferConfig, error) {
	cfg := &TransferConfig{}

	rawCfg, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	if src, ok := rawCfg["src"].(string); ok {
		cfg.Src = src
	}

	if dest, ok := rawCfg["dest"].(string); ok {
		cfg.Dest = dest
	}

	if mode, ok := rawCfg["mode"].(string); ok {
		cfg.Mode = mode
	}

	if owner, ok := rawCfg["owner"].(string); ok {
		cfg.Owner = owner
	}

	if group, ok := rawCfg["group"].(string); ok {
		cfg.Group = group
	}

	if recursive, ok := rawCfg["recursive"].(bool); ok {
		cfg.Recursive = recursive
	}
	return cfg, nil
}

// parseMode parses a file mode string (octal or symbolic)
func parseMode(modeStr string) (os.FileMode, error) {
	// Try parsing as octal
	if parsed, err := strconv.ParseUint(modeStr, 8, 32); err == nil {
		return os.FileMode(parsed), nil
	}

	// Try parsing as symbolic (e.g. "rwxr-xr-x")
	if len(modeStr) == 9 {
		var mode uint32
		perms := []byte{'r', 'w', 'x'}
		for i := 0; i < 9; i++ {
			expected := perms[i%3]
			if modeStr[i] == expected {
				mode |= (1 << (8 - i))
			} else if modeStr[i] != '-' {
				return 0, fmt.Errorf("invalid character '%c' at position %d", modeStr[i], i)
			}
		}
		return os.FileMode(mode), nil
	}

	return 0, fmt.Errorf("must be octal (e.g., '0644') or symbolic (e.g., 'rwxr-xr-x')")
}

func (t *TransferModule) setPermissionsAndOwnership(ctx context.Context, conn connector.Connection, cfg *TransferConfig) (bool, error) {
	// For WinRM, we don't support this yet
	if _, isWinRM := conn.(*winrm.Connection); isWinRM {
		return false, nil
	}

	changed := false
	// Get current metadata to avoid redundant changes
	current, _ := t.getRemoteMetadata(ctx, conn, cfg.Dest)

	// Properly quote the destination path
	quotedDest := fmt.Sprintf("'%s'", strings.ReplaceAll(cfg.Dest, "'", "'\\''"))

	// Set file mode (permissions)
	if cfg.Mode != "" {
		needsUpdate := true
		if current != nil {
			// Normalize for comparison
			desired := strings.TrimPrefix(cfg.Mode, "0")
			actual := strings.TrimPrefix(current.mode, "0")
			if desired == actual {
				needsUpdate = false
			}
		}

		if needsUpdate {
			recursiveFlag := ""
			if cfg.Recursive {
				recursiveFlag = "-R"
			}
			cmd := fmt.Sprintf("chmod %s %s %s", recursiveFlag, cfg.Mode, quotedDest)
			res, err := conn.ExecuteCommand(ctx, cmd)
			if err != nil || res.ExitCode != 0 {
				executionErr := err
				if executionErr == nil && res != nil {
					executionErr = fmt.Errorf("exit code %d: %s", res.ExitCode, res.Stderr)
				}
				return false, fmt.Errorf("failed to set permissions on %s: %w", cfg.Dest, executionErr)
			}
			changed = true
		}
	}

	// Set ownership (Unix only)
	if cfg.Owner != "" || cfg.Group != "" {
		needsUpdate := true
		if current != nil && !cfg.Recursive {
			ownerMatch := cfg.Owner == "" || current.owner == cfg.Owner
			groupMatch := cfg.Group == "" || current.group == cfg.Group
			if ownerMatch && groupMatch {
				needsUpdate = false
			}
		}

		if needsUpdate {
			ownerDetail := cfg.Owner
			if cfg.Group != "" {
				if cfg.Owner != "" {
					ownerDetail = fmt.Sprintf("%s:%s", cfg.Owner, cfg.Group)
				} else {
					ownerDetail = fmt.Sprintf(":%s", cfg.Group)
				}
			}
			recursiveFlag := ""
			if cfg.Recursive {
				recursiveFlag = "-R"
			}
			cmd := fmt.Sprintf("chown %s %s %s", recursiveFlag, ownerDetail, quotedDest)
			res, err := conn.ExecuteCommand(ctx, cmd)
			if err != nil || res.ExitCode != 0 {
				executionErr := err
				if executionErr == nil && res != nil {
					executionErr = fmt.Errorf("exit code %d: %s", res.ExitCode, res.Stderr)
				}
				return false, fmt.Errorf("failed to set ownership on %s: %w", cfg.Dest, executionErr)
			}
			changed = true
		}
	}

	return changed, nil
}

func (t *TransferModule) getRemoteMetadata(ctx context.Context, conn connector.Connection, path string) (*remoteFileMetadata, error) {
	if _, ok := conn.(*winrm.Connection); ok {
		return nil, nil // Not natively supported for WinRM metadata check yet
	}

	// Assume Unix-like
	quotedPath := fmt.Sprintf("'%s'", strings.ReplaceAll(path, "'", "'\\''"))
	// Use stat to get octal mode, owner, and group
	cmd := fmt.Sprintf("stat -c '%%a:%%U:%%G' %s 2>/dev/null", quotedPath)
	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil || res.ExitCode != 0 {
		return nil, nil // File likely doesn't exist
	}

	parts := strings.Split(strings.TrimSpace(res.Stdout), ":")
	if len(parts) != 3 {
		return nil, nil
	}

	return &remoteFileMetadata{
		mode:  parts[0],
		owner: parts[1],
		group: parts[2],
	}, nil
}

func (t *TransferModule) getLocalDirEntries(path string) (map[string]int64, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	result := make(map[string]int64)
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil {
			result[entry.Name()] = info.Size()
		}
	}
	return result, nil
}

func (t *TransferModule) getRemoteDirEntries(ctx context.Context, conn connector.Connection, path string) (map[string]int64, error) {
	result := make(map[string]int64)

	if _, ok := conn.(*winrm.Connection); ok {
		quotedPath := fmt.Sprintf("'%s'", strings.ReplaceAll(path, "'", "''"))
		cmd := fmt.Sprintf("Get-ChildItem -Path %s | ForEach-Object { \"$($_.Name):$($_.Length)\" }", quotedPath)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
			// Directory possibly doesn't exist
			return nil, fmt.Errorf("remote directory check failed")
		}

		scanner := bufio.NewScanner(strings.NewReader(res.Stdout))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				size, err := strconv.ParseInt(parts[1], 10, 64)
				if err == nil {
					result[parts[0]] = size
				}
			}
		}
	} else {
		quotedPath := fmt.Sprintf("'%s'", strings.ReplaceAll(path, "'", "'\\''"))
		// Use ls -A1 to list all except . and ..
		cmd := fmt.Sprintf("cd %s && ls -A1 | xargs -I {} stat -c '%%n:%%s' {}", quotedPath)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
			// Directory possibly doesn't exist
			return nil, fmt.Errorf("remote directory check failed")
		}

		scanner := bufio.NewScanner(strings.NewReader(res.Stdout))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				// stat might return 'file:123', need to handle simple format
				size, err := strconv.ParseInt(parts[1], 10, 64)
				if err == nil {
					result[parts[0]] = size
				}
			}
		}
	}
	return result, nil
}

func (t *TransferModule) calculateLocalHash(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}

	if info.IsDir() {
		// Used for fallback directory hashing if needed, or if logic changes back.
		// Current Plan/Apply uses getLocalDirEntries for granular check.
		// Keeping this consistent with directory entries logic nevertheless.
		entries, err := t.getLocalDirEntries(path)
		if err != nil {
			return "", err
		}

		// Sort keys
		var filenames []string
		for name := range entries {
			filenames = append(filenames, name)
		}
		sort.Strings(filenames)

		h := sha256.New()
		for _, name := range filenames {
			fmt.Fprintf(h, "%s:%d\n", name, entries[name])
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	// Check cache
	if val, ok := t.hashCache.Load(path); ok {
		cached := val.(cachedHash)
		if cached.modTime.Equal(info.ModTime()) && cached.size == info.Size() {
			return cached.hash, nil
		}
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	hash := hex.EncodeToString(h.Sum(nil))

	// Update cache
	t.hashCache.Store(path, cachedHash{
		modTime: info.ModTime(),
		size:    info.Size(),
		hash:    hash,
	})

	return hash, nil
}

func (t *TransferModule) getRemoteHash(ctx context.Context, conn connector.Connection, path string) (string, error) {
	// Only used for files now in Plan/Apply, but sticking to implementation for completeness
	// or if we switch back to whole-dir hashing (which is stricter).

	// First check if it's a directory
	isDir := false
	if _, ok := conn.(*winrm.Connection); ok {
		quotedPath := fmt.Sprintf("'%s'", strings.ReplaceAll(path, "'", "''"))
		cmd := fmt.Sprintf("Test-Path %s -PathType Container", quotedPath)
		res, _ := conn.ExecuteCommand(ctx, cmd)
		isDir = strings.TrimSpace(res.Stdout) == "True"
	} else {
		quotedPath := fmt.Sprintf("'%s'", strings.ReplaceAll(path, "'", "'\\''"))
		cmd := fmt.Sprintf("[ -d %s ] && echo true", quotedPath)
		res, _ := conn.ExecuteCommand(ctx, cmd)
		isDir = strings.TrimSpace(res.Stdout) == "true"
	}

	if isDir {
		entries, err := t.getRemoteDirEntries(ctx, conn, path)
		if err != nil {
			return "", err
		}
		// deterministic hash
		var filenames []string
		for name := range entries {
			filenames = append(filenames, name)
		}
		sort.Strings(filenames)

		h := sha256.New()
		for _, name := range filenames {
			fmt.Fprintf(h, "%s:%d\n", name, entries[name])
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	if _, ok := conn.(*winrm.Connection); ok {
		// PowerShell - use backtick escaping for PowerShell paths or double single quotes
		quotedPath := fmt.Sprintf("'%s'", strings.ReplaceAll(path, "'", "''"))
		cmd := fmt.Sprintf("Get-FileHash -Path %s -Algorithm SHA256 | Select-Object -ExpandProperty Hash", quotedPath)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if err != nil {
			return "", err
		}
		if res.ExitCode != 0 {
			return "", nil
		}
		return strings.TrimSpace(res.Stdout), nil
	}

	// Assume Unix-like
	quotedPath := fmt.Sprintf("'%s'", strings.ReplaceAll(path, "'", "'\\''"))
	cmd := fmt.Sprintf("sha256sum %s 2>/dev/null || shasum -a 256 %s 2>/dev/null", quotedPath, quotedPath)
	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", nil
	}

	fields := strings.Fields(res.Stdout)
	if len(fields) > 0 {
		return fields[0], nil
	}
	return "", nil
}
