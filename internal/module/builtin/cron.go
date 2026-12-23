package builtin

import (
	"context"
	"encoding/base64"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
	module "github.com/twooding/anthesis/internal/module"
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

func (c *CronModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"name", "state", "user", "schedule", "minute", "hour", "day", "month", "weekday", "job"},
	}
}

func (c *CronModule) Validate(config any) error {
	cfgMap, err := module.ValidateConfigMap("cron", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("cron", cfgMap, c.ConfigSchema()); err != nil {
		return err
	}

	cfg, err := c.parseConfig(cfgMap)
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

func (c *CronModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := c.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, c.connManager, c.logger)
	if err != nil {
		return nil, err
	}

	isWindows := strings.Contains(strings.ToLower(hostCtx.OSFamily), "windows")

	if cfg.State == "present" && isWindows {
		// Refuse schedules schtasks cannot represent so Plan fails the same
		// way Apply does, instead of promising a change Apply cannot make.
		if _, ok := windowsScheduleFromCron(cfg); !ok {
			return nil, errWindowsScheduleUnrepresentable(cfg.Name)
		}
	}

	currentExists, currentEntry, err := c.getCronState(ctx, cfg, hostCtx.IsRemote, hostCtx.HostID, isWindows, hostCtx.Escalation.Password)
	if err != nil {
		// Reading state can require privileges whose password only exists at
		// apply time (the executor plans without host credentials). Assume
		// the job is in the opposite of the desired state so Plan reports
		// the change Apply will verify, instead of failing a plan that
		// apply can satisfy.
		c.logger.Debug("Failed to read cron state during planning", "name", cfg.Name, "error", err)
		currentExists = cfg.State != "present"
		currentEntry = ""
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

	return &module.PlanResult{WillChange: willChange, Changes: changes, Details: map[string]any{"name": cfg.Name, "state": cfg.State, "current": currentEntry, "desired": wantEntry}}, nil
}

func (c *CronModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := c.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, c.connManager, c.logger)
	if err != nil {
		return nil, err
	}

	isWindows := strings.Contains(strings.ToLower(hostCtx.OSFamily), "windows")

	currentExists, currentEntry, err := c.getCronState(ctx, cfg, hostCtx.IsRemote, hostCtx.HostID, isWindows, hostCtx.Escalation.Password)
	if err != nil {
		return nil, err
	}

	changed := false
	messages := []string{}

	if cfg.State == "present" {
		if isWindows {
			// schtasks has no compare-and-update: /Create /F replaces the
			// task, and its verbose query output cannot be compared with
			// the desired cron line — Plan always reports an update for an
			// existing task, so Apply rewrites it and reports the same.
			if err := c.applyWindowsTask(ctx, hostCtx.IsRemote, hostCtx.HostID, cfg); err != nil {
				return nil, err
			}
			changed = true
			if !currentExists {
				messages = append(messages, fmt.Sprintf("Created scheduled task %s", cfg.Name))
			} else {
				messages = append(messages, fmt.Sprintf("Updated scheduled task %s", cfg.Name))
			}
		} else {
			wantEntry := c.buildCronLine(cfg)
			if !currentExists {
				if err := c.configureCron(ctx, hostCtx.IsRemote, hostCtx.HostID, cfg.User, cfg.Name, wantEntry, hostCtx.Escalation.Password); err != nil {
					return nil, err
				}
				changed = true
				messages = append(messages, fmt.Sprintf("Created cron job %s", cfg.Name))
			} else if currentEntry != wantEntry {
				if err := c.configureCron(ctx, hostCtx.IsRemote, hostCtx.HostID, cfg.User, cfg.Name, wantEntry, hostCtx.Escalation.Password); err != nil {
					return nil, err
				}
				changed = true
				messages = append(messages, fmt.Sprintf("Updated cron job %s", cfg.Name))
			} else {
				messages = append(messages, fmt.Sprintf("Cron job %s already present", cfg.Name))
			}
		}
	} else {
		if currentExists {
			if isWindows {
				if err := c.removeWindowsTask(ctx, hostCtx.IsRemote, hostCtx.HostID, cfg.Name); err != nil {
					return nil, err
				}
			} else {
				if err := c.removeUnixCronEntry(ctx, hostCtx.IsRemote, hostCtx.HostID, cfg.User, cfg.Name, hostCtx.Escalation.Password); err != nil {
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

	return &module.ApplyResult{Changed: changed, Message: message, Changes: messages, Details: map[string]any{"name": cfg.Name, "state": cfg.State}}, nil
}
func (c *CronModule) parseConfig(cfgData any) (*CronConfig, error) {
	configMap, ok := cfgData.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", cfgData)
	}

	cfg := &CronConfig{State: "present"}

	var err error
	if cfg.Name, err = module.ParseOptionalStringField("cron", configMap, "name"); err != nil {
		return nil, err
	}
	if cfg.State, err = module.ParseOptionalStringField("cron", configMap, "state"); err != nil {
		return nil, err
	}
	if cfg.User, err = module.ParseOptionalStringField("cron", configMap, "user"); err != nil {
		return nil, err
	}
	if cfg.Schedule, err = module.ParseOptionalStringField("cron", configMap, "schedule"); err != nil {
		return nil, err
	}
	if cfg.Minute, err = module.ParseOptionalStringField("cron", configMap, "minute"); err != nil {
		return nil, err
	}
	if cfg.Hour, err = module.ParseOptionalStringField("cron", configMap, "hour"); err != nil {
		return nil, err
	}
	if cfg.Day, err = module.ParseOptionalStringField("cron", configMap, "day"); err != nil {
		return nil, err
	}
	if cfg.Month, err = module.ParseOptionalStringField("cron", configMap, "month"); err != nil {
		return nil, err
	}
	if cfg.Weekday, err = module.ParseOptionalStringField("cron", configMap, "weekday"); err != nil {
		return nil, err
	}
	if cfg.Job, err = module.ParseOptionalStringField("cron", configMap, "job"); err != nil {
		return nil, err
	}

	cfg.State = strings.ToLower(cfg.State)
	if cfg.State == "" {
		cfg.State = "present"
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

// getCronState reads the current cron entry (Unix) or scheduled task
// (Windows). sudoPassword backs the `crontab -u` privilege fallback; the
// executor plans without host credentials, so it is empty at plan time and
// the fallback can fail there even though apply succeeds with the password.
func (c *CronModule) getCronState(ctx context.Context, cfg *CronConfig, isRemote bool, hostID string, isWindows bool, sudoPassword string) (bool, string, error) {
	if isWindows {
		return c.fetchWindowsTask(ctx, isRemote, hostID, cfg.Name)
	}
	return c.fetchUnixCronEntry(ctx, isRemote, hostID, cfg.User, cfg.Name, sudoPassword)
}

// If the caller is already connected as the requested user, avoid using `crontab -u`.
// Many systems restrict `crontab -u` to root, even for the same user.
func (c *CronModule) effectiveUnixCrontabUser(isRemote bool, hostID, requestedUser string) string {
	requestedUser = strings.TrimSpace(requestedUser)
	if requestedUser == "" {
		return ""
	}
	if !isRemote || c.connManager == nil {
		return requestedUser
	}
	conn, err := c.connManager.GetConnection(hostID)
	if err != nil || conn == nil {
		return requestedUser
	}
	if strings.EqualFold(strings.TrimSpace(conn.User()), requestedUser) {
		return ""
	}
	return requestedUser
}

func (c *CronModule) hasExactCronMarker(line, name string) bool {
	trim := strings.TrimSpace(line)
	marker := cronMarker + name
	if !strings.Contains(trim, marker) {
		return false
	}
	idx := strings.Index(trim, marker)
	endPos := idx + len(marker)
	if endPos == len(trim) {
		return true
	}
	nextChar := trim[endPos]
	return nextChar == ' ' || nextChar == '\t'
}

func (c *CronModule) fetchUnixCronEntry(ctx context.Context, isRemote bool, hostID, user, name, hostPassword string) (bool, string, error) {
	user = c.effectiveUnixCrontabUser(isRemote, hostID, user)
	output, err := c.readUnixCrontab(ctx, isRemote, hostID, user, hostPassword)
	if err != nil {
		return false, "", err
	}

	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if c.hasExactCronMarker(trim, name) {
			return true, trim, nil
		}
	}

	return false, "", nil
}

func (c *CronModule) removeUnixCronEntry(ctx context.Context, isRemote bool, hostID, user, name, hostPassword string) error {
	user = c.effectiveUnixCrontabUser(isRemote, hostID, user)
	output, err := c.readUnixCrontab(ctx, isRemote, hostID, user, hostPassword)
	if err != nil {
		return err
	}

	keep := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if c.hasExactCronMarker(line, name) {
			continue
		}
		keep = append(keep, line)
	}

	newCrontab := strings.Join(keep, "\n")
	return c.writeUnixCrontab(ctx, isRemote, hostID, user, newCrontab, hostPassword)
}

func (c *CronModule) configureCron(ctx context.Context, isRemote bool, hostID, user, name, entry, hostPassword string) error {
	user = c.effectiveUnixCrontabUser(isRemote, hostID, user)
	output, err := c.readUnixCrontab(ctx, isRemote, hostID, user, hostPassword)
	if err != nil {
		return err
	}

	filtered := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if c.hasExactCronMarker(line, name) {
			continue
		}
		filtered = append(filtered, line)
	}

	filtered = append(filtered, entry)
	newCrontab := strings.Join(filtered, "\n")
	return c.writeUnixCrontab(ctx, isRemote, hostID, user, newCrontab, hostPassword)
}

func (c *CronModule) readUnixCrontab(ctx context.Context, isRemote bool, hostID, user, hostPassword string) (string, error) {
	cmd := "crontab -l"
	if user != "" {
		cmd = fmt.Sprintf("crontab -l -u %s", shellQuote(user))
	}

	result, err := runCommandResult(ctx, isRemote, hostID, cmd, c.connManager, nil)
	if err != nil {
		return "", err
	}

	if result.ExitCode == 0 {
		return result.Stdout, nil
	}

	output := strings.TrimSpace(result.Stderr + "\n" + result.Stdout)
	lower := strings.ToLower(output)
	if strings.Contains(lower, "no crontab for") {
		return "", nil
	}

	if user != "" && isRemote && isCrontabPrivilegeError(lower) {
		esc := connector.EscalationConfig{Method: "sudo", Password: hostPassword}
		escResult, escErr := runCommandResult(ctx, isRemote, hostID, cmd, c.connManager, &esc)
		if escErr != nil {
			return "", escErr
		}

		if escResult.ExitCode == 0 {
			return escResult.Stdout, nil
		}

		escOutput := strings.TrimSpace(escResult.Stderr + "\n" + escResult.Stdout)
		if strings.Contains(strings.ToLower(escOutput), "no crontab for") {
			return "", nil
		}
		return "", fmt.Errorf("failed to read crontab: %s", escOutput)
	}

	return "", fmt.Errorf("failed to read crontab: %s", output)
}

func (c *CronModule) writeUnixCrontab(ctx context.Context, isRemote bool, hostID, user, crontab, hostPassword string) error {
	// crontab requires a trailing newline before EOF
	if !strings.HasSuffix(crontab, "\n") {
		crontab += "\n"
	}

	writeCmd := fmt.Sprintf("echo %s | crontab%s -", shellQuote(crontab), userFlag(user))
	writeResult, err := runCommandResult(ctx, isRemote, hostID, writeCmd, c.connManager, nil)
	if err != nil {
		return err
	}
	if writeResult.ExitCode == 0 {
		return nil
	}

	output := strings.TrimSpace(writeResult.Stderr + "\n" + writeResult.Stdout)
	if user != "" && isRemote && isCrontabPrivilegeError(strings.ToLower(output)) {
		// The write command is a pipeline (`echo ... | crontab -u user -`).
		// ExecuteEscalatedCommand prepends `echo 'password' | sudo -S -p '' <command>`,
		// which makes the shell interpret the outer pipe first — crontab ends up
		// running as the unprivileged user. Wrapping the whole pipeline in
		// `bash -c '...'` lets sudo own the entire subshell.
		// Base64-encoding the content keeps it safe inside the single-quoted
		// bash -c argument (base64 output never contains single quotes).
		encoded := base64.StdEncoding.EncodeToString([]byte(crontab))
		sudoCmd := fmt.Sprintf("bash -c 'echo %s | base64 -d | crontab -u %s -'", encoded, user)
		conn, connErr := c.connManager.GetConnection(hostID)
		if connErr != nil {
			return fmt.Errorf("failed to get connection: %w", connErr)
		}
		escConfig := connector.EscalationConfig{Method: "sudo", Password: hostPassword}
		escResult, escErr := conn.ExecuteEscalatedCommand(ctx, sudoCmd, escConfig)
		if escErr != nil {
			return escErr
		}
		if escResult.ExitCode == 0 {
			return nil
		}
		escOutput := strings.TrimSpace(escResult.Stderr + "\n" + escResult.Stdout)
		return fmt.Errorf("failed to write crontab: %s", escOutput)
	}

	return fmt.Errorf("failed to write crontab: %s", output)
}

func isCrontabPrivilegeError(output string) bool {
	return strings.Contains(output, "must be privileged to use -u") ||
		strings.Contains(output, "not allowed to use this program") ||
		strings.Contains(output, "permission denied")
}

func (c *CronModule) fetchWindowsTask(ctx context.Context, isRemote bool, hostID, name string) (bool, string, error) {
	nameArg, qErr := cmdQuote(name)
	if qErr != nil {
		return false, "", qErr
	}
	cmd := fmt.Sprintf("schtasks /Query /TN %s /FO LIST /V", nameArg)
	if !isRemote && strings.EqualFold(runtime.GOOS, "windows") {
		cmd = "cmd /c " + cmd
	}
	result, err := runCommandResult(ctx, isRemote, hostID, cmd, c.connManager, nil)
	if err != nil {
		return false, "", err
	}

	output := result.Stdout + result.Stderr
	if result.ExitCode != 0 {
		lower := strings.ToLower(output)
		if strings.Contains(lower, "cannot find the file specified") || strings.Contains(lower, "does not exist") {
			return false, "", nil
		}
		return false, "", fmt.Errorf("schtasks query failed: %s", strings.TrimSpace(output))
	}
	return true, output, nil
}

func (c *CronModule) removeWindowsTask(ctx context.Context, isRemote bool, hostID, name string) error {
	nameArg, qErr := cmdQuote(name)
	if qErr != nil {
		return qErr
	}
	cmd := fmt.Sprintf("schtasks /Delete /TN %s /F", nameArg)
	if !isRemote && strings.EqualFold(runtime.GOOS, "windows") {
		cmd = "cmd /c " + cmd
	}
	result, err := runCommandResult(ctx, isRemote, hostID, cmd, c.connManager, nil)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		output := strings.TrimSpace(result.Stdout + result.Stderr)
		return fmt.Errorf("schtasks delete failed: %s", output)
	}
	return nil
}

// errWindowsScheduleUnrepresentable is returned by both Plan and Apply when
// a cron schedule has no faithful schtasks equivalent.
func errWindowsScheduleUnrepresentable(name string) error {
	return fmt.Errorf("cron job %s: schedule cannot be represented as a Windows scheduled task; use minute/hour/day/month/weekday fields (single values or */N minutes), not arbitrary cron expressions", name)
}

// windowsTaskSchedule is the schtasks flag set a cron schedule maps onto.
type windowsTaskSchedule struct {
	frequency string // /SC value
	modifier  string // /MO value
	startTime string // /ST value (HH:MM)
	day       string // /D value (weekday abbreviation or day of month)
}

// windowsScheduleFromCron maps cron schedule fields onto schtasks flags.
// schtasks supports a fixed set of frequencies, so only the representable
// shapes map; anything else returns ok=false and both Plan and Apply refuse
// instead of silently installing a different schedule than requested.
// Empty fields count as "*" (the buildCronLine default).
func windowsScheduleFromCron(cfg *CronConfig) (windowsTaskSchedule, bool) {
	fields := []string{cfg.Minute, cfg.Hour, cfg.Day, cfg.Month, cfg.Weekday}
	if s := strings.TrimSpace(cfg.Schedule); s != "" {
		parts := strings.Fields(s)
		if len(parts) != 5 {
			return windowsTaskSchedule{}, false
		}
		fields = parts
	}

	norm := func(f string) string {
		f = strings.TrimSpace(f)
		if f == "" {
			return "*"
		}
		return f
	}
	minute, hour, dayOfMonth, month, weekday := norm(fields[0]), norm(fields[1]), norm(fields[2]), norm(fields[3]), norm(fields[4])

	// Month-bound and day+weekday combinations have no faithful schtasks
	// representation.
	if month != "*" {
		return windowsTaskSchedule{}, false
	}

	// Every minute: * * * * *
	if minute == "*" && hour == "*" && dayOfMonth == "*" && weekday == "*" {
		return windowsTaskSchedule{frequency: "MINUTE", modifier: "1"}, true
	}

	// Every N minutes: */N * * * *
	if strings.HasPrefix(minute, "*/") && hour == "*" && dayOfMonth == "*" && weekday == "*" {
		n, err := strconv.Atoi(strings.TrimPrefix(minute, "*/"))
		if err != nil || n < 1 {
			return windowsTaskSchedule{}, false
		}
		return windowsTaskSchedule{frequency: "MINUTE", modifier: strconv.Itoa(n)}, true
	}

	// A specific time needs numeric minute and hour; schtasks cannot pin the
	// minute of an hourly job, so "M H * * *" shapes only.
	m, merr := strconv.Atoi(minute)
	h, herr := strconv.Atoi(hour)
	if merr != nil || herr != nil || m < 0 || m > 59 || h < 0 || h > 23 {
		return windowsTaskSchedule{}, false
	}
	startTime := fmt.Sprintf("%02d:%02d", h, m)

	switch {
	case dayOfMonth == "*" && weekday == "*":
		return windowsTaskSchedule{frequency: "DAILY", startTime: startTime}, true
	case dayOfMonth == "*" && weekday != "*":
		day, ok := windowsWeekday(weekday)
		if !ok {
			return windowsTaskSchedule{}, false
		}
		return windowsTaskSchedule{frequency: "WEEKLY", startTime: startTime, day: day}, true
	case dayOfMonth != "*" && weekday == "*":
		d, err := strconv.Atoi(dayOfMonth)
		if err != nil || d < 1 || d > 31 {
			return windowsTaskSchedule{}, false
		}
		return windowsTaskSchedule{frequency: "MONTHLY", startTime: startTime, day: strconv.Itoa(d)}, true
	}

	return windowsTaskSchedule{}, false
}

// windowsWeekday maps a cron weekday field (0-6, 7, or a three-letter name)
// onto the schtasks /D abbreviation.
func windowsWeekday(field string) (string, bool) {
	names := []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}
	if n, err := strconv.Atoi(field); err == nil {
		if n == 7 {
			n = 0
		}
		if n >= 0 && n <= 6 {
			return names[n], true
		}
		return "", false
	}
	upper := strings.ToUpper(field)
	for _, name := range names {
		if upper == name {
			return name, true
		}
	}
	return "", false
}

// applyWindowsTask creates or replaces the scheduled task for cfg with
// schtasks /Create /F. The task runs as the connecting user; run-as-user
// (schtasks /RU) is not supported yet.
func (c *CronModule) applyWindowsTask(ctx context.Context, isRemote bool, hostID string, cfg *CronConfig) error {
	sched, ok := windowsScheduleFromCron(cfg)
	if !ok {
		return errWindowsScheduleUnrepresentable(cfg.Name)
	}
	nameArg, qErr := cmdQuote(cfg.Name)
	if qErr != nil {
		return qErr
	}
	jobArg, jErr := cmdQuote(cfg.Job)
	if jErr != nil {
		return jErr
	}

	cmd := fmt.Sprintf("schtasks /Create /F /TN %s /SC %s", nameArg, sched.frequency)
	if sched.modifier != "" {
		cmd += fmt.Sprintf(" /MO %s", sched.modifier)
	}
	if sched.startTime != "" {
		cmd += fmt.Sprintf(" /ST %s", sched.startTime)
	}
	if sched.day != "" {
		cmd += fmt.Sprintf(" /D %s", sched.day)
	}
	cmd += fmt.Sprintf(" /TR %s", jobArg)
	if !isRemote && strings.EqualFold(runtime.GOOS, "windows") {
		cmd = "cmd /c " + cmd
	}

	result, err := runCommandResult(ctx, isRemote, hostID, cmd, c.connManager, nil)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		output := strings.TrimSpace(result.Stdout + result.Stderr)
		return fmt.Errorf("schtasks create failed: %s", output)
	}
	return nil
}

func userFlag(user string) string {
	if user == "" {
		return ""
	}
	return fmt.Sprintf(" -u %s", shellQuote(user))
}
