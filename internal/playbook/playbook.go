package playbook

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/token"
	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/diagnostic"
)

// Macro represents a reusable step template
type Macro struct {
	Params []string `yaml:"params,omitempty"`
	Steps  []Step   `yaml:"steps" validate:"required,dive"`
	Expose []string `yaml:"expose,omitempty"`
}

// Playbook represents the main configuration structure
type Playbook struct {
	APIVersion          string           `yaml:"apiVersion,omitempty"`
	Kind                string           `yaml:"kind,omitempty"`
	Metadata            Metadata         `yaml:"metadata" validate:"required"`
	Vars                map[string]any   `yaml:"vars,omitempty"`
	ImportMacros        []string         `yaml:"import_macros,omitempty"`
	Macros              map[string]Macro `yaml:"macros,omitempty"`
	Targets             []string         `yaml:"targets" validate:"required,dive,required"`
	Parallel            int              `yaml:"parallel,omitempty" json:"parallel,omitempty"`
	FailFast            bool             `yaml:"fail_fast,omitempty" json:"fail_fast,omitempty"`
	MaxFailPercentage   *float64         `yaml:"max_fail_percentage,omitempty" json:"max_fail_percentage,omitempty"`
	As                  any              `yaml:"as,omitempty" json:"as,omitempty"` // playbook-level privilege declaration for all steps
	Steps               []Step           `yaml:"steps" validate:"required,dive"`
	Filename            string           // internal: source filename for error reporting
	source              []byte           // internal: source content for error reporting
	allowMissingTargets bool             // internal: allow a playbook with no targets when inheriting from parent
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
	Name      string         `yaml:"name,omitempty"`
	Module    string         `yaml:"module,omitempty"`
	Playbook  any            `yaml:"playbook,omitempty"`
	Use       string         `yaml:"use,omitempty"`
	Args      map[string]any `yaml:"args,omitempty"`
	WithItems any            `yaml:"with_items,omitempty"`
	Loop      *LoopConfig    `yaml:"loop,omitempty"`
	Targets   []string       `yaml:"targets,omitempty"`
	DependsOn []string       `yaml:"depends_on,omitempty"`
	When      string         `yaml:"when,omitempty"`
	Register  string         `yaml:"register,omitempty"`
	Config    map[string]any `yaml:"config,omitempty"`
	FailFast          *bool          `yaml:"fail_fast,omitempty" json:"fail_fast,omitempty"`
	MaxFailPercentage *float64       `yaml:"max_fail_percentage,omitempty" json:"max_fail_percentage,omitempty"`
	As                any            `yaml:"as,omitempty" json:"as,omitempty"` // step-level privilege declaration (see as.go)
}

// LoopConfig configures step-level iteration. Each item is substituted into
// the step's config as {{ item }} (for scalars) or {{ item.field }} (for maps).
type LoopConfig struct {
	Items any    `yaml:"items,omitempty"` // list of scalars or objects
	Label string `yaml:"label,omitempty"` // {{ }} expr shown in plan output (defaults to item)
	Index string `yaml:"index,omitempty"` // variable name for the 0-based index (e.g. "idx" → {{ idx }})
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

	// Use the full absolute path as sourceName for resolving cross-file imports properly
	absPath, err := filepath.Abs(filename)
	if err == nil {
		filename = absPath
	}
	pb, err := loadFromBytesWithSource(data, filename, allowMissingTargets, true)
	if err != nil {
		return nil, err
	}

	pb.Filename = filename
	return pb, nil
}

// LoadFromBytes loads a playbook from YAML bytes
func LoadFromBytes(data []byte) (*Playbook, error) {
	return loadFromBytesWithSource(data, "playbook.yaml", false, false)
}

func loadFromBytesWithSource(data []byte, sourceName string, allowMissingTargets bool, allowFileImports bool) (*Playbook, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	source := string(data)
	invalidKind := ""

	// Loop through documents to find the Playbook
	for {
		var doc any
		if err := decoder.Decode(&doc); err != nil {
			if err == io.EOF {
				break
			}
			_, line, col := extractYamlErrorInfo(err)
			return nil, diagnostic.PlaybookParseError(sourceName, line, col, err, source)
		}

		docMap, ok := doc.(map[string]any)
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
		if filepath.IsAbs(sourceName) {
			pb.Filename = sourceName
		} else {
			if abs, err := filepath.Abs(sourceName); err == nil {
				pb.Filename = abs
			} else {
				pb.Filename = sourceName
			}
		}
		pb.allowMissingTargets = allowMissingTargets

		decoder2 := yaml.NewDecoder(bytes.NewReader(docBytes), yaml.DisallowUnknownField())
		if err := decoder2.Decode(&pb); err != nil {
			// Try to extract field name and position from goccy's
			// UnknownFieldError for a richer diagnostic with suggestions.
			fieldName, line, col := extractYamlErrorInfo(err)
			if fieldName != "" {
				return nil, diagnostic.PlaybookUnknownFieldError(sourceName, fieldName, line, col, source)
			}
			return nil, diagnostic.PlaybookParseError(sourceName, line, col, err, source)
		}

		if len(pb.ImportMacros) > 0 && !allowFileImports {
			return nil, diagnostic.PlaybookValidationError(sourceName, "import_macros is only supported when loading playbooks from a local file", source)
		}

		if err := resolveImportMacros(&pb); err != nil {
			if diag, ok := diagnostic.As(err); ok {
				return nil, diag
			}
			return nil, diagnostic.PlaybookValidationError(sourceName, err.Error(), source)
		}

		if err := ExpandMacros(&pb); err != nil {
			if diag, ok := diagnostic.As(err); ok {
				return nil, diag
			}
			return nil, diagnostic.PlaybookValidationError(sourceName, err.Error(), source)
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

func resolveImportMacros(pb *Playbook) error {
	if len(pb.ImportMacros) == 0 {
		return nil
	}

	if pb.Macros == nil {
		pb.Macros = make(map[string]Macro)
	}

	baseDir := "."
	if pb.Filename != "" && pb.Filename != "playbook.yaml" && filepath.IsAbs(pb.Filename) {
		baseDir = filepath.Dir(pb.Filename)
	} else if pb.Filename != "" && pb.Filename != "playbook.yaml" {
		// Attempt to resolve caller's real caller info context if available, otherwise strict base
		baseDir = filepath.Dir(pb.Filename)
	}

	for _, importPath := range pb.ImportMacros {
		fullPath := importPath
		if !filepath.IsAbs(importPath) {
			fullPath = filepath.Join(baseDir, importPath)
		}

		data, err := os.ReadFile(fullPath)
		if err != nil {
			return diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("failed to read imported macro file '%s': %v", importPath, err), string(pb.source))
		}

		var libPb Playbook
		// Use unmarshal gracefully. Since this is an import, we skip Validate() so it
		// functions as a raw macro library regardless of empty steps/targets.
		if err := yaml.Unmarshal(data, &libPb); err != nil {
			return diagnostic.PlaybookMacroError(pb.Filename, fmt.Sprintf("failed to parse imported macro file '%s': %v", importPath, err), string(pb.source))
		}

		for name, macro := range libPb.Macros {
			if _, exists := pb.Macros[name]; !exists {
				pb.Macros[name] = macro
			}
			// Note: If macro already exists in the current file, it acts as an override
		}
	}

	return nil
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
			return diagnostic.PlaybookEmptyTargetError(filename, i, source)
		}
	}
	if len(p.Steps) == 0 {
		return diagnostic.PlaybookNoStepsError(filename, source)
	}

	if err := validateAs(p.As); err != nil {
		return diagnostic.PlaybookValidationError(filename, fmt.Sprintf("invalid playbook-level 'as': %v", err), source)
	}


	if err := validateMaxFailPercentage(p.MaxFailPercentage); err != nil {
		return diagnostic.PlaybookValidationError(filename, fmt.Sprintf("invalid playbook-level 'max_fail_percentage': %v", err), source)
	}
	// Validate steps
	seenSteps := make(map[string]bool)
	for _, step := range p.Steps {
		if err := step.Validate(); err != nil {
			return diagnostic.PlaybookValidationError(filename, err.Error(), source)
		}
		if step.Name != "" {
			if seenSteps[step.Name] {
				return diagnostic.PlaybookValidationError(filename, fmt.Sprintf("duplicate step name: '%s'", step.Name), source).
					WithHelp("Step names must be unique within a playbook to ensure reliable logging and referencing in 'depends_on'. Macros generate step names dynamically, check macro invocations.")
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

	if s.Loop != nil && s.Use != "" {
		return fmt.Errorf("step cannot specify both 'loop' and 'use' (use macro with_items instead)")
	}
	if s.Loop != nil && s.Loop.Items == nil {
		return fmt.Errorf("loop requires 'items' field")
	}

	if hasPlaybook {
		if _, err := s.ParsePlaybookRef(); err != nil {
			return err
		}
	}

	if err := validateAs(s.As); err != nil {
		return fmt.Errorf("invalid 'as': %w", err)
	}


	if err := validateMaxFailPercentage(s.MaxFailPercentage); err != nil {
		return fmt.Errorf("invalid 'max_fail_percentage': %w", err)
	}
	if strings.TrimSpace(s.When) != "" && !strings.Contains(s.When, "{{") {
		if err := condition.Validate(s.When); err != nil {
			return fmt.Errorf("invalid 'when' condition %q: %w", s.When, err)
		}
	}

	return nil
}

func validateMaxFailPercentage(pct *float64) error {
	if pct == nil {
		return nil
	}
	if *pct < 0 || *pct > 100 {
		return fmt.Errorf("must be between 0 and 100, got %v", *pct)
	}
	return nil
}

// FailureThresholdExceeded reports whether failedCount out of totalHosts violates
// the effective failure policy resolved from step overriding playbook.
//
// Precedence:
//  1. An explicit step-level `fail_fast` or `max_fail_percentage` overrides the
//     playbook-level policy (when both are set on the same layer, `fail_fast: true`
//     acts as a 0% threshold and wins).
//  2. Otherwise, the playbook-level `fail_fast` / `max_fail_percentage` applies.
//  3. With neither set, no percentage threshold applies (default drop-host behavior:
//     the executor stops early only when 0 hosts remain active).
//
// Threshold semantics follow standard CM behavior (`failedPercentage > max_fail_percentage`):
//   - `fail_fast: true` or `max_fail_percentage: 0` aborts on >= 1 failed host (> 0%).
//   - `max_fail_percentage: 25` on 4 hosts allows 1 failure (25% <= 25%) and aborts on 2 (50% > 25%).
//   - `max_fail_percentage: 30` on 3 hosts aborts on 1 failure (33.33% > 30%).
func FailureThresholdExceeded(pb *Playbook, step *Step, failedCount, totalHosts int) (bool, string) {
	if failedCount <= 0 || totalHosts <= 0 {
		return false, ""
	}

	failFast, maxPct := effectiveFailurePolicy(pb, step)
	if failFast {
		return true, fmt.Sprintf("fail_fast enabled (%d/%d hosts failed)", failedCount, totalHosts)
	}
	if maxPct == nil {
		return false, ""
	}

	actualPct := (float64(failedCount) * 100.0) / float64(totalHosts)
	// Guard against IEEE-754 rounding on exact integer ratios such as 1/3 * 100 vs 3/3.
	if actualPct > *maxPct+1e-9 {
		return true, fmt.Sprintf("failure percentage %.1f%% (%d/%d hosts) exceeded max_fail_percentage %.1f%%", actualPct, failedCount, totalHosts, *maxPct)
	}
	return false, ""
}

func effectiveFailurePolicy(pb *Playbook, step *Step) (bool, *float64) {
	if step != nil && (step.FailFast != nil || step.MaxFailPercentage != nil) {
		ff := step.FailFast != nil && *step.FailFast
		return ff, step.MaxFailPercentage
	}
	if pb != nil {
		return pb.FailFast, pb.MaxFailPercentage
	}
	return false, nil
}

// PlaybookRef represents a parsed playbook reference from a step
type PlaybookRef struct {
	Src  string         `yaml:"src"`
	Vars map[string]any `yaml:"vars"`
}

// ParsePlaybookRef parses the Playbook field if it exists
func (s *Step) ParsePlaybookRef() (*PlaybookRef, error) {
	if s.Playbook == nil {
		return nil, nil
	}

	switch v := s.Playbook.(type) {
	case string:
		return &PlaybookRef{Src: v}, nil
	case map[string]any:
		for k := range v {
			if k != "src" && k != "vars" {
				return nil, fmt.Errorf("unknown field '%s' in 'playbook' reference (valid fields: src, vars)", k)
			}
		}
		srcRaw, ok := v["src"]
		if !ok {
			return nil, fmt.Errorf("playbook object must specify 'src'")
		}

		src, ok := srcRaw.(string)
		if !ok || strings.TrimSpace(src) == "" {
			return nil, fmt.Errorf("playbook object 'src' must be a non-empty string")
		}

		ref := &PlaybookRef{Src: src}
		if varsRaw, ok := v["vars"]; ok {
			if vars, ok := varsRaw.(map[string]any); ok {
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

// extractYamlErrorInfo attempts to extract a field name and line/col position
// from a goccy/go-yaml error. goccy's UnknownFieldError and SyntaxError carry
// a token with position info and a message containing the field name. This
// helper type-asserts and parses to provide rich diagnostics instead of
// hardcoded "1:1" locations.
func extractYamlErrorInfo(err error) (fieldName string, line int, col int) {
	line, col = 1, 1

	// goccy errors implement the Error interface with GetToken().
	type goccyError interface {
		GetToken() *token.Token
		GetMessage() string
	}

	var gErr goccyError
	if errors.As(err, &gErr) {
		if tk := gErr.GetToken(); tk != nil && tk.Position != nil {
			if tk.Position.Line > 0 {
				line = tk.Position.Line
			}
			if tk.Position.Column > 0 {
				col = tk.Position.Column
			}
		}
	}

	// Extract field name from the message. goccy formats unknown field errors
	// as: unknown field "run_as" — possibly prefixed with [line:col].
	msg := gErr.GetMessage()
	if msg == "" {
		msg = err.Error()
	}
	re := regexp.MustCompile(`unknown field "([^"]+)"`)
	if m := re.FindStringSubmatch(msg); len(m) > 1 {
		fieldName = m[1]
	}

	// If no token position, try to parse [line:col] from the error text.
	if line == 1 && col == 1 {
		posRe := regexp.MustCompile(`\[(\d+):(\d+)\]`)
		if m := posRe.FindStringSubmatch(err.Error()); len(m) > 2 {
			if l, e := strconv.Atoi(m[1]); e == nil && l > 0 {
				line = l
			}
			if c, e := strconv.Atoi(m[2]); e == nil && c > 0 {
				col = c
			}
		}
	}

	return fieldName, line, col
}
