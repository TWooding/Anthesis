package executor

import (
	"context"
	"runtime"
	"strconv"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
)

// FactsCollector collects system information from hosts
type FactsCollector struct {
	logger logger.Logger
}

// NewFactsCollector creates a new facts collector
func NewFactsCollector(logger logger.Logger) *FactsCollector {
	return &FactsCollector{
		logger: logger,
	}
}

// SystemFacts represents collected system information
type SystemFacts struct {
	// Basic system information
	Hostname            string `json:"hostname"`
	OS                  string `json:"os"`
	OSFamily            string `json:"os_family"`
	OSVersion           string `json:"os_version"`
	Architecture        string `json:"architecture"`
	Kernel              string `json:"kernel"`
	Distribution        string `json:"distribution"`
	DistributionVersion string `json:"distribution_version"`

	// Network information
	IPAddress  string `json:"ip_address"`
	MACAddress string `json:"mac_address"`

	// Hardware information
	CPUCount    int    `json:"cpu_count"`
	MemoryTotal string `json:"memory_total"`
	DiskTotal   string `json:"disk_total"`

	// Anthesis-specific information
	InventoryHostname string `json:"inventory_hostname"`
	ConnectionType    string `json:"connection_type"`
	User              string `json:"user"`
}

// CollectFacts gathers system facts from the given host
func (fc *FactsCollector) CollectFacts(ctx context.Context, host *inventory.Host, conn connector.Connection) (*SystemFacts, error) {
	facts := &SystemFacts{
		InventoryHostname: host.ID,
		ConnectionType:    string(connector.ConnectionType(host.ConnectorType)),
		User:              host.User,
	}

	// For local connections, use Go runtime information first
	if host.ConnectorType == "local" || host.ID == "localhost" {
		fc.collectLocalFacts(facts)

		// On Windows, we can gather more detailed facts even locally using commands
		if runtime.GOOS == "windows" {
			return fc.collectWindowsFacts(ctx, facts, conn)
		}
		return facts, nil
	}

	// For remote connections, gather facts via commands
	return fc.collectRemoteFacts(ctx, facts, conn)
}

// collectLocalFacts gathers facts for localhost using Go runtime information
func (fc *FactsCollector) collectLocalFacts(facts *SystemFacts) {
	facts.OS = runtime.GOOS
	facts.Architecture = runtime.GOARCH
	facts.OSFamily = fc.getOSFamily(runtime.GOOS)
	facts.CPUCount = runtime.NumCPU()

	// Only set generic hostname if not already set or it's remote.
	// For local we still want facts.Hostname to be accurate.
	if facts.Hostname == "" {
		facts.Hostname = "localhost"
	}

	fc.logger.Debug("Collected local system facts via runtime", "os", facts.OS, "arch", facts.Architecture)
}

// collectRemoteFacts gathers facts from remote hosts via SSH/WinRM
func (fc *FactsCollector) collectRemoteFacts(ctx context.Context, facts *SystemFacts, conn connector.Connection) (*SystemFacts, error) {
	// Try to detect OS family first
	osFamily, err := fc.detectOSFamily(ctx, conn)
	if err != nil {
		fc.logger.Warn("Failed to detect OS family, assuming Linux", "error", err)
		osFamily = "Linux"
	}
	facts.OSFamily = osFamily

	// Gather facts based on OS family
	switch strings.ToLower(osFamily) {
	case "linux":
		return fc.collectLinuxFacts(ctx, facts, conn)
	case "windows":
		return fc.collectWindowsFacts(ctx, facts, conn)
	case "darwin":
		return fc.collectDarwinFacts(ctx, facts, conn)
	default:
		fc.logger.Warn("Unknown OS family, using basic facts", "os_family", osFamily)
		return facts, nil
	}
}

// detectOSFamily tries to determine the OS family
func (fc *FactsCollector) detectOSFamily(ctx context.Context, conn connector.Connection) (string, error) {
	// Try uname first (works on Linux, macOS, some Unix)
	result, err := conn.ExecuteCommand(ctx, "uname -s")
	if err == nil && result.ExitCode == 0 {
		osName := strings.TrimSpace(result.Stdout)
		switch strings.ToLower(osName) {
		case "linux":
			return "Linux", nil
		case "darwin":
			return "Darwin", nil
		case "freebsd", "openbsd", "netbsd":
			return "Unix", nil
		}
	}

	// Try Windows detection
	result, err = conn.ExecuteCommand(ctx, "ver")
	if err == nil && result.ExitCode == 0 {
		if strings.Contains(strings.ToLower(result.Stdout), "windows") {
			return "Windows", nil
		}
	}

	return "Unknown", nil
}

// collectLinuxFacts gathers facts specific to Linux systems
func (fc *FactsCollector) collectLinuxFacts(ctx context.Context, facts *SystemFacts, conn connector.Connection) (*SystemFacts, error) {
	// Get hostname
	if result, err := conn.ExecuteCommand(ctx, "hostname"); err == nil {
		facts.Hostname = strings.TrimSpace(result.Stdout)
	}

	// Get OS and version from /etc/os-release
	if result, err := conn.ExecuteCommand(ctx, "cat /etc/os-release"); err == nil {
		fc.parseOSRelease(strings.TrimSpace(result.Stdout), facts)
	}

	// Get kernel version
	if result, err := conn.ExecuteCommand(ctx, "uname -r"); err == nil {
		facts.Kernel = strings.TrimSpace(result.Stdout)
	}

	// Get architecture
	if result, err := conn.ExecuteCommand(ctx, "uname -m"); err == nil {
		facts.Architecture = strings.TrimSpace(result.Stdout)
	}

	// Get CPU count
	if result, err := conn.ExecuteCommand(ctx, "nproc"); err == nil {
		if cpuCount := fc.parseInt(strings.TrimSpace(result.Stdout)); cpuCount > 0 {
			facts.CPUCount = cpuCount
		}
	}

	// Get memory info
	if result, err := conn.ExecuteCommand(ctx, "free -h | grep '^Mem:' | awk '{print $2}'"); err == nil {
		facts.MemoryTotal = strings.TrimSpace(result.Stdout)
	}

	// Get disk info
	if result, err := conn.ExecuteCommand(ctx, "df -h / | tail -1 | awk '{print $2}'"); err == nil {
		facts.DiskTotal = strings.TrimSpace(result.Stdout)
	}

	// Get IP address
	if result, err := conn.ExecuteCommand(ctx, "hostname -I | awk '{print $1}'"); err == nil {
		facts.IPAddress = strings.TrimSpace(result.Stdout)
	}

	fc.logger.Debug("Collected Linux system facts", "hostname", facts.Hostname, "distro", facts.Distribution)
	return facts, nil
}

// collectWindowsFacts gathers facts specific to Windows systems
func (fc *FactsCollector) collectWindowsFacts(ctx context.Context, facts *SystemFacts, conn connector.Connection) (*SystemFacts, error) {
	facts.OS = "Windows"

	// Get hostname
	if result, err := conn.ExecuteCommand(ctx, "hostname"); err == nil {
		facts.Hostname = strings.TrimSpace(result.Stdout)
	}

	// Get Windows version (try to get something more detailed than just ver)
	if result, err := conn.ExecuteCommand(ctx, "(Get-WmiObject -Class Win32_OperatingSystem).Caption"); err == nil && result.ExitCode == 0 {
		facts.OSVersion = strings.TrimSpace(result.Stdout)
	} else if result, err := conn.ExecuteCommand(ctx, "ver"); err == nil {
		facts.OSVersion = strings.TrimSpace(result.Stdout)
	}

	// Get architecture
	if result, err := conn.ExecuteCommand(ctx, "$env:PROCESSOR_ARCHITECTURE"); err == nil {
		facts.Architecture = strings.TrimSpace(result.Stdout)
	} else if result, err := conn.ExecuteCommand(ctx, "echo %PROCESSOR_ARCHITECTURE%"); err == nil {
		facts.Architecture = strings.TrimSpace(result.Stdout)
	}

	// Get CPU count
	if result, err := conn.ExecuteCommand(ctx, "$env:NUMBER_OF_PROCESSORS"); err == nil {
		if cpuCount := fc.parseInt(strings.TrimSpace(result.Stdout)); cpuCount > 0 {
			facts.CPUCount = cpuCount
		}
	} else if result, err := conn.ExecuteCommand(ctx, "echo %NUMBER_OF_PROCESSORS%"); err == nil {
		if cpuCount := fc.parseInt(strings.TrimSpace(result.Stdout)); cpuCount > 0 {
			facts.CPUCount = cpuCount
		}
	}

	// Get memory info using PowerShell
	if result, err := conn.ExecuteCommand(ctx, "([Math]::Round((Get-CimInstance Win32_PhysicalMemory | Measure-Object -Property Capacity -Sum).Sum / 1GB, 2).ToString() + ' GB')"); err == nil && result.ExitCode == 0 {
		facts.MemoryTotal = strings.TrimSpace(result.Stdout)
	}

	// Get disk info using PowerShell
	if result, err := conn.ExecuteCommand(ctx, "([Math]::Round((Get-PSDrive C).Used / 1GB, 2).ToString() + ' / ' + [Math]::Round((Get-PSDrive C).Used + (Get-PSDrive C).Free / 1GB, 2).ToString() + ' GB')"); err == nil && result.ExitCode == 0 {
		// Just want the total for now to match MemoryTotal's style
		if result, err := conn.ExecuteCommand(ctx, "([Math]::Round(((Get-PSDrive C).Used + (Get-PSDrive C).Free) / 1GB, 2).ToString() + ' GB')"); err == nil {
			facts.DiskTotal = strings.TrimSpace(result.Stdout)
		}
	}

	fc.logger.Debug("Collected Windows system facts", "hostname", facts.Hostname, "os_version", facts.OSVersion)
	return facts, nil
}

// collectDarwinFacts gathers facts specific to macOS systems
func (fc *FactsCollector) collectDarwinFacts(ctx context.Context, facts *SystemFacts, conn connector.Connection) (*SystemFacts, error) {
	facts.OS = "Darwin"

	// Get hostname
	if result, err := conn.ExecuteCommand(ctx, "hostname"); err == nil {
		facts.Hostname = strings.TrimSpace(result.Stdout)
	}

	// Get macOS version
	if result, err := conn.ExecuteCommand(ctx, "sw_vers -productVersion"); err == nil {
		facts.OSVersion = strings.TrimSpace(result.Stdout)
	}

	// Get architecture
	if result, err := conn.ExecuteCommand(ctx, "uname -m"); err == nil {
		facts.Architecture = strings.TrimSpace(result.Stdout)
	}

	// Get CPU count
	if result, err := conn.ExecuteCommand(ctx, "sysctl -n hw.ncpu"); err == nil {
		if cpuCount := fc.parseInt(strings.TrimSpace(result.Stdout)); cpuCount > 0 {
			facts.CPUCount = cpuCount
		}
	}

	fc.logger.Debug("Collected Darwin system facts", "hostname", facts.Hostname)
	return facts, nil
}

// parseOSRelease parses /etc/os-release content
func (fc *FactsCollector) parseOSRelease(content string, facts *SystemFacts) {
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.Trim(parts[0], `"`)
		value := strings.Trim(parts[1], `"`)

		switch key {
		case "ID":
			facts.Distribution = value
		case "VERSION_ID":
			facts.DistributionVersion = value
		case "PRETTY_NAME":
			facts.OSVersion = value
		}
	}
}

// getOSFamily maps GOOS to OS family
func (fc *FactsCollector) getOSFamily(goos string) string {
	switch strings.ToLower(goos) {
	case "linux":
		return "Linux"
	case "darwin":
		return "Darwin"
	case "windows":
		return "Windows"
	default:
		return "Unix"
	}
}

// parseInt safely parses a string to int
func (fc *FactsCollector) parseInt(s string) int {
	val, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return val
}
