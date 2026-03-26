package module

import (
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

func (g *GroupModule) Version() string {
	return "1.0.0"
}

func (g *GroupModule) Validate(config any) error {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return fmt.Errorf("configuration must be a map")
	}

	name, ok := configMap["name"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return fmt.Errorf("group name is required")
	}

	state := "present"
	if st, exists := configMap["state"]; exists {
		stateStr, ok := st.(string)
		if !ok {
			return fmt.Errorf("state must be a string")
		}
		state = strings.ToLower(strings.TrimSpace(stateStr))
	}

	validStates := []string{"present", "absent"}
	if !slices.Contains(validStates, state) {
		return fmt.Errorf("state must be one of: %s", strings.Join(validStates, ", "))
	}

	if state == "present" {
		if members, exists := configMap["members"]; exists {
			_, ok := members.([]interface{})
			if !ok {
				_, ok2 := members.([]string)
				if !ok2 {
					return fmt.Errorf("members must be array of strings")
				}
			}
		}
	}

	return nil
}

func (g *GroupModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfg, err := g.parseConfig(config)
	if err != nil {
		return nil, err
	}

	configMap, _ := config.(map[string]interface{})
	hostID, hostExists := configMap["_host"].(string)
	targetOS := getTargetOS(configMap)

	isRemote := hostExists && hostID != "localhost"

	exists, currentGID, currentMembers, err := g.fetchGroupState(ctx, cfg.Name, targetOS, isRemote, hostID)
	if err != nil {
		return nil, err
	}

	changes := []string{}
	willChange := false

	switch cfg.State {
	case "present":
		if !exists {
			changes = append(changes, fmt.Sprintf("Create group %s", cfg.Name))
			willChange = true
		} else {
			if cfg.GID != nil && *cfg.GID != currentGID {
				changes = append(changes, fmt.Sprintf("Update GID from %d to %d", currentGID, *cfg.GID))
				willChange = true
			}

			if len(cfg.Members) > 0 {
				if !membersEqual(cfg.Members, currentMembers) {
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

	return &PlanResult{WillChange: willChange, Changes: changes, Details: map[string]interface{}{"group": cfg.Name, "state": cfg.State, "current": map[string]interface{}{"gid": currentGID, "members": currentMembers}}}, nil
}

func (g *GroupModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfg, err := g.parseConfig(config)
	if err != nil {
		return nil, err
	}

	configMap, _ := config.(map[string]interface{})
	hostID, hostExists := configMap["_host"].(string)
	hostPassword, _ := configMap["_host_password"].(string)
	targetOS := getTargetOS(configMap)

	isRemote := hostExists && hostID != "localhost"

	exists, currentGID, currentMembers, err := g.fetchGroupState(ctx, cfg.Name, targetOS, isRemote, hostID)
	if err != nil {
		return nil, err
	}

	if isRemote {
		if g.connManager == nil {
			return nil, fmt.Errorf("connection manager not initialized for remote operation")
		}

		conn, err := g.connManager.GetConnection(hostID)
		if err != nil {
			return nil, fmt.Errorf("failed to get connection: %w", err)
		}

		escConfig := connector.EscalationConfig{
			Method:   "sudo",
			Password: hostPassword,
		}

		return g.applyRemoteGroup(ctx, conn, cfg, targetOS, exists, currentGID, currentMembers, escConfig)
	}

	return g.applyLocalGroup(ctx, cfg, exists, currentGID, currentMembers)
}

func (g *GroupModule) parseConfig(config any) (*GroupConfig, error) {
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("expected config to be a map, got %T", config)
	}

	cfg := &GroupConfig{State: "present"}

	if name, ok := configMap["name"].(string); ok {
		cfg.Name = strings.TrimSpace(name)
	}
	if cfg.Name == "" {
		return nil, fmt.Errorf("group name is required")
	}

	if state, ok := configMap["state"].(string); ok {
		cfg.State = strings.ToLower(strings.TrimSpace(state))
	}

	if gid, ok := configMap["gid"].(int); ok {
		cfg.GID = &gid
	} else if gidf, ok := configMap["gid"].(float64); ok {
		id := int(gidf)
		cfg.GID = &id
	}

	if system, ok := configMap["system"].(bool); ok {
		cfg.System = system
	}

	if members, ok := configMap["members"].([]interface{}); ok {
		for _, member := range members {
			if m, ok := member.(string); ok {
				cfg.Members = append(cfg.Members, strings.TrimSpace(m))
			}
		}
	} else if members, ok := configMap["members"].([]string); ok {
		cfg.Members = members
	}

	if appendFlag, ok := configMap["append"].(bool); ok {
		cfg.Append = appendFlag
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
	cmdStr := fmt.Sprintf("cmd /C net localgroup \"%s\"", name)
	result, err := conn.ExecuteCommand(ctx, cmdStr)
	if err != nil {
		if strings.Contains(result.Stderr, "There is no such global user or group") || strings.Contains(result.Stderr, "The system cannot find the file specified") {
			return false, 0, nil, nil
		}
		return false, 0, nil, fmt.Errorf("failed to query remote windows group state: %w", err)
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

func (g *GroupModule) applyLocalGroup(ctx context.Context, cfg *GroupConfig, exists bool, currentGID int, currentMembers []string) (*ApplyResult, error) {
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
		} else {
			if cfg.GID != nil && *cfg.GID != currentGID {
				cmd := fmt.Sprintf("groupmod -g %d %s", *cfg.GID, escapeShellArg(cfg.Name))
				if err := executeLocalCommand(ctx, cmd); err != nil {
					return nil, err
				}
				changed = true
				messages = append(messages, fmt.Sprintf("Updated GID for group %s", cfg.Name))
			}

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
		}
	case "absent":
		if exists {
			cmd := fmt.Sprintf("groupdel %s", escapeShellArg(cfg.Name))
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

	return &ApplyResult{Changed: changed, Message: message, Changes: messages, Details: map[string]interface{}{"group": cfg.Name, "state": cfg.State}}, nil
}

func (g *GroupModule) applyRemoteGroup(ctx context.Context, conn connector.Connection, cfg *GroupConfig, targetOS string, exists bool, currentGID int, currentMembers []string, escConfig connector.EscalationConfig) (*ApplyResult, error) {
	changed := false
	messages := []string{}

	isWindows := strings.Contains(strings.ToLower(targetOS), "windows")

	switch cfg.State {
	case "present":
		if !exists {
			cmd := g.buildRemoteGroupAddCommand(cfg, targetOS)
			if isWindows {
				if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
					return nil, err
				}
			} else {
				if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
					return nil, err
				}
			}
			changed = true
			messages = append(messages, fmt.Sprintf("Created group %s", cfg.Name))
		} else {
			if cfg.GID != nil && !isWindows && *cfg.GID != currentGID {
				cmd := fmt.Sprintf("groupmod -g %d %s", *cfg.GID, escapeShellArg(cfg.Name))
				if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
					return nil, err
				}
				changed = true
				messages = append(messages, fmt.Sprintf("Updated GID for group %s", cfg.Name))
			}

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
		}
	case "absent":
		if exists {
			if isWindows {
				cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" /delete", cfg.Name)
				if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
					return nil, err
				}
			} else {
				cmd := fmt.Sprintf("groupdel %s", escapeShellArg(cfg.Name))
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

	return &ApplyResult{Changed: changed, Message: message, Changes: messages, Details: map[string]interface{}{"group": cfg.Name, "state": cfg.State}}, nil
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
	cmd := "dscl . -read /Groups/" + escapeShellArg(name)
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
		return fmt.Sprintf("cmd /C net localgroup \"%s\" /add", cfg.Name), nil
	}

	args := []string{"groupadd"}
	if cfg.System {
		args = append(args, "-r")
	}
	if cfg.GID != nil {
		args = append(args, "-g", strconv.Itoa(*cfg.GID))
	}
	args = append(args, escapeShellArg(cfg.Name))

	return strings.Join(args, " "), nil
}

func (g *GroupModule) buildRemoteGroupAddCommand(cfg *GroupConfig, targetOS string) string {
	lowerOS := strings.ToLower(targetOS)
	if strings.Contains(lowerOS, "windows") {
		return fmt.Sprintf("cmd /C net localgroup \"%s\" /add", cfg.Name)
	}

	if strings.Contains(lowerOS, "darwin") {
		// macOS: basic group creation
		return fmt.Sprintf("dseditgroup -o create %s", escapeShellArg(cfg.Name))
	}

	args := []string{"groupadd"}
	if cfg.System {
		args = append(args, "-r")
	}
	if cfg.GID != nil {
		args = append(args, "-g", strconv.Itoa(*cfg.GID))
	}
	args = append(args, escapeShellArg(cfg.Name))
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
				cmd := fmt.Sprintf("usermod -a -G %s %s", escapeShellArg(cfg.Name), escapeShellArg(member))
				if err := executeLocalCommand(ctx, cmd); err != nil {
					return nil, err
				}
				changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
			}
		}
		return changes, nil
	}

	// Overwrite membership
	if len(cfg.Members) == 0 {
		return nil, nil
	}

	memberList := strings.Join(cfg.Members, ",")
	cmd := fmt.Sprintf("gpasswd -M %s %s", escapeShellArg(memberList), escapeShellArg(cfg.Name))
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
			cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" \"%s\" /delete", cfg.Name, member)
			if err := executeLocalCommand(ctx, cmd); err != nil {
				return nil, err
			}
			changes = append(changes, fmt.Sprintf("Removed %s from group %s", member, cfg.Name))
		}
	}

	for _, member := range cfg.Members {
		if !slices.Contains(currentMembers, member) {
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
		if cfg.Append {
			for _, member := range cfg.Members {
				if !slices.Contains(currentMembers, member) {
					cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" \"%s\" /add", cfg.Name, member)
					if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
						return nil, err
					}
					changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
				}
			}
			return changes, nil
		}

		for _, member := range currentMembers {
			if !slices.Contains(cfg.Members, member) {
				cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" \"%s\" /delete", cfg.Name, member)
				if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
					return nil, err
				}
				changes = append(changes, fmt.Sprintf("Removed %s from group %s", member, cfg.Name))
			}
		}

		for _, member := range cfg.Members {
			if !slices.Contains(currentMembers, member) {
				cmd := fmt.Sprintf("cmd /C net localgroup \"%s\" \"%s\" /add", cfg.Name, member)
				if _, err := conn.ExecuteCommand(ctx, cmd); err != nil {
					return nil, err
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
				cmd := fmt.Sprintf("usermod -a -G %s %s", escapeShellArg(cfg.Name), escapeShellArg(member))
				if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
					return nil, err
				}
				changes = append(changes, fmt.Sprintf("Added %s to group %s", member, cfg.Name))
			}
		}
		return changes, nil
	}

	if len(cfg.Members) > 0 {
		memberList := strings.Join(cfg.Members, ",")
		cmd := fmt.Sprintf("gpasswd -M %s %s", escapeShellArg(memberList), escapeShellArg(cfg.Name))
		if _, err := conn.ExecuteEscalatedCommand(ctx, cmd, escConfig); err != nil {
			return nil, err
		}
		changes = append(changes, fmt.Sprintf("Set group %s members to [%s]", cfg.Name, strings.Join(cfg.Members, ", ")))
	}

	return changes, nil
}

func membersEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	slices.Sort(as)
	slices.Sort(bs)

	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}

	return true
}

func getTargetOS(configMap map[string]interface{}) string {
	if configMap == nil {
		return runtime.GOOS
	}
	if targetOS, ok := configMap["_host_os_family"].(string); ok && targetOS != "" {
		return targetOS
	}
	return runtime.GOOS
}

func executeLocalCommand(ctx context.Context, command string) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	if strings.EqualFold(runtime.GOOS, "windows") {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("command failed: %w, output: %s", err, string(output))
	}
	return nil
}

func escapeShellArg(arg string) string {
	if arg == "" {
		return ""
	}
	// Basic escapes for shell argument safety
	specialChars := " \"'`$&|*?~<>^()[]{};"
	if strings.ContainsAny(arg, specialChars) {
		return fmt.Sprintf("'%s'", strings.ReplaceAll(arg, "'", "'\\''"))
	}
	return arg
}
