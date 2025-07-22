package module

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/twooding/anthesis/internal/ssh"
)

// PackageModule handles package management across different operating systems
type PackageModule struct {
	sshManager *ssh.ConnectionManager
}

// PackageConfig represents configuration for package operations
type PackageConfig struct {
	Name         string `yaml:"name" json:"name"`
	State        string `yaml:"state" json:"state"` // present, absent, latest
	Version      string `yaml:"version,omitempty" json:"version,omitempty"`
	UpdateCache  bool   `yaml:"update_cache,omitempty" json:"update_cache,omitempty"`
	AllowRestart bool   `yaml:"allow_restart,omitempty" json:"allow_restart,omitempty"`
}

// PackagesConfig for handling multiple packages
type PackagesConfig struct {
	Packages     []PackageConfig `yaml:"packages" json:"packages"`
	UpdateCache  bool            `yaml:"update_cache,omitempty" json:"update_cache,omitempty"`
	AllowRestart bool            `yaml:"allow_restart,omitempty" json:"allow_restart,omitempty"`
}

// NewPackageModule creates a new package module
func NewPackageModule(sshManager *ssh.ConnectionManager) *PackageModule {
	return &PackageModule{
		sshManager: sshManager,
	}
}

func (p *PackageModule) Name() string {
	return "package"
}

func (p *PackageModule) Version() string {
	return "1.0.0"
}

func (p *PackageModule) Validate(config interface{}) error {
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
	valid := false
	for _, validState := range validStates {
		if state == validState {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	return nil
}

func (p *PackageModule) Plan(ctx context.Context, config interface{}) (*PlanResult, error) {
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

func (p *PackageModule) Apply(ctx context.Context, config interface{}) (*ApplyResult, error) {
	configMap := config.(map[string]interface{})

	// Detect package manager
	packageManager, err := p.detectPackageManager()
	if err != nil {
		return nil, fmt.Errorf("failed to detect package manager: %w", err)
	}

	changed := false
	var results []string

	if packages, exists := configMap["packages"]; exists {
		// Handle multiple packages
		packagesList := packages.([]interface{})
		for _, pkg := range packagesList {
			pkgMap := pkg.(map[string]interface{})
			pkgChanged, err := p.handleSinglePackage(ctx, packageManager, pkgMap)
			if err != nil {
				return nil, err
			}
			if pkgChanged {
				changed = true
				results = append(results, fmt.Sprintf("Package %s %s", pkgMap["name"], pkgMap["state"]))
			}
		}
	} else {
		// Handle single package
		pkgChanged, err := p.handleSinglePackage(ctx, packageManager, configMap)
		if err != nil {
			return nil, err
		}
		if pkgChanged {
			changed = true
			results = append(results, fmt.Sprintf("Package %s %s", configMap["name"], configMap["state"]))
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(results, "; ")
	}

	return &ApplyResult{
		Changed: changed,
		Message: message,
		Details: map[string]interface{}{
			"package_manager": packageManager,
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

func (p *PackageModule) handleSinglePackage(ctx context.Context, packageManager string, pkgConfig map[string]interface{}) (bool, error) {
	name := pkgConfig["name"].(string)
	state := pkgConfig["state"].(string)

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
