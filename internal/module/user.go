package module

import (
	"context"
	"fmt"
	"os/exec"
	"os/user"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	_ "github.com/twooding/anthesis/internal/diagnostic"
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

func (u *UserModule) Version() string {
	return "1.0.0"
}

func (u *UserModule) Validate(config any) error {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return fmt.Errorf("configuration must be a map")
	}

	name, ok := configMap["name"].(string)
	if !ok || name == "" {
		return fmt.Errorf("user name is required")
	}

	// Validate state if provided
	if state, exists := configMap["state"]; exists {
		stateStr, ok := state.(string)
		if !ok {
			return fmt.Errorf("state must be a string")
		}
		validStates := []string{"present", "absent"}
		if !slices.Contains(validStates, stateStr) {
			return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
		}
	}

	return nil
}

func (u *UserModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	cfg, err := u.parseConfig(config)
	if err != nil {
		return nil, err
	}

	// Get host information
	hostID, hostExists := configMap["_host"].(string)
	targetOS, _ := configMap["_host_os_family"].(string)
	if targetOS == "" {
		targetOS = runtime.GOOS
	}

	// Determine if this is a remote operation
	isRemote := hostExists && hostID != "localhost"

	changes := []string{}
	willChange := false

	// Check current user state
	var exists bool
	var currentUID, currentGID int
	var currentGroup, currentHome, currentShell, currentComment string

	if isRemote {
		if u.connManager == nil {
			return nil, fmt.Errorf("connection manager not initialized for remote operation")
		}

		var conn connector.Connection
		conn, err = u.connManager.GetConnection(hostID)
		if err != nil {
			return nil, fmt.Errorf("failed to get connection: %w", err)
		}

		exists, currentUID, currentGID, currentGroup, currentHome, currentShell, currentComment, err = u.checkRemoteUserState(ctx, conn, cfg.Name, targetOS)
		if err != nil {
			u.logger.Debug("Failed to check remote user state", "user", cfg.Name, "host", hostID, "error", err)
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
				// Check if properties need to change
				if cfg.UID != nil && *cfg.UID != currentUID {
					changes = append(changes, fmt.Sprintf("Change UID from %d to %d", currentUID, *cfg.UID))
					willChange = true
				}
				if cfg.GID != nil && *cfg.GID != currentGID {
					changes = append(changes, fmt.Sprintf("Change GID from %d to %d", currentGID, *cfg.GID))
					willChange = true
				}
				if cfg.Group != "" && cfg.Group != currentGroup {
					changes = append(changes, fmt.Sprintf("Change primary group from %s to %s", currentGroup, cfg.Group))
					willChange = true
				}
				if cfg.Home != "" && cfg.Home != currentHome {
					changes = append(changes, fmt.Sprintf("Change home directory from %s to %s", currentHome, cfg.Home))
					willChange = true
				}
				if cfg.Shell != "" && cfg.Shell != currentShell {
					changes = append(changes, fmt.Sprintf("Change shell from %s to %s", currentShell, cfg.Shell))
					willChange = true
				}
				if cfg.Comment != "" && cfg.Comment != currentComment {
					changes = append(changes, fmt.Sprintf("Change comment from %s to %s", currentComment, cfg.Comment))
					willChange = true
				}
				// Check groups (simplified)
				if len(cfg.Groups) > 0 {
					changes = append(changes, fmt.Sprintf("Update supplementary groups to %s", strings.Join(cfg.Groups, ", ")))
					willChange = true // Simplified: assume groups need updating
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

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]interface{}{
			"user":  cfg.Name,
			"state": cfg.State,
			"host":  hostID,
		},
	}, nil
}

func (u *UserModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	cfg, err := u.parseConfig(config)
	if err != nil {
		return nil, err
	}

	// Get host information from config
	hostID, hostExists := configMap["_host"].(string)
	hostPassword, _ := configMap["_host_password"].(string)
	targetOS, _ := configMap["_host_os_family"].(string)
	if targetOS == "" {
		targetOS = runtime.GOOS
	}

	// Determine if this is a remote operation
	isRemote := hostExists && hostID != "localhost"

	u.logger.Debug("Applying user module", "remote", isRemote, "host", hostID, "user", cfg.Name, "targetOS", targetOS)

	var changed bool
	var message string
	var results []string

	if isRemote {
		if u.connManager == nil {
			return nil, fmt.Errorf("connection manager not initialized for remote operation")
		}

		// Get connection
		var conn connector.Connection
		conn, err = u.connManager.GetConnection(hostID)
		if err != nil {
			return nil, fmt.Errorf("failed to get connection: %w", err)
		}

		escConfig := connector.EscalationConfig{
			Method:   "sudo",
			Password: hostPassword,
		}

		changed, message, results, err = u.handleRemoteUser(ctx, conn, cfg, hostID, targetOS, escConfig)
	} else {
		changed, message, results, err = u.handleLocalUser(ctx, cfg, targetOS)
	}

	if err != nil {
		return nil, err
	}

	return &ApplyResult{
		Changed: changed,
		Message: message,
		Changes: results,
		Details: map[string]interface{}{
			"user":  cfg.Name,
			"state": cfg.State,
			"host":  hostID,
		},
	}, nil
}

func (u *UserModule) parseConfig(config any) (*UserConfig, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	cfg := &UserConfig{
		State: "present", // default state
	}

	if name, ok := configMap["name"].(string); ok {
		cfg.Name = name
	} else {
		return nil, fmt.Errorf("user name is required")
	}

	if state, ok := configMap["state"].(string); ok {
		cfg.State = state
	}

	if uid, ok := configMap["uid"].(int); ok {
		cfg.UID = &uid
	} else if uid, ok := configMap["uid"].(float64); ok {
		uidInt := int(uid)
		cfg.UID = &uidInt
	}

	if gid, ok := configMap["gid"].(int); ok {
		cfg.GID = &gid
	} else if gid, ok := configMap["gid"].(float64); ok {
		gidInt := int(gid)
		cfg.GID = &gidInt
	}

	if group, ok := configMap["group"].(string); ok {
		cfg.Group = group
	}

	if groups, ok := configMap["groups"].([]interface{}); ok {
		cfg.Groups = make([]string, len(groups))
		for i, g := range groups {
			if groupStr, ok := g.(string); ok {
				cfg.Groups[i] = groupStr
			}
		}
	} else if groups, ok := configMap["groups"].([]string); ok {
		cfg.Groups = groups
	}

	if append, ok := configMap["append"].(bool); ok {
		cfg.Append = append
	}

	if comment, ok := configMap["comment"].(string); ok {
		cfg.Comment = comment
	}

	if home, ok := configMap["home"].(string); ok {
		cfg.Home = home
	}

	if createHome, ok := configMap["create_home"].(bool); ok {
		cfg.CreateHome = &createHome
	}

	if shell, ok := configMap["shell"].(string); ok {
		cfg.Shell = shell
	}

	if password, ok := configMap["password"].(string); ok {
		cfg.Password = password
	}

	if system, ok := configMap["system"].(bool); ok {
		cfg.System = system
	}

	if expires, ok := configMap["expires"].(int64); ok {
		cfg.Expires = &expires
	} else if expires, ok := configMap["expires"].(float64); ok {
		expiresInt := int64(expires)
		cfg.Expires = &expiresInt
	}

	if remove, ok := configMap["remove"].(bool); ok {
		cfg.Remove = remove
	}

	if force, ok := configMap["force"].(bool); ok {
		cfg.Force = force
	}

	if moveHome, ok := configMap["move_home"].(bool); ok {
		cfg.MoveHome = moveHome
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
	exists, _, _, _, _, _, _, err := u.checkRemoteUserState(ctx, conn, cfg.Name, targetOS)
	if err != nil {
		u.logger.Debug("Failed to check remote user state during apply", "user", cfg.Name, "host", hostID, "error", err)
		// If we can't check, we'll continue and let the creation command fail if it already exists
	}

	switch cfg.State {
	case "present":
		if !exists {
			// Create user
			cmd := u.buildUserAddCommand(cfg, targetOS)
			u.logger.Debug("Creating remote user", "host", hostID, "command", cmd)
			if isWindows {
				result, err := conn.ExecuteCommand(ctx, cmd)
				if err != nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to create user on %s: %v (stderr: %s)", hostID, err, result.Stderr)
				}
			} else {
				result, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
				if err != nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to create user on %s: %v (stderr: %s)", hostID, err, result.Stderr)
				}
			}
			changed = true
			results = append(results, fmt.Sprintf("Created user %s on %s", cfg.Name, hostID))
		} else {
			// Modify user if needed
			userChanged, modResults, err := u.modifyRemoteUser(ctx, conn, cfg, hostID, targetOS, escConfig)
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
			u.logger.Debug("Deleting remote user", "host", hostID, "command", cmd)
			if isWindows {
				result, err := conn.ExecuteCommand(ctx, cmd)
				if err != nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to delete user on %s: %v (stderr: %s)", hostID, err, result.Stderr)
				}
			} else {
				result, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
				if err != nil || result.ExitCode != 0 {
					return false, "", nil, fmt.Errorf("failed to delete user on %s: %v (stderr: %s)", hostID, err, result.Stderr)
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
	u.logger.Debug("Creating local user", "command", cmd)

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

	// Build usermod command for modifications
	cmd := u.buildUserModCommand(cfg, targetOS)
	if cmd != "" {
		u.logger.Debug("Modifying local user", "command", cmd)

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

func (u *UserModule) modifyRemoteUser(ctx context.Context, conn connector.Connection, cfg *UserConfig, hostID string, targetOS string, escConfig connector.EscalationConfig) (bool, []string, error) {
	changed := false
	var results []string

	// Build usermod command for modifications
	cmd := u.buildUserModCommand(cfg, targetOS)
	if cmd != "" {
		u.logger.Debug("Modifying remote user", "host", hostID, "command", cmd)
		if strings.ToLower(targetOS) == "windows" {
			result, err := conn.ExecuteCommand(ctx, cmd)
			if err != nil || result.ExitCode != 0 {
				return false, nil, fmt.Errorf("failed to modify user on %s: %v (stderr: %s)", hostID, err, result.Stderr)
			}
		} else {
			result, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig)
			if err != nil || result.ExitCode != 0 {
				return false, nil, fmt.Errorf("failed to modify user on %s: %v (stderr: %s)", hostID, err, result.Stderr)
			}
		}

		changed = true
		results = append(results, fmt.Sprintf("Modified user %s on %s", cfg.Name, hostID))
	}

	return changed, results, nil
}

func (u *UserModule) deleteLocalUser(ctx context.Context, cfg *UserConfig, targetOS string) error {
	cmd := u.buildUserDelCommand(cfg, targetOS)
	u.logger.Debug("Deleting local user", "command", cmd)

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
		args = append(args, "-g", cfg.Group)
	}

	if len(cfg.Groups) > 0 {
		args = append(args, "-G", strings.Join(cfg.Groups, ","))
	}

	if cfg.Comment != "" {
		args = append(args, "-c", fmt.Sprintf("\"%s\"", cfg.Comment))
	}

	if cfg.Home != "" {
		args = append(args, "-d", cfg.Home)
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
		args = append(args, "-s", cfg.Shell)
	}

	if cfg.System {
		args = append(args, "-r")
	}

	if cfg.Expires != nil {
		args = append(args, "-e", strconv.FormatInt(*cfg.Expires, 10))
	}

	if cfg.Password != "" {
		args = append(args, "-p", fmt.Sprintf("\"%s\"", cfg.Password))
	}

	args = append(args, cfg.Name)

	return strings.Join(args, " ")
}

func (u *UserModule) buildUserModCommand(cfg *UserConfig, targetOS string) string {
	var args []string

	if strings.ToLower(targetOS) == "windows" {
		// Windows doesn't have a direct usermod equivalent
		// We would need to use multiple commands
		return ""
	}

	// Unix/Linux user modification
	hasChanges := false

	args = append(args, "usermod")

	if cfg.UID != nil {
		args = append(args, "-u", strconv.Itoa(*cfg.UID))
		hasChanges = true
	}

	if cfg.GID != nil {
		args = append(args, "-g", strconv.Itoa(*cfg.GID))
		hasChanges = true
	} else if cfg.Group != "" {
		args = append(args, "-g", cfg.Group)
		hasChanges = true
	}

	if len(cfg.Groups) > 0 {
		if cfg.Append {
			args = append(args, "-a", "-G", strings.Join(cfg.Groups, ","))
		} else {
			args = append(args, "-G", strings.Join(cfg.Groups, ","))
		}
		hasChanges = true
	}

	if cfg.Comment != "" {
		args = append(args, "-c", fmt.Sprintf("\"%s\"", cfg.Comment))
		hasChanges = true
	}

	if cfg.Home != "" {
		args = append(args, "-d", cfg.Home)
		if cfg.MoveHome {
			args = append(args, "-m")
		}
		hasChanges = true
	}

	if cfg.Shell != "" {
		args = append(args, "-s", cfg.Shell)
		hasChanges = true
	}

	if cfg.Expires != nil {
		args = append(args, "-e", strconv.FormatInt(*cfg.Expires, 10))
		hasChanges = true
	}

	if cfg.Password != "" {
		args = append(args, "-p", fmt.Sprintf("\"%s\"", cfg.Password))
		hasChanges = true
	}

	if !hasChanges {
		return ""
	}

	args = append(args, cfg.Name)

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
