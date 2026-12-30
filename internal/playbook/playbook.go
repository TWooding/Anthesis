package playbook

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Macro represents a reusable step template
type Macro struct {
	Params []string `yaml:"params,omitempty"`
	Steps  []Step   `yaml:"steps" validate:"required,dive"`
	Expose []string `yaml:"expose,omitempty"`
}

// Playbook represents the main configuration structure
type Playbook struct {
	APIVersion         string           `yaml:"apiVersion,omitempty"`
	Kind               string           `yaml:"kind,omitempty"`
	Metadata           Metadata         `yaml:"metadata" validate:"required"`
	Vars               map[string]any   `yaml:"vars,omitempty"`
	ImportMacros       []string         `yaml:"import_macros,omitempty"`
	Macros             map[string]Macro `yaml:"macros,omitempty"`
	Targets            []string         `yaml:"targets" validate:"required,dive,required"`
	Parallel           int              `yaml:"parallel,omitempty" json:"parallel,omitempty"`
	FailFast           bool             `yaml:"fail_fast,omitempty" json:"fail_fast,omitempty"`
	MaxFailPercentage  *float64         `yaml:"max_fail_percentage,omitempty" json:"max_fail_percentage,omitempty"`
	As                 any              `yaml:"as,omitempty" json:"as,omitempty"` // playbook-level privilege declaration for all steps
	Steps              []Step           `yaml:"steps" validate:"required,dive"`
	Filename           string           `yaml:"-" json:"-"` // internal: local filesystem path when loaded from disk
	SourceFS           fs.FS            `yaml:"-" json:"-"` // internal: virtual filesystem for non-disk playbook sources (git tree, web templates)
	SourceDir          string           `yaml:"-" json:"-"` // internal: slash-separated playbook directory within SourceFS
	DisallowLocalFiles bool             `yaml:"-" json:"-"` // internal: forbid reading local controller files for remote sources
	source             []byte           // internal: source content for error reporting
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
	Name              string         `yaml:"name,omitempty"`
	Module            string         `yaml:"module,omitempty"`
	Playbook          any            `yaml:"playbook,omitempty"`
	Use               string         `yaml:"use,omitempty"`
	Args              map[string]any `yaml:"args,omitempty"`
	WithItems         any            `yaml:"with_items,omitempty"`
	Loop              *LoopConfig    `yaml:"loop,omitempty"`
	Targets           []string       `yaml:"targets,omitempty"`
	DependsOn         []string       `yaml:"depends_on,omitempty"`
	When              string         `yaml:"when,omitempty"`
	Register          string         `yaml:"register,omitempty"`
	Config            map[string]any `yaml:"config,omitempty"`
	FailFast          *bool          `yaml:"fail_fast,omitempty" json:"fail_fast,omitempty"`
	MaxFailPercentage *float64       `yaml:"max_fail_percentage,omitempty" json:"max_fail_percentage,omitempty"`
	As                any            `yaml:"as,omitempty" json:"as,omitempty"` // step-level privilege declaration (see as.go)
	originStep        int            // internal: 1-based pre-expansion step index for diagnostics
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
	res := ParseBytes(data, ParseOptions{
		SourceName:          sourceName,
		AllowMissingTargets: allowMissingTargets,
		AllowFileImports:    allowFileImports,
	})
	if err := res.FirstError(); err != nil {
		return nil, err
	}
	return res.Playbook, nil
}

// Validate validates a step configuration.
func (s *Step) Validate() error {
	diags := validateStepDetailed(s, 0, func(int, string, string) (int, int) { return 1, 1 }, "playbook.yaml", "")
	if len(diags) == 0 {
		return nil
	}
	return diags[0]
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
