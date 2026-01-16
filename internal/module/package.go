package module

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/twooding/anthesis/internal/connector"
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

var validPackageManagers = []string{"auto", "apt", "yum", "dnf", "pacman", "brew", "chocolatey", "winget"}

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
		return fmt.Errorf("configuration must be a map")
	}

	// Check if it's a single package or multiple packages
	if packages, exists := configMap["packages"]; exists {
		packagesList, ok := packages.([]interface{})
		if !ok {
			return fmt.Errorf("packages must be a list")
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
	} else {
		// Single package configuration
		return p.validateSinglePackage(configMap)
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
	configMap := config.(map[string]interface{})
	changes := []string{}
	willChange := true

	if packages, exists := configMap["packages"]; exists {
		packagesList := packages.([]interface{})
		for _, pkg := range packagesList {
			pkgMap := pkg.(map[string]interface{})
			name := pkgMap["name"].(string)
			state := pkgMap["state"].(string)

			switch state {
			case "present":
				changes = append(changes, fmt.Sprintf("Install package %s", name))
			case "absent":
				changes = append(changes, fmt.Sprintf("Remove package %s", name))
			case "latest":
				changes = append(changes, fmt.Sprintf("Install/upgrade package %s to latest", name))
			}
		}
	} else {
		// Single package
		name := configMap["name"].(string)
		state := configMap["state"].(string)

		switch state {
		// Log with version number if provided
		case "present":
			changes = append(changes, fmt.Sprintf("Install package %s ", name))
			if version, exists := configMap["version"]; exists {
				changes = append(changes, fmt.Sprintf("Version: %s", version))
			}
		case "absent":
			changes = append(changes, fmt.Sprintf("Uninstall package %s", name))
		case "latest":
			changes = append(changes, fmt.Sprintf("Upgrade package %s", name))
		}
	}

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
	}, nil
}

func (p *PackageModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	// Get host information from config
	hostID, hostExists := configMap["_host"].(string)
	_, addressExists := configMap["_host_address"].(string)
	hostKey, hostKeyExists := configMap["_host_key"].(string)
	hostPassword, _ := configMap["_host_password"].(string) // Get sudo password if available

	// Determine if this is a remote operation
	isRemote := hostExists && addressExists && hostID != "localhost"

	p.logger.Debug("Applying package module", "remote", isRemote, "host", hostID)

	changed := false
	var results []string
	var packageManager string

	// Check for specified package manager
	specifiedPM, hasPM := configMap["package_manager"].(string)
	if !hasPM || specifiedPM == "" {
		specifiedPM = "auto"
	}

	// Set up package manager
	if isRemote {
		if p.connManager == nil {
			return nil, fmt.Errorf("connection manager not initialized for remote operation in PackageModule.Apply")
		}

		// Get connection
		var conn connector.Connection
		var err error

		if hostKeyExists {
			// Use the full connection key if available
			p.logger.Debug("Looking for connection", "hostKey", hostKey)
			conn, err = p.connManager.GetConnection(hostKey)
		} else {
			// Fall back to host ID
			p.logger.Debug("Looking for connection", "hostID", hostID)
			conn, err = p.connManager.GetConnection(hostID)
		}

		if err != nil {
			return nil, fmt.Errorf("failed to get connection: %w", err)
		}

		if specifiedPM == "auto" {
			// Detect package manager on remote host
			detectResult, err := conn.ExecuteCommand(ctx, "which apt-get || which yum || which dnf || which pacman || which brew || which choco || which winget")
			if err != nil {
				return nil, fmt.Errorf("failed to detect package manager: %w", err)
			}

			detectedPM := detectPackageManagerFromOutput(detectResult.Stdout)
			if detectedPM == "" {
				return nil, fmt.Errorf("no supported package manager found on host %s", hostID)
			}
			packageManager = detectedPM
		} else {
			packageManager = specifiedPM
		}
	} else {
		if specifiedPM == "auto" {
			// Detect local package manager
			var err error
			packageManager, err = p.detectPackageManager()
			if err != nil {
				return nil, fmt.Errorf("failed to detect package manager: %w", err)
			}
		} else {
			packageManager = specifiedPM
		}
	}

	if packages, exists := configMap["packages"]; exists {
		// Handle multiple packages
		packagesList, ok := packages.([]interface{})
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

			pkgChanged := false
			var err error

			if isRemote {
				pkgChanged, err = p.handleRemotePackageWithPassword(ctx, packageManager, name, state, hostID, hostPassword)
			} else {
				pkgChanged, err = p.handleLocalPackage(ctx, packageManager, name, state)
			}

			if err != nil {
				return nil, err
			}

			if pkgChanged {
				changed = true
				results = append(results, fmt.Sprintf("Package %s %s", name, state))
			}
		}
	} else {
		// Handle single package
		name, ok := configMap["name"].(string)
		if !ok {
			return nil, fmt.Errorf("package name is required")
		}

		state := "present"
		if stateVal, ok := configMap["state"].(string); ok && stateVal != "" {
			state = stateVal
		}

		pkgChanged := false
		var err error

		if isRemote {
			pkgChanged, err = p.handleRemotePackageWithPassword(ctx, packageManager, name, state, hostID, hostPassword)
		} else {
			pkgChanged, err = p.handleLocalPackage(ctx, packageManager, name, state)
		}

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
		Changes: results, // Add the Changes field
		Details: map[string]interface{}{
			"package_manager": packageManager,
			"host":            hostID,
			"results":         results,
		},
	}, nil
}

func (p *PackageModule) detectPackageManager() (string, error) {
	switch runtime.GOOS {
	case "linux":
		// Check for various Linux package managers
		if _, err := exec.LookPath("apt-get"); err == nil {
			return "apt", nil
		}
		if _, err := exec.LookPath("yum"); err == nil {
			return "yum", nil
		}
		if _, err := exec.LookPath("dnf"); err == nil {
			return "dnf", nil
		}
		if _, err := exec.LookPath("pacman"); err == nil {
			return "pacman", nil
		}
		if _, err := exec.LookPath("zypper"); err == nil {
			return "zypper", nil
		}
		return "", fmt.Errorf("no supported package manager found")
	case "darwin":
		if _, err := exec.LookPath("brew"); err == nil {
			return "brew", nil
		}
		return "", fmt.Errorf("homebrew not found")
	case "windows":
		if _, err := exec.LookPath("choco"); err == nil {
			return "chocolatey", nil
		}
		if _, err := exec.LookPath("winget"); err == nil {
			return "winget", nil
		}
		return "", fmt.Errorf("no supported package manager found (chocolatey or winget)")
	default:
		return "", fmt.Errorf("unsupported operating system: %s", runtime.GOOS)
	}
}

func (p *PackageModule) isPackageInstalled(packageManager, packageName string) (bool, error) {
	var cmd *exec.Cmd

	switch packageManager {
	case "apt":
		cmd = exec.Command("dpkg", "-l", packageName)
	case "yum", "dnf":
		cmd = exec.Command(packageManager, "list", "installed", packageName)
	case "pacman":
		cmd = exec.Command("pacman", "-Q", packageName)
	case "zypper":
		cmd = exec.Command("zypper", "search", "--installed-only", packageName)
	case "brew":
		cmd = exec.Command("brew", "list", packageName)
	case "chocolatey":
		cmd = exec.Command("choco", "list", "--local-only", packageName)
	case "winget":
		cmd = exec.Command("winget", "list", packageName)
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	err := cmd.Run()
	return err == nil, nil
}

func (p *PackageModule) installPackage(packageManager, packageName string) (bool, error) {
	var cmd *exec.Cmd

	switch packageManager {
	case "apt":
		cmd = exec.Command("apt-get", "install", "-y", packageName)
	case "yum":
		cmd = exec.Command("yum", "install", "-y", packageName)
	case "dnf":
		cmd = exec.Command("dnf", "install", "-y", packageName)
	case "pacman":
		cmd = exec.Command("pacman", "-S", "--noconfirm", packageName)
	case "zypper":
		cmd = exec.Command("zypper", "install", "-y", packageName)
	case "brew":
		cmd = exec.Command("brew", "install", packageName)
	case "chocolatey":
		cmd = exec.Command("choco", "install", packageName, "-y", "--no-progress")
	case "winget":
		cmd = exec.Command("winget", "install", packageName, "--silent", "--accept-package-agreements", "--accept-source-agreements")
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	// Set up environment for sudo if needed (Unix systems)
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		return false, fmt.Errorf("failed to install package %s: %w", packageName, err)
	}

	return true, nil
}

func (p *PackageModule) removePackage(packageManager, packageName string) (bool, error) {
	var cmd *exec.Cmd

	switch packageManager {
	case "apt":
		cmd = exec.Command("apt-get", "remove", "-y", packageName)
	case "yum":
		cmd = exec.Command("yum", "remove", "-y", packageName)
	case "dnf":
		cmd = exec.Command("dnf", "remove", "-y", packageName)
	case "pacman":
		cmd = exec.Command("pacman", "-R", "--noconfirm", packageName)
	case "zypper":
		cmd = exec.Command("zypper", "remove", "-y", packageName)
	case "brew":
		cmd = exec.Command("brew", "uninstall", packageName)
	case "chocolatey":
		cmd = exec.Command("choco", "uninstall", packageName, "-y", "--no-progress")
	case "winget":
		cmd = exec.Command("winget", "uninstall", packageName, "--force", "--accept-source-agreements")
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	// Set up environment for sudo if needed (Unix systems)
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		return false, fmt.Errorf("failed to remove package %s: %w", packageName, err)
	}

	return true, nil
}

func (p *PackageModule) upgradePackage(packageManager, packageName string) (bool, error) {
	var cmd *exec.Cmd

	switch packageManager {
	case "apt":
		cmd = exec.Command("apt-get", "upgrade", "-y", packageName)
	case "yum":
		cmd = exec.Command("yum", "update", "-y", packageName)
	case "dnf":
		cmd = exec.Command("dnf", "update", "-y", packageName)
	case "pacman":
		cmd = exec.Command("pacman", "-S", "--noconfirm", packageName)
	case "zypper":
		cmd = exec.Command("zypper", "update", "-y", packageName)
	case "brew":
		cmd = exec.Command("brew", "upgrade", packageName)
	case "chocolatey":
		cmd = exec.Command("choco", "upgrade", packageName, "-y")
	case "winget":
		cmd = exec.Command("winget", "upgrade", packageName)
	default:
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	// Set up environment for sudo if needed (Unix systems)
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		cmd = exec.Command("sudo", append([]string{cmd.Path}, cmd.Args[1:]...)...)
	}

	err := cmd.Run()
	if err != nil {
		// Upgrade might fail if package is already latest, which is not necessarily an error
		return false, nil
	}

	return true, nil
}

// handleLocalPackage handles package operations on the local system
func (p *PackageModule) handleLocalPackage(ctx context.Context, packageManager, name, state string) (bool, error) {
	// Check if package is installed
	installed, err := p.isPackageInstalled(packageManager, name)
	if err != nil {
		return false, fmt.Errorf("failed to check if package %s is installed: %w", name, err)
	}

	switch state {
	case "present":
		if !installed {
			return p.installPackage(packageManager, name)
		}
		return false, nil
	case "absent":
		if installed {
			return p.removePackage(packageManager, name)
		}
		return false, nil
	case "latest":
		if !installed {
			return p.installPackage(packageManager, name)
		}
		return p.upgradePackage(packageManager, name)
	}

	return false, nil
}

// detectPackageManagerFromOutput detects package manager from command output
func detectPackageManagerFromOutput(output string) string {
	pmMap := map[string]string{
		"apt-get": "apt",
		"yum":     "yum",
		"dnf":     "dnf",
		"pacman":  "pacman",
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

// handleRemotePackage handles package operations on a remote host
func (p *PackageModule) handleRemotePackage(ctx context.Context, packageManager, name, state, hostID string) (bool, error) {
	return p.handleRemotePackageWithPassword(ctx, packageManager, name, state, hostID, "")
}

// handleRemotePackageWithPassword handles package operations on a remote host with sudo password
func (p *PackageModule) handleRemotePackageWithPassword(ctx context.Context, packageManager, name, state, hostID, sudoPassword string) (bool, error) {
	// Get connection
	conn, err := p.connManager.GetConnection(hostID)
	if err != nil {
		p.logger.Debug("Connection lookup failed", "hostID", hostID, "error", err)
		return false, fmt.Errorf("failed to get connection: %w", err)
	}

	// First check if NOPASSWD sudo is available
	sudoNoPasswdAvailable := false
	sudoCheckCtx, sudoCancel := context.WithTimeout(ctx, 5*time.Second)
	defer sudoCancel()

	sudoCheckResult, err := conn.ExecuteCommand(sudoCheckCtx, "sudo -n true 2>/dev/null && echo 'sudo_nopasswd_available' || echo 'sudo_nopasswd_unavailable'")
	if err == nil {
		sudoNoPasswdAvailable = strings.Contains(sudoCheckResult.Stdout, "sudo_nopasswd_available")
	}

	// Prepare sudo prefix and password handling
	sudoPrefix := "sudo"
	var passwordPrefix string
	if !sudoNoPasswdAvailable {
		// If NOPASSWD sudo is not available, check if we have a password
		if sudoPassword == "" {
			return false, fmt.Errorf("sudo password required but not provided. Please configure NOPASSWD sudo or provide a password for the host")
		}

		// Use echo with -S flag to pipe password to sudo via stdin
		// This is more reliable than SUDO_ASKPASS
		escapedPassword := strings.ReplaceAll(sudoPassword, "'", "'\\''")
		passwordPrefix = fmt.Sprintf("echo '%s' | ", escapedPassword)
		sudoPrefix = "sudo -S"
	} // Check if package is installed
	isInstalled := false
	switch packageManager {
	case "apt":
		cmdResult, _ := conn.ExecuteCommand(ctx, fmt.Sprintf("dpkg-query -W -f='${Status}' %s 2>/dev/null | grep -c 'ok installed'", name))
		isInstalled = cmdResult.ExitCode == 0 && strings.TrimSpace(cmdResult.Stdout) == "1"
	case "yum", "dnf":
		cmdResult, _ := conn.ExecuteCommand(ctx, fmt.Sprintf("rpm -q %s", name))
		isInstalled = cmdResult.ExitCode == 0
	case "pacman":
		cmdResult, _ := conn.ExecuteCommand(ctx, fmt.Sprintf("pacman -Q %s", name))
		isInstalled = cmdResult.ExitCode == 0
	case "brew":
		cmdResult, _ := conn.ExecuteCommand(ctx, fmt.Sprintf("brew list %s", name))
		isInstalled = cmdResult.ExitCode == 0
	case "chocolatey":
		cmdResult, _ := conn.ExecuteCommand(ctx, fmt.Sprintf("choco list --local-only %s", name))
		isInstalled = cmdResult.ExitCode == 0 && !strings.Contains(cmdResult.Stdout, "0 packages installed")
	case "winget":
		cmdResult, _ := conn.ExecuteCommand(ctx, fmt.Sprintf("winget list %s", name))
		isInstalled = cmdResult.ExitCode == 0 && strings.Contains(cmdResult.Stdout, name)
	}

	// Install/remove package as needed
	pkgChanged := false
	if state == "present" && !isInstalled {
		// Install the package
		var installCmd string
		switch packageManager {
		case "apt":
			if sudoPrefix != "" {
				installCmd = fmt.Sprintf("%s%s apt-get install -y %s", passwordPrefix, sudoPrefix, name)
			} else {
				installCmd = fmt.Sprintf("apt-get install -y %s", name)
			}
		case "yum":
			if sudoPrefix != "" {
				installCmd = fmt.Sprintf("%s%s yum install -y %s", passwordPrefix, sudoPrefix, name)
			} else {
				installCmd = fmt.Sprintf("yum install -y %s", name)
			}
		case "dnf":
			if sudoPrefix != "" {
				installCmd = fmt.Sprintf("%s%s dnf install -y %s", passwordPrefix, sudoPrefix, name)
			} else {
				installCmd = fmt.Sprintf("dnf install -y %s", name)
			}
		case "pacman":
			if sudoPrefix != "" {
				installCmd = fmt.Sprintf("%s%s pacman -S --noconfirm %s", passwordPrefix, sudoPrefix, name)
			} else {
				installCmd = fmt.Sprintf("pacman -S --noconfirm %s", name)
			}
		case "brew":
			installCmd = fmt.Sprintf("brew install %s", name)
		case "chocolatey":
			installCmd = fmt.Sprintf("choco install %s -y --no-progress", name)
		case "winget":
			installCmd = fmt.Sprintf("winget install %s --silent --accept-package-agreements --accept-source-agreements", name)
		}

		// Create a context with timeout for the installation command
		installCtx, installCancel := context.WithTimeout(ctx, 5*time.Minute)
		defer installCancel()

		cmdResult, err := conn.ExecuteCommand(installCtx, installCmd)
		if err != nil {
			if installCtx.Err() == context.DeadlineExceeded {
				return false, fmt.Errorf("package installation timed out after 5 minutes: %s", name)
			}
			return false, fmt.Errorf("failed to install package %s: %w", name, err)
		}

		// Check command execution status
		if cmdResult.ExitCode != 0 {
			// Check for common errors in stderr
			errorMsg := cmdResult.Stderr
			if errorMsg == "" {
				errorMsg = "Unknown error (exit code: " + fmt.Sprintf("%d", cmdResult.ExitCode) + ")"
			}

			return false, fmt.Errorf("package installation failed: %s (exit code: %d)",
				strings.TrimSpace(errorMsg), cmdResult.ExitCode)
		}

		pkgChanged = true
	} else if state == "absent" && isInstalled {
		// Remove the package
		var removeCmd string
		switch packageManager {
		case "apt":
			if sudoPrefix != "" {
				removeCmd = fmt.Sprintf("%s%s apt-get remove -y %s", passwordPrefix, sudoPrefix, name)
			} else {
				removeCmd = fmt.Sprintf("apt-get remove -y %s", name)
			}
		case "yum":
			if sudoPrefix != "" {
				removeCmd = fmt.Sprintf("%s%s yum remove -y %s", passwordPrefix, sudoPrefix, name)
			} else {
				removeCmd = fmt.Sprintf("yum remove -y %s", name)
			}
		case "dnf":
			if sudoPrefix != "" {
				removeCmd = fmt.Sprintf("%s%s dnf remove -y %s", passwordPrefix, sudoPrefix, name)
			} else {
				removeCmd = fmt.Sprintf("dnf remove -y %s", name)
			}
		case "pacman":
			if sudoPrefix != "" {
				removeCmd = fmt.Sprintf("%s%s pacman -R --noconfirm %s", passwordPrefix, sudoPrefix, name)
			} else {
				removeCmd = fmt.Sprintf("pacman -R --noconfirm %s", name)
			}
		case "brew":
			removeCmd = fmt.Sprintf("brew uninstall %s", name)
		case "chocolatey":
			removeCmd = fmt.Sprintf("choco uninstall %s -y --no-progress", name)
		case "winget":
			removeCmd = fmt.Sprintf("winget uninstall %s --silent", name)
		}

		// Create a context with timeout for the removal command
		removeCtx, removeCancel := context.WithTimeout(ctx, 3*time.Minute)
		defer removeCancel()

		cmdResult, err := conn.ExecuteCommand(removeCtx, removeCmd)
		if err != nil {
			if removeCtx.Err() == context.DeadlineExceeded {
				return false, fmt.Errorf("package removal timed out after 3 minutes: %s", name)
			}
			return false, fmt.Errorf("failed to remove package %s: %w", name, err)
		}

		// Check command execution status
		if cmdResult.ExitCode != 0 {
			// Check for common errors in stderr
			errorMsg := cmdResult.Stderr
			if errorMsg == "" {
				errorMsg = "Unknown error (exit code: " + fmt.Sprintf("%d", cmdResult.ExitCode) + ")"
			}

			return false, fmt.Errorf("package removal failed: %s (exit code: %d)",
				strings.TrimSpace(errorMsg), cmdResult.ExitCode)
		}

		pkgChanged = true
	} else if state == "latest" {
		// Handle upgrade/latest functionality
		var upgradeCmd string
		if !isInstalled {
			// Install if not already installed
			switch packageManager {
			case "apt":
				upgradeCmd = fmt.Sprintf("%s%s apt-get install -y %s", passwordPrefix, sudoPrefix, name)
			case "yum":
				upgradeCmd = fmt.Sprintf("%s%s yum install -y %s", passwordPrefix, sudoPrefix, name)
			case "dnf":
				upgradeCmd = fmt.Sprintf("%s%s dnf install -y %s", passwordPrefix, sudoPrefix, name)
			case "pacman":
				upgradeCmd = fmt.Sprintf("%s%s pacman -S --noconfirm %s", passwordPrefix, sudoPrefix, name)
			case "brew":
				upgradeCmd = fmt.Sprintf("brew install %s", name)
			case "chocolatey":
				upgradeCmd = fmt.Sprintf("choco install %s -y --no-progress", name)
			case "winget":
				upgradeCmd = fmt.Sprintf("winget install %s --silent --accept-package-agreements --accept-source-agreements", name)
			}
		} else {
			// Upgrade if already installed
			switch packageManager {
			case "apt":
				upgradeCmd = fmt.Sprintf("%s%s apt-get upgrade -y %s", passwordPrefix, sudoPrefix, name)
			case "yum":
				upgradeCmd = fmt.Sprintf("%s%s yum update -y %s", passwordPrefix, sudoPrefix, name)
			case "dnf":
				upgradeCmd = fmt.Sprintf("%s%s dnf update -y %s", passwordPrefix, sudoPrefix, name)
			case "pacman":
				upgradeCmd = fmt.Sprintf("%s%s pacman -S --noconfirm %s", passwordPrefix, sudoPrefix, name)
			case "brew":
				upgradeCmd = fmt.Sprintf("brew upgrade %s", name)
			case "chocolatey":
				upgradeCmd = fmt.Sprintf("choco upgrade %s -y", name)
			case "winget":
				upgradeCmd = fmt.Sprintf("winget upgrade %s", name)
			}
		}

		// Create a context with timeout for the upgrade/install command
		upgradeCtx, upgradeCancel := context.WithTimeout(ctx, 5*time.Minute)
		defer upgradeCancel()

		cmdResult, err := conn.ExecuteCommand(upgradeCtx, upgradeCmd)
		if err != nil {
			if upgradeCtx.Err() == context.DeadlineExceeded {
				return false, fmt.Errorf("package operation timed out after 5 minutes: %s", name)
			}
			// For upgrades, failure might not be an error if already at latest version
			if isInstalled {
				return false, nil
			}
			return false, fmt.Errorf("failed to install/upgrade package: %w", err)
		}

		// Check command execution status, but be more lenient with upgrades
		if cmdResult.ExitCode != 0 {
			// For upgrades, a non-zero exit code might just mean it's already at the latest version
			if isInstalled {
				// Check if it's likely a "already at latest version" message
				if strings.Contains(cmdResult.Stderr, "already") ||
					strings.Contains(cmdResult.Stdout, "already") ||
					strings.Contains(cmdResult.Stderr, "latest") ||
					strings.Contains(cmdResult.Stdout, "latest") {
					return false, nil
				}
			}

			// This is a real error
			errorMsg := cmdResult.Stderr
			if errorMsg == "" {
				errorMsg = "Unknown error (exit code: " + fmt.Sprintf("%d", cmdResult.ExitCode) + ")"
			}

			return false, fmt.Errorf("package upgrade failed: %s (exit code: %d)",
				strings.TrimSpace(errorMsg), cmdResult.ExitCode)
		}

		pkgChanged = true
	}

	return pkgChanged, nil
}
