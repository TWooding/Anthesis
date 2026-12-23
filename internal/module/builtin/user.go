package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"fmt"
	"os/exec"
	"os/user"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// UserModule handles user account management across different operating systems
type UserModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// UserConfig represents configuration for user operations
type UserConfig struct {
	Name       string   `yaml:"name" json:"name"`                                   // required
	State      string   `yaml:"state" json:"state"`                                 // present, absent
	UID        *int     `yaml:"uid,omitempty" json:"uid,omitempty"`                 // user ID
	GID        *int     `yaml:"gid,omitempty" json:"gid,omitempty"`                 // primary group ID
	Group      string   `yaml:"group,omitempty" json:"group,omitempty"`             // primary group name
	Groups     []string `yaml:"groups,omitempty" json:"groups,omitempty"`           // supplementary groups
	Append     bool     `yaml:"append,omitempty" json:"append,omitempty"`           // append to groups or replace
	Comment    string   `yaml:"comment,omitempty" json:"comment,omitempty"`         // GECOS field
	Home       string   `yaml:"home,omitempty" json:"home,omitempty"`               // home directory
	CreateHome *bool    `yaml:"create_home,omitempty" json:"create_home,omitempty"` // create home directory
	Shell      string   `yaml:"shell,omitempty" json:"shell,omitempty"`             // login shell
	Password   string   `yaml:"password,omitempty" json:"password,omitempty"`       // encrypted password
	System     bool     `yaml:"system,omitempty" json:"system,omitempty"`           // create system user
	Expires    *int64   `yaml:"expires,omitempty" json:"expires,omitempty"`         // account expiration (epoch)
	Remove     bool     `yaml:"remove,omitempty" json:"remove,omitempty"`           // remove home on delete
	Force      bool     `yaml:"force,omitempty" json:"force,omitempty"`             // force operations
	MoveHome   bool     `yaml:"move_home,omitempty" json:"move_home,omitempty"`     // move home directory
}

// NewUserModule creates a new user module
func NewUserModule(connManager connector.Manager, logger logger.Logger) *UserModule {
	logger.Debug("Creating user module", "connAvailable", connManager != nil)
	return &UserModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (u *UserModule) Name() string {
	return "user"
}

func (u *UserModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"name", "state", "uid", "gid", "group", "groups", "append", "comment", "home", "create_home", "shell", "password", "system", "expires", "remove", "force", "move_home"},
	}
}

func (u *UserModule) Validate(config any) error {
	configMap, err := module.ValidateConfigMap("user", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("user", configMap, u.ConfigSchema()); err != nil {
		return err
	}

	if _, err := module.ParseRequiredStringField("user", configMap, "name"); err != nil {
		return err
	}

	state, err := module.ParseOptionalStringField("user", configMap, "state")
	if err != nil {
		return err
	}
	if state != "" {
		validStates := []string{"present", "absent"}
		if !slices.Contains(validStates, state) {
			return diagnostic.ModuleInvalidStateError("user", state, validStates)
		}
	}

	return nil
}

func (u *UserModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := u.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, u.connManager, u.logger)
	if err != nil {
		return nil, err
	}

	targetOS := hostCtx.OSFamily
	if targetOS == "" {
		targetOS = runtime.GOOS
	}

	changes := []string{}
	willChange := false

	// Check current user state
	var exists bool
	var currentUID, currentGID int
	var currentGroup, currentHome, currentShell, currentComment string

	if hostCtx.IsRemote {
		exists, currentUID, currentGID, currentGroup, currentHome, currentShell, currentComment, err = u.checkRemoteUserState(ctx, hostCtx.Connection, cfg.Name, targetOS)
		if err != nil {
			u.logger.Debug("Failed to check remote user state", "user", cfg.Name, "host", hostCtx.HostID, "error", err)
			// If we can't check, assume we need to change
			willChange = true
		}
	} else {
		exists, currentUID, currentGID, currentGroup, currentHome, currentShell, currentComment, err = u.checkLocalUserState(cfg.Name)
		if err != nil {
			u.logger.Debug("Failed to check local user state", "user", cfg.Name, "error", err)
			willChange = true
		}
	}

	if !willChange {
		switch cfg.State {
		case "present":
			if !exists {
				changes = append(changes, fmt.Sprintf("Create user %s", cfg.Name))
				willChange = true
			} else {
				cur := userAccountState{uid: currentUID, gid: currentGID, group: currentGroup, home: currentHome, shell: currentShell, comment: currentComment}
				for _, mod := range userModifications(cfg, cur, targetOS) {
					changes = append(changes, mod.description)
					willChange = true
				}
			}
		case "absent":
			if exists {
				changes = append(changes, fmt.Sprintf("Remove user %s", cfg.Name))
				if cfg.Remove {
					changes = append(changes, "Remove home directory and mail spool")
				}
				willChange = true
			}
		}
	}

	if !willChange {
		switch cfg.State {
		case "present":
			changes = append(changes, fmt.Sprintf("Ensure user %s exists with correct properties", cfg.Name))
		case "absent":
			changes = append(changes, fmt.Sprintf("Ensure user %s is absent", cfg.Name))
		}
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]any{
			"user":  cfg.Name,
			"state": cfg.State,
			"host":  hostCtx.HostID,
		},
	}, nil
}

func (u *UserModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := u.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, u.connManager, u.logger)
	if err != nil {
		return nil, err
	}

	targetOS := hostCtx.OSFamily
	if targetOS == "" {
		targetOS = runtime.GOOS
	}

	u.logger.Debug("Applying user module", "remote", hostCtx.IsRemote, "host", hostCtx.HostID, "user", cfg.Name, "targetOS", targetOS)

	var changed bool
	var message string
	var results []string

	if hostCtx.IsRemote {
		changed, message, results, err = u.handleRemoteUser(ctx, hostCtx.Connection, cfg, hostCtx.HostID, targetOS, hostCtx.Escalation)
	} else {
		changed, message, results, err = u.handleLocalUser(ctx, cfg, targetOS)
	}

	if err != nil {
		return nil, err
	}

	return &module.ApplyResult{
		Changed: changed,
		Message: message,
		Changes: results,
		Details: map[string]any{
			"user":  cfg.Name,
			"state": cfg.State,
			"host":  hostCtx.HostID,
		},
	}, nil
}

func (u *UserModule) parseConfig(config any) (*UserConfig, error) {
	configMap, err := module.ValidateConfigMap("user", config)
	if err != nil {
		return nil, err
	}

	cfg := &UserConfig{State: "present"}

	cfg.Name, err = module.ParseRequiredStringField("user", configMap, "name")
	if err != nil {
		return nil, err
	}

	if cfg.State, err = module.ParseOptionalStringField("user", configMap, "state"); err != nil {
		return nil, err
	}
	// ParseOptionalStringField returns "" for an omitted field, which would
	// otherwise discard the documented default.
	if cfg.State == "" {
		cfg.State = "present"
	}

	if cfg.UID, err = module.ParseOptionalIntField("user", configMap, "uid"); err != nil {
		return nil, err
	}

	if cfg.GID, err = module.ParseOptionalIntField("user", configMap, "gid"); err != nil {
		return nil, err
	}

	if cfg.Group, err = module.ParseOptionalStringField("user", configMap, "group"); err != nil {
		return nil, err
	}

	if cfg.Groups, err = module.ParseOptionalStringSliceField("user", configMap, "groups"); err != nil {
		return nil, err
	}

	if cfg.Append, err = module.ParseOptionalBoolField("user", configMap, "append"); err != nil {
		return nil, err
	}

	if cfg.Comment, err = module.ParseOptionalStringField("user", configMap, "comment"); err != nil {
		return nil, err
	}

	if cfg.Home, err = module.ParseOptionalStringField("user", configMap, "home"); err != nil {
		return nil, err
	}

	if cfg.CreateHome, err = module.ParseOptionalBoolPtrField("user", configMap, "create_home"); err != nil {
		return nil, err
	}

	if cfg.Shell, err = module.ParseOptionalStringField("user", configMap, "shell"); err != nil {
		return nil, err
	}

	if cfg.Password, err = module.ParseOptionalStringField("user", configMap, "password"); err != nil {
		return nil, err
	}

	if cfg.System, err = module.ParseOptionalBoolField("user", configMap, "system"); err != nil {
		return nil, err
	}

	if cfg.Expires, err = module.ParseOptionalInt64Field("user", configMap, "expires"); err != nil {
		return nil, err
	}

	if cfg.Remove, err = module.ParseOptionalBoolField("user", configMap, "remove"); err != nil {
		return nil, err
	}

	if cfg.Force, err = module.ParseOptionalBoolField("user", configMap, "force"); err != nil {
		return nil, err
	}

	if cfg.MoveHome, err = module.ParseOptionalBoolField("user", configMap, "move_home"); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (u *UserModule) handleLocalUser(ctx context.Context, cfg *UserConfig, targetOS string) (bool, string, []string, error) {
	changed := false
	var results []string

	// Check if user exists
	exists, err := u.userExists(cfg.Name)
	if err != nil {
		return false, "", nil, fmt.Errorf("failed to check if user exists: %w", err)
	}

	switch cfg.State {
	case "present":
		if !exists {
			// Create user
			if err := u.createLocalUser(ctx, cfg, targetOS); err != nil {
				return false, "", nil, fmt.Errorf("failed to create user: %w", err)
			}
			changed = true
			results = append(results, fmt.Sprintf("Created user %s", cfg.Name))
		} else {
			// Modify user if needed
			userChanged, modResults, err := u.modifyLocalUser(ctx, cfg, targetOS)
			if err != nil {
				return false, "", nil, fmt.Errorf("failed to modify user: %w", err)
			}
			if userChanged {
				changed = true
				results = append(results, modResults...)
			}
		}

	case "absent":
		if exists {
			// Delete user
			if err := u.deleteLocalUser(ctx, cfg, targetOS); err != nil {
				return false, "", nil, fmt.Errorf("failed to delete user: %w", err)
			}
			changed = true
			results = append(results, fmt.Sprintf("Deleted user %s", cfg.Name))
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(results, "; ")
	}

	return changed, message, results, nil
}

func (u *UserModule) handleRemoteUser(ctx context.Context, conn connector.Connection, cfg *UserConfig, hostID string, targetOS string, escConfig connector.EscalationConfig) (bool, string, []string, error) {
	changed := false
	var results []string

	isWindows := strings.ToLower(targetOS) == "windows"

	// Check if user exists on remote host
	exists, uid, gid, group, home, shell, comment, err := u.checkRemoteUserState(ctx, conn, cfg.Name, targetOS)
	if err != nil {
		u.logger.Debug("Failed to check remote user state during apply", "user", cfg.Name, "host", hostID, "error", err)
		// If we can't check, we'll continue and let the creation command fail if it already exists
	}

	switch cfg.State {
	case "present":
		if !exists {
			// Create user
			cmd := u.buildUserAddCommand(cfg, targetOS)
			u.logger.Debug("Creating remote user", "host", hostID, "user", cfg.Name)
			if isWindows {
				result, err := conn.ExecuteCommand(ctx, cmd)
				if err != nil || result == nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to create user on %s: %s", hostID, getErrorMsg(result, err))
				}
			} else {
				result, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
				if err != nil || result == nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to create user on %s: %s", hostID, getErrorMsg(result, err))
				}
			}
			changed = true
			results = append(results, fmt.Sprintf("Created user %s on %s", cfg.Name, hostID))
		} else {
			// Modify user if needed
			cur := userAccountState{uid: uid, gid: gid, group: group, home: home, shell: shell, comment: comment}
			userChanged, modResults, err := u.modifyRemoteUser(ctx, conn, cfg, cur, hostID, targetOS, escConfig)
			if err != nil {
				return false, "", nil, err
			}
			if userChanged {
				changed = true
				results = append(results, modResults...)
			}
		}

	case "absent":
		if exists {
			// Delete user
			cmd := u.buildUserDelCommand(cfg, targetOS)
			u.logger.Debug("Deleting remote user", "host", hostID, "user", cfg.Name)
			if isWindows {
				result, err := conn.ExecuteCommand(ctx, cmd)
				if err != nil || result == nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to delete user on %s: %s", hostID, getErrorMsg(result, err))
				}
			} else {
				result, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
				if err != nil || result == nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to delete user on %s: %s", hostID, getErrorMsg(result, err))
				}
			}
			changed = true
			results = append(results, fmt.Sprintf("Deleted user %s from %s", cfg.Name, hostID))
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(results, "; ")
	}

	return changed, message, results, nil
}

func (u *UserModule) userExists(username string) (bool, error) {
	_, err := user.Lookup(username)
	if err != nil {
		if _, ok := err.(user.UnknownUserError); ok {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (u *UserModule) createLocalUser(ctx context.Context, cfg *UserConfig, targetOS string) error {
	cmd := u.buildUserAddCommand(cfg, targetOS)
	u.logger.Debug("Creating local user", "user", cfg.Name)

	var cmdExec *exec.Cmd
	if strings.ToLower(targetOS) == "windows" {
		cmdExec = exec.CommandContext(ctx, "cmd", "/C", cmd)
	} else {
		cmdExec = exec.CommandContext(ctx, "sh", "-c", cmd)
	}

	output, err := cmdExec.CombinedOutput()
	if err != nil {
		return fmt.Errorf("command failed: %w, output: %s", err, string(output))
	}

	return nil
}

func (u *UserModule) modifyLocalUser(ctx context.Context, cfg *UserConfig, targetOS string) (bool, []string, error) {
	changed := false
	var results []string

	// Local account state is not read back (checkLocalUserState reports
	// only existence), so diff against the same empty state Plan sees.
	cmd := userModCommand(cfg.Name, userModifications(cfg, userAccountState{}, targetOS))
	if cmd != "" {
		u.logger.Debug("Modifying local user", "user", cfg.Name)

		var cmdExec *exec.Cmd
		if strings.ToLower(targetOS) == "windows" {
			cmdExec = exec.CommandContext(ctx, "cmd", "/C", cmd)
		} else {
			cmdExec = exec.CommandContext(ctx, "sh", "-c", cmd)
		}

		output, err := cmdExec.CombinedOutput()
		if err != nil {
			return false, nil, fmt.Errorf("command failed: %w, output: %s", err, string(output))
		}

		changed = true
		results = append(results, fmt.Sprintf("Modified user %s", cfg.Name))
	}

	return changed, results, nil
}

func (u *UserModule) modifyRemoteUser(ctx context.Context, conn connector.Connection, cfg *UserConfig, cur userAccountState, hostID string, targetOS string, escConfig connector.EscalationConfig) (bool, []string, error) {
	changed := false
	var results []string

	cmd := userModCommand(cfg.Name, userModifications(cfg, cur, targetOS))
	if cmd != "" {
		u.logger.Debug("Modifying remote user", "host", hostID, "user", cfg.Name)
		if strings.ToLower(targetOS) == "windows" {
			result, err := conn.ExecuteCommand(ctx, cmd)
			if err != nil || result == nil || result.ExitCode != 0 {
				return false, nil, fmt.Errorf("failed to modify user on %s: %s", hostID, getErrorMsg(result, err))
			}
		} else {
			result, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
			if err != nil || result == nil || result.ExitCode != 0 {
				return false, nil, fmt.Errorf("failed to modify user on %s: %s", hostID, getErrorMsg(result, err))
			}
		}

		changed = true
		results = append(results, fmt.Sprintf("Modified user %s on %s", cfg.Name, hostID))
	}

	return changed, results, nil
}

func (u *UserModule) deleteLocalUser(ctx context.Context, cfg *UserConfig, targetOS string) error {
	cmd := u.buildUserDelCommand(cfg, targetOS)
	u.logger.Debug("Deleting local user", "user", cfg.Name)

	var cmdExec *exec.Cmd
	if strings.ToLower(targetOS) == "windows" {
		cmdExec = exec.CommandContext(ctx, "cmd", "/C", cmd)
	} else {
		cmdExec = exec.CommandContext(ctx, "sh", "-c", cmd)
	}

	output, err := cmdExec.CombinedOutput()
	if err != nil {
		return fmt.Errorf("command failed: %w, output: %s", err, string(output))
	}

	return nil
}

func (u *UserModule) buildUserAddCommand(cfg *UserConfig, targetOS string) string {
	var args []string

	if strings.ToLower(targetOS) == "windows" {
		// Windows user creation
		args = append(args, "net", "user", cfg.Name)
		if cfg.Password != "" {
			args = append(args, cfg.Password)
		} else {
			args = append(args, "*") // Prompt for password
		}
		args = append(args, "/add")
		if cfg.Comment != "" {
			args = append(args, fmt.Sprintf("/fullname:\"%s\"", cfg.Comment))
		}
		return strings.Join(args, " ")
	}

	// Unix/Linux user creation
	args = append(args, "useradd")

	if cfg.UID != nil {
		args = append(args, "-u", strconv.Itoa(*cfg.UID))
	}

	if cfg.GID != nil {
		args = append(args, "-g", strconv.Itoa(*cfg.GID))
	} else if cfg.Group != "" {
		args = append(args, "-g", shellQuote(cfg.Group))
	}

	if len(cfg.Groups) > 0 {
		args = append(args, "-G", shellQuote(strings.Join(cfg.Groups, ",")))
	}

	if cfg.Comment != "" {
		args = append(args, "-c", shellQuote(cfg.Comment))
	}

	if cfg.Home != "" {
		args = append(args, "-d", shellQuote(cfg.Home))
		if cfg.MoveHome {
			args = append(args, "-m")
		}
	}

	if cfg.CreateHome != nil {
		if *cfg.CreateHome {
			args = append(args, "-m")
		} else {
			args = append(args, "-M")
		}
	} else {
		// Default to creating home directory
		args = append(args, "-m")
	}

	if cfg.Shell != "" {
		args = append(args, "-s", shellQuote(cfg.Shell))
	}

	if cfg.System {
		args = append(args, "-r")
	}

	if cfg.Expires != nil {
		args = append(args, "-e", strconv.FormatInt(*cfg.Expires, 10))
	}

	if cfg.Password != "" {
		// Single-quote the hash: bcrypt hashes contain '$' which must not
		// undergo shell expansion inside double quotes.
		args = append(args, "-p", shellQuote(cfg.Password))
	}

	args = append(args, shellQuote(cfg.Name))

	return strings.Join(args, " ")
}

// userAccountState is the current account as read from the target host.
type userAccountState struct {
	uid, gid                    int
	group, home, shell, comment string
}

// userModification is one usermod change: the plan description and the
// usermod arguments that apply it.
type userModification struct {
	description string
	args        []string
}

// userModifications returns the usermod changes needed to bring the current
// account in line with cfg. Plan reports the descriptions and Apply runs the
// arguments, so both act on the same diff. Supplementary groups, password,
// and expiry cannot be read back, so they are applied whenever set. Windows
// has no usermod equivalent and gets none.
func userModifications(cfg *UserConfig, cur userAccountState, targetOS string) []userModification {
	if strings.ToLower(targetOS) == "windows" {
		return nil
	}

	var mods []userModification

	if cfg.UID != nil && *cfg.UID != cur.uid {
		mods = append(mods, userModification{
			description: fmt.Sprintf("Change UID from %d to %d", cur.uid, *cfg.UID),
			args:        []string{"-u", strconv.Itoa(*cfg.UID)},
		})
	}

	// usermod -g takes one primary group; a numeric gid wins over a name.
	if cfg.GID != nil {
		if *cfg.GID != cur.gid {
			mods = append(mods, userModification{
				description: fmt.Sprintf("Change GID from %d to %d", cur.gid, *cfg.GID),
				args:        []string{"-g", strconv.Itoa(*cfg.GID)},
			})
		}
	} else if cfg.Group != "" && cfg.Group != cur.group {
		mods = append(mods, userModification{
			description: fmt.Sprintf("Change primary group from %s to %s", cur.group, cfg.Group),
			args:        []string{"-g", shellQuote(cfg.Group)},
		})
	}

	if len(cfg.Groups) > 0 {
		args := []string{"-G", shellQuote(strings.Join(cfg.Groups, ","))}
		if cfg.Append {
			args = append([]string{"-a"}, args...)
		}
		mods = append(mods, userModification{
			description: fmt.Sprintf("Update supplementary groups to %s", strings.Join(cfg.Groups, ", ")),
			args:        args,
		})
	}

	if cfg.Comment != "" && cfg.Comment != cur.comment {
		mods = append(mods, userModification{
			description: fmt.Sprintf("Change comment from %s to %s", cur.comment, cfg.Comment),
			args:        []string{"-c", shellQuote(cfg.Comment)},
		})
	}

	if cfg.Home != "" && cfg.Home != cur.home {
		args := []string{"-d", shellQuote(cfg.Home)}
		if cfg.MoveHome {
			args = append(args, "-m")
		}
		mods = append(mods, userModification{
			description: fmt.Sprintf("Change home directory from %s to %s", cur.home, cfg.Home),
			args:        args,
		})
	}

	if cfg.Shell != "" && cfg.Shell != cur.shell {
		mods = append(mods, userModification{
			description: fmt.Sprintf("Change shell from %s to %s", cur.shell, cfg.Shell),
			args:        []string{"-s", shellQuote(cfg.Shell)},
		})
	}

	if cfg.Expires != nil {
		mods = append(mods, userModification{
			description: fmt.Sprintf("Set account expiry to %d", *cfg.Expires),
			args:        []string{"-e", strconv.FormatInt(*cfg.Expires, 10)},
		})
	}

	if cfg.Password != "" {
		mods = append(mods, userModification{
			description: "Set password",
			args:        []string{"-p", shellQuote(cfg.Password)},
		})
	}

	return mods
}

// userModCommand assembles the usermod command applying mods, or "" when
// there is nothing to change.
func userModCommand(name string, mods []userModification) string {
	if len(mods) == 0 {
		return ""
	}
	args := []string{"usermod"}
	for _, mod := range mods {
		args = append(args, mod.args...)
	}
	args = append(args, shellQuote(name))
	return strings.Join(args, " ")
}

func (u *UserModule) buildUserDelCommand(cfg *UserConfig, targetOS string) string {
	var args []string

	if strings.ToLower(targetOS) == "windows" {
		return fmt.Sprintf("net user %s /delete", cfg.Name)
	}

	// Unix/Linux user deletion
	args = append(args, "userdel")

	if cfg.Remove {
		args = append(args, "-r")
	}

	if cfg.Force {
		args = append(args, "-f")
	}

	args = append(args, cfg.Name)

	return strings.Join(args, " ")
}

func (u *UserModule) checkRemoteUserState(ctx context.Context, conn connector.Connection, username string, targetOS string) (exists bool, uid, gid int, group, home, shell, comment string, err error) {
	if strings.ToLower(targetOS) == "windows" {
		// Check if user exists on Windows
		checkCmd := fmt.Sprintf("net user %s", username)
		result, err := conn.ExecuteCommand(ctx, checkCmd)
		if err != nil || result.ExitCode != 0 {
			return false, 0, 0, "", "", "", "", nil
		}
		exists = true
		// On Windows, we don't easily get UID/GID/etc via net user in a parsable way here
		// but we can at least return that it exists.
		return exists, 0, 0, "", "", "", "", nil
	}

	// Check if user exists on Unix/Linux
	checkCmd := fmt.Sprintf("id -u %s 2>/dev/null", username)
	result, err := conn.ExecuteCommand(ctx, checkCmd)
	if err != nil || result.ExitCode != 0 {
		return false, 0, 0, "", "", "", "", nil
	}
	exists = true

	// Get user info from /etc/passwd
	cmd := fmt.Sprintf("getent passwd %s", username)
	result, err = conn.ExecuteCommand(ctx, cmd)
	if err != nil || result.ExitCode != 0 {
		return exists, 0, 0, "", "", "", "", fmt.Errorf("failed to get user info: %v", err)
	}

	// Parse passwd entry: username:password:uid:gid:comment:home:shell
	fields := strings.Split(strings.TrimSpace(result.Stdout), ":")
	if len(fields) >= 7 {
		if uidVal, err := strconv.Atoi(fields[2]); err == nil {
			uid = uidVal
		}
		if gidVal, err := strconv.Atoi(fields[3]); err == nil {
			gid = gidVal
		}
		comment = fields[4]
		home = fields[5]
		shell = fields[6]
	}

	// Get primary group
	cmd = fmt.Sprintf("id -gn %s", username)
	result, err = conn.ExecuteCommand(ctx, cmd)
	if err == nil && result.ExitCode == 0 {
		group = strings.TrimSpace(result.Stdout)
	}

	return exists, uid, gid, group, home, shell, comment, nil
}

func (u *UserModule) checkLocalUserState(username string) (exists bool, uid, gid int, group, home, shell, comment string, err error) {
	// For local operations, we'd need to read /etc/passwd directly
	// This is a simplified implementation
	exists, err = u.userExists(username)
	return exists, 0, 0, "", "", "", "", err
}
