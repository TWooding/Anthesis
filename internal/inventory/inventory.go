package inventory

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// NewInventory creates a new inventory instance
func NewInventory() *Inventory {
	return &Inventory{
		metadata:  nil,
		hosts:     make(map[string]*Host),
		groups:    make(map[string]*Group),
		providers: make([]Provider, 0),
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

// Host represents a target host in the inventory
type Host struct {
	ID         string            `json:"id" yaml:"id"`
	Address    string            `json:"address" yaml:"address"`
	Port       int               `json:"port,omitempty" yaml:"port,omitempty"`
	User       string            `json:"user,omitempty" yaml:"user,omitempty"`
	Password   string            `json:"password,omitempty" yaml:"password,omitempty"`
	KeyFile    string            `json:"key_file,omitempty" yaml:"key_file,omitempty"`
	AuthMethod string            `json:"auth_method,omitempty" yaml:"auth_method,omitempty"` // ssh_key, password, agent
	Groups     []string          `json:"groups" yaml:"groups"`
	Metadata   map[string]string `json:"metadata" yaml:"metadata"`
	Tags       map[string]string `json:"tags" yaml:"tags"`
}

// Group represents a group of hosts
type Group struct {
	Name     string                 `json:"name"`
	Hosts    []string               `json:"hosts"`
	Children []string               `json:"children,omitempty"`
	Vars     map[string]interface{} `json:"vars,omitempty"`
}

// Metadata represents inventory metadata
type Metadata struct {
	Name        string            `yaml:"name" json:"name"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Version     string            `yaml:"version" json:"version"`
	Labels      map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

// DiscoveryConfig represents discovery configuration for an environment
type DiscoveryConfig struct {
	Type       string                 `yaml:"type" json:"type"`
	Regions    []string               `yaml:"regions,omitempty" json:"regions,omitempty"`
	Clusters   []string               `yaml:"clusters,omitempty" json:"clusters,omitempty"`
	Namespaces []string               `yaml:"namespaces,omitempty" json:"namespaces,omitempty"`
	Containers map[string]interface{} `yaml:"containers,omitempty" json:"containers,omitempty"`
	Filters    map[string]interface{} `yaml:"filters,omitempty" json:"filters,omitempty"`
}

// Environment represents an environment configuration
type Environment struct {
	Discovery []DiscoveryConfig `yaml:"discovery" json:"discovery"`
}

// GroupConfig represents group configuration with scaling and constraints
type GroupConfig struct {
	Selector    []string               `yaml:"selector" json:"selector"`
	Scaling     *ScalingConfig         `yaml:"scaling,omitempty" json:"scaling,omitempty"`
	Constraints []string               `yaml:"constraints,omitempty" json:"constraints,omitempty"`
	Vars        map[string]interface{} `yaml:"vars,omitempty" json:"vars,omitempty"`
}

// ScalingConfig represents scaling configuration for a group
type ScalingConfig struct {
	Min  int  `yaml:"min" json:"min"`
	Max  int  `yaml:"max" json:"max"`
	Auto bool `yaml:"auto" json:"auto"`
}

// InventoryConfig represents the configuration structure for a single inventory
type InventoryConfig struct {
	APIVersion   string                 `yaml:"apiVersion" json:"apiVersion"`
	Kind         string                 `yaml:"kind" json:"kind"`
	Metadata     Metadata               `yaml:"metadata" json:"metadata"`
	Environments map[string]Environment `yaml:"environments,omitempty" json:"environments,omitempty"`
	Groups       map[string]GroupConfig `yaml:"groups,omitempty" json:"groups,omitempty"`
	StaticHosts  []Host                 `yaml:"static_hosts,omitempty" json:"static_hosts,omitempty"`
}

// Inventory manages hosts and groups
type Inventory struct {
	metadata  *Metadata
	hosts     map[string]*Host
	groups    map[string]*Group
	providers []Provider
	mutex     sync.RWMutex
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

// Provider defines the interface for inventory providers
type Provider interface {
	Name() string
	Discover(ctx context.Context, config map[string]interface{}) ([]*Host, error)
	Watch(ctx context.Context, config map[string]interface{}) (<-chan InventoryEvent, error)
}

// InventoryEvent represents a change in the inventory
type InventoryEvent struct {
	Type string `json:"type"` // "add", "update", "remove"
	Host *Host  `json:"host"`
}

// Selector represents a parsed selector expression
type Selector struct {
	Key      string
	Operator string // "=", "!=", "in", "notin"
	Value    string
}

// ParseSelector parses a selector string like "id=dietpi" or "role=web"
func ParseSelector(selectorStr string) (*Selector, error) {
	selectorStr = strings.TrimSpace(selectorStr)
	if selectorStr == "" {
		return nil, fmt.Errorf("selector cannot be empty")
	}

	// Support "=" and "!=" operators for now
	if strings.Contains(selectorStr, "!=") {
		parts := strings.SplitN(selectorStr, "!=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid selector format: %s", selectorStr)
		}
		return &Selector{
			Key:      strings.TrimSpace(parts[0]),
			Operator: "!=",
			Value:    strings.TrimSpace(parts[1]),
		}, nil
	}

	if strings.Contains(selectorStr, "=") {
		parts := strings.SplitN(selectorStr, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid selector format: %s", selectorStr)
		}
		return &Selector{
			Key:      strings.TrimSpace(parts[0]),
			Operator: "=",
			Value:    strings.TrimSpace(parts[1]),
		}, nil
	}

	return nil, fmt.Errorf("invalid selector format: %s (expected 'key=value' or 'key!=value')", selectorStr)
}

// MatchesSelector checks if a host matches the given selector
func (h *Host) MatchesSelector(selector *Selector) bool {
	if selector == nil {
		return true
	}

	var hostValue string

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
		return hostValue == selector.Value
	case "!=":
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

	// Add host to groups
	for _, groupName := range host.Groups {
		if group, exists := i.groups[groupName]; exists {
			group.Hosts = append(group.Hosts, host.ID)
		} else {
			i.groups[groupName] = &Group{
				Name:  groupName,
				Hosts: []string{host.ID},
				Vars:  make(map[string]interface{}),
			}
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
		return nil, fmt.Errorf("group %s not found", groupName)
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

	for groupName, group := range i.groups {
		// Check if group has a selector
		if group.Vars == nil {
			continue
		}

		selectorStrs, ok := group.Vars["_selector"].([]string)
		if !ok || len(selectorStrs) == 0 {
			continue
		}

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

		// Clear existing hosts (if any)
		group.Hosts = []string{}

		// Match hosts against any of the selectors
		for hostID, host := range i.hosts {
			for _, selector := range selectors {
				if host.MatchesSelector(selector) {
					group.Hosts = append(group.Hosts, hostID)
					break // Add host once if it matches any selector
				}
			}
		}
	}

	return nil
}

// AddProvider adds an inventory provider
func (i *Inventory) AddProvider(provider Provider) {
	i.mutex.Lock()
	defer i.mutex.Unlock()

	i.providers = append(i.providers, provider)
}

// Discover runs discovery on all providers
func (i *Inventory) Discover(ctx context.Context) error {
	i.mutex.RLock()
	providers := make([]Provider, len(i.providers))
	copy(providers, i.providers)
	i.mutex.RUnlock()

	for _, provider := range providers {
		// For now, use empty config - in real implementation,
		// this would come from inventory configuration
		hosts, err := provider.Discover(ctx, make(map[string]interface{}))
		if err != nil {
			return fmt.Errorf("provider %s discovery failed: %w", provider.Name(), err)
		}

		for _, host := range hosts {
			i.AddHost(host)
		}
	}

	return nil
}

// StaticProvider provides static inventory from configuration
type StaticProvider struct{}

func (p *StaticProvider) Name() string {
	return "static"
}

func (p *StaticProvider) Discover(ctx context.Context, config map[string]interface{}) ([]*Host, error) {
	// Implementation would parse static inventory configuration
	// For now, return empty list
	return []*Host{}, nil
}

func (p *StaticProvider) Watch(ctx context.Context, config map[string]interface{}) (<-chan InventoryEvent, error) {
	// Static inventory doesn't change, so return a closed channel
	ch := make(chan InventoryEvent)
	close(ch)
	return ch, nil
}

// MultiInventoryManager manages multiple inventories from a single file
type MultiInventoryManager struct {
	inventories map[string]*Inventory
	configs     map[string]*InventoryConfig
	mutex       sync.RWMutex
}

// NewMultiInventoryManager creates a new multi-inventory manager
func NewMultiInventoryManager() *MultiInventoryManager {
	return &MultiInventoryManager{
		inventories: make(map[string]*Inventory),
		configs:     make(map[string]*InventoryConfig),
	}
}

// LoadInventoriesFromFile loads multiple inventories from a single YAML file
func (m *MultiInventoryManager) LoadInventoriesFromFile(filename string) error {
	file, err := os.Open(filename)
	if err != nil {
		return fmt.Errorf("failed to open inventory file %s: %w", filename, err)
	}
	defer file.Close()

	decoder := yaml.NewDecoder(file)

	for {
		var config InventoryConfig
		if err := decoder.Decode(&config); err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("failed to decode inventory from file %s: %w", filename, err)
		}

		if config.Kind != "Inventory" {
			continue // Skip non-inventory documents
		}

		if err := m.AddInventoryConfig(&config); err != nil {
			return fmt.Errorf("failed to add inventory config %s: %w", config.Metadata.Name, err)
		}
	}

	return nil
}

// AddInventoryConfig adds an inventory configuration and creates the corresponding inventory
func (m *MultiInventoryManager) AddInventoryConfig(config *InventoryConfig) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	name := config.Metadata.Name
	if name == "" {
		return fmt.Errorf("inventory metadata name is required")
	}

	// Store the configuration
	m.configs[name] = config

	// Create the inventory instance
	inventory := NewInventory()
	inventory.metadata = &config.Metadata

	// Add static hosts
	for _, host := range config.StaticHosts {
		inventory.AddHost(&host)
	}

	// Initialize groups from configuration
	for groupName, groupConfig := range config.Groups {
		group := &Group{
			Name:     groupName,
			Hosts:    []string{},
			Children: []string{},
			Vars:     groupConfig.Vars,
		}

		if group.Vars == nil {
			group.Vars = make(map[string]interface{})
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

	// Apply selectors to populate groups with matching hosts
	if err := inventory.ApplySelectors(); err != nil {
		return fmt.Errorf("failed to apply selectors for inventory %s: %w", name, err)
	}

	m.inventories[name] = inventory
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

	var result []*Inventory

	for name, config := range m.configs {
		if config.Metadata.Labels == nil {
			continue
		}

		match := true
		for key, value := range labelSelector {
			if configValue, exists := config.Metadata.Labels[key]; !exists || configValue != value {
				match = false
				break
			}
		}

		if match {
			if inventory, exists := m.inventories[name]; exists {
				result = append(result, inventory)
			}
		}
	}

	return result
}

// DiscoverAll runs discovery on all inventories
func (m *MultiInventoryManager) DiscoverAll(ctx context.Context) error {
	m.mutex.RLock()
	inventories := make(map[string]*Inventory)
	for name, inv := range m.inventories {
		inventories[name] = inv
	}
	m.mutex.RUnlock()

	var errs []error
	for name, inventory := range inventories {
		if err := inventory.Discover(ctx); err != nil {
			errs = append(errs, fmt.Errorf("discovery failed for inventory %s: %w", name, err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("discovery errors: %v", errs)
	}

	return nil
}
