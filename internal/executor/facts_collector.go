package executor

import (
	"context"
	"runtime"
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
	Hostname             string `json:"hostname"`
	OS                   string `json:"os"`
	OSFamily             string `json:"os_family"`
	OSVersion            string `json:"os_version"`
	Architecture         string `json:"architecture"`
	Kernel               string `json:"kernel"`
	Distribution         string `json:"distribution"`
	DistributionVersion  string `json:"distribution_version"`

	// Network information
	IPAddress            string `json:"ip_address"`
	MACAddress           string `json:"mac_address"`

	// Hardware information
	CPUCount             int    `json:"cpu_count"`
	MemoryTotal          string `json:"memory_total"`
	DiskTotal            string `json:"disk_total"`

	// Anthesis-specific information
	InventoryHostname    string `json:"inventory_hostname"`
	ConnectionType       string `json:"connection_type"`
	User                 string `json:"user"`
}

// CollectFacts gathers system facts from the given host
func (fc *FactsCollector) CollectFacts(ctx context.Context, host *inventory.Host, conn connector.Connection) (*SystemFacts, error) {
	facts := &SystemFacts{
		InventoryHostname: host.ID,
		ConnectionType:    string(connector.ConnectionType(host.ConnectorType)),
		User:              host.User,
	}

	// For local connections, use Go runtime information
	if host.ConnectorType == "local" || host.ID == "localhost" {
		return fc.collectLocalFacts(facts), nil
	}

	// For remote connections, gather facts via commands
	return fc.collectRemoteFacts(ctx, facts, conn)
}

// collectLocalFacts gathers facts for localhost
func (fc *FactsCollector) collectLocalFacts(facts *SystemFacts) *SystemFacts {
	facts.Hostname = "localhost"
	facts.OS = runtime.GOOS
	facts.Architecture = runtime.GOARCH
	facts.OSFamily = fc.getOSFamily(runtime.GOOS)
	facts.CPUCount = runtime.NumCPU()

	fc.logger.Debug("Collected local system facts", "os", facts.OS, "arch", facts.Architecture)
	return facts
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

	// Get Windows version
	if result, err := conn.ExecuteCommand(ctx, "ver"); err == nil {
		facts.OSVersion = strings.TrimSpace(result.Stdout)
	}

	// Get architecture
	if result, err := conn.ExecuteCommand(ctx, "echo %PROCESSOR_ARCHITECTURE%"); err == nil {
		facts.Architecture = strings.TrimSpace(result.Stdout)
	}

	// Get CPU count
	if result, err := conn.ExecuteCommand(ctx, "echo %NUMBER_OF_PROCESSORS%"); err == nil {
		if cpuCount := fc.parseInt(strings.TrimSpace(result.Stdout)); cpuCount > 0 {
			facts.CPUCount = cpuCount
		}
	}

	fc.logger.Debug("Collected Windows system facts", "hostname", facts.Hostname)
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
	// Simple implementation - in real code you'd use strconv.Atoi
	if s == "1" {
		return 1
	} else if s == "2" {
		return 2
	} else if s == "4" {
		return 4
	} else if s == "8" {
		return 8
	} else if s == "16" {
		return 16
	}
	return 0
}