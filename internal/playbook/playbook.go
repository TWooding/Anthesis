package playbook

import (
	"bytes"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Playbook represents the main configuration structure
type Playbook struct {
	APIVersion string   `yaml:"apiVersion,omitempty"`
	Kind       string   `yaml:"kind,omitempty"`
	Metadata   Metadata `yaml:"metadata" validate:"required"`
	Targets    []string `yaml:"targets" validate:"required,dive,required"`
	Parallel   int      `yaml:"parallel,omitempty"`
	Steps      []Step   `yaml:"steps" validate:"required,dive"`
}

// Metadata contains playbook metadata
type Metadata struct {
	Name        string            `yaml:"name" validate:"required"`
	Version     string            `yaml:"version" validate:"required"`
	Description string            `yaml:"description,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
}

// Step represents a single step in the playbook
type Step struct {
	Name      string                 `yaml:"name,omitempty"`
	Module    string                 `yaml:"module" validate:"required"`
	Target    string                 `yaml:"target,omitempty"`
	DependsOn []string               `yaml:"depends_on,omitempty"`
	When      string                 `yaml:"when,omitempty"`
	Register  string                 `yaml:"register,omitempty"`
	Config    map[string]interface{} `yaml:"config,omitempty"`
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
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&pb); err != nil {
		return nil, fmt.Errorf("failed to parse YAML: %w", err)
	}

	if err := pb.Validate(); err != nil {
		return nil, fmt.Errorf("Playbook validation failed: %w", err)
	}

	return &pb, nil
}

// Validate validates the playbook structure
func (p *Playbook) Validate() error {
	if p.APIVersion != "" && p.APIVersion != "anthesis/v1" {
		return fmt.Errorf("unsupported apiVersion: %s", p.APIVersion)
	}
	if p.Kind != "" && p.Kind != "Playbook" {
		return fmt.Errorf("kind must be 'Playbook', got '%s'", p.Kind)
	}
	if p.Metadata.Name == "" {
		return fmt.Errorf("metadata.name is required")
	}
	if p.Metadata.Version == "" {
		return fmt.Errorf("metadata.version is required")
	}
	if len(p.Targets) == 0 {
		return fmt.Errorf("at least one target is required")
	}
	for i, target := range p.Targets {
		if target == "" {
			return fmt.Errorf("target[%d] cannot be empty", i)
		}
	}
	if len(p.Steps) == 0 {
		return fmt.Errorf("at least one step is required")
	}
	return nil
}

// Validate validates a step configuration
func (s *Step) Validate() error {
	if s.Module == "" {
		return fmt.Errorf("step module is required")
	}
	// Target and Config are optional - validation happens at module level
	return nil
}
