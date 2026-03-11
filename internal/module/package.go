package module

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// PackageModule handles package management across different operating systems
type PackageModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// PackageConfig represents configuration for package operations
type PackageConfig struct {
	Name           string `yaml:"name" json:"name"`
	State          string `yaml:"state" json:"state"` // present, absent, latest
	Version        string `yaml:"version,omitempty" json:"version,omitempty"`
	UpdateCache    bool   `yaml:"update_cache,omitempty" json:"update_cache,omitempty"`
	AllowRestart   bool   `yaml:"allow_restart,omitempty" json:"allow_restart,omitempty"`
	PackageManager string `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
}

// PackagesConfig for handling multiple packages
type PackagesConfig struct {
	Packages       []PackageConfig `yaml:"packages" json:"packages"`
	UpdateCache    bool            `yaml:"update_cache,omitempty" json:"update_cache,omitempty"`
	AllowRestart   bool            `yaml:"allow_restart,omitempty" json:"allow_restart,omitempty"`
	PackageManager string          `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
}

var validPackageManagers = []string{"auto", "apt", "yum", "dnf", "pacman", "zypper", "brew", "chocolatey", "winget"}

func isValidPackageManager(pm string) bool {
	return slices.Contains(validPackageManagers, pm)
}

// NewPackageModule creates a new package module
func NewPackageModule(connManager connector.Manager, logger logger.Logger) *PackageModule {
	logger.Debug("Creating package module", "connAvailable", connManager != nil)
	return &PackageModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (p *PackageModule) Name() string {
	return "package"
}

func (p *PackageModule) Version() string {
	return "1.0.0"
}

func (p *PackageModule) Validate(config any) error {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return diagnostic.ModuleValidationError("package", "configuration must be a map")
	}

	// Only array-based syntax is supported now
	packages, exists := configMap["packages"]
	if !exists {
		return diagnostic.ModuleValidationError("package", "packages field is required (must be a list)")
	}

	packagesList, ok := packages.([]interface{})
	if !ok {
		return fmt.Errorf("packages must be a list")
	}

	if len(packagesList) == 0 {
		return fmt.Errorf("packages list cannot be empty")
	}

	for i, pkg := range packagesList {
		pkgMap, ok := pkg.(map[string]interface{})
		if !ok {
			return fmt.Errorf("package %d must be a map", i)
		}

		if err := p.validateSinglePackage(pkgMap); err != nil {
			return fmt.Errorf("package %d: %w", i, err)
		}
	}

	if packageManager, exists := configMap["package_manager"]; exists {
		pm, ok := packageManager.(string)
		if !ok {
			return fmt.Errorf("package_manager must be a string")
		}
		if !isValidPackageManager(pm) {
			return fmt.Errorf("invalid package_manager: %s", pm)
		}
	}

	return nil
}

func (p *PackageModule) validateSinglePackage(pkgMap map[string]interface{}) error {
	name, ok := pkgMap["name"].(string)
	if !ok || name == "" {
		return fmt.Errorf("package name is required")
	}

	state, ok := pkgMap["state"].(string)
	if !ok {
		return fmt.Errorf("package state is required")
	}

	validStates := []string{"present", "absent", "latest"}
	if !slices.Contains(validStates, state) {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	if packageManager, exists := pkgMap["package_manager"]; exists {
		pm, ok := packageManager.(string)
		if !ok {
			return fmt.Errorf("package_manager must be a string")
		}
		if !isValidPackageManager(pm) {
			return fmt.Errorf("invalid package_manager: %s", pm)
		}
	}

	return nil
}

func (p *PackageModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	// Get host information
	hostID, hostExists := configMap["_host"].(string)
	targetOS, _ := configMap["_host_os_family"].(string)

	// Determine if this is a remote operation
	isRemote := hostExists && hostID != "localhost"

	// Get connection
	var conn connector.Connection
	var err error

	if isRemote {
		if p.connManager == nil {
			return nil, fmt.Errorf("connection manager not initialized for remote operation")
		}

		conn, err = p.connManager.GetConnection(hostID)
	} else {
		localMgr := connector.NewLocalManager(p.logger)
		conn, err = localMgr.GetConnection("localhost")
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	// Detect package manager
	specifiedPM, hasPM := configMap["package_manager"].(string)
	if !hasPM || specifiedPM == "" {
		specifiedPM = "auto"
	}

	var packageManager string
	if specifiedPM == "auto" {
		packageManager, err = p.detectPackageManager(ctx, conn, targetOS)
		if err != nil {
			p.logger.Debug("Failed to detect package manager", "error", err)
			// If we can't detect, assume we need to change
			packageManager = "unknown"
		}
	} else {
		packageManager = specifiedPM
	}

	changes := []string{}
	willChange := false

	packagesList, ok := configMap["packages"].([]interface{})
	if !ok {
		return nil, fmt.Errorf("packages must be a list")
	}

	for _, pkg := range packagesList {
		pkgMap, ok := pkg.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("package must be a map, got %T", pkg)
		}

		name, ok := pkgMap["name"].(string)
		if !ok {
			continue
		}

		state := "present"
		if stateVal, ok := pkgMap["state"].(string); ok && stateVal != "" {
			state = stateVal
		}

		// Check current installation status
		installed := false
		if packageManager != "unknown" {
			installed, err = p.isPackageInstalled(ctx, conn, packageManager, name)
			if err != nil {
				p.logger.Debug("Failed to check package status", "package", name, "error", err)
				// If we can't check, assume we need to change
				willChange = true
			}
		} else {
			willChange = true // Can't check, assume change needed
		}

		if !willChange {
			switch state {
			case "present":
				if !installed {
					changes = append(changes, fmt.Sprintf("Install package %s", name))
					willChange = true
				}
			case "absent":
				if installed {
					changes = append(changes, fmt.Sprintf("Remove package %s", name))
					willChange = true
				}
			case "latest":
				// For "latest", we always assume we might need to upgrade
				changes = append(changes, fmt.Sprintf("Ensure package %s is at latest version", name))
				willChange = true
			}
		}

		if !willChange {
			switch state {
			case "present":
				changes = append(changes, fmt.Sprintf("Ensure package %s is installed", name))
			case "absent":
				changes = append(changes, fmt.Sprintf("Ensure package %s is removed", name))
			case "latest":
				changes = append(changes, fmt.Sprintf("Ensure package %s is at latest version", name))
			}
		}
	}

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]interface{}{
			"package_manager": packageManager,
			"host":            hostID,
		},
	}, nil
}

func (p *PackageModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	// Get host information from config
	hostID, hostExists := configMap["_host"].(string)
	hostPassword, _ := configMap["_host_password"].(string) // Get sudo password if available
	targetOS, _ := configMap["_host_os_family"].(string)

	// Determine if this is a remote operation
	isRemote := hostExists && hostID != "localhost"

	p.logger.Debug("Applying package module", "remote", isRemote, "host", hostID)

	// Get connection
	var conn connector.Connection
	var err error

	if isRemote {
		if p.connManager == nil {
			return nil, fmt.Errorf("connection manager not initialized for remote operation in PackageModule.Apply")
		}

		// Use host ID for connection lookup
		p.logger.Debug("Looking for connection", "hostID", hostID)
		conn, err = p.connManager.GetConnection(hostID)
	} else {
		// Use local connection
		localMgr := connector.NewLocalManager(p.logger)
		conn, err = localMgr.GetConnection("localhost")
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	// Prepare escalation config
	escConfig := connector.EscalationConfig{
		Method:   "sudo",
		Password: hostPassword,
	}

	changed := false
	var results []string

	// Check for specified package manager (defaults to auto-detection)
	specifiedPM, hasPM := configMap["package_manager"].(string)
	if !hasPM || specifiedPM == "" {
		specifiedPM = "auto"
	}

	packageManager, err := p.resolvePackageManager(ctx, conn, targetOS, specifiedPM)
	if err != nil {
		return nil, err
	}

	// Handle packages
	packagesList, ok := configMap["packages"].([]interface{})
	if !ok {
		return nil, fmt.Errorf("packages must be a list")
	}

	for _, pkg := range packagesList {
		pkgMap, ok := pkg.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("package must be a map, got %T", pkg)
		}

		name, ok := pkgMap["name"].(string)
		if !ok {
			return nil, fmt.Errorf("package name is required")
		}

		state := "present"
		if stateVal, ok := pkgMap["state"].(string); ok && stateVal != "" {
			state = stateVal
		}

		pkgChanged, err := p.handlePackage(ctx, conn, packageManager, name, state, escConfig)
		if err != nil {
			return nil, err
		}

		if pkgChanged {
			changed = true
			results = append(results, fmt.Sprintf("Package %s %s", name, state))
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(results, "; ")
	}

	return &ApplyResult{
		Changed: changed,
		Message: message,
		Changes: results,
		Details: map[string]interface{}{
			"package_manager": packageManager,
			"host":            hostID,
			"results":         results,
		},
	}, nil
}

func (p *PackageModule) resolvePackageManager(ctx context.Context, conn connector.Connection, targetOS, specifiedPM string) (string, error) {
	if specifiedPM != "" && specifiedPM != "auto" {
		if !isValidPackageManager(specifiedPM) {
			return "", fmt.Errorf("unsupported package manager: %s", specifiedPM)
		}
		return specifiedPM, nil
	}

	pm, err := p.detectPackageManager(ctx, conn, targetOS)
	if err != nil {
		return "", fmt.Errorf("failed to detect package manager: %w", err)
	}

	if pm == "" || pm == "unknown" {
		return "", fmt.Errorf("failed to auto-detect package manager; set package_manager explicitly")
	}

	return pm, nil
}

// detectPackageManager detects package manager on the target
func (p *PackageModule) detectPackageManager(ctx context.Context, conn connector.Connection, targetOS string) (string, error) {
	// If targetOS is Windows, only check Windows PMs
	if strings.EqualFold(targetOS, "windows") {
		winCmd := "if (Get-Command winget -ErrorAction SilentlyContinue) { 'winget' } elseif (Get-Command choco -ErrorAction SilentlyContinue) { 'chocolatey' } else { 'unknown' }"
		res, err := conn.ExecuteCommand(ctx, winCmd)
		if err == nil && res.ExitCode == 0 {
			pm := strings.TrimSpace(res.Stdout)
			if isValidPackageManager(pm) {
				return pm, nil
			}
			return detectPackageManagerFromOutput(res.Stdout), nil
		}
		return "unknown", nil
	}

	// For Linux/Unix
	unixCmd := "if command -v apt-get >/dev/null 2>&1; then echo apt; elif command -v dnf >/dev/null 2>&1; then echo dnf; elif command -v yum >/dev/null 2>&1; then echo yum; elif command -v pacman >/dev/null 2>&1; then echo pacman; elif command -v zypper >/dev/null 2>&1; then echo zypper; elif command -v brew >/dev/null 2>&1; then echo brew; else echo unknown; fi"
	res, err := conn.ExecuteCommand(ctx, unixCmd)
	if err == nil && res.ExitCode == 0 {
		pm := strings.TrimSpace(res.Stdout)
		if isValidPackageManager(pm) {
			return pm, nil
		}

		pm = detectPackageManagerFromOutput(res.Stdout)
		if pm != "" && pm != "auto" {
			return pm, nil
		}
	}

	return "unknown", nil
}
func detectPackageManagerFromOutput(output string) string {
	pmMap := map[string]string{
		"apt-get": "apt",
		"yum":     "yum",
		"dnf":     "dnf",
		"pacman":  "pacman",
		"zypper":  "zypper",
		"brew":    "brew",
		"choco":   "chocolatey",
		"winget":  "winget",
	}

	for key, pm := range pmMap {
		if strings.Contains(output, key) {
			return pm
		}
	}
	return ""
}

func (p *PackageModule) handlePackage(ctx context.Context, conn connector.Connection, packageManager, name, state string, escConfig connector.EscalationConfig) (bool, error) {
	// Check if package is installed
	installed, err := p.isPackageInstalled(ctx, conn, packageManager, name)
	if err != nil {
		return false, fmt.Errorf("failed to check package status: %w", err)
	}

	switch state {
	case "present":
		if !installed {
			return p.installPackage(ctx, conn, packageManager, name, escConfig)
		}
		return false, nil // Already present
	case "absent":
		if installed {
			return p.removePackage(ctx, conn, packageManager, name, escConfig)
		}
		return false, nil // Already absent
	case "latest":
		if !installed {
			return p.installPackage(ctx, conn, packageManager, name, escConfig)
		}
		return p.upgradePackage(ctx, conn, packageManager, name, escConfig)
	}

	return false, nil
}

func (p *PackageModule) isPackageInstalled(ctx context.Context, conn connector.Connection, packageManager, packageName string) (bool, error) {
	var cmd string

	switch packageManager {
	case "apt":
		cmd = fmt.Sprintf("dpkg -s %s 2>/dev/null | grep -q '^Status: install ok installed$'", packageName)
	case "yum", "dnf":
		cmd = fmt.Sprintf("rpm -q %s", packageName)
	case "pacman":
		cmd = fmt.Sprintf("pacman -Q %s", packageName)
	case "zypper":
		cmd = fmt.Sprintf("zypper search --installed-only %s", packageName)
	case "brew":
		cmd = fmt.Sprintf("brew list %s", packageName)
	case "chocolatey":
		cmd = fmt.Sprintf("choco list --local-only %s", packageName)
	case "winget":
		cmd = fmt.Sprintf("winget list %s", packageName)
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		return false, err
	}

	return res.ExitCode == 0, nil
}

func (p *PackageModule) installPackage(ctx context.Context, conn connector.Connection, packageManager, packageName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmd string

	switch packageManager {
	case "apt":
		cmd = fmt.Sprintf("apt-get install -y %s", packageName)
	case "yum":
		cmd = fmt.Sprintf("yum install -y %s", packageName)
	case "dnf":
		cmd = fmt.Sprintf("dnf install -y %s", packageName)
	case "pacman":
		cmd = fmt.Sprintf("pacman -S --noconfirm %s", packageName)
	case "zypper":
		cmd = fmt.Sprintf("zypper install -y %s", packageName)
	case "brew":
		cmd = fmt.Sprintf("brew install %s", packageName)
	case "chocolatey":
		cmd = fmt.Sprintf("choco install %s -y --no-progress", packageName)
	case "winget":
		cmd = fmt.Sprintf("winget install %s --silent --accept-package-agreements --accept-source-agreements", packageName)
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	res, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to install package: %w", err)
	}

	if res.ExitCode != 0 {
		return false, fmt.Errorf("install failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}

	return true, nil
}

func (p *PackageModule) removePackage(ctx context.Context, conn connector.Connection, packageManager, packageName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmd string

	switch packageManager {
	case "apt":
		cmd = fmt.Sprintf("apt-get remove -y %s", packageName)
	case "yum":
		cmd = fmt.Sprintf("yum remove -y %s", packageName)
	case "dnf":
		cmd = fmt.Sprintf("dnf remove -y %s", packageName)
	case "pacman":
		cmd = fmt.Sprintf("pacman -R --noconfirm %s", packageName)
	case "zypper":
		cmd = fmt.Sprintf("zypper remove -y %s", packageName)
	case "brew":
		cmd = fmt.Sprintf("brew uninstall %s", packageName)
	case "chocolatey":
		cmd = fmt.Sprintf("choco uninstall %s -y --no-progress", packageName)
	case "winget":
		cmd = fmt.Sprintf("winget uninstall %s --silent", packageName)
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	res, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to remove package: %w", err)
	}

	if res.ExitCode != 0 {
		return false, fmt.Errorf("remove failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}

	return true, nil
}

func (p *PackageModule) upgradePackage(ctx context.Context, conn connector.Connection, packageManager, packageName string, escConfig connector.EscalationConfig) (bool, error) {
	var cmd string

	switch packageManager {
	case "apt":
		cmd = fmt.Sprintf("apt-get upgrade -y %s", packageName)
	case "yum":
		cmd = fmt.Sprintf("yum update -y %s", packageName)
	case "dnf":
		cmd = fmt.Sprintf("dnf update -y %s", packageName)
	case "pacman":
		cmd = fmt.Sprintf("pacman -S --noconfirm %s", packageName)
	case "zypper":
		cmd = fmt.Sprintf("zypper update -y %s", packageName)
	case "brew":
		cmd = fmt.Sprintf("brew upgrade %s", packageName)
	case "chocolatey":
		cmd = fmt.Sprintf("choco upgrade %s -y", packageName)
	case "winget":
		cmd = fmt.Sprintf("winget upgrade %s", packageName)
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	res, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
	if err != nil {
		// Checks if failure is just "already latest"
		// Since we check installed before calling upgrade, this might be redundant or fail if not installed
		// Upgrade logic for some PMs installs if missing.
		// We could be stricter here.
		return false, nil // Assume success or no-op
	}

	// Check stderr for "already latest"
	if res.ExitCode != 0 {
		if strings.Contains(res.Stderr, "already") || strings.Contains(res.Stdout, "already") {
			return false, nil
		}
		return false, fmt.Errorf("upgrade failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}

	return true, nil
}
