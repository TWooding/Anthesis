package executor

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/winrm"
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

// DateTimeFacts holds UTC timestamps captured once during fact gathering.
type DateTimeFacts struct {
	ISO8601           string `json:"iso8601"`
	ISO8601BasicShort string `json:"iso8601_basic_short"`
	Epoch             int64  `json:"epoch"`
	Date              string `json:"date"`
	Time              string `json:"time"`
}

func newDateTimeFacts(now time.Time) DateTimeFacts {
	utc := now.UTC()
	return DateTimeFacts{
		ISO8601:           utc.Format(time.RFC3339),
		ISO8601BasicShort: utc.Format("20060102T150405"),
		Epoch:             utc.Unix(),
		Date:              utc.Format("2006-01-02"),
		Time:              utc.Format("15:04:05"),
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
	InventoryHostname string            `json:"inventory_hostname"`
	ConnectionType    string            `json:"connection_type"`
	User              string            `json:"user"`
	Tags              map[string]string `json:"tags"`
	DateTime          DateTimeFacts     `json:"date_time"`
}

// ToMap converts SystemFacts to a map[string]any without JSON reflection.
// Tags and date_time become nested maps (facts.tags.<key>,
// facts.date_time.<field>); tags is never nil so a missing tag is reported as
// an unknown key rather than a type error.
func (f *SystemFacts) ToMap() map[string]any {
	tags := make(map[string]any, len(f.Tags))
	for k, v := range f.Tags {
		tags[k] = v
	}

	dateTime := map[string]any{
		"iso8601":             f.DateTime.ISO8601,
		"iso8601_basic_short": f.DateTime.ISO8601BasicShort,
		"epoch":               f.DateTime.Epoch,
		"date":                f.DateTime.Date,
		"time":                f.DateTime.Time,
	}

	return map[string]any{
		"tags":                 tags,
		"date_time":            dateTime,
		"hostname":             f.Hostname,
		"os":                   f.OS,
		"os_family":            f.OSFamily,
		"os_version":           f.OSVersion,
		"architecture":         f.Architecture,
		"kernel":               f.Kernel,
		"distribution":         f.Distribution,
		"distribution_version": f.DistributionVersion,
		"ip_address":           f.IPAddress,
		"mac_address":          f.MACAddress,
		"cpu_count":            f.CPUCount,
		"memory_total":         f.MemoryTotal,
		"disk_total":           f.DiskTotal,
		"inventory_hostname":   f.InventoryHostname,
		"connection_type":      f.ConnectionType,
		"user":                 f.User,
	}
}

// CollectFacts gathers system facts from the given host
func (fc *FactsCollector) CollectFacts(ctx context.Context, host *inventory.Host, conn connector.Connection) (*SystemFacts, error) {
	facts := &SystemFacts{
		InventoryHostname: host.ID,
		ConnectionType:    string(connector.ConnectionType(host.ConnectorType)),
		User:              host.User,
		Tags:              maps.Clone(host.Tags),
		DateTime:          newDateTimeFacts(time.Now()),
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
	script := `
echo "###FACTS_START###"
echo "OS=$(uname -s 2>/dev/null)"
echo "HOSTNAME=$(hostname 2>/dev/null)"
echo "KERNEL=$(uname -r 2>/dev/null)"
echo "ARCH=$(uname -m 2>/dev/null)"
echo "NPROC=$(nproc 2>/dev/null)"
echo "MEM=$(free -h 2>/dev/null | grep '^Mem:' | awk '{print $2}')"
echo "DISK=$(df -h / 2>/dev/null | tail -1 | awk '{print $2}')"
echo "IP=$(hostname -I 2>/dev/null | awk '{print $1}')"
echo "###OS_RELEASE###"
cat /etc/os-release 2>/dev/null
`
	result, err := conn.ExecuteCommand(ctx, script)
	if err == nil && result.ExitCode == 0 {
		out := result.Stdout
		lines := strings.Split(out, "\n")
		osReleaseStarted := false
		var osReleaseContent strings.Builder

		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "###FACTS_START###" {
				continue
			}
			if line == "###OS_RELEASE###" {
				osReleaseStarted = true
				continue
			}

			if osReleaseStarted {
				fmt.Fprintln(&osReleaseContent, line)
				continue
			}

			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				key, val := parts[0], parts[1]
				switch key {
				case "OS":
					facts.OS = val
				case "HOSTNAME":
					facts.Hostname = val
				case "KERNEL":
					facts.Kernel = val
				case "ARCH":
					facts.Architecture = val
				case "NPROC":
					if cpuCount := fc.parseInt(val); cpuCount > 0 {
						facts.CPUCount = cpuCount
					}
				case "MEM":
					facts.MemoryTotal = val
				case "DISK":
					facts.DiskTotal = val
				case "IP":
					facts.IPAddress = val
				}
			}
		}
		if osReleaseContent.Len() > 0 {
			fc.parseOSRelease(osReleaseContent.String(), facts)
		}
	}

	fc.logger.Debug("Collected Linux system facts", "hostname", facts.Hostname, "distro", facts.Distribution)
	return facts, nil
}

// collectWindowsFacts gathers facts specific to Windows systems
func encodeFactsPowerShell(script string) string {
	wrapped := "$ProgressPreference = 'SilentlyContinue'; " + script
	u16 := utf16.Encode([]rune(wrapped))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return "powershell -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(buf)
}

// collectWindowsFacts gathers facts specific to Windows systems.
// Notice `facts.OS` is standardized to `"Windows"` (matching documented
// `when: "facts.os == 'Windows'"` just like `"Linux"` and `"Darwin"`), while
// the full OS edition/caption is stored in `facts.OSVersion`.
func (fc *FactsCollector) collectWindowsFacts(ctx context.Context, facts *SystemFacts, conn connector.Connection) (*SystemFacts, error) {
	facts.OS = "Windows"
	facts.OSFamily = "Windows"

	script := `
$osVersionInfo = Get-CimInstance Win32_OperatingSystem -ErrorAction SilentlyContinue
$hostname = hostname
$osVersion = if ($osVersionInfo -and $osVersionInfo.Caption) { [string]$osVersionInfo.Caption } else { [string](cmd /c ver) }
$arch = $env:PROCESSOR_ARCHITECTURE
$nproc = $env:NUMBER_OF_PROCESSORS
$mem = [Math]::Round((Get-CimInstance Win32_PhysicalMemory -ErrorAction SilentlyContinue | Measure-Object -Property Capacity -Sum).Sum / 1GB, 2).ToString() + ' GB'
$disk = [Math]::Round(((Get-PSDrive C -ErrorAction SilentlyContinue).Used + (Get-PSDrive C -ErrorAction SilentlyContinue).Free) / 1GB, 2).ToString() + ' GB'
$ip = (Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress -notlike '127.*' -and $_.IPAddress -notlike '169.254.*' } | Select-Object -First 1 -ExpandProperty IPAddress)

Write-Output "OS=Windows"
Write-Output "HOSTNAME=$($hostname.Trim())"
Write-Output "OS_VERSION=$($osVersion.Trim())"
Write-Output "ARCH=$arch"
Write-Output "NPROC=$nproc"
Write-Output "MEM=$mem"
Write-Output "DISK=$disk"
Write-Output "IP=$ip"
`
	cmdToRun := script
	if _, isWinRM := conn.(*winrm.Connection); isWinRM {
		cmdToRun = encodeFactsPowerShell(script)
	}

	result, err := conn.ExecuteCommand(ctx, cmdToRun)
	if err == nil && result.ExitCode == 0 {
		out := result.Stdout
		lines := strings.Split(out, "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				key, val := parts[0], strings.TrimSpace(parts[1])
				switch key {
				case "OS":
					if val != "" {
						facts.OS = val
					}
				case "HOSTNAME":
					facts.Hostname = val
				case "OS_VERSION":
					facts.OSVersion = val
				case "ARCH":
					facts.Architecture = val
				case "NPROC":
					if cpuCount := fc.parseInt(val); cpuCount > 0 {
						facts.CPUCount = cpuCount
					}
				case "MEM":
					facts.MemoryTotal = val
				case "DISK":
					facts.DiskTotal = val
				case "IP":
					if val != "" {
						facts.IPAddress = val
					}
				}
			}
		}
	} else {
		// Fallback to pure cmd.exe commands if PowerShell fails
		if res, hErr := conn.ExecuteCommand(ctx, "hostname"); hErr == nil && res.ExitCode == 0 {
			facts.Hostname = strings.TrimSpace(res.Stdout)
		}
		if res, vErr := conn.ExecuteCommand(ctx, "ver"); vErr == nil && res.ExitCode == 0 {
			facts.OSVersion = strings.TrimSpace(res.Stdout)
		}
	}

	fc.logger.Debug("Collected Windows system facts", "hostname", facts.Hostname, "os", facts.OS, "os_version", facts.OSVersion)
	return facts, nil
}

// collectDarwinFacts gathers facts specific to macOS systems
func (fc *FactsCollector) collectDarwinFacts(ctx context.Context, facts *SystemFacts, conn connector.Connection) (*SystemFacts, error) {

	script := `
echo "OS=Darwin"
echo "HOSTNAME=$(hostname 2>/dev/null)"
echo "OS_VERSION=$(sw_vers -productVersion 2>/dev/null)"
echo "ARCH=$(uname -m 2>/dev/null)"
echo "NPROC=$(sysctl -n hw.ncpu 2>/dev/null)"
`
	result, err := conn.ExecuteCommand(ctx, script)
	if err == nil && result.ExitCode == 0 {
		out := result.Stdout
		lines := strings.Split(out, "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				key, val := parts[0], parts[1]
				switch key {
				case "OS":
					facts.OS = val
				case "HOSTNAME":
					facts.Hostname = val
				case "OS_VERSION":
					facts.OSVersion = val
				case "ARCH":
					facts.Architecture = val
				case "NPROC":
					if cpuCount := fc.parseInt(val); cpuCount > 0 {
						facts.CPUCount = cpuCount
					}
				}
			}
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
