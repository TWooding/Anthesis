package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// GroupModule handles group management across different operating systems
type GroupModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// GroupConfig represents configuration for group operations
type GroupConfig struct {
	Name    string   `yaml:"name" json:"name"`
	State   string   `yaml:"state,omitempty" json:"state,omitempty"` // present, absent
	GID     *int     `yaml:"gid,omitempty" json:"gid,omitempty"`
	System  bool     `yaml:"system,omitempty" json:"system,omitempty"`
	Members []string `yaml:"members,omitempty" json:"members,omitempty"`
	Append  bool     `yaml:"append,omitempty" json:"append,omitempty"` // member append mode on Linux/Unix
}

// NewGroupModule creates a new group module
func NewGroupModule(connManager connector.Manager, logger logger.Logger) *GroupModule {
	return &GroupModule{connManager: connManager, logger: logger}
}

func (g *GroupModule) Name() string {
	return "group"
}

func (g *GroupModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"name", "state", "gid", "system", "members", "append"},
	}
}

func (g *GroupModule) Validate(config any) error {
	configMap, err := module.ValidateConfigMap("group", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("group", configMap, g.ConfigSchema()); err != nil {
		return err
	}

	if _, err := module.ParseRequiredStringField("group", configMap, "name"); err != nil {
		return err
	}

	state, err := module.ParseOptionalStringField("group", configMap, "state")
	if err != nil {
		return err
	}
	if state == "" {
		state = "present"
	}

	validStates := []string{"present", "absent"}
	if !slices.Contains(validStates, state) {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	if state == "present" {
		if _, err := module.ParseOptionalStringSliceField("group", configMap, "members"); err != nil {
			return err
		}
	}

	return nil
}

func (g *GroupModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := g.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, g.connManager, g.logger)
	if err != nil {
		return nil, err
	}

	exists, currentGID, currentMembers, err := g.fetchGroupState(ctx, cfg.Name, hostCtx.OSFamily, hostCtx.IsRemote, hostCtx.HostID)
	if err != nil {
		return nil, err
	}

	changes := []string{}
	willChange := false

	switch cfg.State {
	case "present":
		if !exists {
			changes = append(changes, fmt.Sprintf("Create group %s", cfg.Name))
			// Apply syncs members right after creating the group.
			if len(cfg.Members) > 0 {
				changes = append(changes, fmt.Sprintf("Set group members to [%s] for group %s", strings.Join(cfg.Members, ", "), cfg.Name))
			}
			willChange = true
		} else {
			if cfg.GID != nil && *cfg.GID != currentGID {
				changes = append(changes, fmt.Sprintf("Update GID from %d to %d", currentGID, *cfg.GID))
				willChange = true
			}

			if len(cfg.Members) > 0 {
				if !sameStringSet(cfg.Members, currentMembers) {
					if cfg.Append {
						changes = append(changes, fmt.Sprintf("Append members [%s] to group %s", strings.Join(cfg.Members, ", "), cfg.Name))
					} else {
						changes = append(changes, fmt.Sprintf("Set group members to [%s] for group %s", strings.Join(cfg.Members, ", "), cfg.Name))
					}
					willChange = true
				}
			}
		}
	case "absent":
		if exists {
			changes = append(changes, fmt.Sprintf("Remove group %s", cfg.Name))
			willChange = true
		}
	}

	if !willChange {
		if cfg.State == "present" {
			changes = append(changes, fmt.Sprintf("Ensure group %s is present", cfg.Name))
		} else {
			changes = append(changes, fmt.Sprintf("Ensure group %s is absent", cfg.Name))
		}
	}

	return &module.PlanResult{WillChange: willChange, Changes: changes, Details: map[string]any{"group": cfg.Name, "state": cfg.State, "current": map[string]any{"gid": currentGID, "members": currentMembers}}}, nil
}

func (g *GroupModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := g.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, g.connManager, g.logger)
	if err != nil {
		return nil, err
	}

	exists, currentGID, currentMembers, err := g.fetchGroupState(ctx, cfg.Name, hostCtx.OSFamily, hostCtx.IsRemote, hostCtx.HostID)
	if err != nil {
		return nil, err
	}

	if hostCtx.IsRemote {
		return g.applyRemoteGroup(ctx, hostCtx.Connection, cfg, hostCtx.OSFamily, exists, currentGID, currentMembers, hostCtx.Escalation)
	}

	return g.applyLocalGroup(ctx, cfg, exists, currentGID, currentMembers)
}

func (g *GroupModule) parseConfig(config any) (*GroupConfig, error) {
	configMap, err := module.ValidateConfigMap("group", config)
	if err != nil {
		return nil, err
	}

	cfg := &GroupConfig{State: "present"}

	cfg.Name, err = module.ParseRequiredStringField("group", configMap, "name")
	if err != nil {
		return nil, err
	}

	if cfg.State, err = module.ParseOptionalStringField("group", configMap, "state"); err != nil {
		return nil, err
	}
	if cfg.State == "" {
		cfg.State = "present"
	}

	if cfg.GID, err = module.ParseOptionalIntField("group", configMap, "gid"); err != nil {
		return nil, err
	}

	if cfg.System, err = module.ParseOptionalBoolField("group", configMap, "system"); err != nil {
		return nil, err
	}

	if cfg.Members, err = module.ParseOptionalStringSliceField("group", configMap, "members"); err != nil {
		return nil, err
	}

	if cfg.Append, err = module.ParseOptionalBoolField("group", configMap, "append"); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (g *GroupModule) fetchGroupState(ctx context.Context, name, targetOS string, isRemote bool, hostID string) (bool, int, []string, error) {
	if isRemote {
		if g.connManager == nil {
			return false, 0, nil, fmt.Errorf("connection manager not initialized for remote operation")
		}

		conn, err := g.connManager.GetConnection(hostID)
		if err != nil {
			return false, 0, nil, fmt.Errorf("failed to get connection: %w", err)
		}

		return g.checkRemoteGroupState(ctx, conn, name, targetOS)
	}

	return g.checkLocalGroupState(ctx, name)
}

func (g *GroupModule) checkLocalGroupState(ctx context.Context, name string) (bool, int, []string, error) {
	if strings.EqualFold(runtime.GOOS, "windows") {
		return g.checkWindowsGroupState(ctx, name)
	}

	if strings.EqualFold(runtime.GOOS, "darwin") {
		return g.checkMacOSGroupState(ctx, name)
	}

	cmd := exec.CommandContext(ctx, "getent", "group", name)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			if exitErr.ExitCode() == 2 || strings.TrimSpace(string(output)) == "" {
				return false, 0, nil, nil
			}
		}
		return false, 0, nil, fmt.Errorf("failed to query local group state: %w, output: %s", err, string(output))
	}

	line := strings.TrimSpace(string(output))
	if line == "" {
		return false, 0, nil, nil
	}

	parts := strings.Split(line, ":")
	if len(parts) < 3 {
		return false, 0, nil, fmt.Errorf("unexpected getent output for group %s: %s", name, line)
	}

	gid, err := strconv.Atoi(parts[2])
	if err != nil {
		return false, 0, nil, fmt.Errorf("invalid gid for group %s: %w", name, err)
	}

	members := []string{}
	if len(parts) >= 4 && strings.TrimSpace(parts[3]) != "" {
		members = strings.Split(strings.TrimSpace(parts[3]), ",")
	}

	return true, gid, members, nil
}

func (g *GroupModule) checkWindowsGroupState(ctx context.Context, name string) (bool, int, []string, error) {
	// cmd.exe arg escaping is limited: a '"' in the name/member would break out of these double quotes.
	cmd := exec.CommandContext(ctx, "cmd", "/C", fmt.Sprintf("net localgroup \"%s\"", name))
	output, err := cmd.CombinedOutput()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			if exitErr.ExitCode() == 2 || exitErr.ExitCode() == 1 {
				return false, 0, nil, nil
			}
		}
		return false, 0, nil, fmt.Errorf("failed to query windows group state: %w, output: %s", err, string(output))
	}

	text := string(output)
	if strings.Contains(text, "There is no domain user or group by that name") || strings.Contains(text, "The system cannot find the file specified") {
		return false, 0, nil, nil
	}

	members := []string{}
	lines := strings.Split(text, "\n")
	inMembers := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "---" || strings.HasPrefix(trim, "-----") {
			inMembers = true
			continue
		}
		if inMembers {
			if trim == "The command completed successfully." || trim == "" {
				break
			}
			members = append(members, trim)
		}
	}

	return true, 0, members, nil
}

func (g *GroupModule) checkRemoteGroupState(ctx context.Context, conn connector.Connection, name, targetOS string) (bool, int, []string, error) {
	lowerOS := strings.ToLower(targetOS)
	if strings.Contains(lowerOS, "windows") {
		return g.checkRemoteWindowsGroupState(ctx, conn, name)
	}

	if strings.Contains(lowerOS, "darwin") {
		return g.checkRemoteMacOSGroupState(ctx, conn, name)
	}

	cmdStr := fmt.Sprintf("getent group %s", name)
	result, err := conn.ExecuteCommand(ctx, cmdStr)
	if err != nil {
		return false, 0, nil, fmt.Errorf("failed to query remote group state: %w", err)
	}

	line := strings.TrimSpace(result.Stdout)
	if line == "" {
		return false, 0, nil, nil
	}

	parts := strings.Split(line, ":")
	if len(parts) < 3 {
		return false, 0, nil, fmt.Errorf("unexpected remote getent output for group %s: %s", name, line)
	}

	gid, err := strconv.Atoi(parts[2])
	if err != nil {
		return false, 0, nil, fmt.Errorf("invalid gid for group %s: %w", name, err)
	}

	members := []string{}
	if len(parts) >= 4 && strings.TrimSpace(parts[3]) != "" {
		members = strings.Split(strings.TrimSpace(parts[3]), ",")
	}

	return true, gid, members, nil
}

func (g *GroupModule) checkRemoteWindowsGroupState(ctx context.Context, conn connector.Connection, name string) (bool, int, []string, error) {
	nameArg, qErr := cmdQuote(name)
	if qErr != nil {
		return false, 0, nil, qErr
	}
	cmdStr := fmt.Sprintf("cmd /C net localgroup %s", nameArg)
	result, err := conn.ExecuteCommand(ctx, cmdStr)
	if err != nil {
		if result != nil && (strings.Contains(result.Stderr, "There is no such global user or group") || strings.Contains(result.Stderr, "The system cannot find the file specified")) {
			return false, 0, nil, nil
		}
		return false, 0, nil, fmt.Errorf("failed to query remote windows group state: %w", err)
	}
	if result == nil {
		return false, 0, nil, fmt.Errorf("failed to query remote windows group state: nil result")
	}
	combined := result.Stdout + "\n" + result.Stderr
	if result.ExitCode != 0 {
		if result.ExitCode == 1 || result.ExitCode == 2 ||
			strings.Contains(combined, "1376") ||
			strings.Contains(combined, "does not exist") ||
			strings.Contains(combined, "There is no such global user or group") ||
			strings.Contains(combined, "There is no domain user or group") ||
			strings.Contains(combined, "The system cannot find the file specified") {
			return false, 0, nil, nil
		}
		return false, 0, nil, fmt.Errorf("net localgroup %s failed (exit %d): %s", name, result.ExitCode, strings.TrimSpace(combined))
	}

	text := result.Stdout
	members := []string{}
	lines := strings.Split(text, "\n")
	inMembers := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "---" || strings.HasPrefix(trim, "-----") {
			inMembers = true
			continue
		}
		if inMembers {
			if trim == "The command completed successfully." || trim == "" {
				break
			}
			members = append(members, trim)
		}
	}

	return true, 0, members, nil
}

func (g *GroupModule) applyLocalGroup(ctx context.Context, cfg *GroupConfig, exists bool, currentGID int, currentMembers []string) (*module.ApplyResult, error) {
	changed := false
	messages := []string{}

	switch cfg.State {
	case "present":
		if !exists {
			cmd, err := g.buildGroupAddCommand(cfg)
			if err != nil {
				return nil, err
			}

			if err := executeLocalCommand(ctx, cmd); err != nil {
				return nil, err
			}

			changed = true
			messages = append(messages, fmt.Sprintf("Created group %s", cfg.Name))
		} else if cfg.GID != nil && *cfg.GID != currentGID {
			cmd := fmt.Sprintf("groupmod -g %d %s", *cfg.GID, shellQuote(cfg.Name))
			if err := executeLocalCommand(ctx, cmd); err != nil {
				return nil, err
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Updated GID for group %s", cfg.Name))
		}

		// Members are synced for new and existing groups alike; a just-created
		// group starts empty.
		if len(cfg.Members) > 0 {
			memberChanges, err := g.syncGroupMembersLocal(ctx, cfg, currentMembers)
			if err != nil {
				return nil, err
			}
			if len(memberChanges) > 0 {
				changed = true
				messages = append(messages, memberChanges...)
			}
		}
	case "absent":
		if exists {
			cmd := fmt.Sprintf("groupdel %s", shellQuote(cfg.Name))
			if err := executeLocalCommand(ctx, cmd); err != nil {
				return nil, err
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Removed group %s", cfg.Name))
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(messages, "; ")
	}

	return &module.ApplyResult{Changed: changed, Message: message, Changes: messages, Details: map[string]any{"group": cfg.Name, "state": cfg.State}}, nil
}

func (g *GroupModule) applyRemoteGroup(ctx context.Context, conn connector.Connection, cfg *GroupConfig, targetOS string, exists bool, currentGID int, currentMembers []string, escConfig connector.EscalationConfig) (*module.ApplyResult, error) {
	changed := false
	messages := []string{}

	isWindows := strings.Contains(strings.ToLower(targetOS), "windows")

	switch cfg.State {
	case "present":
		if !exists {
			cmd := g.buildRemoteGroupAddCommand(cfg, targetOS)
			if isWindows {
				if res, err := conn.ExecuteCommand(ctx, cmd); err != nil || (res != nil && res.ExitCode != 0) {
					return nil, fmt.Errorf("failed to create Windows group %s: %s", cfg.Name, getErrorMsg(res, err))
				}
			} else {
				if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
					return nil, err
				}
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Created group %s", cfg.Name))
		} else if cfg.GID != nil && !isWindows && *cfg.GID != currentGID {
			cmd := fmt.Sprintf("groupmod -g %d %s", *cfg.GID, shellQuote(cfg.Name))
			if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
				return nil, err
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Updated GID for group %s", cfg.Name))
		}

		// Members are synced for new and existing groups alike; a just-created
		// group starts empty.
		if len(cfg.Members) > 0 {
			memberChanges, err := g.syncGroupMembersRemote(ctx, conn, cfg, targetOS, currentMembers, escConfig)
			if err != nil {
				return nil, err
			}
			if len(memberChanges) > 0 {
				changed = true
				messages = append(messages, memberChanges...)
			}
		}
	case "absent":
		if exists {
			if isWindows {
				nameArg, qErr := cmdQuote(cfg.Name)
				if qErr != nil {
					return nil, qErr
				}
				cmd := fmt.Sprintf("cmd /C net localgroup %s /delete", nameArg)
				if res, err := conn.ExecuteCommand(ctx, cmd); err != nil || (res != nil && res.ExitCode != 0) {
					return nil, fmt.Errorf("failed to remove Windows group %s: %s", cfg.Name, getErrorMsg(res, err))
				}
			} else {
				cmd := fmt.Sprintf("groupdel %s", shellQuote(cfg.Name))
				if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
					return nil, err
				}
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Removed group %s", cfg.Name))
		}
	}

	message := "No changes required"
	if changed {
		message = strings.Join(messages, "; ")
	}

	return &module.ApplyResult{Changed: changed, Message: message, Changes: messages, Details: map[string]any{"group": cfg.Name, "state": cfg.State}}, nil
}

func (g *GroupModule) checkMacOSGroupState(ctx context.Context, name string) (bool, int, []string, error) {
	cmd := exec.CommandContext(ctx, "dscl", ".", "-read", "/Groups/"+name)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if strings.Contains(string(output), "eDSObjectNotFound") {
			return false, 0, nil, nil
		}
		return false, 0, nil, err
	}
	return g.parseDsclOutput(string(output))
}

func (g *GroupModule) checkRemoteMacOSGroupState(ctx context.Context, conn connector.Connection, name string) (bool, int, []string, error) {
	cmd := "dscl . -read " + shellQuote("/Groups/"+name)
	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		if strings.Contains(res.Stderr, "eDSObjectNotFound") {
			return false, 0, nil, nil
		}
		return false, 0, nil, err
	}
	return g.parseDsclOutput(res.Stdout)
}

func (g *GroupModule) parseDsclOutput(output string) (bool, int, []string, error) {
	lines := strings.Split(output, "\n")
	gid := 0
	members := []string{}
	found := false
	for _, line := range lines {
		if strings.HasPrefix(line, "PrimaryGroupID:") {
			found = true
			fmt.Sscanf(line, "PrimaryGroupID: %d", &gid)
		}
		if strings.HasPrefix(line, "GroupMembership:") {
			members = strings.Fields(strings.TrimPrefix(line, "GroupMembership:"))
		}
	}
	return found, gid, members, nil
}

func (g *GroupModule) buildGroupAddCommand(cfg *GroupConfig) (string, error) {
	if cfg.Name == "" {
		return "", fmt.Errorf("group name required")
	}

	if strings.EqualFold(runtime.GOOS, "windows") {
		// cmd.exe arg escaping is limited: a '"' in the name/member would break out of these double quotes.
		return fmt.Sprintf("cmd /C net localgroup \"%s\" /add", cfg.Name), nil
	}

	args := []string{"groupadd"}
	if cfg.System {
		args = append(args, "-r")
	}
	if cfg.GID != nil {
		args = append(args, "-g", strconv.Itoa(*cfg.GID))
	}
	args = append(args, shellQuote(cfg.Name))

	return strings.Join(args, " "), nil
}

func (g *GroupModule) buildRemoteGroupAddCommand(cfg *GroupConfig, targetOS string) string {
	lowerOS := strings.ToLower(targetOS)
	if strings.Contains(lowerOS, "windows") {
		// cmd.exe arg escaping is limited: a '"' in the name/member would break out of these double quotes.
		return fmt.Sprintf("cmd /C net localgroup \"%s\" /add", cfg.Name)
	}

	if strings.Contains(lowerOS, "darwin") {
		// macOS: basic group creation
		return fmt.Sprintf("dseditgroup -o create %s", shellQuote(cfg.Name))
	}

	args := []string{"groupadd"}
	if cfg.System {
		args = append(args, "-r")
	}
	if cfg.GID != nil {
		args = append(args, "-g", strconv.Itoa(*cfg.GID))
	}
	args = append(args, shellQuote(cfg.Name))
	return strings.Join(args, " ")
}

func (g *GroupModule) syncGroupMembersLocal(ctx context.Context, cfg *GroupConfig, currentMembers []string) ([]string, error) {
	if strings.EqualFold(runtime.GOOS, "windows") {
		return g.syncGroupMembersWindowsLocal(ctx, cfg, currentMembers)
	}

	if cfg.Append {
		changes := []string{}
		for _, member := range cfg.Members {
			if !slices.Contains(currentMembers, member) {
				cmd := fmt.Sprintf("usermod -a -G %s %s", shellQuote(cfg.Name), shellQuote(member))
				if err := executeLocalCommand(ctx, cmd); err != nil {
					return nil, err
				}
				changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
			}
		}
		return changes, nil
	}

	// Overwrite membership — skipped when it already matches, the same
	// comparison Plan uses.
	if len(cfg.Members) == 0 || sameStringSet(cfg.Members, currentMembers) {
		return nil, nil
	}

	memberList := strings.Join(cfg.Members, ",")
	cmd := fmt.Sprintf("gpasswd -M %s %s", shellQuote(memberList), shellQuote(cfg.Name))
	if err := executeLocalCommand(ctx, cmd); err != nil {
		return nil, err
	}

	return []string{fmt.Sprintf("Set group %s members to [%s]", cfg.Name, strings.Join(cfg.Members, ", "))}, nil
}

func (g *GroupModule) syncGroupMembersWindowsLocal(ctx context.Context, cfg *GroupConfig, currentMembers []string) ([]string, error) {
	changes := []string{}

	if cfg.Append {
		for _, member := range cfg.Members {
			if !slices.Contains(currentMembers, member) {
				// cmd.exe arg escaping is limited: a '"' in the name/member would break out of these double quotes.
				cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" \"%s\" /add", cfg.Name, member)
				if err := executeLocalCommand(ctx, cmd); err != nil {
					return nil, err
				}
				changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
			}
		}
		return changes, nil
	}

	// non-append: remove users not in desired list and add missing ones
	for _, member := range currentMembers {
		if !slices.Contains(cfg.Members, member) {
			// cmd.exe arg escaping is limited: a '"' in the name/member would break out of these double quotes.
			cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" \"%s\" /delete", cfg.Name, member)
			if err := executeLocalCommand(ctx, cmd); err != nil {
				return nil, err
			}
			changes = append(changes, fmt.Sprintf("Removed %s from group %s", member, cfg.Name))
		}
	}

	for _, member := range cfg.Members {
		if !slices.Contains(currentMembers, member) {
			// cmd.exe arg escaping is limited: a '"' in the name/member would break out of these double quotes.
			cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" \"%s\" /add", cfg.Name, member)
			if err := executeLocalCommand(ctx, cmd); err != nil {
				return nil, err
			}
			changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
		}
	}

	return changes, nil
}

func (g *GroupModule) syncGroupMembersRemote(ctx context.Context, conn connector.Connection, cfg *GroupConfig, targetOS string, currentMembers []string, escConfig connector.EscalationConfig) ([]string, error) {
	isWindows := strings.Contains(strings.ToLower(targetOS), "windows")
	changes := []string{}

	if isWindows {
		nameArg, qErr := cmdQuote(cfg.Name)
		if qErr != nil {
			return nil, qErr
		}
		if cfg.Append {
			for _, member := range cfg.Members {
				if !slices.Contains(currentMembers, member) {
					memArg, mErr := cmdQuote(member)
					if mErr != nil {
						return nil, mErr
					}
					cmd := fmt.Sprintf("cmd /C net localgroup %s %s /add", nameArg, memArg)
					if res, err := conn.ExecuteCommand(ctx, cmd); err != nil || (res != nil && res.ExitCode != 0) {
						return nil, fmt.Errorf("failed to add %s to group %s: %s", member, cfg.Name, getErrorMsg(res, err))
					}
					changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
				}
			}
			return changes, nil
		}

		for _, member := range currentMembers {
			if !slices.Contains(cfg.Members, member) {
				memArg, mErr := cmdQuote(member)
				if mErr != nil {
					return nil, mErr
				}
				cmd := fmt.Sprintf("cmd /C net localgroup %s %s /delete", nameArg, memArg)
				if res, err := conn.ExecuteCommand(ctx, cmd); err != nil || (res != nil && res.ExitCode != 0) {
					return nil, fmt.Errorf("failed to remove %s from group %s: %s", member, cfg.Name, getErrorMsg(res, err))
				}
				changes = append(changes, fmt.Sprintf("Removed %s from group %s", member, cfg.Name))
			}
		}

		for _, member := range cfg.Members {
			if !slices.Contains(currentMembers, member) {
				memArg, mErr := cmdQuote(member)
				if mErr != nil {
					return nil, mErr
				}
				cmd := fmt.Sprintf("cmd /C net localgroup %s %s /add", nameArg, memArg)
				if res, err := conn.ExecuteCommand(ctx, cmd); err != nil || (res != nil && res.ExitCode != 0) {
					return nil, fmt.Errorf("failed to add %s to group %s: %s", member, cfg.Name, getErrorMsg(res, err))
				}
				changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
			}
		}

		return changes, nil
	}

	// Linux/Unix remote
	if cfg.Append {
		for _, member := range cfg.Members {
			if !slices.Contains(currentMembers, member) {
				cmd := fmt.Sprintf("usermod -a -G %s %s", shellQuote(cfg.Name), shellQuote(member))
				if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
					return nil, err
				}
				changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
			}
		}
		return changes, nil
	}

	if len(cfg.Members) > 0 && !sameStringSet(cfg.Members, currentMembers) {
		memberList := strings.Join(cfg.Members, ",")
		cmd := fmt.Sprintf("gpasswd -M %s %s", shellQuote(memberList), shellQuote(cfg.Name))
		if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
			return nil, err
		}
		changes = append(changes, fmt.Sprintf("Set group %s members to [%s]", cfg.Name, strings.Join(cfg.Members, ", ")))
	}

	return changes, nil
}
