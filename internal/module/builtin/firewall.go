package builtin

import (
	module "github.com/twooding/anthesis/internal/module"

	"context"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// FirewallModule handles cross-platform firewall rules
type FirewallModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

type firewallHostPasswordKey struct{}

// FirewallConfig represents the desired state of a firewall rule
type FirewallConfig struct {
	Rules    []FirewallRule `yaml:"rules" json:"rules"`
	Provider string         `yaml:"provider,omitempty" json:"provider,omitempty"`
}

type FirewallRule struct {
	Name        string `yaml:"name" json:"name"`                                   // Rule name
	State       string `yaml:"state,omitempty" json:"state,omitempty"`             // present, absent
	Action      string `yaml:"action,omitempty" json:"action,omitempty"`           // allow, deny, reject
	Direction   string `yaml:"direction,omitempty" json:"direction,omitempty"`     // in, out
	Protocol    string `yaml:"protocol,omitempty" json:"protocol,omitempty"`       // tcp, udp, icmp, any
	Port        string `yaml:"port,omitempty" json:"port,omitempty"`               // Single port or range (e.g., "80", "1000-2000")
	Source      string `yaml:"source,omitempty" json:"source,omitempty"`           // IP or CIDR
	Destination string `yaml:"destination,omitempty" json:"destination,omitempty"` // IP or CIDR
	Insert      bool   `yaml:"insert,omitempty" json:"insert,omitempty"`           // Insert at top of chain/list
}

func NewFirewallModule(connManager connector.Manager, logger logger.Logger) *FirewallModule {
	return &FirewallModule{connManager: connManager, logger: logger}
}

func (f *FirewallModule) Name() string {
	return "firewall"
}

func (f *FirewallModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"provider", "rules"},
		ListItemFields: map[string][]string{
			"rules": {"name", "state", "action", "direction", "protocol", "port", "source", "destination", "insert"},
		},
	}
}

func (f *FirewallModule) Validate(config any) error {
	cfgMap, err := module.ValidateConfigMap("firewall", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("firewall", cfgMap, f.ConfigSchema()); err != nil {
		return err
	}

	cfg, err := f.parseConfig(cfgMap)
	if err != nil {
		return err
	}

	if cfg.Provider != "" {
		provider := strings.ToLower(cfg.Provider)
		if provider != "ufw" && provider != "firewalld" && provider != "iptables" {
			return fmt.Errorf("provider must be 'ufw', 'firewalld', or 'iptables'")
		}
	}

	if len(cfg.Rules) == 0 {
		return fmt.Errorf("at least one firewall rule is required")
	}

	if cfg.Provider != "" {
		provider := strings.ToLower(cfg.Provider)
		if provider != "ufw" && provider != "firewalld" && provider != "iptables" {
			return fmt.Errorf("provider must be 'ufw', 'firewalld', or 'iptables'")
		}
	}

	for i, rule := range cfg.Rules {
		if rule.Name == "" {
			return fmt.Errorf("rule %d: firewall rule name is required", i)
		}
		if !isSafeFirewallName(rule.Name) {
			return fmt.Errorf("rule %d: firewall rule name %q contains unsafe characters", i, rule.Name)
		}

		state := strings.ToLower(rule.State)
		if state != "present" && state != "absent" {
			return fmt.Errorf("rule %s: state must be 'present' or 'absent'", rule.Name)
		}

		if state == "present" {
			action := strings.ToLower(rule.Action)
			if action != "allow" && action != "deny" && action != "reject" {
				return fmt.Errorf("rule %s: action must be 'allow', 'deny', or 'reject'", rule.Name)
			}

			dir := strings.ToLower(rule.Direction)
			if dir != "in" && dir != "out" {
				return fmt.Errorf("rule %s: direction must be 'in' or 'out'", rule.Name)
			}
		}

		if rule.Protocol != "" && !isSafeFirewallToken(rule.Protocol) {
			return fmt.Errorf("rule %s: protocol %q contains unsafe characters", rule.Name, rule.Protocol)
		}
		if rule.Port != "" && !isSafeFirewallToken(rule.Port) {
			return fmt.Errorf("rule %s: port %q contains unsafe characters", rule.Name, rule.Port)
		}
		if rule.Source != "" && !isSafeFirewallToken(rule.Source) {
			return fmt.Errorf("rule %s: source %q contains unsafe characters", rule.Name, rule.Source)
		}
		if rule.Destination != "" && !isSafeFirewallToken(rule.Destination) {
			return fmt.Errorf("rule %s: destination %q contains unsafe characters", rule.Name, rule.Destination)
		}
	}

	return nil
}

func (f *FirewallModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, err := f.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, f.connManager, f.logger)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, firewallHostPasswordKey{}, hostCtx.Escalation.Password)

	targetOS := f.resolveOS(ctx, hostCtx)

	willChange := false
	rulePlans := make([]map[string]any, 0)
	changes := []string{}

	for _, rule := range cfg.Rules {
		exists, currentAction, err := f.fetchRuleState(ctx, &rule, targetOS, cfg.Provider, hostCtx.IsRemote, hostCtx.HostID)
		if err != nil {
			return nil, err
		}

		ruleNeedsChange := false
		switch rule.State {
		case "present":
			if !exists {
				ruleNeedsChange = true
				changes = append(changes, fmt.Sprintf("Create firewall rule: %s", rule.Name))
			} else if rule.Action != "" && !strings.EqualFold(currentAction, rule.Action) {
				ruleNeedsChange = true
				changes = append(changes, fmt.Sprintf("Update firewall rule: %s", rule.Name))
			}
		case "absent":
			if exists {
				ruleNeedsChange = true
				changes = append(changes, fmt.Sprintf("Remove firewall rule: %s", rule.Name))
			}
		}

		if ruleNeedsChange {
			willChange = true
		}

		rulePlans = append(rulePlans, map[string]any{
			"name":         rule.Name,
			"needs_change": ruleNeedsChange,
			"exists":       exists,
		})
	}

	return &module.PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]any{
			"rules":  rulePlans,
			"target": hostCtx.OSFamily,
		},
	}, nil
}

func (f *FirewallModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, err := f.parseConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, f.connManager, f.logger)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, firewallHostPasswordKey{}, hostCtx.Escalation.Password)

	targetOS := f.resolveOS(ctx, hostCtx)

	changed := false
	messages := []string{}

	for _, rule := range cfg.Rules {
		exists, currentAction, err := f.fetchRuleState(ctx, &rule, targetOS, cfg.Provider, hostCtx.IsRemote, hostCtx.HostID)
		if err != nil {
			return nil, err
		}

		switch rule.State {
		case "present":
			if !exists {
				if err := f.createRule(ctx, &rule, targetOS, cfg.Provider, hostCtx.IsRemote, hostCtx.HostID); err != nil {
					return nil, err
				}
				changed = true
				messages = append(messages, fmt.Sprintf("Created firewall rule: %s", rule.Name))
			} else if rule.Action != "" && !strings.EqualFold(currentAction, rule.Action) {
				if err := f.deleteRule(ctx, &rule, targetOS, cfg.Provider, hostCtx.IsRemote, hostCtx.HostID); err != nil {
					return nil, err
				}
				if err := f.createRule(ctx, &rule, targetOS, cfg.Provider, hostCtx.IsRemote, hostCtx.HostID); err != nil {
					return nil, err
				}
				changed = true
				messages = append(messages, fmt.Sprintf("Updated firewall rule: %s", rule.Name))
			}
		case "absent":
			if exists {
				if err := f.deleteRule(ctx, &rule, targetOS, cfg.Provider, hostCtx.IsRemote, hostCtx.HostID); err != nil {
					return nil, err
				}
				changed = true
				messages = append(messages, fmt.Sprintf("Removed firewall rule: %s", rule.Name))
			}
		}
	}

	msg := "No changes required"
	if changed {
		msg = strings.Join(messages, "; ")
	}

	return &module.ApplyResult{
		Changed: changed,
		Message: msg,
		Changes: messages,
		Details: map[string]any{
			"provider": cfg.Provider,
			"host":     hostCtx.HostID,
			"changed":  changed,
		},
	}, nil
}

// -- Helpers --

// resolveOS returns a non-empty OS family string, falling back to
// the shared detectOS helper when hostCtx.OSFamily is empty.
func (f *FirewallModule) resolveOS(ctx context.Context, hostCtx *module.TargetHostCtx) string {
	return detectOS(ctx, hostCtx.Connection, hostCtx.OSFamily)
}

func (f *FirewallModule) parseConfig(config any) (*FirewallConfig, error) {
	cfgMap, err := module.ValidateConfigMap("firewall", config)
	if err != nil {
		return nil, err
	}

	cfg := &FirewallConfig{}

	if cfg.Provider, err = module.ParseOptionalStringField("firewall", cfgMap, "provider"); err != nil {
		return nil, err
	}

	if rules, ok := cfgMap["rules"].([]any); ok {
		for _, r := range rules {
			if rm, ok := r.(map[string]any); ok {
				rule := FirewallRule{
					State:     "present",
					Direction: "in",
					Protocol:  "any",
				}
				if v, ok := rm["name"].(string); ok {
					rule.Name = v
				}
				if v, ok := rm["state"].(string); ok {
					rule.State = v
				}
				if v, ok := rm["action"].(string); ok {
					rule.Action = v
				}
				if v, ok := rm["direction"].(string); ok {
					rule.Direction = v
				}
				if v, ok := rm["protocol"].(string); ok {
					rule.Protocol = v
				}
				if v, ok := rm["port"].(string); ok {
					rule.Port = v
				}
				if v, ok := rm["source"].(string); ok {
					rule.Source = v
				}
				if v, ok := rm["destination"].(string); ok {
					rule.Destination = v
				}
				if v, ok := rm["insert"].(bool); ok {
					rule.Insert = v
				}
				cfg.Rules = append(cfg.Rules, rule)
			}
		}
	} else {
		return nil, fmt.Errorf("the 'rules' list is required for the firewall module")
	}

	return cfg, nil
}

func (f *FirewallModule) fetchRuleState(ctx context.Context, rule *FirewallRule, targetOS, provider string, isRemote bool, hostID string) (bool, string, error) {
	lowerOS := strings.ToLower(targetOS)
	if strings.Contains(lowerOS, "windows") {
		return f.checkWindowsRule(ctx, rule.Name, isRemote, hostID)
	}
	if strings.Contains(lowerOS, "linux") {
		return f.checkLinuxRule(ctx, rule, provider, isRemote, hostID)
	}
	if strings.Contains(lowerOS, "darwin") {
		return f.checkMacOSRule(ctx, rule.Name, isRemote, hostID)
	}
	return false, "", fmt.Errorf("unsupported OS: %s", targetOS)
}

// checkLinuxRule uses ufw if available, then firewalld, otherwise falls back to iptables
func (f *FirewallModule) checkLinuxRule(ctx context.Context, rule *FirewallRule, provider string, isRemote bool, hostID string) (bool, string, error) {
	provider = strings.ToLower(provider)

	if provider == "ufw" || provider == "" {
		_, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin command -v ufw")
		if err == nil {
			return f.checkUfwRule(ctx, rule.Name, isRemote, hostID)
		} else if provider == "ufw" {
			return false, "", fmt.Errorf("provider 'ufw' specified but ufw is not available")
		}
	}

	if provider == "firewalld" || provider == "" {
		_, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin command -v firewall-cmd")
		if err == nil {
			return f.checkFirewalldRule(ctx, rule.Name, isRemote, hostID)
		} else if provider == "firewalld" {
			return false, "", fmt.Errorf("provider 'firewalld' specified but firewall-cmd is not available")
		}
	}

	if provider == "iptables" || provider == "" {
		return f.checkIptablesRule(ctx, rule.Name, isRemote, hostID)
	}

	return false, "", fmt.Errorf("unsupported or unavailable provider: %s", provider)
}

func (f *FirewallModule) checkFirewalldRule(ctx context.Context, name string, isRemote bool, hostID string) (bool, string, error) {
	marker := fmt.Sprintf("anthesis-fw-name=%s", name)
	cmd := "PATH=$PATH:/usr/sbin:/sbin firewall-cmd --direct --get-all-rules"
	out, err := f.runCommand(ctx, isRemote, hostID, cmd)
	if err != nil {
		return false, "", err
	}

	if strings.Contains(out, marker) {
		lines := strings.Split(out, "\n")
		for _, line := range lines {
			if strings.Contains(line, marker) {
				if strings.Contains(line, "-j ACCEPT") {
					return true, "allow", nil
				}
				if strings.Contains(line, "-j DROP") || strings.Contains(line, "-j REJECT") {
					return true, "deny", nil
				}
			}
		}
		return true, "allow", nil
	}
	return false, "", nil
}

func (f *FirewallModule) checkUfwRule(ctx context.Context, name string, isRemote bool, hostID string) (bool, string, error) {
	cmd := "PATH=$PATH:/usr/sbin:/sbin ufw status numbered"
	out, err := f.runCommand(ctx, isRemote, hostID, cmd)
	if err != nil {
		return false, "", err
	}

	marker := fmt.Sprintf("anthesis-fw-name=%s", name)
	if strings.Contains(out, marker) {
		lines := strings.Split(out, "\n")
		for _, line := range lines {
			if strings.Contains(line, marker) {
				lineUpper := strings.ToUpper(line)
				if strings.Contains(lineUpper, "ALLOW") {
					return true, "allow", nil
				}
				if strings.Contains(lineUpper, "DENY") || strings.Contains(lineUpper, "REJECT") {
					return true, "deny", nil
				}
			}
		}
		return true, "allow", nil
	}
	return false, "", nil
}

func (f *FirewallModule) checkIptablesRule(ctx context.Context, name string, isRemote bool, hostID string) (bool, string, error) {
	// Look for rule with the name in the comment
	marker := fmt.Sprintf("anthesis-fw-name=%s", name)
	cmd := "PATH=$PATH:/usr/sbin:/sbin iptables -S"
	out, err := f.runCommand(ctx, isRemote, hostID, cmd)
	if err != nil {
		return false, "", err
	}

	if strings.Contains(out, marker) {
		lines := strings.Split(out, "\n")
		for _, line := range lines {
			if strings.Contains(line, marker) {
				if strings.Contains(line, "-j ACCEPT") {
					return true, "allow", nil
				}
				if strings.Contains(line, "-j DROP") || strings.Contains(line, "-j REJECT") {
					return true, "deny", nil
				}
			}
		}
		return true, "allow", nil
	}
	return false, "", nil
}

func (f *FirewallModule) createLinuxRule(ctx context.Context, cfg *FirewallRule, provider string, isRemote bool, hostID string) error {
	provider = strings.ToLower(provider)

	if provider == "ufw" || provider == "" {
		_, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin command -v ufw")
		if err == nil {
			return f.createUfwRule(ctx, cfg, isRemote, hostID)
		} else if provider == "ufw" {
			return fmt.Errorf("provider 'ufw' specified but ufw is not available")
		}
	}

	if provider == "firewalld" || provider == "" {
		_, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin command -v firewall-cmd")
		if err == nil {
			return f.createFirewalldRule(ctx, cfg, isRemote, hostID)
		} else if provider == "firewalld" {
			return fmt.Errorf("provider 'firewalld' specified but firewall-cmd is not available")
		}
	}

	if provider == "iptables" || provider == "" {
		return f.createIptablesRule(ctx, cfg, isRemote, hostID)
	}

	return fmt.Errorf("unsupported or unavailable provider: %s", provider)
}

func (f *FirewallModule) createFirewalldRule(ctx context.Context, cfg *FirewallRule, isRemote bool, hostID string) error {
	chain := "INPUT"
	if strings.ToLower(cfg.Direction) == "out" {
		chain = "OUTPUT"
	}

	target := "ACCEPT"
	action := strings.ToLower(cfg.Action)
	switch action {
	case "deny":
		target = "DROP"
	case "reject":
		target = "REJECT"
	}

	parts := []string{"PATH=$PATH:/usr/sbin:/sbin firewall-cmd", "--permanent", "--direct", "--add-rule", "ipv4", "filter", chain, "0"}
	if cfg.Protocol != "" && cfg.Protocol != "any" {
		parts = append(parts, "-p", cfg.Protocol)
	}
	if cfg.Port != "" {
		parts = append(parts, "--dport", cfg.Port)
	}
	if cfg.Source != "" && cfg.Source != "any" {
		parts = append(parts, "-s", cfg.Source)
	}
	if cfg.Destination != "" && cfg.Destination != "any" {
		parts = append(parts, "-d", cfg.Destination)
	}

	parts = append(parts, "-j", target)
	parts = append(parts, "-m", "comment", "--comment", shellQuote(fmt.Sprintf("anthesis-fw-name=%s", cfg.Name)))

	cmd := strings.Join(parts, " ")
	if _, err := f.runCommand(ctx, isRemote, hostID, cmd); err != nil {
		return err
	}
	_, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin firewall-cmd --reload")
	return err
}

func (f *FirewallModule) createUfwRule(ctx context.Context, cfg *FirewallRule, isRemote bool, hostID string) error {
	action := strings.ToLower(cfg.Action)
	if action == "reject" {
		action = "deny"
	}

	parts := []string{"PATH=$PATH:/usr/sbin:/sbin ufw"}
	if cfg.Insert {
		parts = append(parts, "insert", "1")
	}
	parts = append(parts, action)
	if cfg.Direction == "out" {
		parts = append(parts, "out")
	}

	if cfg.Protocol != "" && cfg.Protocol != "any" {
		parts = append(parts, "proto", cfg.Protocol)
	}

	if cfg.Port != "" {
		// ufw expects colon-separated port ranges (e.g. 30000:32767),
		// not dash-separated (e.g. 30000-32767) which it rejects as "Bad port".
		ufwPort := strings.Replace(cfg.Port, "-", ":", 1)
		parts = append(parts, "to", "any", "port", ufwPort)
	}

	parts = append(parts, "comment", shellQuote(fmt.Sprintf("anthesis-fw-name=%s", cfg.Name)))

	cmd := strings.Join(parts, " ")
	_, err := f.runCommand(ctx, isRemote, hostID, cmd)
	return err
}

func (f *FirewallModule) createIptablesRule(ctx context.Context, cfg *FirewallRule, isRemote bool, hostID string) error {
	chain := "INPUT"
	if strings.ToLower(cfg.Direction) == "out" {
		chain = "OUTPUT"
	}

	target := "ACCEPT"
	action := strings.ToLower(cfg.Action)
	switch action {
	case "deny":
		target = "DROP"
	case "reject":
		target = "REJECT"
	}

	mode := "-A"
	if cfg.Insert {
		mode = "-I"
	}

	parts := []string{"PATH=$PATH:/usr/sbin:/sbin iptables", mode, chain}
	if cfg.Protocol != "" && cfg.Protocol != "any" {
		parts = append(parts, "-p", cfg.Protocol)
	}
	if cfg.Port != "" {
		parts = append(parts, "--dport", cfg.Port)
	}
	if cfg.Source != "" && cfg.Source != "any" {
		parts = append(parts, "-s", cfg.Source)
	}
	if cfg.Destination != "" && cfg.Destination != "any" {
		parts = append(parts, "-d", cfg.Destination)
	}

	parts = append(parts, "-j", target)
	parts = append(parts, "-m", "comment", "--comment", shellQuote(fmt.Sprintf("anthesis-fw-name=%s", cfg.Name)))

	cmd := strings.Join(parts, " ")
	_, err := f.runCommand(ctx, isRemote, hostID, cmd)
	return err
}

func (f *FirewallModule) deleteLinuxRule(ctx context.Context, rule *FirewallRule, provider string, isRemote bool, hostID string) error {
	provider = strings.ToLower(provider)

	if provider == "ufw" || provider == "" {
		_, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin command -v ufw")
		if err == nil {
			return f.deleteUfwRule(ctx, rule.Name, isRemote, hostID)
		} else if provider == "ufw" {
			return fmt.Errorf("provider 'ufw' specified but ufw is not available")
		}
	}

	if provider == "firewalld" || provider == "" {
		_, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin command -v firewall-cmd")
		if err == nil {
			return f.deleteFirewalldRule(ctx, rule.Name, isRemote, hostID)
		} else if provider == "firewalld" {
			return fmt.Errorf("provider 'firewalld' specified but firewall-cmd is not available")
		}
	}

	if provider == "iptables" || provider == "" {
		return f.deleteIptablesRule(ctx, rule.Name, isRemote, hostID)
	}

	return fmt.Errorf("unsupported or unavailable provider: %s", provider)
}

func (f *FirewallModule) deleteFirewalldRule(ctx context.Context, name string, isRemote bool, hostID string) error {
	marker := fmt.Sprintf("anthesis-fw-name=%s", name)
	cmd := "PATH=$PATH:/usr/sbin:/sbin firewall-cmd --direct --get-all-rules"
	out, err := f.runCommand(ctx, isRemote, hostID, cmd)
	if err != nil {
		return err
	}

	lines := strings.Split(out, "\n")
	for _, line := range lines {
		if strings.Contains(line, marker) {
			// shellQuote the entire rule line: it is remote command output and
			// must not be re-injected into a shell command unescaped.
			args := shellQuote(strings.TrimSpace(line))
			delCmd := fmt.Sprintf("PATH=$PATH:/usr/sbin:/sbin firewall-cmd --permanent --direct --remove-rule %s", args)
			if _, err := f.runCommand(ctx, isRemote, hostID, delCmd); err != nil {
				return fmt.Errorf("failed to delete firewalld rule: %w", err)
			}
		}
	}
	_, err = f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin firewall-cmd --reload")
	return err
}

func (f *FirewallModule) deleteUfwRule(ctx context.Context, name string, isRemote bool, hostID string) error {
	out, err := f.runCommand(ctx, isRemote, hostID, "PATH=$PATH:/usr/sbin:/sbin ufw status numbered")
	if err != nil {
		return err
	}

	marker := fmt.Sprintf("anthesis-fw-name=%s", name)
	lines := strings.Split(out, "\n")

	// Collect ALL matching rule indices. ufw creates separate v4 and v6
	// rules for each allow/deny command — both carry the same comment
	// marker. Deleting only the first leaves the second behind.
	var ruleIndices []string
	for _, line := range lines {
		if strings.Contains(line, marker) {
			re := regexp.MustCompile(`\[\s*(\d+)\]`)
			matches := re.FindStringSubmatch(line)
			if len(matches) > 1 {
				ruleIndices = append(ruleIndices, matches[1])
			}
		}
	}

	// Delete in reverse order so earlier indices don't shift as later
	// rules are removed.
	for i := len(ruleIndices) - 1; i >= 0; i-- {
		cmd := fmt.Sprintf("echo 'y' | ufw delete %s", ruleIndices[i])
		_, err := f.runCommand(ctx, isRemote, hostID, cmd)
		if err != nil {
			return err
		}
	}

	return nil
}

func (f *FirewallModule) deleteIptablesRule(ctx context.Context, name string, isRemote bool, hostID string) error {
	marker := fmt.Sprintf("anthesis-fw-name=%s", name)
	// We need to find the exact rule command to delete it, or find the line number
	for _, table := range []string{"INPUT", "OUTPUT"} {
		cmd := fmt.Sprintf("PATH=$PATH:/usr/sbin:/sbin iptables -n -L %s --line-numbers", table)
		out, err := f.runCommand(ctx, isRemote, hostID, cmd)
		if err != nil {
			continue
		}

		lines := strings.Split(out, "\n")
		var ruleNum string
		for _, line := range lines {
			if strings.Contains(line, marker) {
				fields := strings.Fields(line)
				if len(fields) > 0 {
					ruleNum = fields[0]
					break
				}
			}
		}

		if ruleNum != "" {
			delCmd := fmt.Sprintf("PATH=$PATH:/usr/sbin:/sbin iptables -D %s %s", table, ruleNum)
			_, err := f.runCommand(ctx, isRemote, hostID, delCmd)
			return err
		}
	}
	return nil
}

func (f *FirewallModule) createRule(ctx context.Context, cfg *FirewallRule, targetOS, provider string, isRemote bool, hostID string) error {
	lowerOS := strings.ToLower(targetOS)
	if strings.Contains(lowerOS, "windows") {
		return f.createWindowsRule(ctx, cfg, isRemote, hostID)
	}
	if strings.Contains(lowerOS, "linux") {
		return f.createLinuxRule(ctx, cfg, provider, isRemote, hostID)
	}
	if strings.Contains(lowerOS, "darwin") {
		return f.createMacOSRule(ctx, cfg, isRemote, hostID)
	}
	return fmt.Errorf("unsupported OS: %s", targetOS)
}

func (f *FirewallModule) deleteRule(ctx context.Context, rule *FirewallRule, targetOS, provider string, isRemote bool, hostID string) error {
	lowerOS := strings.ToLower(targetOS)
	if strings.Contains(lowerOS, "windows") {
		return f.deleteWindowsRule(ctx, rule.Name, isRemote, hostID)
	}
	if strings.Contains(lowerOS, "linux") {
		return f.deleteLinuxRule(ctx, rule, provider, isRemote, hostID)
	}
	if strings.Contains(lowerOS, "darwin") {
		return f.deleteMacOSRule(ctx, rule.Name, isRemote, hostID)
	}
	return fmt.Errorf("unsupported OS: %s", targetOS)
}

func (f *FirewallModule) checkWindowsRule(ctx context.Context, name string, isRemote bool, hostID string) (bool, string, error) {
	// We'll use netsh advfirewall as it exists since Windows 7 / Server 2008 and works over standard CMD (WinRM)
	// Alternatively, New-NetFirewallRule would require PowerShell
	cmd := fmt.Sprintf("netsh advfirewall firewall show rule name=\"%s\"", name)
	out, err := f.runCommand(ctx, isRemote, hostID, cmd)
	if err != nil {
		if strings.Contains(out, "No rules match the specified criteria") {
			return false, "", nil
		}
		return false, "", err
	}

	lines := strings.Split(out, "\n")
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "Action:") {
			action := strings.TrimSpace(strings.TrimPrefix(line, "Action:"))
			if strings.EqualFold(action, "Allow") {
				return true, "allow", nil
			}
			return true, "deny", nil
		}
	}

	return true, "allow", nil // Found it, but could not parse action; fallback to allow
}

func (f *FirewallModule) createWindowsRule(ctx context.Context, cfg *FirewallRule, isRemote bool, hostID string) error {
	// Template: netsh advfirewall firewall add rule name="..." dir=[in|out] action=[allow|block|bypass] [protocol=...] [localport=...] [remoteip=...]
	action := "allow"
	if strings.ToLower(cfg.Action) == "deny" || strings.ToLower(cfg.Action) == "reject" {
		action = "block"
	}

	parts := []string{"netsh", "advfirewall", "firewall", "add", "rule"}
	parts = append(parts, fmt.Sprintf("name=\"%s\"", cfg.Name))

	dir := "in"
	if strings.ToLower(cfg.Direction) == "out" {
		dir = "out"
	}
	parts = append(parts, fmt.Sprintf("dir=%s", dir))
	parts = append(parts, fmt.Sprintf("action=%s", action))

	if cfg.Protocol != "" && cfg.Protocol != "any" {
		parts = append(parts, fmt.Sprintf("protocol=%s", cfg.Protocol))
	}
	if cfg.Port != "" {
		parts = append(parts, fmt.Sprintf("localport=%s", cfg.Port))
	}
	if cfg.Source != "" && cfg.Source != "any" {
		parts = append(parts, fmt.Sprintf("remoteip=%s", cfg.Source))
	}

	cmd := strings.Join(parts, " ")
	_, err := f.runCommand(ctx, isRemote, hostID, cmd)
	return err
}

func (f *FirewallModule) deleteWindowsRule(ctx context.Context, name string, isRemote bool, hostID string) error {
	cmd := fmt.Sprintf("netsh advfirewall firewall delete rule name=\"%s\"", name)
	_, err := f.runCommand(ctx, isRemote, hostID, cmd)
	return err
}

func (f *FirewallModule) checkMacOSRule(ctx context.Context, name string, isRemote bool, hostID string) (bool, string, error) {
	// macOS uses PF (Packet Filter) or socketfilter. Socketfilter is easier for simple App-based rules.
	// We'll use socketfilter as it handles global ports effectively via 'alf'.
	// This requires sudo/root.
	cmd := "/usr/libexec/ApplicationFirewall/socketfilterfw --listapps"
	_, err := f.runCommand(ctx, isRemote, hostID, cmd)
	if err != nil {
		return false, "", err
	}
	// socketfilter doesn't easily name rules by string markers.
	// For cross-platform parity, we might need to rely on PF rules.
	return false, "", nil
}

func (f *FirewallModule) createMacOSRule(ctx context.Context, cfg *FirewallRule, isRemote bool, hostID string) error {
	return fmt.Errorf("firewall module implementation for macOS is currently limited to manual PF configurations")
}

func (f *FirewallModule) deleteMacOSRule(ctx context.Context, name string, isRemote bool, hostID string) error {
	return nil
}

func isSafeFirewallName(name string) bool {
	if strings.TrimSpace(name) == "" || len(name) > 128 {
		return false
	}
	return !strings.ContainsAny(name, "\r\n\t;|&`$()<>'\"\\#*?[]{}")
}

func isSafeFirewallToken(tok string) bool {
	if len(tok) > 128 || strings.HasPrefix(tok, "-") {
		return false
	}
	return !strings.ContainsAny(tok, " \r\n\t;|&`$()<>'\"\\#*?[]{}")
}

func (f *FirewallModule) runCommand(ctx context.Context, isRemote bool, hostID, cmd string) (string, error) {
	if isRemote {
		hostPassword, _ := ctx.Value(firewallHostPasswordKey{}).(string)
		conn, err := f.connManager.GetConnection(hostID)
		if err != nil {
			return "", err
		}

		// Proactive escalation: use escalatedExecute which wraps in bash -c
		// so sudo owns the entire command including pipelines. Respect step
		// `as` context via HandlerEscalation (returns nil when `as: none`).
		escConfig := module.HandlerEscalation(ctx)
		if escConfig != nil && escConfig.Password == "" && hostPassword != "" {
			escCopy := *escConfig
			escCopy.Password = hostPassword
			escConfig = &escCopy
		}
		res, err := escalatedExecute(ctx, conn, cmd, escConfig)
		if err != nil {
			if res != nil {
				return res.Stdout + res.Stderr, err
			}
			return "", err
		}

		if res.ExitCode == 0 {
			return res.Stdout, nil
		}

		output := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		return output, fmt.Errorf("command failed: %s", output)
	}

	var execCmd *exec.Cmd
	if runtime.GOOS == "windows" {
		execCmd = exec.CommandContext(ctx, "cmd", "/C", cmd)
	} else {
		execCmd = exec.CommandContext(ctx, "sh", "-c", cmd)
	}
	out, err := execCmd.CombinedOutput()
	return string(out), err
}
