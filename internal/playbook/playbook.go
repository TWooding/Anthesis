package playbook

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/goccy/go-yaml"
	"github.com/twooding/anthesis/internal/diagnostic"
)

// Playbook represents the main configuration structure
type Playbook struct {
	APIVersion string                 `yaml:"apiVersion,omitempty"`
	Kind       string                 `yaml:"kind,omitempty"`
	Metadata   Metadata               `yaml:"metadata" validate:"required"`
	Vars       map[string]interface{} `yaml:"vars,omitempty"`
	Targets    []string               `yaml:"targets" validate:"required,dive,required"`
	Parallel   int                    `yaml:"parallel,omitempty"`
	Steps      []Step                 `yaml:"steps" validate:"required,dive"`
	filename   string                 // internal: source filename for error reporting
	source     []byte                 // internal: source content for error reporting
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

	pb, err := LoadFromBytes(data)
	if err != nil {
		// If it's already a diagnostic error, return it
		if _, ok := err.(*diagnostic.Diagnostic); ok {
			return nil, err
		}
		// Otherwise wrap with file context
		return nil, err
	}

	// Store filename for better error messages
	pb.filename = filename
	return pb, nil
}

// LoadFromBytes loads a playbook from YAML bytes
func LoadFromBytes(data []byte) (*Playbook, error) {
	var pb Playbook
	pb.source = data

	decoder := yaml.NewDecoder(bytes.NewReader(data))

	// Loop through documents to find the Playbook
	for {
		var doc interface{}
		if err := decoder.Decode(&doc); err != nil {
			if err == io.EOF {
				return nil, diagnostic.PlaybookParseError("playbook.yaml", 1, 1, fmt.Errorf("no Playbook document found in YAML"), string(data))
			}
			return nil, diagnostic.PlaybookParseError("playbook.yaml", 1, 1, err, string(data))
		}

		if docMap, ok := doc.(map[string]interface{}); ok {
			if kind, ok := docMap["kind"].(string); ok && kind == "Playbook" {
				// Found the Playbook, marshal back to bytes and decode properly
				docBytes, err := yaml.Marshal(doc)
				if err != nil {
					return nil, diagnostic.PlaybookParseError("playbook.yaml", 1, 1, err, string(data))
				}
				decoder2 := yaml.NewDecoder(bytes.NewReader(docBytes), yaml.DisallowUnknownField())
				if err := decoder2.Decode(&pb); err != nil {
					return nil, diagnostic.PlaybookParseError("playbook.yaml", 1, 1, err, string(data))
				}
				break
			}
		}
	}

	if pb.Kind == "" {
		return nil, diagnostic.PlaybookParseError("playbook.yaml", 1, 1, fmt.Errorf("no Playbook document found in YAML"), string(data))
	}

	if err := pb.Validate(); err != nil {
		// If it's already a diagnostic, return as-is
		if diag, ok := err.(*diagnostic.Diagnostic); ok {
			return nil, diag
		}
		return nil, err
	}

	return &pb, nil
}

// Validate validates the playbook structure
func (p *Playbook) Validate() error {
	filename := p.filename
	if filename == "" {
		filename = "playbook.yaml"
	}
	source := string(p.source)

	if p.APIVersion != "" && p.APIVersion != "anthesis/v1" {
		return diagnostic.PlaybookInvalidAPIVersionError(filename, p.APIVersion, 1, source)
	}
	if p.Kind != "" && p.Kind != "Playbook" {
		return diagnostic.PlaybookInvalidKindError(filename, p.Kind, 1, source)
	}
	if p.Metadata.Name == "" {
		return diagnostic.PlaybookMissingFieldError(filename, "metadata.name", source)
	}
	if p.Metadata.Version == "" {
		return diagnostic.PlaybookMissingFieldError(filename, "metadata.version", source)
	}
	if p.Metadata.Description == "" {
		return diagnostic.PlaybookMissingFieldError(filename, "metadata.description", source)
	}
	if len(p.Targets) == 0 {
		return diagnostic.PlaybookNoTargetsError(filename, source)
	}
	for i, target := range p.Targets {
		if target == "" {
			return fmt.Errorf("target[%d] cannot be empty", i)
		}
	}
	if len(p.Steps) == 0 {
		return diagnostic.PlaybookNoStepsError(filename, source)
	}

	// Validate step names are unique
	seenSteps := make(map[string]bool)
	for _, step := range p.Steps {
		if step.Name != "" {
			if seenSteps[step.Name] {
				return diagnostic.NewError(diagnostic.ErrCodePlaybookValidation, fmt.Sprintf("duplicate step name: '%s'", step.Name)).
					WithLocation(diagnostic.Location{File: filename}).
					WithSource(source).
					WithHelp("Step names must be unique within a playbook to ensure reliable logging and referencing in 'depends_on'.")
			}
			seenSteps[step.Name] = true
		}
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
