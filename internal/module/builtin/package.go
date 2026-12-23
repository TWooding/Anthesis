package builtin

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	module "github.com/twooding/anthesis/internal/module"
)

// PackageModule handles package management across different operating systems
type PackageModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// PackageConfig represents configuration for package operations
type PackageConfig struct {
	Name           string   `yaml:"name" json:"name"`
	State          string   `yaml:"state" json:"state"` // present, absent, latest
	Version        string   `yaml:"version,omitempty" json:"version,omitempty"`
	UpdateCache    bool     `yaml:"update_cache,omitempty" json:"update_cache,omitempty"`
	AllowRestart   bool     `yaml:"allow_restart,omitempty" json:"allow_restart,omitempty"`
	PackageManager string   `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
	Options        []string `yaml:"options,omitempty" json:"options,omitempty"`
}

// PackagesConfig for handling multiple packages
type PackagesConfig struct {
	Packages       []PackageConfig `yaml:"packages" json:"packages"`
	State          string          `yaml:"state,omitempty" json:"state,omitempty"` // top-level default state, overridden per-package
	Batch          bool            `yaml:"batch,omitempty" json:"batch,omitempty"` // batch checks and actions by state group (fewer SSH round trips)
	UpdateCache    bool            `yaml:"update_cache,omitempty" json:"update_cache,omitempty"`
	AllowRestart   bool            `yaml:"allow_restart,omitempty" json:"allow_restart,omitempty"`
	PackageManager string          `yaml:"package_manager,omitempty" json:"package_manager,omitempty"`
	Options        []string        `yaml:"options,omitempty" json:"options,omitempty"`
}

var validPackageManagers = []string{"auto", "apt", "yum", "dnf", "pacman", "zypper", "brew", "chocolatey", "winget"}

func isValidPackageManager(pm string) bool {
	return slices.Contains(validPackageManagers, pm)
}

// isSafeShellToken rejects whitespace, control characters, and shell metacharacters
// in package names and CLI option tokens so unquoted template commands cannot be injected.
func isSafeShellToken(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r <= 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case ';', '&', '|', '`', '$', '(', ')', '<', '>', '\'', '"', '\\', '#', '*', '?', '[', ']', '{', '}', '!':
			return false
		}
	}
	return true
}

// extractPackagesList normalizes either `packages: [...]` or the single-package
// shorthand `name: <pkg>` (with optional `state`, `version`, `options`) into a
// uniform slice of package maps.
func extractPackagesList(configMap map[string]any) ([]any, error) {
	packages, hasPackages := configMap["packages"]
	_, hasSingleName := configMap["name"]
	if hasPackages && hasSingleName {
		return nil, diagnostic.ModuleValidationError("package", "cannot specify both 'packages' and top-level 'name'")
	}
	if hasPackages {
		packagesList, ok := packages.([]any)
		if !ok {
			return nil, fmt.Errorf("packages must be a list")
		}
		if len(packagesList) == 0 {
			return nil, fmt.Errorf("packages list cannot be empty")
		}
		return packagesList, nil
	}
	if hasSingleName {
		single := map[string]any{
			"name": configMap["name"],
		}
		if st, ok := configMap["state"]; ok {
			single["state"] = st
		}
		if ver, ok := configMap["version"]; ok {
			single["version"] = ver
		}
		if opts, ok := configMap["options"]; ok {
			single["options"] = opts
		}
		return []any{single}, nil
	}
	return nil, diagnostic.ModuleValidationError("package", "either 'packages' (list) or 'name' (string) is required")
}
// NewPackageModule creates a new package module
func NewPackageModule(connManager connector.Manager, logger logger.Logger) *PackageModule {
	logger.Debug("Creating package module", "connAvailable", connManager != nil)
	return &PackageModule{
		connManager: connManager,
		logger:      logger,
	}
}

// pkgCmds holds command templates for various package operations.
// Each template should include a single "%s" placeholder for the package name.
type pkgCmds struct {
	check        string
	install      string
	remove       string
	upgrade      string
	cacheRefresh string
}

// command templates indexed by package manager name.
var packageCommandTemplates = map[string]pkgCmds{
	"apt":        {check: "dpkg -s %s 2>/dev/null | grep -q '^Status: install ok installed$'", install: "DEBIAN_FRONTEND=noninteractive apt-get install -y %s", remove: "DEBIAN_FRONTEND=noninteractive apt-get remove -y %s", upgrade: "DEBIAN_FRONTEND=noninteractive apt-get upgrade -y %s", cacheRefresh: "DEBIAN_FRONTEND=noninteractive apt-get update"},
	"yum":        {check: "rpm -q %s", install: "yum install -y %s", remove: "yum remove -y %s", upgrade: "yum update -y %s", cacheRefresh: "yum makecache"},
	"dnf":        {check: "rpm -q %s", install: "dnf install -y %s", remove: "dnf remove -y %s", upgrade: "dnf update -y %s", cacheRefresh: "dnf makecache"},
	"pacman":     {check: "pacman -Q %s", install: "pacman -S --noconfirm %s", remove: "pacman -R --noconfirm %s", upgrade: "pacman -S --noconfirm %s", cacheRefresh: "pacman -Sy --noconfirm"},
	"zypper":     {check: "rpm -q %s", install: "zypper install -y %s", remove: "zypper remove -y %s", upgrade: "zypper update -y %s", cacheRefresh: "zypper --non-interactive refresh"},
	"brew":       {check: "brew list %s", install: "brew install %s", remove: "brew uninstall %s", upgrade: "brew upgrade %s", cacheRefresh: "brew update"},
	"chocolatey": {check: "choco list --local-only %s", install: "choco install %s -y --no-progress", remove: "choco uninstall %s -y --no-progress", upgrade: "choco upgrade %s -y"},
	"winget":     {check: "winget list --exact -q %s --accept-source-agreements", install: "winget install --exact %s --silent --accept-package-agreements --accept-source-agreements", remove: "winget uninstall --exact %s --silent --accept-source-agreements", upgrade: "winget upgrade --exact %s --silent --accept-package-agreements --accept-source-agreements", cacheRefresh: "winget source update"},
}

// getPackageCommand returns a formatted command for the given package manager and action.
// Supported actions are "check", "install", "remove", and "upgrade".
func getPackageCommand(packageManager, action, packageName string, options []string) (string, error) {
	tmpl, ok := packageCommandTemplates[packageManager]
	if !ok {
		return "", fmt.Errorf("unsupported package manager: %s", packageManager)
	}

	var raw string
	switch action {
	case "check":
		raw = tmpl.check
	case "install":
		raw = tmpl.install
	case "remove":
		raw = tmpl.remove
	case "upgrade":
		raw = tmpl.upgrade
	default:
		return "", fmt.Errorf("unsupported action: %s", action)
	}

	if raw == "" {
		return "", fmt.Errorf("no command defined for %s %s", packageManager, action)
	}

	optStr := ""
	if action != "check" && len(options) > 0 {
		optStr = strings.Join(options, " ") + " "
	}

	// Inject options before the package name
	rawWithOptions := strings.Replace(raw, "%s", optStr+"%s", 1)

	return fmt.Sprintf(rawWithOptions, packageName), nil
}

func (p *PackageModule) Name() string {
	return "package"
}

func (p *PackageModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"packages", "name", "state", "version", "batch", "update_cache", "allow_restart", "package_manager", "options"},
		ListItemFields: map[string][]string{
			"packages": {"name", "state", "version", "update_cache", "allow_restart", "package_manager", "options"},
		},
	}
}

func (p *PackageModule) Validate(config any) error {
	configMap, err := module.ValidateConfigMap("package", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("package", configMap, p.ConfigSchema()); err != nil {
		return err
	}

	packagesList, err := extractPackagesList(configMap)
	if err != nil {
		return err
	}
	// Read top-level state default so per-package state can be optional
	defaultState, _ := configMap["state"].(string)

	for i, pkg := range packagesList {
		pkgMap, ok := pkg.(map[string]any)
		if !ok {
			return fmt.Errorf("package %d must be a map", i)
		}

		if err := p.validateSinglePackage(pkgMap, defaultState); err != nil {
			return fmt.Errorf("package %d: %w", i, err)
		}
	}

	if _, exists := configMap["package_manager"]; exists {
		pm, err := module.ParseOptionalStringField("package", configMap, "package_manager")
		if err != nil {
			return err
		}
		if !isValidPackageManager(pm) {
			return fmt.Errorf("invalid package_manager: %s", pm)
		}
	}

	// Validate top-level state default if present
	if stateVal, exists := configMap["state"].(string); exists && stateVal != "" {
		validStates := []string{"present", "absent", "latest", "query"}
		if !slices.Contains(validStates, stateVal) {
			return fmt.Errorf("top-level state must be one of: %s", strings.Join(validStates, ", "))
		}
	}
	if optsVal, exists := configMap["options"]; exists {
		if err := validatePackageOptions(optsVal); err != nil {
			return err
		}
	}

	return nil
}

func validatePackageOptions(optionsVal any) error {
	switch opts := optionsVal.(type) {
	case []any:
		for _, item := range opts {
			s, ok := item.(string)
			if !ok {
				return fmt.Errorf("options must be a list of strings")
			}
			if !isSafeShellToken(s) {
				return diagnostic.ModuleValidationError("package", fmt.Sprintf("invalid package option %q: contains whitespace or unsafe shell characters", s))
			}
		}
		return nil
	case []string:
		for _, s := range opts {
			if !isSafeShellToken(s) {
				return diagnostic.ModuleValidationError("package", fmt.Sprintf("invalid package option %q: contains whitespace or unsafe shell characters", s))
			}
		}
		return nil
	default:
		return fmt.Errorf("options must be a list of strings")
	}
}

func (p *PackageModule) validateSinglePackage(pkgMap map[string]any, defaultState string) error {
	name, err := module.ParseRequiredStringField("package", pkgMap, "name")
	if err != nil {
		return err
	}
	if !isSafeShellToken(name) {
		return diagnostic.ModuleValidationError("package", fmt.Sprintf("invalid package name %q: contains whitespace or unsafe shell characters", name))
	}

	// Per-package state is optional when a top-level default exists.
	// If neither is provided, fall back to "present".
	state := resolvePackageState(pkgMap, defaultState)

	validStates := []string{"present", "absent", "latest", "query"}
	if !slices.Contains(validStates, state) {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	if _, exists := pkgMap["package_manager"]; exists {
		pm, err := module.ParseOptionalStringField("package", pkgMap, "package_manager")
		if err != nil {
			return err
		}
		if !isValidPackageManager(pm) {
			return fmt.Errorf("invalid package_manager: %s", pm)
		}
	}

	if optionsVal, exists := pkgMap["options"]; exists {
		if err := validatePackageOptions(optionsVal); err != nil {
			return err
		}
	}

	return nil
}

func (p *PackageModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	configMap, ok := config.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, p.connManager, p.logger)
	if err != nil {
		return nil, err
	}

	// Detect package manager
	specifiedPM, hasPM := configMap["package_manager"].(string)
	if !hasPM || specifiedPM == "" {
		specifiedPM = "auto"
	}

	var packageManager string
	if specifiedPM == "auto" {
		packageManager, err = p.detectPackageManager(ctx, hostCtx.Connection, hostCtx.OSFamily)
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

	packagesList, err := extractPackagesList(configMap)
	if err != nil {
		return nil, err
	}

	// Read top-level state default
	defaultState, _ := configMap["state"].(string)

	for _, pkg := range packagesList {
		pkgMap, ok := pkg.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("package must be a map, got %T", pkg)
		}

		name, ok := pkgMap["name"].(string)
		if !ok {
			continue
		}

		state := resolvePackageState(pkgMap, defaultState)

		// Check current installation status
		installed := false
		statusKnown := packageManager != "unknown"
		if statusKnown {
			var checkErr error
			installed, checkErr = p.isPackageInstalled(ctx, hostCtx.Connection, packageManager, name)
			if checkErr != nil {
				p.logger.Debug("Failed to check package status", "package", name, "error", checkErr)
				statusKnown = false
			}
		}

		// query is read-only — report installation status without changing anything
		if state == "query" {
			switch {
			case !statusKnown:
				changes = append(changes, fmt.Sprintf("Package %s status unknown (query failed)", name))
			case installed:
				changes = append(changes, fmt.Sprintf("Package %s is installed (query only, no changes)", name))
			default:
				changes = append(changes, fmt.Sprintf("Package %s is not installed (query only, no changes)", name))
			}
			continue
		}

		// pkgWillChange is scoped to this package: an earlier package needing
		// a change must not suppress the plan entries of the packages after it.
		pkgWillChange := !statusKnown // can't check → assume change needed
		if pkgWillChange {
			changes = append(changes, fmt.Sprintf("Assume change needed for package %s (status check failed)", name))
		} else {
			switch state {
			case "present":
				if !installed {
					changes = append(changes, fmt.Sprintf("Install package %s", name))
					pkgWillChange = true
				}
			case "absent":
				if installed {
					changes = append(changes, fmt.Sprintf("Remove package %s", name))
					pkgWillChange = true
				}
			case "latest":
				// Version comparison is package-manager-specific; plan the
				// conservative action — Apply reports the actual outcome.
				if !installed {
					changes = append(changes, fmt.Sprintf("Install package %s", name))
				} else {
					changes = append(changes, fmt.Sprintf("Upgrade package %s to latest version", name))
				}
				pkgWillChange = true
			}
		}

		if pkgWillChange {
			willChange = true
			continue
		}

		switch state {
		case "present":
			changes = append(changes, fmt.Sprintf("Ensure package %s is installed", name))
		case "absent":
			changes = append(changes, fmt.Sprintf("Ensure package %s is removed", name))
		case "latest":
			changes = append(changes, fmt.Sprintf("Ensure package %s is at latest version", name))
		}
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]any{
			"package_manager": packageManager,
			"host":            hostCtx.HostID,
		},
	}, nil
}

func (p *PackageModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	configMap, ok := config.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, p.connManager, p.logger)
	if err != nil {
		return nil, err
	}

	p.logger.Debug("Applying package module", "remote", hostCtx.IsRemote, "host", hostCtx.HostID)

	// Read top-level state default and batch flag
	defaultState, _ := configMap["state"].(string)
	batch, _ := configMap["batch"].(bool)

	changed := false
	var results []string
	pkgStatuses := make(map[string]bool) // per-package is_installed, for Details

	// Global options
	var globalOptions []string
	if optsVal, exists := configMap["options"].([]any); exists {
		for _, o := range optsVal {
			globalOptions = append(globalOptions, fmt.Sprintf("%v", o))
		}
	}

	// Check for specified package manager (defaults to auto-detection)
	specifiedPM, hasPM := configMap["package_manager"].(string)
	if !hasPM || specifiedPM == "" {
		specifiedPM = "auto"
	}

	packageManager, err := p.resolvePackageManager(ctx, hostCtx.Connection, hostCtx.OSFamily, specifiedPM)
	if err != nil {
		return nil, err
	}

	// Refresh the package manager cache before any check or install
	// (update_cache: true). Only Apply does this — Plan must stay read-only.
	if updateCache, _ := configMap["update_cache"].(bool); updateCache {
		if _, err := p.refreshPackageCache(ctx, hostCtx.Connection, packageManager, hostCtx.Escalation); err != nil {
			return nil, err
		}
	}
	// Handle packages
	packagesList, err := extractPackagesList(configMap)
	if err != nil {
		return nil, err
	}

	// Batch path: group by state, run one check + one action per group
	if batch {
		allNames := make([]string, 0, len(packagesList))
		for _, pkg := range packagesList {
			pkgMap, ok := pkg.(map[string]any)
			if !ok {
				continue
			}
			if name, ok := pkgMap["name"].(string); ok {
				allNames = append(allNames, name)
			}
		}

		// Single batched check for all packages
		installedMap, _ := p.batchCheckInstalled(ctx, hostCtx.Connection, packageManager, allNames)
		for name, installed := range installedMap {
			pkgStatuses[name] = installed
		}

		// Group by resolved state
		groups := groupPackagesByState(packagesList, defaultState)

		for state, names := range groups {
			switch state {
			case "query":
				for _, name := range names {
					status := "not installed"
					if pkgStatuses[name] {
						status = "installed"
					}
					results = append(results, fmt.Sprintf("Package %s is %s", name, status))
				}

			case "present":
				var toInstall []string
				for _, name := range names {
					if !pkgStatuses[name] {
						toInstall = append(toInstall, name)
					}
				}
				if len(toInstall) > 0 {
					_, err := p.batchInstall(ctx, hostCtx.Connection, packageManager, toInstall, globalOptions, hostCtx.Escalation)
					if err != nil {
						return nil, err
					}
					changed = true
					results = append(results, fmt.Sprintf("Installed packages: %s", strings.Join(toInstall, ", ")))
				}

			case "absent":
				var toRemove []string
				for _, name := range names {
					if pkgStatuses[name] {
						toRemove = append(toRemove, name)
					}
				}
				if len(toRemove) > 0 {
					_, err := p.batchRemove(ctx, hostCtx.Connection, packageManager, toRemove, globalOptions, hostCtx.Escalation)
					if err != nil {
						return nil, err
					}
					changed = true
					results = append(results, fmt.Sprintf("Removed packages: %s", strings.Join(toRemove, ", ")))
				}

			case "latest":
				// For latest, batch install if missing then batch upgrade
				var toInstall, toUpgrade []string
				for _, name := range names {
					if !pkgStatuses[name] {
						toInstall = append(toInstall, name)
					} else {
						toUpgrade = append(toUpgrade, name)
					}
				}
				if len(toInstall) > 0 {
					_, err := p.batchInstall(ctx, hostCtx.Connection, packageManager, toInstall, globalOptions, hostCtx.Escalation)
					if err != nil {
						return nil, err
					}
					changed = true
					results = append(results, fmt.Sprintf("Installed packages: %s", strings.Join(toInstall, ", ")))
				}
				for _, name := range toUpgrade {
					upgraded, err := p.upgradePackage(ctx, hostCtx.Connection, packageManager, name, globalOptions, hostCtx.Escalation)
					if err != nil {
						return nil, fmt.Errorf("failed to upgrade package %s: %w", name, err)
					}
					if upgraded {
						changed = true
						results = append(results, fmt.Sprintf("Upgraded package %s", name))
					}
				}
			}
		}

		message := "No changes required"
		if changed {
			message = strings.Join(results, "; ")
		}

		return &module.ApplyResult{
			Changed: changed,
			Message: message,
			Changes: results,
			Details: map[string]any{
				"package_manager": packageManager,
				"host":            hostCtx.HostID,
				"results":         results,
				"packages_status": pkgStatuses,
				"batched":         true,
			},
		}, nil
	}

	// Per-package path (existing behavior, with top-level state default)
	for _, pkg := range packagesList {
		pkgMap, ok := pkg.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("package must be a map, got %T", pkg)
		}

		name, ok := pkgMap["name"].(string)
		if !ok {
			return nil, fmt.Errorf("package name is required")
		}

		state := resolvePackageState(pkgMap, defaultState)
		if state == "query" {
			installed, _ := p.isPackageInstalled(ctx, hostCtx.Connection, packageManager, name)
			pkgStatuses[name] = installed
			status := "not installed"
			if installed {
				status = "installed"
			}
			results = append(results, fmt.Sprintf("Package %s is %s", name, status))
			continue
		}

		var pkgOptions []string
		pkgOptions = append(pkgOptions, globalOptions...)
		if optsVal, ok := pkgMap["options"].([]any); ok {
			for _, o := range optsVal {
				pkgOptions = append(pkgOptions, fmt.Sprintf("%v", o))
			}
		}

		pkgChanged, err := p.handlePackage(ctx, hostCtx.Connection, packageManager, name, state, pkgOptions, hostCtx.Escalation)
		if err != nil {
			return nil, err
		}

		if pkgChanged {
			changed = true
			results = append(results, fmt.Sprintf("Package %s now %s", name, state))
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(results, "; ")
	}

	return &module.ApplyResult{
		Changed: changed,
		Message: message,
		Changes: results,
		Details: map[string]any{
			"package_manager": packageManager,
			"host":            hostCtx.HostID,
			"results":         results,
			"packages_status": pkgStatuses,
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
	if strings.EqualFold(targetOS, "windows") || isWinRMConn(conn) {
		winScript := "if (Get-Command winget -ErrorAction SilentlyContinue) { 'winget' } elseif (Get-Command choco -ErrorAction SilentlyContinue) { 'chocolatey' } else { 'unknown' }"
		res, err := executePowerShell(ctx, conn, winScript, nil)
		if err == nil && res != nil && res.ExitCode == 0 {
			pm := strings.TrimSpace(res.Stdout)
			if isValidPackageManager(pm) {
				return pm, nil
			}
			return detectPackageManagerFromOutput(res.Stdout), nil
		}
		// Fallback to cmd.exe `where` if PowerShell fails
		if wRes, wErr := conn.ExecuteCommand(ctx, "where winget 2>nul && echo winget || (where choco 2>nul && echo chocolatey || echo unknown)"); wErr == nil && wRes != nil && wRes.ExitCode == 0 {
			pm := detectPackageManagerFromOutput(wRes.Stdout)
			if isValidPackageManager(pm) {
				return pm, nil
			}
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

func (p *PackageModule) handlePackage(ctx context.Context, conn connector.Connection, packageManager, name, state string, options []string, escConfig connector.EscalationConfig) (bool, error) {
	// Check if package is installed
	installed, err := p.isPackageInstalled(ctx, conn, packageManager, name)
	if err != nil {
		return false, fmt.Errorf("failed to check package status: %w", err)
	}

	switch state {
	case "present":
		if !installed {
			return p.installPackage(ctx, conn, packageManager, name, options, escConfig)
		}
		return false, nil // Already present
	case "absent":
		if installed {
			return p.removePackage(ctx, conn, packageManager, name, options, escConfig)
		}
		return false, nil // Already absent
	case "latest":
		if !installed {
			return p.installPackage(ctx, conn, packageManager, name, options, escConfig)
		}
		return p.upgradePackage(ctx, conn, packageManager, name, options, escConfig)
	}

	return false, nil
}

func (p *PackageModule) isPackageInstalled(ctx context.Context, conn connector.Connection, packageManager, packageName string) (bool, error) {
	cmd, err := getPackageCommand(packageManager, "check", packageName, nil)
	if err != nil {
		return false, err
	}

	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		return false, err
	}

	return res.ExitCode == 0, nil
}

func (p *PackageModule) installPackage(ctx context.Context, conn connector.Connection, packageManager, packageName string, options []string, escConfig connector.EscalationConfig) (bool, error) {
	cmd, err := getPackageCommand(packageManager, "install", packageName, options)
	if err != nil {
		return false, err
	}

	res, err := escalatedExecute(ctx, conn, cmd, &escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to install package: %w", err)
	}

	if res.ExitCode != 0 {
		return false, fmt.Errorf("install failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}

	return true, nil
}

func (p *PackageModule) removePackage(ctx context.Context, conn connector.Connection, packageManager, packageName string, options []string, escConfig connector.EscalationConfig) (bool, error) {
	cmd, err := getPackageCommand(packageManager, "remove", packageName, options)
	if err != nil {
		return false, err
	}

	res, err := escalatedExecute(ctx, conn, cmd, &escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to remove package: %w", err)
	}

	if res.ExitCode != 0 {
		return false, fmt.Errorf("remove failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}

	return true, nil
}

func (p *PackageModule) upgradePackage(ctx context.Context, conn connector.Connection, packageManager, packageName string, options []string, escConfig connector.EscalationConfig) (bool, error) {
	cmd, err := getPackageCommand(packageManager, "upgrade", packageName, options)
	if err != nil {
		return false, err
	}

	res, err := escalatedExecute(ctx, conn, cmd, &escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to upgrade package: %w", err)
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

// refreshPackageCache updates the package manager's local package cache
// (update_cache: true). Managers without a local cache to refresh
// (chocolatey queries its sources live) have no template and are a logged
// no-op. Returns an error when the refresh command itself fails, so a
// broken mirror blocks the install instead of causing "unable to locate
// package" confusion later.
func (p *PackageModule) refreshPackageCache(ctx context.Context, conn connector.Connection, packageManager string, escConfig connector.EscalationConfig) (bool, error) {
	tmpl, ok := packageCommandTemplates[packageManager]
	if !ok {
		return false, fmt.Errorf("unsupported package manager: %s", packageManager)
	}
	if tmpl.cacheRefresh == "" {
		p.logger.Debug("No cache refresh command for package manager, skipping", "package_manager", packageManager)
		return false, nil
	}

	res, err := escalatedExecute(ctx, conn, tmpl.cacheRefresh, &escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to update package cache: %w", err)
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("cache update failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}

	p.logger.Info("Package cache updated", "package_manager", packageManager)
	return true, nil
}

// resolvePackageState returns the effective state for a package, falling back
// to the top-level default when the per-package state is empty.
func resolvePackageState(pkgMap map[string]any, defaultState string) string {
	if stateVal, ok := pkgMap["state"].(string); ok && stateVal != "" {
		return stateVal
	}
	if defaultState != "" {
		return defaultState
	}
	return "present"
}

// groupPackagesByState resolves each package's effective state (using the
// top-level default) and groups package names by state.
func groupPackagesByState(packagesList []any, defaultState string) map[string][]string {
	groups := make(map[string][]string)
	for _, pkg := range packagesList {
		pkgMap, ok := pkg.(map[string]any)
		if !ok {
			continue
		}
		name, ok := pkgMap["name"].(string)
		if !ok {
			continue
		}
		state := resolvePackageState(pkgMap, defaultState)
		groups[state] = append(groups[state], name)
	}
	return groups
}

// batchCheckInstalled checks installation status for all packages in one
// command per package manager. Returns a map of package name → installed.
// Package names are matched exactly (never by substring) so sibling packages
// sharing a name prefix cannot flip each other's status, and every requested
// name gets an entry — absent from the listing means not installed.
func (p *PackageModule) batchCheckInstalled(ctx context.Context, conn connector.Connection, packageManager string, names []string) (map[string]bool, error) {
	statuses := make(map[string]bool)
	if len(names) == 0 {
		return statuses, nil
	}

	// Build a single command that checks all packages at once.
	joined := strings.Join(names, " ")
	var cmd string

	switch packageManager {
	case "apt":
		cmd = fmt.Sprintf("dpkg-query -W -f='${Package} ${Status}\\n' %s 2>/dev/null || true", joined)
	case "yum", "dnf", "zypper":
		// rpm -q prints exactly one line per installed package; missing
		// packages only report on stderr, so stdout is an exact name listing.
		cmd = fmt.Sprintf("rpm -q --qf '%%{NAME}\\n' %s 2>/dev/null || true", joined)
	case "pacman":
		cmd = fmt.Sprintf("pacman -Q %s 2>/dev/null || true", joined)
	default:
		// No exact batched listing for other managers (e.g. `brew list <names>`
		// prints owned files, not names): fall back to the same per-package
		// check Plan uses so batched and unbatched runs agree.
		for _, name := range names {
			installed, err := p.isPackageInstalled(ctx, conn, packageManager, name)
			if err == nil {
				statuses[name] = installed
			}
		}
		return statuses, nil
	}

	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		for _, name := range names {
			installed, ferr := p.isPackageInstalled(ctx, conn, packageManager, name)
			if ferr == nil {
				statuses[name] = installed
			}
		}
		return statuses, nil
	}

	lines := strings.Split(res.Stdout, "\n")
	for _, name := range names {
		installed := false
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			switch packageManager {
			case "apt":
				// Line format: "<name> <dpkg status>"
				if fields := strings.SplitN(line, " ", 2); len(fields) == 2 && fields[0] == name && strings.TrimSpace(fields[1]) == "install ok installed" {
					installed = true
				}
			case "yum", "dnf", "zypper":
				// Line format: "<name>" (rpm --qf '%{NAME}')
				if line == name {
					installed = true
				}
			case "pacman":
				// Line format: "<name> <version>"
				if fields := strings.Fields(line); len(fields) > 0 && fields[0] == name {
					installed = true
				}
			}
		}
		statuses[name] = installed
	}

	return statuses, nil
}

// batchInstall installs all packages in one command.
func (p *PackageModule) batchInstall(ctx context.Context, conn connector.Connection, packageManager string, names []string, options []string, escConfig connector.EscalationConfig) (bool, error) {
	if len(names) == 0 {
		return false, nil
	}
	joined := strings.Join(names, " ")
	cmd, err := getPackageCommand(packageManager, "install", joined, options)
	if err != nil {
		return false, err
	}
	res, err := escalatedExecute(ctx, conn, cmd, &escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to batch install packages: %w", err)
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("batch install failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}
	return true, nil
}

// batchRemove removes all packages in one command.
func (p *PackageModule) batchRemove(ctx context.Context, conn connector.Connection, packageManager string, names []string, options []string, escConfig connector.EscalationConfig) (bool, error) {
	if len(names) == 0 {
		return false, nil
	}
	joined := strings.Join(names, " ")
	cmd, err := getPackageCommand(packageManager, "remove", joined, options)
	if err != nil {
		return false, err
	}
	res, err := escalatedExecute(ctx, conn, cmd, &escConfig)
	if err != nil {
		return false, fmt.Errorf("failed to batch remove packages: %w", err)
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("batch remove failed: %s (stderr: %s)", res.Stdout, res.Stderr)
	}
	return true, nil
}
