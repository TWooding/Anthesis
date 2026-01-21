package module

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/ssh"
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

// TransferConfig represents configuration for file transfer
type TransferConfig struct {
	Src   string `yaml:"src" json:"src"`                         // Source file path on the host
	Dest  string `yaml:"dest" json:"dest"`                       // Destination file path on the remote machine
	Mode  string `yaml:"mode,omitempty" json:"mode,omitempty"`   // File permissions (e.g., "0644", "0755")
	Owner string `yaml:"owner,omitempty" json:"owner,omitempty"` // File owner (Unix only)
	Group string `yaml:"group,omitempty" json:"group,omitempty"` // File group (Unix only)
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

	changes := []string{
		fmt.Sprintf("Transfer file from %s to %s", cfg.Src, cfg.Dest),
	}

	if cfg.Mode != "" {
		changes = append(changes, fmt.Sprintf("Set permissions to %s", cfg.Mode))
	}

	if cfg.Owner != "" || cfg.Group != "" {
		changes = append(changes, fmt.Sprintf("Set ownership to %s:%s", cfg.Owner, cfg.Group))
	}

	return &PlanResult{
		WillChange: true,
		Changes:    changes,
		Details: map[string]interface{}{
			"src":   cfg.Src,
			"dest":  cfg.Dest,
			"mode":  cfg.Mode,
			"owner": cfg.Owner,
			"group": cfg.Group,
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

	t.logger.Debug("Starting file transfer check", "host", hostID, "src", cfg.Src, "dest", cfg.Dest)

	// Check if source file exists on host
	if _, err := os.Stat(cfg.Src); os.IsNotExist(err) {
		return nil, fmt.Errorf("source file does not exist: %s", cfg.Src)
	}

	// Calculate local hash
	localHash, err := t.calculateLocalHash(cfg.Src)
	if err != nil {
		return nil, fmt.Errorf("failed to calculate local hash: %w", err)
	}

	// Try to get remote hash
	remoteHash, _ := t.getRemoteHash(ctx, conn, cfg.Dest)

	skipped := false
	if localHash != "" && localHash == remoteHash {
		skipped = true
		t.logger.Info("File up to date, skipping transfer", "src", cfg.Src, "dest", cfg.Dest)
	} else {
		// Parse mode
		mode := os.FileMode(0644) // default
		if cfg.Mode != "" {
			if parsedMode, err := parseMode(cfg.Mode); err == nil {
				mode = parsedMode
			}
		}

		// Attempt to transfer file based on connection type
		var transferErr error
		if sshConn, ok := conn.(*ssh.Connection); ok {
			transferErr = sshConn.CopyFile(ctx, cfg.Src, cfg.Dest, mode)
		} else if sshWrapper, ok := conn.(*ssh.SSHConnectionWrapper); ok {
			transferErr = sshWrapper.Connection.CopyFile(ctx, cfg.Src, cfg.Dest, mode)
		} else if winrmConn, ok := conn.(*winrm.Connection); ok {
			transferErr = t.transferToWindows(ctx, winrmConn, cfg.Src, cfg.Dest)
		} else {
			transferErr = fmt.Errorf("file transfer not supported for this connection type: %T", conn)
		}

		if transferErr != nil {
			return nil, fmt.Errorf("failed to transfer file: %w", transferErr)
		}
		t.logger.Info("File transferred successfully", "src", cfg.Src, "dest", cfg.Dest, "host", hostID)
	}

	// Set permissions and ownership if specified (Unix only)
	if _, isWinRM := conn.(*winrm.Connection); !isWinRM {
		if cfg.Mode != "" || cfg.Owner != "" || cfg.Group != "" {
			if err := t.setPermissionsAndOwnership(ctx, conn, cfg); err != nil {
				return nil, fmt.Errorf("failed to set permissions/ownership: %w", err)
			}
		}
	}

	message := fmt.Sprintf("File %s transferred to %s", cfg.Src, cfg.Dest)
	if skipped {
		message = fmt.Sprintf("File %s is up to date at %s", cfg.Src, cfg.Dest)
	}

	return &ApplyResult{
		Changed: !skipped,
		Message: message,
		Details: map[string]interface{}{
			"src":   cfg.Src,
			"dest":  cfg.Dest,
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

func (t *TransferModule) transferToWindows(ctx context.Context, conn *winrm.Connection, src, dest string) error {
	// Use PowerShell Copy-Item -ToSession as recommended
	// We need to construct a PowerShell script to run locally that establishes a session
	// and copies the file.

	// Determine absolute path for source
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return fmt.Errorf("failed to get absolute path of source: %w", err)
	}

	// Determine if we should use 'pwsh' (Core) or 'powershell' (Windows)
	shellBin := "powershell"
	if _, err := exec.LookPath("pwsh"); err == nil {
		shellBin = "pwsh"
	}

	// Construct the command
	// Note: Careful with escaping.
	// We create a secure string for password, credential object, session, then copy.
	psScript := fmt.Sprintf(`
$p = ConvertTo-SecureString '%s' -AsPlainText -Force
$c = New-Object Management.Automation.PSCredential ('%s', $p)
$s = New-PSSession -ComputerName '%s' -Port %d -Credential $c -SessionOption (New-PSSessionOption -SkipCACheck -SkipCNCheck)
try {
    Copy-Item -Path '%s' -Destination '%s' -ToSession $s -Force
} finally {
    Remove-PSSession $s
}
`, strings.ReplaceAll(conn.Password(), "'", "''"), conn.User(), conn.Host(), conn.Port(), strings.ReplaceAll(absSrc, "'", "''"), strings.ReplaceAll(dest, "'", "''"))

	cmd := exec.CommandContext(ctx, shellBin, "-NoProfile", "-NonInteractive", "-Command", psScript)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("PowerShell transfer failed: %w. Output: %s", err, string(output))
	}

	return nil
}

func (t *TransferModule) setPermissionsAndOwnership(ctx context.Context, conn connector.Connection, cfg *TransferConfig) error {
	// Set file mode (permissions)
	if cfg.Mode != "" {
		cmd := fmt.Sprintf("chmod %s '%s'", cfg.Mode, cfg.Dest)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if err != nil || res.ExitCode != 0 {
			return fmt.Errorf("failed to set permissions on %s: %w", cfg.Dest, err)
		}
	}

	// Set ownership (Unix only)
	if cfg.Owner != "" || cfg.Group != "" {
		ownerDetail := cfg.Owner
		if cfg.Group != "" {
			if cfg.Owner != "" {
				ownerDetail = fmt.Sprintf("%s:%s", cfg.Owner, cfg.Group)
			} else {
				ownerDetail = fmt.Sprintf(":%s", cfg.Group)
			}
		}
		cmd := fmt.Sprintf("chown %s '%s'", ownerDetail, cfg.Dest)
		res, err := conn.ExecuteCommand(ctx, cmd)
		if err != nil || res.ExitCode != 0 {
			return fmt.Errorf("failed to set ownership on %s: %w", cfg.Dest, err)
		}
	}

	return nil
}

func (t *TransferModule) calculateLocalHash(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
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
	if _, ok := conn.(*winrm.Connection); ok {
		// PowerShell
		cmd := fmt.Sprintf("Get-FileHash -Path '%s' -Algorithm SHA256 | Select-Object -ExpandProperty Hash", path)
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
	cmd := fmt.Sprintf("sha256sum '%s' 2>/dev/null || shasum -a 256 '%s' 2>/dev/null", path, path)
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
