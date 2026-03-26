package module

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// CronModule handles cron job scheduling across platforms
type CronModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// CronConfig represents cron job configuration
type CronConfig struct {
	Name     string `yaml:"name" json:"name"`
	State    string `yaml:"state,omitempty" json:"state,omitempty"` // present, absent
	User     string `yaml:"user,omitempty" json:"user,omitempty"`
	Schedule string `yaml:"schedule,omitempty" json:"schedule,omitempty"` // 5-field cron or char
	Minute   string `yaml:"minute,omitempty" json:"minute,omitempty"`
	Hour     string `yaml:"hour,omitempty" json:"hour,omitempty"`
	Day      string `yaml:"day,omitempty" json:"day,omitempty"`
	Month    string `yaml:"month,omitempty" json:"month,omitempty"`
	Weekday  string `yaml:"weekday,omitempty" json:"weekday,omitempty"`
	Job      string `yaml:"job,omitempty" json:"job,omitempty"`
}

const cronMarker = "# anthesis-cron-name="

// NewCronModule creates a new CronModule
func NewCronModule(connManager connector.Manager, logger logger.Logger) *CronModule {
	return &CronModule{connManager: connManager, logger: logger}
}

func (c *CronModule) Name() string {
	return "cron"
}

func (c *CronModule) Version() string {
	return "1.0.0"
}

func (c *CronModule) Validate(config any) error {
	cfg, err := c.parseConfig(config)
	if err != nil {
		return err
	}

	if cfg.Name == "" {
		return fmt.Errorf("cron name is required")
	}

	if cfg.State != "present" && cfg.State != "absent" {
		return fmt.Errorf("state must be one of: present, absent")
	}

	if cfg.State == "present" {
		if strings.TrimSpace(cfg.Job) == "" {
			return fmt.Errorf("cron job is required for state present")
		}

		if cfg.Schedule == "" {
			if cfg.Minute == "" || cfg.Hour == "" || cfg.Day == "" || cfg.Month == "" || cfg.Weekday == "" {
				return fmt.Errorf("cron schedule must include minute, hour, day, month, and weekday when schedule is omitted")
			}
		} else {
			parts := strings.Fields(cfg.Schedule)
			if len(parts) != 5 {
				return fmt.Errorf("schedule must be 5 fields like a cron expression")
			}
		}
	}

	return nil
}

func (c *CronModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfg, err := c.parseConfig(config)
	if err != nil {
		return nil, err
	}

	configMap, _ := config.(map[string]interface{})
	hostID, hostExists := configMap["_host"].(string)
	targetOS := getTargetOS(configMap)

	isRemote := hostExists && hostID != "localhost"
	isWindows := strings.Contains(strings.ToLower(targetOS), "windows")

	currentExists, currentEntry, err := c.getCronState(ctx, cfg, isRemote, hostID, isWindows)
	if err != nil {
		return nil, err
	}

	wantEntry := ""
	if cfg.State == "present" {
		wantEntry = c.buildCronLine(cfg)
	}

	willChange := false
	changes := []string{}

	if cfg.State == "present" {
		if !currentExists {
			willChange = true
			changes = append(changes, fmt.Sprintf("Create cron job %s", cfg.Name))
		} else if currentEntry != wantEntry {
			willChange = true
			changes = append(changes, fmt.Sprintf("Update cron job %s", cfg.Name))
		} else {
			changes = append(changes, fmt.Sprintf("Cron job %s already in desired state", cfg.Name))
		}
	} else {
		if currentExists {
			willChange = true
			changes = append(changes, fmt.Sprintf("Remove cron job %s", cfg.Name))
		} else {
			changes = append(changes, fmt.Sprintf("Cron job %s is absent", cfg.Name))
		}
	}

	return &PlanResult{WillChange: willChange, Changes: changes, Details: map[string]interface{}{"name": cfg.Name, "state": cfg.State, "current": currentEntry, "desired": wantEntry}}, nil
}

func (c *CronModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := c.parseConfig(config)
	if err != nil {
		return nil, err
	}

	configMap, _ := config.(map[string]interface{})
	hostID, hostExists := configMap["_host"].(string)
	targetOS := getTargetOS(configMap)

	isRemote := hostExists && hostID != "localhost"
	isWindows := strings.Contains(strings.ToLower(targetOS), "windows")

	currentExists, currentEntry, err := c.getCronState(ctx, cfg, isRemote, hostID, isWindows)
	if err != nil {
		return nil, err
	}

	changed := false
	messages := []string{}

	if cfg.State == "present" {
		wantEntry := c.buildCronLine(cfg)
		if !currentExists {
			if err := c.configureCron(ctx, isRemote, hostID, cfg.User, cfg.Name, wantEntry); err != nil {
				return nil, err
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Created cron job %s", cfg.Name))
		} else if currentEntry != wantEntry {
			if err := c.configureCron(ctx, isRemote, hostID, cfg.User, cfg.Name, wantEntry); err != nil {
				return nil, err
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Updated cron job %s", cfg.Name))
		} else {
			messages = append(messages, fmt.Sprintf("Cron job %s already present", cfg.Name))
		}
	} else {
		if currentExists {
			if isWindows {
				if err := c.removeWindowsTask(ctx, isRemote, hostID, cfg.Name); err != nil {
					return nil, err
				}
			} else {
				if err := c.removeUnixCronEntry(ctx, isRemote, hostID, cfg.User, cfg.Name); err != nil {
					return nil, err
				}
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Removed cron job %s", cfg.Name))
		} else {
			messages = append(messages, fmt.Sprintf("Cron job %s already absent", cfg.Name))
		}
	}

	message := "No changes required"
	if len(messages) > 0 {
		message = strings.Join(messages, "; ")
	}

	return &ApplyResult{Changed: changed, Message: message, Changes: messages, Details: map[string]interface{}{"name": cfg.Name, "state": cfg.State}}, nil
}

func (c *CronModule) parseConfig(config any) (*CronConfig, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	cfg := &CronConfig{State: "present"}

	if name, ok := configMap["name"].(string); ok {
		cfg.Name = strings.TrimSpace(name)
	}
	if state, ok := configMap["state"].(string); ok {
		cfg.State = strings.ToLower(strings.TrimSpace(state))
	}
	if user, ok := configMap["user"].(string); ok {
		cfg.User = strings.TrimSpace(user)
	}
	if schedule, ok := configMap["schedule"].(string); ok {
		cfg.Schedule = strings.TrimSpace(schedule)
	}
	if minute, ok := configMap["minute"].(string); ok {
		cfg.Minute = strings.TrimSpace(minute)
	}
	if hour, ok := configMap["hour"].(string); ok {
		cfg.Hour = strings.TrimSpace(hour)
	}
	if day, ok := configMap["day"].(string); ok {
		cfg.Day = strings.TrimSpace(day)
	}
	if month, ok := configMap["month"].(string); ok {
		cfg.Month = strings.TrimSpace(month)
	}
	if weekday, ok := configMap["weekday"].(string); ok {
		cfg.Weekday = strings.TrimSpace(weekday)
	}
	if job, ok := configMap["job"].(string); ok {
		cfg.Job = strings.TrimSpace(job)
	}

	return cfg, nil
}

func (c *CronModule) buildCronLine(cfg *CronConfig) string {
	schedule := strings.TrimSpace(cfg.Schedule)
	if schedule == "" {
		if cfg.Minute == "" {
			cfg.Minute = "*"
		}
		if cfg.Hour == "" {
			cfg.Hour = "*"
		}
		if cfg.Day == "" {
			cfg.Day = "*"
		}
		if cfg.Month == "" {
			cfg.Month = "*"
		}
		if cfg.Weekday == "" {
			cfg.Weekday = "*"
		}
		schedule = fmt.Sprintf("%s %s %s %s %s", cfg.Minute, cfg.Hour, cfg.Day, cfg.Month, cfg.Weekday)
	}

	return fmt.Sprintf("%s %s %s%s", schedule, cfg.Job, " ", cronMarker+cfg.Name)
}

func (c *CronModule) getCronState(ctx context.Context, cfg *CronConfig, isRemote bool, hostID string, isWindows bool) (bool, string, error) {
	if isWindows {
		return c.fetchWindowsTask(ctx, isRemote, hostID, cfg.Name)
	}
	return c.fetchUnixCronEntry(ctx, isRemote, hostID, cfg.User, cfg.Name)
}

func (c *CronModule) fetchUnixCronEntry(ctx context.Context, isRemote bool, hostID, user, name string) (bool, string, error) {
	cmd := "crontab -l 2>/dev/null || true"
	if user != "" {
		cmd = fmt.Sprintf("crontab -l -u %s 2>/dev/null || true", escapeShellArg(user))
	}

	output, err := runCommand(ctx, isRemote, hostID, cmd, c.connManager)
	if err != nil {
		return false, "", err
	}

	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.Contains(trim, cronMarker+name) {
			return true, trim, nil
		}
	}

	return false, "", nil
}

func (c *CronModule) removeUnixCronEntry(ctx context.Context, isRemote bool, hostID, user, name string) error {
	cmd := "crontab -l 2>/dev/null || true"
	if user != "" {
		cmd = fmt.Sprintf("crontab -l -u %s 2>/dev/null || true", escapeShellArg(user))
	}

	output, err := runCommand(ctx, isRemote, hostID, cmd, c.connManager)
	if err != nil {
		return err
	}

	keep := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if strings.Contains(line, cronMarker+name) {
			continue
		}
		keep = append(keep, line)
	}

	newCrontab := strings.Join(keep, "\n")
	writeCmd := fmt.Sprintf("echo '%s' | crontab -%s", escapeSingleQuotes(newCrontab), userFlag(user))
	_, err = runCommand(ctx, isRemote, hostID, writeCmd, c.connManager)
	return err
}

func (c *CronModule) configureCron(ctx context.Context, isRemote bool, hostID, user, name, entry string) error {
	cmd := "crontab -l 2>/dev/null || true"
	if user != "" {
		cmd = fmt.Sprintf("crontab -l -u %s 2>/dev/null || true", escapeShellArg(user))
	}

	output, err := runCommand(ctx, isRemote, hostID, cmd, c.connManager)
	if err != nil {
		return err
	}

	filtered := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if strings.Contains(line, cronMarker+name) {
			continue
		}
		filtered = append(filtered, line)
	}

	filtered = append(filtered, entry)
	newCrontab := strings.Join(filtered, "\n")
	writeCmd := fmt.Sprintf("echo '%s' | crontab -%s", escapeSingleQuotes(newCrontab), userFlag(user))
	_, err = runCommand(ctx, isRemote, hostID, writeCmd, c.connManager)
	return err
}

func (c *CronModule) fetchWindowsTask(ctx context.Context, isRemote bool, hostID, name string) (bool, string, error) {
	cmd := fmt.Sprintf("schtasks /Query /TN %s /FO LIST /V", escapeShellArg(name))
	output, err := runCommand(ctx, isRemote, hostID, cmd, c.connManager)
	if err != nil {
		if strings.Contains(strings.ToLower(output), "cannot find the file specified") || strings.Contains(strings.ToLower(output), "does not exist") {
			return false, "", nil
		}
		return false, "", err
	}
	return true, output, nil
}

func (c *CronModule) removeWindowsTask(ctx context.Context, isRemote bool, hostID, name string) error {
	cmd := fmt.Sprintf("schtasks /Delete /TN %s /F", escapeShellArg(name))
	_, err := runCommand(ctx, isRemote, hostID, cmd, c.connManager)
	return err
}

func runCommand(ctx context.Context, isRemote bool, hostID, cmd string, connManager connector.Manager) (string, error) {
	if isRemote {
		if connManager == nil {
			return "", fmt.Errorf("connection manager is not initialized")
		}
		conn, err := connManager.GetConnection(hostID)
		if err != nil {
			return "", fmt.Errorf("failed to get connection: %w", err)
		}
		result, err := conn.ExecuteCommand(ctx, cmd)
		if err != nil {
			return "", err
		}
		return result.Stdout, nil
	}

	var execCmd *exec.Cmd
	if strings.EqualFold(runtime.GOOS, "windows") {
		execCmd = exec.CommandContext(ctx, "cmd", "/C", cmd)
	} else {
		execCmd = exec.CommandContext(ctx, "sh", "-c", cmd)
	}
	out, err := execCmd.CombinedOutput()
	if err != nil {
		// Non-zero exit may be normal for missing crontab; we still return output.
		return string(out), nil
	}
	return string(out), nil
}

func userFlag(user string) string {
	if user == "" {
		return ""
	}
	return fmt.Sprintf(" -u %s", escapeShellArg(user))
}

func escapeSingleQuotes(input string) string {
	return strings.ReplaceAll(input, "'", "'\\''")
}
