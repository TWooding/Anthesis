package playbook

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Playbook represents the main configuration structure
type Playbook struct {
	APIVersion string   `yaml:"apiVersion" validate:"required"`
	Kind       string   `yaml:"kind" validate:"required,eq=Playbook"`
	Metadata   Metadata `yaml:"metadata" validate:"required"`
	Modules    []Module `yaml:"modules" validate:"required,dive"`
}

// Metadata contains playbook metadata
type Metadata struct {
	Name        string            `yaml:"name" validate:"required"`
	Version     string            `yaml:"version" validate:"required"`
	Description string            `yaml:"description,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
}

// Module represents a module configuration within a playbook
type Module struct {
	Name      string                 `yaml:"name" validate:"required"`
	Type      string                 `yaml:"type" validate:"required"`
	Targets   string                 `yaml:"targets" validate:"required"`
	DependsOn []string               `yaml:"depends_on,omitempty"`
	When      string                 `yaml:"when,omitempty"`
	Config    map[string]interface{} `yaml:"config" validate:"required"`
}

// LoadFromFile loads a playbook from a YAML file
func LoadFromFile(filename string) (*Playbook, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read file %s: %w", filename, err)
	}

	return LoadFromBytes(data)
}

// LoadFromBytes loads a playbook from YAML bytes
func LoadFromBytes(data []byte) (*Playbook, error) {
	var pb Playbook
	if err := yaml.Unmarshal(data, &pb); err != nil {
		return nil, fmt.Errorf("failed to parse YAML: %w", err)
	}

	if err := pb.Validate(); err != nil {
		return nil, fmt.Errorf("Playbook validation failed: %w", err)
	}

	return &pb, nil
}

// Validate validates the playbook structure
func (p *Playbook) Validate() error {
	if p.APIVersion == "" {
		return fmt.Errorf("apiVersion is required")
	}

	if p.Kind != "Playbook" {
		return fmt.Errorf("kind must be 'Playbook', got '%s'", p.Kind)
	}

	if p.Metadata.Name == "" {
		return fmt.Errorf("metadata.name is required")
	}

	if p.Metadata.Version == "" {
		return fmt.Errorf("metadata.version is required")
	}

	if len(p.Modules) == 0 {
		return fmt.Errorf("at least one module is required")
	}

	// Validate each module
	for _, module := range p.Modules {
		if err := module.Validate(); err != nil {
			return fmt.Errorf("module %s validation failed: %w", module.Name, err)
		}
	}

	return nil
}

// Validate validates a module configuration
func (m *Module) Validate() error {
	if m.Name == "" {
		return fmt.Errorf("module name is required")
	}

	if m.Type == "" {
		return fmt.Errorf("module type is required")
	}

	if m.Targets == "" {
		return fmt.Errorf("module targets is required")
	}

	if m.Config == nil {
		return fmt.Errorf("module config is required")
	}

	return nil
}
