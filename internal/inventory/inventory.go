package inventory

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// NewInventory creates a new inventory instance
func NewInventory(logger logger.Logger) *Inventory {
	return &Inventory{
		metadata: nil,
		hosts:    make(map[string]*Host),
		groups:   make(map[string]*Group),
		logger:   logger,
	}
}

// GetMetadata returns the inventory metadata
func (i *Inventory) GetMetadata() *Metadata {
	i.mutex.RLock()
	defer i.mutex.RUnlock()
	return i.metadata
}

// SetMetadata sets the inventory metadata
func (i *Inventory) SetMetadata(metadata *Metadata) {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	i.metadata = metadata
}

// SSHHop represents an intermediate jump host for SSH connection
type SSHHop struct {
	Host       string `json:"host" yaml:"host"`
	Port       int    `json:"port,omitempty" yaml:"port,omitempty"`
	User       string `json:"user,omitempty" yaml:"user,omitempty"`
	AuthMethod string `json:"auth_method,omitempty" yaml:"auth_method,omitempty"`
	KeyFile    string `json:"key_file,omitempty" yaml:"key_file,omitempty"`
	Password   string `json:"password,omitempty" yaml:"password,omitempty"`
}

// Host represents a target host in the inventory
type Host struct {
	ID            string            `json:"hostname" yaml:"hostname"`
	Address       string            `json:"address" yaml:"address"`
	Port          int               `json:"port,omitempty" yaml:"port,omitempty"`
	User          string            `json:"user,omitempty" yaml:"user,omitempty"`
	Password      string            `json:"password,omitempty" yaml:"password,omitempty"`
	SudoPassword  string            `json:"sudo_password,omitempty" yaml:"sudo_password,omitempty"`
	KeyFile       string            `json:"key_file,omitempty" yaml:"key_file,omitempty"`
	AuthMethod    string            `json:"auth_method,omitempty" yaml:"auth_method,omitempty"`       // ssh_key, password, agent
	ConnectorType string            `json:"connector_type,omitempty" yaml:"connector_type,omitempty"` // ssh, winrm, local
	SSHJump       []SSHHop          `json:"ssh_jump,omitempty" yaml:"ssh_jump,omitempty"`             // List of jump hosts to traverse
	Groups        []string          `json:"groups" yaml:"groups"`
	Metadata      map[string]string `json:"metadata" yaml:"metadata"`
	Vars          map[string]any    `json:"vars,omitempty" yaml:"vars,omitempty"`
	Tags          map[string]string `json:"tags" yaml:"tags"`
	Except        []string          `json:"except,omitempty" yaml:"except,omitempty"`
	// output sink. secrets_file is env-format (KEY=VALUE), read lazily.
	Secrets     map[string]any `json:"secrets,omitempty" yaml:"secrets,omitempty"`
	SecretsFile string         `json:"secrets_file,omitempty" yaml:"secrets_file,omitempty"`
	// Internal fields
	CredentialKey string `json:"-" yaml:"-"` // Used for Just-In-Time decryption
}

// parseIntAny converts numeric values decoded from YAML (int, int64, uint64, float64) to int.
func parseIntAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

// normalizeStringMap gracefully extracts a map[string]string from various unmarshaled types
func normalizeStringMap(mRaw any) map[string]string {
	if mRaw == nil {
		return nil
	}
	result := make(map[string]string)
	if m, ok := mRaw.(map[string]any); ok {
		for k, v := range m {
			if vs, ok := v.(string); ok {
				result[k] = vs
			}
		}
	} else if m, ok := mRaw.(map[string]string); ok {
		for k, v := range m {
			result[k] = v
		}
	} else if m, ok := mRaw.(map[any]any); ok {
		for k, v := range m {
			if ks, ok := k.(string); ok {
				if vs, ok := v.(string); ok {
					result[ks] = vs
				}
			}
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// normalizeMapInterface gracefully extracts a map[string]any from various unmarshaled types
func normalizeMapInterface(mRaw any) map[string]any {
	if mRaw == nil {
		return nil
	}
	if m, ok := mRaw.(map[string]any); ok {
		return m
	} else if m, ok := mRaw.(map[any]any); ok {
		result := make(map[string]any)
		for k, v := range m {
			if ks, ok := k.(string); ok {
				result[ks] = v
			}
		}
		return result
	}
	return nil
}

// UnmarshalYAML custom unmarshaler for Host
func (h *Host) UnmarshalYAML(unmarshal func(any) error) error {
	// First, try to unmarshal into a map to handle both old and new formats
	var raw map[string]any
	if err := unmarshal(&raw); err != nil {
		return err
	}

	// Handle the standard fields
	if hostname, ok := raw["hostname"].(string); ok {
		h.ID = hostname
	}
	if address, ok := raw["address"].(string); ok {
		h.Address = address
	}
	if v, ok := raw["port"]; ok {
		if port, ok := parseIntAny(v); ok {
			h.Port = port
		}
	}
	if user, ok := raw["user"].(string); ok {
		h.User = user
	}
	if password, ok := raw["password"].(string); ok {
		h.Password = password
	}
	if sudoPassword, ok := raw["sudo_password"].(string); ok {
		h.SudoPassword = sudoPassword
	}
	if keyFile, ok := raw["key_file"].(string); ok {
		h.KeyFile = keyFile
	}
	if authMethod, ok := raw["auth_method"].(string); ok {
		h.AuthMethod = authMethod
	}
	if connectorType, ok := raw["connector_type"].(string); ok {
		h.ConnectorType = strings.TrimSpace(strings.ToLower(connectorType))
	}
	if h.ConnectorType == "" {
		h.ConnectorType = string(connector.ConnectionTypeSSH)
	}

	// Handle ssh_jump
	if sshJump, ok := raw["ssh_jump"]; ok {
		parseHop := func(jmap map[string]any) SSHHop {
			hop := SSHHop{}
			if host, ok := jmap["host"].(string); ok {
				hop.Host = host
			}
			if port, ok := parseIntAny(jmap["port"]); ok {
				hop.Port = port
			}
			if user, ok := jmap["user"].(string); ok {
				hop.User = user
			}
			if auth, ok := jmap["auth_method"].(string); ok {
				hop.AuthMethod = auth
			}
			if key, ok := jmap["key_file"].(string); ok {
				hop.KeyFile = key
			}
			if pass, ok := jmap["password"].(string); ok {
				hop.Password = pass
			}
			return hop
		}
		switch jumps := sshJump.(type) {
		case []any:
			for _, j := range jumps {
				if jmap, ok := j.(map[string]any); ok {
					h.SSHJump = append(h.SSHJump, parseHop(jmap))
				}
			}
		case map[string]any:
			h.SSHJump = append(h.SSHJump, parseHop(jumps))
		}
	}

	switch h.ConnectorType {
	case string(connector.ConnectionTypeSSH), string(connector.ConnectionTypeWinRM), string(connector.ConnectionTypeLocal):
	default:
		return diagnostic.NewError(diagnostic.ErrCodeInventoryValidation, fmt.Sprintf("unsupported connector_type: %s", h.ConnectorType)).
			WithHelp("Supported connector types are 'ssh', 'winrm', and 'local'.").
			WithDocs("https://github.com/TWooding/Anthesis/blob/dev/docs/v1/usage/syntax/inventory.md#complete-inventory-structure")
	}

	if groupsRaw, ok := raw["groups"]; ok {
		switch g := groupsRaw.(type) {
		case []any:
			h.Groups = make([]string, len(g))
			for i, v := range g {
				if gs, ok := v.(string); ok {
					h.Groups[i] = gs
				}
			}
		case []string:
			h.Groups = g
		case string:
			h.Groups = []string{g}
		}
	}

	// Handle tags
	if tagsRaw, ok := raw["tags"]; ok {
		if tags := normalizeStringMap(tagsRaw); tags != nil {
			h.Tags = tags
		} else {
			h.Tags = make(map[string]string)
		}
	} else {
		h.Tags = make(map[string]string)
	}

	// Handle metadata
	h.Metadata = make(map[string]string)

	if metadataRaw, ok := raw["metadata"]; ok {
		if m := normalizeStringMap(metadataRaw); m != nil {
			for k, v := range m {
				h.Metadata[k] = v
			}
		}
	}

	// Handle host-level vars
	if varsRaw, ok := raw["vars"]; ok {
		if v := normalizeMapInterface(varsRaw); v != nil {
			h.Vars = v
		}
	}

	// Handle secrets: inline map, an env-format file, or both.
	if secretsRaw, ok := raw["secrets"]; ok {
		if s := normalizeMapInterface(secretsRaw); s != nil {
			h.Secrets = s
		}
	}
	if secretsFile, ok := raw["secrets_file"].(string); ok {
		h.SecretsFile = secretsFile
	}

	// Handle except list for ranged host definitions
	if exceptRaw, ok := raw["except"]; ok {
		switch e := exceptRaw.(type) {
		case []any:
			h.Except = make([]string, 0, len(e))
			for _, value := range e {
				if s, ok := value.(string); ok {
					h.Except = append(h.Except, s)
				}
			}
		case []string:
			h.Except = e
		}
	}

	return nil
}

// Group represents a group of hosts
type Group struct {
	Name     string         `json:"name"`
	Hosts    []string       `json:"hosts"`
	Children []string       `json:"children,omitempty"`
	Vars     map[string]any `json:"vars,omitempty"`
}

// Metadata represents inventory metadata
type Metadata struct {
	Name        string            `yaml:"name" json:"name"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Version     string            `yaml:"version" json:"version"`
	Labels      map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

// GroupConfig represents group configuration with scaling and constraints
type GroupConfig struct {
	Selector    []string       `yaml:"selector" json:"selector"`
	Scaling     *ScalingConfig `yaml:"scaling,omitempty" json:"scaling,omitempty"`
	Constraints []string       `yaml:"constraints,omitempty" json:"constraints,omitempty"`
	Vars        map[string]any `yaml:"vars,omitempty" json:"vars,omitempty"`
	Secrets     map[string]any `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	SecretsFile string         `yaml:"secrets_file,omitempty" json:"secrets_file,omitempty"`
}

// UnmarshalYAML supports both a single selector string (`selector: "role=web"`)
// and a list of selector strings (`selector: ["role=web"]`).
func (gc *GroupConfig) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Selector    any            `yaml:"selector"`
		Scaling     *ScalingConfig `yaml:"scaling,omitempty"`
		Constraints []string       `yaml:"constraints,omitempty"`
		Vars        map[string]any `yaml:"vars,omitempty"`
		Secrets     map[string]any `yaml:"secrets,omitempty"`
		SecretsFile string         `yaml:"secrets_file,omitempty"`
	}
	if err := unmarshal(&raw); err != nil {
		return err
	}
	gc.Scaling = raw.Scaling
	gc.Constraints = raw.Constraints
	gc.Vars = raw.Vars
	gc.Secrets = raw.Secrets
	gc.SecretsFile = raw.SecretsFile

	switch s := raw.Selector.(type) {
	case nil:
	case string:
		if strings.TrimSpace(s) != "" {
			gc.Selector = []string{s}
		}
	case []any:
		gc.Selector = make([]string, 0, len(s))
		for _, item := range s {
			str, ok := item.(string)
			if !ok {
				return diagnostic.NewError(diagnostic.ErrCodeInventoryParse, "group selector entries must be strings").
					WithHelp("Provide selector as a string (selector: \"role=web\") or list of strings (selector: [\"role=web\"]).")
			}
			gc.Selector = append(gc.Selector, str)
		}
	case []string:
		gc.Selector = s
	default:
		return diagnostic.NewError(diagnostic.ErrCodeInventoryParse, "invalid group selector format, expected string or list of strings").
			WithHelp("Provide selector as a string (selector: \"role=web\") or list of strings (selector: [\"role=web\"]).")
	}
	return nil
}

// ScalingConfig represents scaling configuration for a group
type ScalingConfig struct {
	Min  int  `yaml:"min" json:"min"`
	Max  int  `yaml:"max" json:"max"`
	Auto bool `yaml:"auto" json:"auto"`
}

// InventoryConfig represents the configuration structure for a single inventory
type InventoryConfig struct {
	APIVersion string                 `yaml:"apiVersion" json:"apiVersion"`
	Kind       string                 `yaml:"kind" json:"kind"`
	Metadata   Metadata               `yaml:"metadata" json:"metadata"`
	Groups     map[string]GroupConfig `yaml:"groups,omitempty" json:"groups,omitempty"`
	Hosts      []Host                 `yaml:"hosts,omitempty" json:"hosts,omitempty"`
}

// UnmarshalYAML custom unmarshaler for InventoryConfig to handle host range expansion
func (c *InventoryConfig) UnmarshalYAML(unmarshal func(any) error) error {
	type BaseConfig struct {
		APIVersion string                 `yaml:"apiVersion" json:"apiVersion"`
		Kind       string                 `yaml:"kind" json:"kind"`
		Metadata   Metadata               `yaml:"metadata" json:"metadata"`
		Groups     map[string]GroupConfig `yaml:"groups,omitempty" json:"groups,omitempty"`
	}
	type RawConfig struct {
		BaseConfig `yaml:",inline"`
		Hosts      any `yaml:"hosts,omitempty" json:"hosts,omitempty"`
	}

	var raw RawConfig
	if err := unmarshal(&raw); err != nil {
		return err
	}

	c.APIVersion = raw.APIVersion
	c.Kind = raw.Kind
	c.Metadata = raw.Metadata
	c.Groups = raw.Groups

	var rawHostsList []map[string]any
	switch v := raw.Hosts.(type) {
	case []any:
		for _, item := range v {
			if m := normalizeMapInterface(item); m != nil {
				rawHostsList = append(rawHostsList, m)
			}
		}
	case map[string]any:
		for k, val := range v {
			if m := normalizeMapInterface(val); m != nil {
				m["hostname"] = k
				rawHostsList = append(rawHostsList, m)
			}
		}
	case map[any]any:
		for key, val := range v {
			if ks, ok := key.(string); ok {
				if m := normalizeMapInterface(val); m != nil {
					m["hostname"] = ks
					rawHostsList = append(rawHostsList, m)
				}
			}
		}
	case nil:
		// empty or unspecified
	default:
		return diagnostic.NewError(diagnostic.ErrCodeInventoryParse, "invalid hosts format, expected list or map").
			WithHelp("The 'hosts' field should be either a list of host definitions or a map where keys are hostnames.")
	}

	if len(rawHostsList) > 0 {
		b, err := yaml.Marshal(rawHostsList)
		if err != nil {
			return err
		}
		var parsedHosts []Host
		if err := yaml.Unmarshal(b, &parsedHosts); err != nil {
			return err
		}
		c.Hosts = parsedHosts
	}

	// Handle explicit precedence
	explicitHosts := make(map[string]Host)
	var generatedHosts []Host

	// First pass: collect all explicit hosts that do NOT have a range syntax in their ID
	for _, host := range c.Hosts {
		if !strings.Contains(host.ID, "[") || !strings.Contains(host.ID, "..") || !strings.Contains(host.ID, "]") {
			explicitHosts[host.ID] = host
		}
	}

	// Now expand ranges in remaining hosts
	for _, host := range c.Hosts {
		if strings.Contains(host.ID, "[") && strings.Contains(host.ID, "..") && strings.Contains(host.ID, "]") {
			// Parse and expand range
			expanded, err := expandHostRange(host.ID)
			if err != nil {
				return fmt.Errorf("failed to expand range in host ID %s: %w", host.ID, err)
			}
			exceptSet := make(map[string]struct{}, len(host.Except))
			for _, excluded := range host.Except {
				exceptSet[excluded] = struct{}{}
			}
			for _, id := range expanded {
				// Check except list
				if _, excluded := exceptSet[id]; excluded {
					continue
				}

				// Generate host
				newHost := host
				newHost.ID = id
				newHost.Except = nil

				// Deep copy Maps to avoid sharing references
				newMetadata := make(map[string]string, len(host.Metadata))
				for k, v := range host.Metadata {
					newMetadata[k] = v
				}
				newMetadata["_range_def"] = host.ID
				newHost.Metadata = newMetadata

				newTags := make(map[string]string, len(host.Tags))
				for k, v := range host.Tags {
					newTags[k] = v
				}
				newHost.Tags = newTags

				if host.Vars != nil {
					newVars := make(map[string]any, len(host.Vars))
					for k, v := range host.Vars {
						newVars[k] = v
					}
					newHost.Vars = newVars
				}
				if host.Secrets != nil {
					newSecrets := make(map[string]any, len(host.Secrets))
					for k, v := range host.Secrets {
						newSecrets[k] = v
					}
					newHost.Secrets = newSecrets
				}
				// Deep copy slices
				if host.Groups != nil {
					newGroups := make([]string, len(host.Groups))
					copy(newGroups, host.Groups)
					newHost.Groups = newGroups
				}

				if host.SSHJump != nil {
					newSSHJump := make([]SSHHop, len(host.SSHJump))
					copy(newSSHJump, host.SSHJump)
					newHost.SSHJump = newSSHJump
				}

				// PRECEDENCE: only append if NOT explicitly defined
				if _, explicit := explicitHosts[id]; !explicit {
					generatedHosts = append(generatedHosts, newHost)
				}
			}
		}
	}

	// Final merge: all explicit hosts plus non-overridden generated hosts
	finalHosts := make([]Host, 0, len(explicitHosts)+len(generatedHosts))
	for _, h := range explicitHosts { // Note: this iteration loses document order for explicit hosts, but maps to a single list.
		finalHosts = append(finalHosts, h)
	}
	finalHosts = append(finalHosts, generatedHosts...)

	// Sort final hosts by ID to ensure deterministic output
	slices.SortFunc(finalHosts, func(a, b Host) int {
		return strings.Compare(a.ID, b.ID)
	})

	c.Hosts = finalHosts
	return nil
}

// maxRangeExpansion caps how many hosts a single "[start..end]" range may
// expand to, so a typo (e.g. "[0..999999999]") cannot allocate an unbounded
// host list.
const maxRangeExpansion = 10000

// expandHostRange expands a host ID with range syntax like "machine-[01..99]" to ["machine-01", "machine-02", ..., "machine-99"]
func expandHostRange(s string) ([]string, error) {
	startIdx := strings.Index(s, "[")
	endIdx := strings.Index(s, "]")
	if startIdx == -1 || endIdx == -1 || startIdx > endIdx {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse, "invalid range syntax").
			WithHelp("Range syntax should be 'prefix-[start..end]'. Example: 'web-[01..10]'")
	}
	prefix := s[:startIdx]
	rangePart := s[startIdx+1 : endIdx]
	parts := strings.SplitN(rangePart, "..", 2)
	if len(parts) != 2 {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse, "invalid range format, expected 'start..end'").
			WithHelp("Use '..' to separate start and end of range. Example: '[01..10]'")
	}
	startStr := strings.TrimSpace(parts[0])
	endPart := strings.TrimSpace(parts[1])
	step := 1
	endStr := endPart
	if strings.Contains(endPart, ":") {
		endParts := strings.SplitN(endPart, ":", 2)
		endStr = strings.TrimSpace(endParts[0])
		stepStr := strings.TrimSpace(endParts[1])
		if stepStr == "" {
			return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse, "invalid range format, missing step value").
				WithHelp("If using a step, provide a number after the colon. Example: '[01..10:2]'")
		}
		parsedStep, err := strconv.Atoi(stepStr)
		if err != nil || parsedStep <= 0 {
			return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse, fmt.Sprintf("invalid step value: %s", stepStr)).
				WithHelp("Step must be a positive integer.")
		}
		step = parsedStep
	}
	start, err := strconv.Atoi(startStr)
	if err != nil {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse, fmt.Sprintf("invalid start number: %s", startStr))
	}
	end, err := strconv.Atoi(endStr)
	if err != nil {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse, fmt.Sprintf("invalid end number: %s", endStr))
	}
	if start > end {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse, "start cannot be greater than end").
			WithHelp(fmt.Sprintf("Ensure start value (%d) is less than or equal to end value (%d).", start, end))
	}
	padLen := 0
	if len(startStr) > 1 || len(endStr) > 1 {
		padLen = max(len(startStr), len(endStr))
	}
	if hasLeadingZero(startStr) || hasLeadingZero(endStr) {
		padLen = max(padLen, max(len(startStr), len(endStr)))
	}
	count := (end-start)/step + 1
	if count > maxRangeExpansion {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryParse,
			fmt.Sprintf("host range '%s' expands to %d hosts, exceeding the maximum of %d", s, count, maxRangeExpansion)).
			WithHelp("Reduce the range or split it into multiple smaller ranges.")
	}
	result := make([]string, 0, count)
	for i := start; i <= end; i += step {
		numStr := fmt.Sprintf("%0*d", padLen, i)
		result = append(result, prefix+numStr)
	}
	return result, nil
}

func hasLeadingZero(value string) bool {
	return len(value) > 1 && value[0] == '0'
}

// Inventory manages hosts and groups
type Inventory struct {
	metadata *Metadata
	hosts    map[string]*Host
	groups   map[string]*Group
	logger   logger.Logger
	mutex    sync.RWMutex
}

func (i *Inventory) GetAllHosts() []*Host {
	i.mutex.RLock()
	defer i.mutex.RUnlock()

	hosts := make([]*Host, 0, len(i.hosts))
	for _, host := range i.hosts {
		hosts = append(hosts, host)
	}
	return hosts
}

// Selector represents a parsed selector expression used to filter hosts.
//
// Selectors support two operators today: "=" and "!=".  The left-hand side may
// reference any standard host field (`id`, `address`, `user`, `auth_method`),
// the literal key `group` (to test membership in another group), or any custom
// entry found in the host's tags or metadata maps.  The right-hand side is treated
// as a plain string.  Multiple selector strings are ORed together when groups are
// evaluated.
//
// The struct's Operator comment still lists "in"/"notin" even though they are
// not implemented; those are placeholders for potential future extensions.

type Selector struct {
	Key      string
	Operator string // "=", "!=" (future versions may add "in"/"notin")
	Value    string
}

// ParseSelector parses a selector string like "id=dietpi" or "role=web".
// It trims whitespace, validates syntax, and converts the input into a Selector
// instance.  Empty or malformed strings produce an error.
func ParseSelector(selectorStr string) (*Selector, error) {
	selectorStr = strings.TrimSpace(selectorStr)
	if selectorStr == "" {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryValidation, "selector cannot be empty").
			WithHelp("Provide a selector in 'key=value' or 'key!=value' format. Example: 'id=host1'")
	}

	// Reject multi-character comparison operators like "==", "!==", ">=", "<="
	if strings.Contains(selectorStr, "==") || strings.Contains(selectorStr, ">=") || strings.Contains(selectorStr, "<=") {
		return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryValidation, fmt.Sprintf("invalid selector format: %s (expected 'key=value' or 'key!=value')", selectorStr)).
			WithHelp("Selectors use single '=' for equality or '!=' for inequality (not '=='). Example: 'role=web'")
	}

	// Support "=" and "!=" operators
	if strings.Contains(selectorStr, "!=") {
		parts := strings.SplitN(selectorStr, "!=", 2)
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		if key == "" || strings.ContainsAny(val, "=!") {
			return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryValidation, fmt.Sprintf("invalid selector format: %s", selectorStr)).
				WithHelp("Use 'key!=value' for inequality selectors with a non-empty key.")
		}
		return &Selector{
			Key:      key,
			Operator: "!=",
			Value:    val,
		}, nil
	}

	if strings.Contains(selectorStr, "=") {
		parts := strings.SplitN(selectorStr, "=", 2)
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		if key == "" || strings.Contains(val, "=") {
			return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryValidation, fmt.Sprintf("invalid selector format: %s", selectorStr)).
				WithHelp("Use 'key=value' for equality selectors with a non-empty key.")
		}
		return &Selector{
			Key:      key,
			Operator: "=",
			Value:    val,
		}, nil
	}

	return nil, diagnostic.NewError(diagnostic.ErrCodeInventoryValidation, fmt.Sprintf("invalid selector format: %s (expected 'key=value' or 'key!=value')", selectorStr)).
		WithHelp("Ensure your selector includes either '=' or '!='. Example: 'group=web'")
}

// MatchesSelector checks if a host matches the given selector
func (h *Host) MatchesSelector(selector *Selector) bool {
	if selector == nil {
		return true
	}

	var hostValue string
	var isGroup bool

	// Check standard host fields first
	switch selector.Key {
	case "id":
		hostValue = h.ID
	case "address":
		hostValue = h.Address
	case "user":
		hostValue = h.User
	case "auth_method":
		hostValue = h.AuthMethod
	case "group":
		isGroup = true
	default:
		// Check in tags
		if h.Tags != nil {
			if val, exists := h.Tags[selector.Key]; exists {
				hostValue = val
			}
		}
		// Check in metadata
		if hostValue == "" && h.Metadata != nil {
			if val, exists := h.Metadata[selector.Key]; exists {
				hostValue = val
			}
		}
	}

	// Apply operator
	switch selector.Operator {
	case "=":
		if isGroup {
			return slices.Contains(h.Groups, selector.Value)
		}
		return hostValue == selector.Value
	case "!=":
		if isGroup {
			return !slices.Contains(h.Groups, selector.Value)
		}
		return hostValue != selector.Value
	default:
		return false
	}
}

// AddHost adds a host to the inventory
func (i *Inventory) AddHost(host *Host) {
	i.mutex.Lock()
	defer i.mutex.Unlock()

	i.hosts[host.ID] = host
	i.logger.Debug("Added host to inventory", "host_id", host.ID, "address", host.Address)

	// Add host to groups
	for _, groupName := range host.Groups {
		if group, exists := i.groups[groupName]; exists {
			group.Hosts = append(group.Hosts, host.ID)
			i.logger.Debug("Added host to existing group", "host_id", host.ID, "group", groupName)
		} else {
			i.groups[groupName] = &Group{
				Name:  groupName,
				Hosts: []string{host.ID},
				Vars:  make(map[string]any),
			}
			i.logger.Debug("Created new group for host", "host_id", host.ID, "group", groupName)
		}
	}
}

// GetHost retrieves a host by ID
func (i *Inventory) GetHost(id string) (*Host, bool) {
	i.mutex.RLock()
	defer i.mutex.RUnlock()

	host, exists := i.hosts[id]
	return host, exists
}

// GetHosts returns all hosts
func (i *Inventory) GetHosts() []*Host {
	i.mutex.RLock()
	defer i.mutex.RUnlock()

	hosts := make([]*Host, 0, len(i.hosts))
	for _, host := range i.hosts {
		hosts = append(hosts, host)
	}

	return hosts
}

// GetAllGroups returns all groups in the inventory
func (i *Inventory) GetAllGroups() []*Group {
	i.mutex.RLock()
	defer i.mutex.RUnlock()

	groups := make([]*Group, 0, len(i.groups))
	for _, group := range i.groups {
		groups = append(groups, group)
	}

	return groups
}

// GetGroup retrieves a group by name
func (i *Inventory) GetGroup(name string) (*Group, bool) {
	i.mutex.RLock()
	defer i.mutex.RUnlock()

	group, exists := i.groups[name]
	return group, exists
}

// GetHostsByGroup returns all hosts in a group
func (i *Inventory) GetHostsByGroup(groupName string) ([]*Host, error) {
	i.mutex.RLock()
	defer i.mutex.RUnlock()

	group, exists := i.groups[groupName]
	if !exists {
		return nil, diagnostic.InventoryInvalidGroupError(i.metadata.Name, groupName, "")
	}

	hosts := make([]*Host, 0, len(group.Hosts))
	for _, hostID := range group.Hosts {
		if host, exists := i.hosts[hostID]; exists {
			hosts = append(hosts, host)
		}
	}

	return hosts, nil
}

// ApplySelectors applies selector-based matching to populate groups
func (i *Inventory) ApplySelectors() error {
	i.mutex.Lock()
	defer i.mutex.Unlock()

	i.logger.Debug("Applying selectors to populate groups")

	for groupName, group := range i.groups {
		// Check if group has a selector
		if group.Vars == nil {
			continue
		}

		selectorStrs, ok := group.Vars["_selector"].([]string)
		if !ok || len(selectorStrs) == 0 {
			continue
		}

		i.logger.Debug("Processing selectors for group", "group", groupName, "selectors", selectorStrs)

		// Parse all selectors
		var selectors []*Selector
		for _, selectorStr := range selectorStrs {
			if selectorStr == "" {
				continue
			}
			selector, err := ParseSelector(selectorStr)
			if err != nil {
				return fmt.Errorf("failed to parse selector %s for group %s: %w", selectorStr, groupName, err)
			}
			selectors = append(selectors, selector)
		}

		if len(selectors) == 0 {
			continue
		}

		// Match hosts against any of the selectors while preserving static memberships
		matchedHosts := 0
		for hostID, host := range i.hosts {
			for _, selector := range selectors {
				if host.MatchesSelector(selector) {
					if !slices.Contains(group.Hosts, hostID) {
						group.Hosts = append(group.Hosts, hostID)
					}
					if !slices.Contains(host.Groups, groupName) {
						host.Groups = append(host.Groups, groupName)
					}
					matchedHosts++
					break
				}
			}
		}

		i.logger.Debug("Applied selectors for group", "group", groupName, "matched_hosts", matchedHosts)
	}

	i.logger.Debug("Selectors applied successfully")
	return nil
}

// MultiInventoryManager manages multiple inventories from a single file
type MultiInventoryManager struct {
	inventories map[string]*Inventory
	configs     map[string]*InventoryConfig
	hostIndex   map[string]*Host
	groupIndex  map[string][]*Host
	labelIndex  map[string]map[string]map[string]*Inventory
	hostCount   int
	logger      logger.Logger
	mutex       sync.RWMutex
}

// NewMultiInventoryManager creates a new multi-inventory manager
func NewMultiInventoryManager(logger logger.Logger) *MultiInventoryManager {
	return &MultiInventoryManager{
		inventories: make(map[string]*Inventory),
		configs:     make(map[string]*InventoryConfig),
		hostIndex:   make(map[string]*Host),
		groupIndex:  make(map[string][]*Host),
		labelIndex:  make(map[string]map[string]map[string]*Inventory),
		logger:      logger,
	}
}

// rebuildIndexesLocked rebuilds host/group/label indexes.
// Caller must hold m.mutex write lock.
func (m *MultiInventoryManager) rebuildIndexesLocked() {
	m.hostIndex = make(map[string]*Host)
	m.groupIndex = make(map[string][]*Host)
	m.labelIndex = make(map[string]map[string]map[string]*Inventory)

	inventoryNames := make([]string, 0, len(m.inventories))
	for name := range m.inventories {
		inventoryNames = append(inventoryNames, name)
	}
	slices.Sort(inventoryNames)

	groupSeenHost := make(map[string]map[string]bool)

	for _, name := range inventoryNames {
		inv := m.inventories[name]

		inv.mutex.RLock()

		for hostID, host := range inv.hosts {
			if _, exists := m.hostIndex[hostID]; !exists {
				m.hostIndex[hostID] = host
			}
		}

		for groupName, group := range inv.groups {
			if _, exists := groupSeenHost[groupName]; !exists {
				groupSeenHost[groupName] = make(map[string]bool)
			}

			for _, hostID := range group.Hosts {
				host, exists := inv.hosts[hostID]
				if !exists {
					continue
				}
				if groupSeenHost[groupName][hostID] {
					continue
				}

				m.groupIndex[groupName] = append(m.groupIndex[groupName], host)
				groupSeenHost[groupName][hostID] = true
			}
		}

		inv.mutex.RUnlock()
	}

	m.hostCount = len(m.hostIndex)
	m.buildLabelIndexLocked()
}

func (m *MultiInventoryManager) buildLabelIndexLocked() {
	for name, config := range m.configs {
		inv, exists := m.inventories[name]
		if !exists || config.Metadata.Labels == nil {
			continue
		}

		for key, value := range config.Metadata.Labels {
			if m.labelIndex[key] == nil {
				m.labelIndex[key] = make(map[string]map[string]*Inventory)
			}
			if m.labelIndex[key][value] == nil {
				m.labelIndex[key][value] = make(map[string]*Inventory)
			}
			m.labelIndex[key][value][name] = inv
		}
	}
}

// LoadInventoriesFromFile loads multiple inventories from a single YAML file
func (m *MultiInventoryManager) LoadInventoriesFromFile(filename string) error {
	m.logger.Debug("Loading inventories from file", "file", filename)

	data, err := os.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("failed to open inventory file %s: %w", filename, err)
	}

	return m.LoadInventoriesFromBytes(data, filename)
}

// decodeInventoryConfig decodes a single YAML document into an
// InventoryConfig. goccy/go-yaml's decoder panics on some malformed node
// shapes (for example a tagged scalar targeting a slice field), so decoder
// panics are converted into errors at this boundary.
func decodeInventoryConfig(decoder *yaml.Decoder, out *InventoryConfig) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("invalid YAML structure: %v", r)
		}
	}()
	return decoder.Decode(out)
}

// ParseInventoryConfigs extracts the Inventory documents from a
// multi-document YAML stream without modifying any manager.
func ParseInventoryConfigs(data []byte, source string) ([]*InventoryConfig, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	sourceText := string(data)

	configs := []*InventoryConfig{}
	invalidKind := ""
	for {
		var config InventoryConfig
		if err := decodeInventoryConfig(decoder, &config); err != nil {
			if err == io.EOF {
				break
			}
			return nil, diagnostic.InventoryParseError(source, err, sourceText)
		}

		if config.Kind != "Inventory" {
			if config.Kind != "" && config.Kind != "Playbook" && invalidKind == "" {
				invalidKind = config.Kind
			}
			continue // Skip non-inventory documents
		}

		configs = append(configs, &config)
	}

	if len(configs) == 0 && invalidKind != "" {
		return nil, diagnostic.InventoryInvalidKindError(source, invalidKind, 1, sourceText)
	}
	return configs, nil
}

// LoadInventoriesFromBytes loads multiple inventories from a byte slice
func (m *MultiInventoryManager) LoadInventoriesFromBytes(data []byte, source string) error {
	configs, err := ParseInventoryConfigs(data, source)
	if err != nil {
		return err
	}

	for _, config := range configs {
		if err := m.AddInventoryConfig(config); err != nil {
			if diag, ok := diagnostic.As(err); ok {
				return diag
			}
			return fmt.Errorf("failed to add inventory config %s: %w", config.Metadata.Name, err)
		}
	}

	if len(configs) > 0 {
		m.logger.Debug("Inventories loaded successfully", "source", source, "count", len(configs))
	}
	return nil
}

// newInventoryFromConfig builds an inventory instance from its configuration
// without mutating any manager.
func newInventoryFromConfig(config *InventoryConfig, log logger.Logger) (*Inventory, error) {
	name := config.Metadata.Name
	if name == "" {
		return nil, diagnostic.InventoryValidationError("", "inventory metadata.name is required", "").
			WithHelp("Add a name under metadata. Example:\nmetadata:\n  name: my-inventory")
	}

	log.Debug("Adding inventory configuration", "name", name, "description", config.Metadata.Description)

	inventory := NewInventory(log)
	inventory.metadata = &config.Metadata

	// Initialize groups from configuration first so explicit host membership is preserved
	for groupName, groupConfig := range config.Groups {
		group := &Group{
			Name:     groupName,
			Hosts:    []string{},
			Children: []string{},
			Vars:     groupConfig.Vars,
		}

		if group.Vars == nil {
			group.Vars = make(map[string]any)
		}

		// Add group-specific metadata
		group.Vars["_selector"] = groupConfig.Selector
		if groupConfig.Scaling != nil {
			group.Vars["_scaling"] = groupConfig.Scaling
		}
		if len(groupConfig.Constraints) > 0 {
			group.Vars["_constraints"] = groupConfig.Constraints
		}

		inventory.groups[groupName] = group
	}

	log.Debug("Initialized groups", "inventory", name, "count", len(config.Groups))

	// Add hosts (after groups are initialized) so hosts appended to existing groups
	for _, host := range config.Hosts {
		inventory.AddHost(&host)
	}

	log.Debug("Added hosts", "inventory", name, "count", len(config.Hosts))

	// Apply selectors to populate groups with matching hosts
	if err := inventory.ApplySelectors(); err != nil {
		return nil, fmt.Errorf("failed to apply selectors for inventory %s: %w", name, err)
	}
	return inventory, nil
}

// AddInventoryConfig adds an inventory configuration and creates the corresponding inventory
func (m *MultiInventoryManager) AddInventoryConfig(config *InventoryConfig) error {
	inventory, err := newInventoryFromConfig(config, m.logger)
	if err != nil {
		return err
	}

	m.mutex.Lock()
	defer m.mutex.Unlock()

	name := config.Metadata.Name
	m.configs[name] = config
	m.inventories[name] = inventory
	m.rebuildIndexesLocked()
	m.logger.Debug("Inventory configuration added successfully", "name", name)
	return nil
}

// ReplaceInventories atomically removes the named inventories and adds configs.
// All configs are built before anything changes, so an invalid config leaves
// the manager untouched.
func (m *MultiInventoryManager) ReplaceInventories(remove []string, configs []*InventoryConfig) error {
	built := make(map[string]*Inventory, len(configs))
	for _, config := range configs {
		inv, err := newInventoryFromConfig(config, m.logger)
		if err != nil {
			return err
		}
		built[config.Metadata.Name] = inv
	}

	m.mutex.Lock()
	defer m.mutex.Unlock()

	for _, name := range remove {
		delete(m.inventories, name)
		delete(m.configs, name)
	}
	for _, config := range configs {
		name := config.Metadata.Name
		m.configs[name] = config
		m.inventories[name] = built[name]
	}
	m.rebuildIndexesLocked()
	return nil
}

// GetInventory retrieves an inventory by name
func (m *MultiInventoryManager) GetInventory(name string) (*Inventory, bool) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	inventory, exists := m.inventories[name]
	return inventory, exists
}

// GetInventoryConfig retrieves an inventory configuration by name
func (m *MultiInventoryManager) GetInventoryConfig(name string) (*InventoryConfig, bool) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	config, exists := m.configs[name]
	return config, exists
}

// ListInventories returns a list of all inventory names
func (m *MultiInventoryManager) ListInventories() []string {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	names := make([]string, 0, len(m.inventories))
	for name := range m.inventories {
		names = append(names, name)
	}
	return names
}

// GetInventoriesByLabel returns inventories that match the given label selector
func (m *MultiInventoryManager) GetInventoriesByLabel(labelSelector map[string]string) []*Inventory {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	if len(labelSelector) == 0 {
		inventories := make([]*Inventory, 0, len(m.inventories))
		for _, inv := range m.inventories {
			inventories = append(inventories, inv)
		}
		return inventories
	}

	var resultSet map[string]*Inventory
	for key, value := range labelSelector {
		entriesByValue, ok := m.labelIndex[key]
		if !ok {
			return nil
		}
		matchedInventories, ok := entriesByValue[value]
		if !ok {
			return nil
		}

		if resultSet == nil {
			resultSet = make(map[string]*Inventory, len(matchedInventories))
			for name, inv := range matchedInventories {
				resultSet[name] = inv
			}
			continue
		}

		for name := range resultSet {
			if _, exists := matchedInventories[name]; !exists {
				delete(resultSet, name)
			}
		}
		if len(resultSet) == 0 {
			return nil
		}
	}

	result := make([]*Inventory, 0, len(resultSet))
	for _, inv := range resultSet {
		result = append(result, inv)
	}
	return result
}

// GetAllHosts returns all hosts from all inventories
func (m *MultiInventoryManager) GetAllHosts() []*Host {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	var allHosts []*Host
	for _, inv := range m.inventories {
		inv.mutex.RLock()
		for _, host := range inv.hosts {
			allHosts = append(allHosts, host)
		}
		inv.mutex.RUnlock()
	}
	return allHosts
}

// GetHostCount returns the total number of hosts across all inventories
func (m *MultiInventoryManager) GetHostCount() int {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	return m.hostCount
}

// GetHost retrieves a host by ID from any inventory
func (m *MultiInventoryManager) GetHost(hostID string) (*Host, error) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	host, found := m.hostIndex[hostID]
	if found {
		return host, nil
	}

	return nil, fmt.Errorf("host %s not found in any inventory", hostID)
}

// GetHostsByGroup retrieves hosts in the given group across all inventories.
func (m *MultiInventoryManager) GetHostsByGroup(groupName string) ([]*Host, bool) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	hosts, exists := m.groupIndex[groupName]
	if !exists {
		return nil, false
	}

	result := make([]*Host, len(hosts))
	copy(result, hosts)
	return result, true
}

// ListGroups returns all known group names across inventories.
func (m *MultiInventoryManager) ListGroups() []string {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	groups := make([]string, 0, len(m.groupIndex))
	for groupName := range m.groupIndex {
		groups = append(groups, groupName)
	}
	return groups
}

// ListHostIDs returns all known host IDs across inventories.
func (m *MultiInventoryManager) ListHostIDs() []string {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	hostIDs := make([]string, 0, len(m.hostIndex))
	for hostID := range m.hostIndex {
		hostIDs = append(hostIDs, hostID)
	}
	return hostIDs
}

// ReplaceInventory replaces an existing inventory or adds a new one
func (m *MultiInventoryManager) ReplaceInventory(name string, inv *Inventory) {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	m.inventories[name] = inv
	m.rebuildIndexesLocked()
	m.logger.Debug("Replaced inventory", "name", name)
}

// VarsForHost merges inventory variables declared for a host in precedence order
// (later wins): group vars (in the order the host lists its groups) -> host metadata
// (excluding internal keys starting with "_") -> host vars.
func (m *MultiInventoryManager) VarsForHost(h *Host) map[string]any {
	if h == nil {
		return nil
	}
	merged := make(map[string]any)

	if m != nil {
		m.mutex.RLock()
		invNames := make([]string, 0, len(m.inventories))
		for name := range m.inventories {
			invNames = append(invNames, name)
		}
		slices.Sort(invNames)

		for _, invName := range invNames {
			inv := m.inventories[invName]
			inv.mutex.RLock()
			_, owns := inv.hosts[h.ID]
			if owns {
				for _, groupName := range h.Groups {
					if grp, ok := inv.groups[groupName]; ok && grp.Vars != nil {
						for k, v := range grp.Vars {
							if !strings.HasPrefix(k, "_") {
								merged[k] = v
							}
						}
					}
				}
			}
			inv.mutex.RUnlock()
			if owns {
				break
			}
		}
		m.mutex.RUnlock()
	}

	for k, v := range h.Metadata {
		if !strings.HasPrefix(k, "_") {
			merged[k] = v
		}
	}
	for k, v := range h.Vars {
		merged[k] = v
	}

	if len(merged) == 0 {
		return nil
	}
	return merged
}
