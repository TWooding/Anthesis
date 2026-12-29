package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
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

func (t *TransferModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"src", "dest", "mode", "owner", "group", "recursive"},
	}
}

func (t *TransferModule) Validate(config any) error {
	cfg, err := module.ValidateConfigMap("transfer", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("transfer", cfg, t.ConfigSchema()); err != nil {
		return err
	}

	if _, err := module.ParseRequiredStringField("transfer", cfg, "src"); err != nil {
		return err
	}
	if _, err := module.ParseRequiredStringField("transfer", cfg, "dest"); err != nil {
		return err
	}

	if mode, err := module.ParseOptionalStringField("transfer", cfg, "mode"); err != nil {
		return err
	} else if mode != "" {
		if _, err := parseMode(mode); err != nil {
			return diagnostic.ModuleValidationError("transfer",
				fmt.Sprintf("invalid mode format '%s': %v", mode, err))
		}
	}

	return nil
}

func (t *TransferModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := t.parseConfig(config)
	if err != nil {
		return nil, err
	}
	cfg.Src = resolveTransferSrc(ctx, cfg.Src)

	hostCtx, err := module.GetTargetHostCtx(ctx, config, t.connManager, t.logger)
	if err != nil {
		return nil, err
	}

	matches, err := filepath.Glob(cfg.Src)
	if err != nil {
		return nil, fmt.Errorf("failed to glob src %s: %w", cfg.Src, err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no files match pattern %s", cfg.Src)
	}

	isMultiple := len(matches) > 1
	if isMultiple {
		if !strings.HasSuffix(cfg.Dest, "/") && !strings.HasSuffix(cfg.Dest, "\\") {
			cfg.Dest += "/"
		}
	}

	changes := []string{}
	willChange := false

	for _, match := range matches {
		if err := validateTransferSourcePath(match); err != nil {
			return nil, err
		}
		info, err := os.Stat(match)
		if err != nil {
			return nil, fmt.Errorf("failed to stat %s: %w", match, err)
		}

		effectiveDest := cfg.Dest
		if isMultiple || strings.HasSuffix(cfg.Dest, "/") || strings.HasSuffix(cfg.Dest, "\\") {
			effectiveDest = filepath.Join(strings.TrimRight(cfg.Dest, "/\\"), filepath.Base(match))
		}
		// Normalize path separators for remote systems
		effectiveDest = strings.ReplaceAll(effectiveDest, "\\", "/")

		// Get remote metadata for idempotency check
		remoteMetadata, _ := t.getRemoteMetadata(ctx, hostCtx.Connection, effectiveDest)

		upToDate := false
		var localEntries map[string]int64
		if !info.IsDir() {
			// Calculate local hash
			localHash, err := t.calculateLocalHash(match)
			if err != nil {
				t.logger.Debug("Failed to calculate local hash", "src", match, "error", err)
				willChange = true // Assume we need to transfer if we can't check
			} else {
				// Get remote hash
				remoteHash, err := t.getRemoteHash(ctx, hostCtx.Connection, effectiveDest)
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
			localEntries, err = t.getLocalDirEntries(match)
			if err != nil {
				t.logger.Debug("Failed to get local dir entries", "src", match, "error", err)
				willChange = true
			} else {
				remoteEntries, err := t.getRemoteDirEntries(ctx, hostCtx.Connection, effectiveDest)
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

		if !upToDate {
			msg := fmt.Sprintf("Transfer %s to %s", match, effectiveDest)
			if info.IsDir() {
				msg = fmt.Sprintf("Sync directory %s to %s", match, effectiveDest)
			}
			changes = append(changes, msg)
			willChange = true
		}

		// Mode/ownership promises mirror what Apply performs: Unix-like
		// connections only (see setPermissionsAndOwnership) and only the
		// fields the user specified.
		if !isWinRMConn(hostCtx.Connection) {
			modeMsg, ownerMsg, metadataChange := planMetadataEntries(cfg, effectiveDest, remoteMetadata, info.IsDir())
			if modeMsg != "" {
				changes = append(changes, modeMsg)
			}
			if ownerMsg != "" {
				changes = append(changes, ownerMsg)
			}
			if metadataChange {
				willChange = true
			}
		}
	}

	if !willChange {
		msg := fmt.Sprintf("All files matching %s are up to date at %s", cfg.Src, cfg.Dest)
		changes = append(changes, msg)
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]any{
			"src":            cfg.Src,
			"dest":           cfg.Dest,
			"mode":           cfg.Mode,
			"owner":          cfg.Owner,
			"group":          cfg.Group,
			"recursive_meta": cfg.Recursive,
		},
	}, nil
}

func (t *TransferModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := t.parseConfig(config)
	if err != nil {
		return nil, err
	}
	cfg.Src = resolveTransferSrc(ctx, cfg.Src)

	hostCtx, err := module.GetTargetHostCtx(ctx, config, t.connManager, t.logger)
	if err != nil {
		return nil, err
	}

	matches, err := filepath.Glob(cfg.Src)
	if err != nil {
		return nil, fmt.Errorf("failed to glob src %s: %w", cfg.Src, err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no files match pattern %s", cfg.Src)
	}

	isMultiple := len(matches) > 1
	if isMultiple {
		if !strings.HasSuffix(cfg.Dest, "/") && !strings.HasSuffix(cfg.Dest, "\\") {
			cfg.Dest += "/"
		}
	}

	transferred := false
	metadataChanged := false
	var changes []string

	for _, match := range matches {
		if err := validateTransferSourcePath(match); err != nil {
			return nil, err
		}
		info, err := os.Stat(match)
		if err != nil {
			return nil, fmt.Errorf("failed to stat %s: %w", match, err)
		}

		effectiveDest := cfg.Dest
		if isMultiple || strings.HasSuffix(cfg.Dest, "/") || strings.HasSuffix(cfg.Dest, "\\") {
			effectiveDest = filepath.Join(strings.TrimRight(cfg.Dest, "/\\"), filepath.Base(match))
		}
		// Normalize path separators for remote systems
		effectiveDest = strings.ReplaceAll(effectiveDest, "\\", "/")

		t.logger.Debug("Starting file transfer", "host", hostCtx.HostID, "src", match, "dest", effectiveDest)

		upToDate := false
		var localEntries map[string]int64

		if !info.IsDir() {
			// Calculate local hash
			localHash, err := t.calculateLocalHash(match)
			if err != nil {
				return nil, fmt.Errorf("failed to calculate local hash: %w", err)
			}

			// Try to get remote hash
			remoteHash, _ := t.getRemoteHash(ctx, hostCtx.Connection, effectiveDest)

			if localHash != "" && localHash == remoteHash {
				upToDate = true
			}
		} else {
			// Directory check
			var err error
			localEntries, err = t.getLocalDirEntries(match)
			if err == nil {
				remoteEntries, err := t.getRemoteDirEntries(ctx, hostCtx.Connection, effectiveDest)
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
			t.logger.Info("Resource up to date, skipping transfer", "src", match, "dest", effectiveDest)
		} else {
			// Parse mode
			mode := os.FileMode(0644) // default
			if cfg.Mode != "" {
				if parsedMode, err := parseMode(cfg.Mode); err == nil {
					mode = parsedMode
				}
			}

			if err := hostCtx.Connection.CopyFile(ctx, match, effectiveDest, mode); err != nil {
				return nil, fmt.Errorf("failed to transfer file: %w", err)
			}
			transferred = true
			if info.IsDir() {
				changes = append(changes, fmt.Sprintf("Synced directory %s to %s", match, effectiveDest))
			} else {
				changes = append(changes, fmt.Sprintf("Transferred %s to %s", match, effectiveDest))
			}
		}

		// Set permissions and ownership if specified (Unix only)
		if !isWinRMConn(hostCtx.Connection) {
			if cfg.Mode != "" || cfg.Owner != "" || cfg.Group != "" || cfg.Recursive {
				changed, err := t.setPermissionsAndOwnership(ctx, hostCtx.Connection, &TransferConfig{
					Dest:      effectiveDest,
					Mode:      cfg.Mode,
					Owner:     cfg.Owner,
					Group:     cfg.Group,
					Recursive: cfg.Recursive,
				}, &hostCtx.Escalation)
				if err != nil {
					return nil, fmt.Errorf("failed to set permissions/ownership for %s: %w", effectiveDest, err)
				}
				if changed {
					metadataChanged = true
					changes = append(changes, fmt.Sprintf("Updated permissions/ownership for %s", effectiveDest))
				}
			}
		}
	}

	message := fmt.Sprintf("Transferred files matching %s to %s", cfg.Src, cfg.Dest)
	if !transferred && !metadataChanged {
		message = fmt.Sprintf("Files matching %s are up to date at %s", cfg.Src, cfg.Dest)
	} else if !transferred && metadataChanged {
		message = fmt.Sprintf("Updated permissions/ownership for files matching %s", cfg.Src)
	}

	return &module.ApplyResult{
		Changed: transferred || metadataChanged,
		Message: message,
		Changes: changes,
		Details: map[string]any{
			"src":   cfg.Src,
			"dest":  cfg.Dest,
			"mode":  cfg.Mode,
			"owner": cfg.Owner,
			"group": cfg.Group,
		},
	}, nil
}

func (t *TransferModule) parseConfig(config any) (*TransferConfig, error) {
	cfgMap, err := module.ValidateConfigMap("transfer", config)
	if err != nil {
		return nil, err
	}

	cfg := &TransferConfig{}

	cfg.Src, err = module.ParseRequiredStringField("transfer", cfgMap, "src")
	if err != nil {
		return nil, err
	}

	cfg.Dest, err = module.ParseRequiredStringField("transfer", cfgMap, "dest")
	if err != nil {
		return nil, err
	}

	if cfg.Mode, err = module.ParseOptionalStringField("transfer", cfgMap, "mode"); err != nil {
		return nil, err
	}

	if cfg.Owner, err = module.ParseOptionalStringField("transfer", cfgMap, "owner"); err != nil {
		return nil, err
	}

	if cfg.Group, err = module.ParseOptionalStringField("transfer", cfgMap, "group"); err != nil {
		return nil, err
	}

	if cfg.Recursive, err = module.ParseOptionalBoolField("transfer", cfgMap, "recursive"); err != nil {
		return nil, err
	}

	return cfg, nil
}

// resolveTransferSrc resolves relative local source paths against the playbook
// directory, matching content_file resolution.
func resolveTransferSrc(ctx context.Context, src string) string {
	if filepath.IsAbs(src) {
		return src
	}
	if fileCtx, ok := module.ContentFileContextFromContext(ctx); ok && !fileCtx.DisallowLocalFiles && fileCtx.PlaybookDir != "" {
		return filepath.Join(fileCtx.PlaybookDir, src)
	}
	return src
}

func (t *TransferModule) setPermissionsAndOwnership(ctx context.Context, conn connector.Connection, cfg *TransferConfig, escConfig *connector.EscalationConfig) (bool, error) {
	// For WinRM, we don't support this yet
	if isWinRMConn(conn) {
		return false, nil
	}

	changed := false
	// Get current metadata to avoid redundant changes
	current, _ := t.getRemoteMetadata(ctx, conn, cfg.Dest)

	// Properly quote the destination path
	quotedDest := shellQuote(cfg.Dest)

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
			res, err := escalatedExecute(ctx, conn, cmd, escConfig)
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
		if current != nil {
			// Compare the top-level entry even when recursive: a recursive
			// chown that already ran leaves it matching, so re-running would
			// report a change Plan does not predict.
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
			res, err := escalatedExecute(ctx, conn, cmd, escConfig)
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

// planMetadataEntries describes the mode/ownership work Plan should promise
// for dest, using the same comparisons as setPermissionsAndOwnership: only
// fields the user specified are compared, and unknown current metadata
// (nil) assumes a change is needed.
func planMetadataEntries(cfg *TransferConfig, dest string, current *remoteFileMetadata, isDir bool) (modeMsg, ownerMsg string, willChange bool) {
	if cfg.Mode != "" {
		currentMode := ""
		if current != nil {
			currentMode = current.mode
		}

		// Normalize desired mode for comparison (octal, no leading zero or matching length)
		desired := strings.TrimPrefix(cfg.Mode, "0")
		actual := strings.TrimPrefix(currentMode, "0")

		if actual != desired {
			msg := fmt.Sprintf("Set permissions for %s to %s", dest, cfg.Mode)
			if cfg.Recursive && isDir {
				msg = fmt.Sprintf("Set permissions for %s to %s recursively", dest, cfg.Mode)
			}
			modeMsg = msg
			willChange = true
		}
	}

	if cfg.Owner != "" || cfg.Group != "" {
		currentOwner := ""
		currentGroup := ""
		if current != nil {
			currentOwner = current.owner
			currentGroup = current.group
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
			msg := fmt.Sprintf("Set ownership for %s to %s", dest, ownerDetail)
			if cfg.Recursive && isDir {
				msg = fmt.Sprintf("Set ownership for %s to %s recursively", dest, ownerDetail)
			}
			ownerMsg = msg
			willChange = true
		}
	}

	return modeMsg, ownerMsg, willChange
}

func (t *TransferModule) getRemoteMetadata(ctx context.Context, conn connector.Connection, path string) (*remoteFileMetadata, error) {
	if isWinRMConn(conn) {
		return nil, nil // Not natively supported for WinRM metadata check yet
	}

	// Assume Unix-like
	quotedPath := shellQuote(path)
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

	if isWinRMConn(conn) {
		quotedPath := psQuote(path)
		cmd := fmt.Sprintf("if (Test-Path -LiteralPath %s -PathType Container) { Get-ChildItem -LiteralPath %s -Force | ForEach-Object { \"$($_.Name):$($_.Length)\" } } else { exit 1 }", quotedPath, quotedPath)
		res, err := executePowerShell(ctx, conn, cmd, nil)
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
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
		quotedPath := shellQuote(path)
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
	if isWinRMConn(conn) {
		quotedPath := psQuote(path)
		cmd := fmt.Sprintf("Test-Path -LiteralPath %s -PathType Container", quotedPath)
		res, err := executePowerShell(ctx, conn, cmd, nil)
		if res == nil {
			return "", err
		}
		isDir = strings.TrimSpace(res.Stdout) == "True"
	} else {
		quotedPath := shellQuote(path)
		cmd := fmt.Sprintf("[ -d %s ] && echo true", quotedPath)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if res == nil {
			return "", err
		}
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

	if isWinRMConn(conn) {
		quotedPath := psQuote(path)
		cmd := fmt.Sprintf("if (Test-Path -LiteralPath %s -PathType Leaf) { (Get-FileHash -LiteralPath %s -Algorithm SHA256).Hash.ToLower() }", quotedPath, quotedPath)
		res, err := executePowerShell(ctx, conn, cmd, nil)
		if err != nil {
			return "", err
		}
		if res.ExitCode != 0 {
			return "", nil
		}
		return strings.ToLower(strings.TrimSpace(res.Stdout)), nil
	}

	// Assume Unix-like
	quotedPath := shellQuote(path)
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

func validateTransferSourcePath(srcPath string) error {
	if err := checkSingleTransferPath(srcPath); err != nil {
		return err
	}
	info, err := os.Stat(srcPath)
	if err != nil || !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(srcPath, func(p string, _ os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		return checkSingleTransferPath(p)
	})
}

func checkSingleTransferPath(srcPath string) error {
	absPath, err := filepath.Abs(srcPath)
	if err != nil {
		return fmt.Errorf("failed to resolve source path %s: %w", srcPath, err)
	}
	candidates := []string{filepath.Clean(absPath)}
	if evalPath, err := filepath.EvalSymlinks(absPath); err == nil {
		candidates = append(candidates, filepath.Clean(evalPath))
	}

	var protectedDirs []string
	var protectedFiles []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, h := range resolvePathAndSymlink(home) {
			protectedDirs = append(protectedDirs,
				filepath.Join(h, ".anthesis"),
				filepath.Join(h, ".ssh"),
			)
		}
	}
	for _, envKey := range []string{"ANTHESIS_CONFIG", "ANTHESIS_DB"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			for _, resolved := range resolvePathAndSymlink(v) {
				protectedFiles = append(protectedFiles, resolved, resolved+"-wal", resolved+"-shm")
			}
		}
	}

	for _, cand := range candidates {
		base := strings.ToLower(filepath.Base(cand))
		if base == ".anthesis.yaml" || base == "anthesis.db" || base == "anthesis.db-wal" || base == "anthesis.db-shm" {
			return fmt.Errorf("refusing to transfer protected controller file %q", srcPath)
		}
		for _, pf := range protectedFiles {
			if pathsEqual(cand, pf) {
				return fmt.Errorf("refusing to transfer protected controller file %q", srcPath)
			}
		}
		for _, pd := range protectedDirs {
			if isWithinOrEqualDir(cand, pd) {
				return fmt.Errorf("refusing to transfer protected controller path %q", srcPath)
			}
		}
	}
	return nil
}

func resolvePathAndSymlink(p string) []string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return []string{filepath.Clean(p)}
	}
	out := []string{filepath.Clean(abs)}
	if eval, err := filepath.EvalSymlinks(abs); err == nil && eval != abs {
		out = append(out, filepath.Clean(eval))
	}
	return out
}

func pathsEqual(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func isWithinOrEqualDir(path, dir string) bool {
	cleanPath := filepath.Clean(path)
	cleanDir := filepath.Clean(dir)
	if pathsEqual(cleanPath, cleanDir) {
		return true
	}
	prefix := cleanDir + string(filepath.Separator)
	return len(cleanPath) > len(prefix) && strings.EqualFold(cleanPath[:len(prefix)], prefix)
}

