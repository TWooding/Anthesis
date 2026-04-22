package playbook

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/goccy/go-yaml"
	"github.com/twooding/anthesis/internal/diagnostic"
)

// Playbook represents the main configuration structure
type Playbook struct {
	APIVersion          string                 `yaml:"apiVersion,omitempty"`
	Kind                string                 `yaml:"kind,omitempty"`
	Metadata            Metadata               `yaml:"metadata" validate:"required"`
	Vars                map[string]interface{} `yaml:"vars,omitempty"`
	Targets             []string               `yaml:"targets" validate:"required,dive,required"`
	Parallel            int                    `yaml:"parallel,omitempty"`
	Steps               []Step                 `yaml:"steps" validate:"required,dive"`
	Filename            string                 // internal: source filename for error reporting
	source              []byte                 // internal: source content for error reporting
	allowMissingTargets bool                   // internal: allow a playbook with no targets when inheriting from parent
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
	Module    string                 `yaml:"module,omitempty"`
	Playbook  interface{}            `yaml:"playbook,omitempty"`
	Targets   []string               `yaml:"targets,omitempty"`
	DependsOn []string               `yaml:"depends_on,omitempty"`
	When      string                 `yaml:"when,omitempty"`
	Register  string                 `yaml:"register,omitempty"`
	Config    map[string]interface{} `yaml:"config,omitempty"`
}

// LoadFromFile loads a playbook from a YAML file
func LoadFromFile(filename string) (*Playbook, error) {
	return loadFromFile(filename, false)
}

// LoadFromFileAllowMissingTargets loads a child playbook and allows omitted targets.
func LoadFromFileAllowMissingTargets(filename string) (*Playbook, error) {
	return loadFromFile(filename, true)
}

func loadFromFile(filename string, allowMissingTargets bool) (*Playbook, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read file %s: %w", filename, err)
	}

	// Use a stable, user-facing filename in diagnostics.
	// For logs and diagnostics, basenames are usually clearer than full paths.
	sourceName := filepath.Base(filename)
	pb, err := loadFromBytesWithSource(data, sourceName, allowMissingTargets)
	if err != nil {
		return nil, err
	}

	// Store filename for better error messages
	pb.Filename = filename
	return pb, nil
}

// LoadFromBytes loads a playbook from YAML bytes
func LoadFromBytes(data []byte) (*Playbook, error) {
	return loadFromBytesWithSource(data, "playbook.yaml", false)
}

// LoadFromBytesWithSource loads a playbook from YAML bytes and uses sourceName for diagnostics.
// sourceName should be something user-facing (e.g. a filename, "<input>", or a database identifier).
func LoadFromBytesWithSource(data []byte, sourceName string) (*Playbook, error) {
	return loadFromBytesWithSource(data, sourceName, false)
}

func loadFromBytesWithSource(data []byte, sourceName string, allowMissingTargets bool) (*Playbook, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	source := string(data)
	invalidKind := ""

	// Loop through documents to find the Playbook
	for {
		var doc interface{}
		if err := decoder.Decode(&doc); err != nil {
			if err == io.EOF {
				break
			}
			return nil, diagnostic.PlaybookParseError(sourceName, 1, 1, err, source)
		}

		docMap, ok := doc.(map[string]interface{})
		if !ok {
			continue
		}

		kind, hasKind := docMap["kind"].(string)
		if hasKind {
			switch kind {
			case "Playbook":
				// Continue below and parse this document.
			case "Inventory":
				// Skip inventory documents in mixed YAML files.
				continue
			default:
				if invalidKind == "" {
					invalidKind = kind
				}
				continue
			}
		} else {
			if _, ok := docMap["metadata"]; !ok {
				continue
			}
			if _, ok := docMap["targets"]; !ok {
				if !allowMissingTargets {
					continue
				}
			}
			if _, ok := docMap["steps"]; !ok {
				continue
			}
		}

		// Found a playbook candidate, decode with strict field checking.
		docBytes, err := yaml.Marshal(docMap)
		if err != nil {
			return nil, diagnostic.PlaybookParseError(sourceName, 1, 1, err, source)
		}

		var pb Playbook
		pb.source = data
		pb.Filename = sourceName
		pb.allowMissingTargets = allowMissingTargets

		decoder2 := yaml.NewDecoder(bytes.NewReader(docBytes), yaml.DisallowUnknownField())
		if err := decoder2.Decode(&pb); err != nil {
			return nil, diagnostic.PlaybookParseError(sourceName, 1, 1, err, source)
		}

		if err := pb.Validate(); err != nil {
			if diag, ok := diagnostic.As(err); ok {
				return nil, diag
			}
			return nil, err
		}

		return &pb, nil
	}

	if invalidKind != "" {
		return nil, diagnostic.PlaybookInvalidKindError(sourceName, invalidKind, 1, source)
	}

	return nil, diagnostic.PlaybookParseError(sourceName, 1, 1, fmt.Errorf("no Playbook document found in YAML"), source)
}

// Validate validates the playbook structure
func (p *Playbook) Validate() error {
	filename := p.Filename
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
	if len(p.Targets) == 0 {
		// Allow nil targets when the playbook is loaded as a nested child and
		// target inheritance is explicitly enabled.
		if p.allowMissingTargets && p.Targets == nil {
			// Child playbook will inherit the parent targets later during execution.
		} else {
			return diagnostic.PlaybookNoTargetsError(filename, source)
		}
	}
	for i, target := range p.Targets {
		if target == "" {
			return fmt.Errorf("target[%d] cannot be empty", i)
		}
	}
	if len(p.Steps) == 0 {
		return diagnostic.PlaybookNoStepsError(filename, source)
	}

	// Validate steps
	seenSteps := make(map[string]bool)
	for _, step := range p.Steps {
		if err := step.Validate(); err != nil {
			return diagnostic.NewError(diagnostic.ErrCodePlaybookValidation, err.Error()).
				WithLocation(diagnostic.Location{File: filename}).
				WithSource(source)
		}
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
	hasModule := s.Module != ""
	hasPlaybook := s.Playbook != nil

	if hasModule && hasPlaybook {
		return fmt.Errorf("step cannot specify both 'module' and 'playbook'")
	}
	if !hasModule && !hasPlaybook {
		return fmt.Errorf("step must specify either 'module' or 'playbook'")
	}
	if hasPlaybook && len(s.Config) > 0 {
		return fmt.Errorf("step with 'playbook' cannot have a 'config' block")
	}

	if hasPlaybook {
		if _, err := s.ParsePlaybookRef(); err != nil {
			return err
		}
	}

	return nil
}

// PlaybookRef represents a parsed playbook reference from a step
type PlaybookRef struct {
	Src  string                 `yaml:"src"`
	Vars map[string]interface{} `yaml:"vars"`
}

// ParsePlaybookRef parses the Playbook field if it exists
func (s *Step) ParsePlaybookRef() (*PlaybookRef, error) {
	if s.Playbook == nil {
		return nil, nil
	}

	switch v := s.Playbook.(type) {
	case string:
		return &PlaybookRef{Src: v}, nil
	case map[string]interface{}:
		srcRaw, ok := v["src"]
		if !ok {
			return nil, fmt.Errorf("playbook object must specify 'src'")
		}

		src, ok := srcRaw.(string)
		if !ok || src == "" {
			return nil, fmt.Errorf("playbook object 'src' must be a non-empty string")
		}

		ref := &PlaybookRef{Src: src}
		if varsRaw, ok := v["vars"]; ok {
			if vars, ok := varsRaw.(map[string]interface{}); ok {
				ref.Vars = vars
			} else {
				return nil, fmt.Errorf("playbook 'vars' must be an object")
			}
		}
		return ref, nil
	default:
		return nil, fmt.Errorf("playbook must be a string or an object with 'src' and 'vars'")
	}
}
