package playbook

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/module"
)

func sortDiagnosticsByLocation(diags []*diagnostic.Diagnostic, mainSource string) {
	fileRank := map[string]int{mainSource: 0, "": 0}
	nextRank := 1
	for _, d := range diags {
		if d == nil || d.Location == nil {
			continue
		}
		if _, ok := fileRank[d.Location.File]; !ok {
			fileRank[d.Location.File] = nextRank
			nextRank++
		}
	}
	sort.SliceStable(diags, func(i, j int) bool {
		fi, fj := diagnosticFile(diags[i]), diagnosticFile(diags[j])
		ri, oki := fileRank[fi]
		if !oki {
			ri = 1 << 30
		}
		rj, okj := fileRank[fj]
		if !okj {
			rj = 1 << 30
		}
		if ri != rj {
			return ri < rj
		}
		li, ci := diagPos(diags[i])
		lj, cj := diagPos(diags[j])
		if li != lj {
			return li < lj
		}
		return ci < cj
	})
}

func diagnosticFile(d *diagnostic.Diagnostic) string {
	if d == nil || d.Location == nil {
		return ""
	}
	return d.Location.File
}

func diagPos(d *diagnostic.Diagnostic) (int, int) {
	if d == nil || d.Location == nil {
		return 1 << 30, 1 << 30
	}
	return d.Location.Line, d.Location.Column
}

func rawStepIndex(pb *Playbook, stepIdx int) int {
	if pb != nil && stepIdx >= 0 && stepIdx < len(pb.Steps) && pb.Steps[stepIdx].originStep > 0 {
		return pb.Steps[stepIdx].originStep - 1
	}
	return stepIdx
}

// validateDocumentHeader checks the apiVersion and kind fields shared by
// playbooks and macro library documents.
func validateDocumentHeader(apiVersion, kind string, root *ast.MappingNode, sourceName, source string) []*diagnostic.Diagnostic {
	var diags []*diagnostic.Diagnostic

	if apiVersion != "" && apiVersion != "anthesis/v1" {
		line, col := nodePos(root)
		if mv := findMapValue(root, "apiVersion"); mv != nil {
			line, col = nodePos(mv.Value)
		}
		d := diagnostic.PlaybookInvalidAPIVersionError(sourceName, apiVersion, line, source)
		d.WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col})
		diags = append(diags, d)
	}

	if kind != "" && kind != "Playbook" {
		line, col := nodePos(root)
		if mv := findMapValue(root, "kind"); mv != nil {
			line, col = nodePos(mv.Value)
		}
		d := diagnostic.PlaybookInvalidKindError(sourceName, kind, line, source)
		d.WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col})
		diags = append(diags, d)
	}

	return diags
}

func validateTopLevel(pb *Playbook, pbNode *ast.MappingNode, loc *astLocationIndex, sourceName, source string, opts ParseOptions) []*diagnostic.Diagnostic {
	diags := validateDocumentHeader(pb.APIVersion, pb.Kind, pbNode, sourceName, source)

	metaLine, metaCol := loc.fieldPos("metadata", 1, 1)
	if pb.Metadata.Name == "" {
		l, c := metaLine, metaCol
		if p, ok := loc.metaFields["name"]; ok {
			l, c = p.line, p.col
		}
		diags = append(diags,
			diagnostic.PlaybookMissingFieldError(sourceName, "metadata.name", source).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
	}
	if pb.Metadata.Version == "" {
		l, c := metaLine, metaCol
		if p, ok := loc.metaFields["version"]; ok {
			l, c = p.line, p.col
		}
		diags = append(diags,
			diagnostic.PlaybookMissingFieldError(sourceName, "metadata.version", source).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
	}

	if len(pb.Targets) == 0 {
		if !(opts.AllowMissingTargets && pb.Targets == nil) {
			l, c := loc.fieldPos("targets", 1, 1)
			diags = append(diags,
				diagnostic.PlaybookNoTargetsError(sourceName, source).
					WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
		}
	}
	for i, target := range pb.Targets {
		if target == "" {
			l, c := loc.fieldPos("targets", 1, 1)
			if i < len(loc.targetItems) {
				l, c = loc.targetItems[i].line, loc.targetItems[i].col
			}
			diags = append(diags,
				diagnostic.PlaybookEmptyTargetError(sourceName, i, source).
					WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
		}
	}

	if pb.Parallel < 0 {
		l, c := loc.fieldPos("parallel", 1, 1)
		diags = append(diags,
			diagnostic.PlaybookValidationError(sourceName, fmt.Sprintf("invalid playbook-level 'parallel': must be >= 0, got %d", pb.Parallel), source).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
	}

	if err := validateAs(pb.As); err != nil {
		l, c := loc.fieldPos("as", 1, 1)
		diags = append(diags,
			diagnostic.PlaybookValidationError(sourceName, fmt.Sprintf("invalid playbook-level 'as': %v", err), source).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
	}

	if err := validateMaxFailPercentage(pb.MaxFailPercentage); err != nil {
		l, c := loc.fieldPos("max_fail_percentage", 1, 1)
		diags = append(diags,
			diagnostic.PlaybookValidationError(sourceName, fmt.Sprintf("invalid playbook-level 'max_fail_percentage': %v", err), source).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
	}

	return diags
}

func validateSteps(
	pb *Playbook,
	pbNode *ast.MappingNode,
	rawStepLocs []astPos,
	rawStepNameLocs map[string]astPos,
	sourceName, source string,
	registry *module.Registry,
) ([]*diagnostic.Diagnostic, []*diagnostic.Diagnostic) {
	var diags []*diagnostic.Diagnostic
	var warnings []*diagnostic.Diagnostic

	// Build raw step field position lookup from the pre-expansion AST.
	stepASTNodes := stepASTNodesFor(pbNode)

	stepPos := func(stepIdx int, stepName string, field string) (int, int) {
		ridx := rawStepIndex(pb, stepIdx)
		if ridx >= 0 && ridx < len(stepASTNodes) && stepASTNodes[ridx] != nil {
			if field != "" {
				if mv := findMapValue(stepASTNodes[ridx], field); mv != nil {
					return nodePos(mv.Key)
				}
			}
			return nodePos(stepASTNodes[ridx])
		}
		if stepName != "" {
			if p, ok := rawStepNameLocs[stepName]; ok {
				return p.line, p.col
			}
		}
		if ridx >= 0 && ridx < len(rawStepLocs) {
			return rawStepLocs[ridx].line, rawStepLocs[ridx].col
		}
		if stepsMV := findMapValue(pbNode, "steps"); stepsMV != nil {
			return nodePos(stepsMV.Key)
		}
		return 1, 1
	}

	seenSteps := make(map[string]bool)
	stepIndexByName := make(map[string]int, len(pb.Steps))
	for i, step := range pb.Steps {
		if step.Name != "" && !seenSteps[step.Name] {
			stepIndexByName[step.Name] = i
		}
		if step.Name != "" {
			if seenSteps[step.Name] {
				l, c := stepPos(i, step.Name, "name")
				diags = append(diags,
					diagnostic.PlaybookValidationError(sourceName, fmt.Sprintf("duplicate step name: '%s'", step.Name), source).
						WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}).
						WithHelp("Step names must be unique within a playbook to ensure reliable logging and referencing in 'depends_on'. Macros generate step names dynamically, check macro invocations."))
			}
			seenSteps[step.Name] = true
		}

		// Collect all structural errors on this step.
		stepErrs := validateStepDetailed(&step, i, stepPos, sourceName, source)
		diags = append(diags, stepErrs...)

		// Static module existence & config validation when a registry is provided.
		if registry != nil && step.Module != "" {
			var stepAST *ast.MappingNode
			if ridx := rawStepIndex(pb, i); ridx >= 0 && ridx < len(stepASTNodes) {
				stepAST = stepASTNodes[ridx]
			}
			diags = append(diags, validateStepModule(&step, stepAST, i, stepPos, sourceName, source, registry)...)
		}
	}

	// Validate depends_on references & detect dependency cycles.
	// Reported as warnings to preserve compatibility with playbooks where the
	// executor skips unknown/cyclic dependencies while still surfacing typos.
	for i, step := range pb.Steps {
		for _, dep := range step.DependsOn {
			if dep == step.Name && step.Name != "" {
				l, c := stepPos(i, step.Name, "depends_on")
				warnings = append(warnings,
					diagnostic.NewWarning(diagnostic.ErrCodePlaybookValidation,
						fmt.Sprintf("step '%s' depends on itself", step.Name)).
						WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}).
						WithSource(source).
						WithHelp("Remove the self-reference from 'depends_on'."))
				continue
			}
			if _, exists := stepIndexByName[dep]; !exists {
				l, c := stepPos(i, step.Name, "depends_on")
				stepLabel := step.Name
				if stepLabel == "" {
					stepLabel = fmt.Sprintf("step[%d]", i)
				}
				warnings = append(warnings,
					diagnostic.NewWarning(diagnostic.ErrCodePlaybookValidation,
						fmt.Sprintf("step '%s' depends_on unknown step '%s'", stepLabel, dep)).
						WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}).
						WithSource(source).
						WithHelp("Ensure every step name listed in 'depends_on' matches the 'name' field of another step in this playbook."))
			}
		}
	}

	if cycle := detectDependsOnCycle(pb.Steps, stepIndexByName); len(cycle) > 0 {
		firstStep := cycle[0]
		idx := stepIndexByName[firstStep]
		l, c := stepPos(idx, firstStep, "depends_on")
		warnings = append(warnings,
			diagnostic.NewWarning(diagnostic.ErrCodePlaybookValidation,
				fmt.Sprintf("cyclic depends_on detected: %s", strings.Join(cycle, " -> "))).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}).
				WithSource(source).
				WithHelp("Break the dependency cycle so steps execute in a deterministic topological order."))
	}

	return diags, warnings
}

// validateStepModule checks a single step's module name and config against a
// registry. Shared between playbook post-expansion validation and imported
// macro-library definition validation.
func validateStepModule(
	step *Step,
	stepAST *ast.MappingNode,
	stepIdx int,
	stepPos func(int, string, string) (int, int),
	sourceName, source string,
	registry *module.Registry,
) []*diagnostic.Diagnostic {
	if registry == nil || step.Module == "" {
		return nil
	}

	var diags []*diagnostic.Diagnostic
	mod, err := registry.Get(step.Module)
	if err != nil {
		l, c := stepPos(stepIdx, step.Name, "module")
		available := registry.List()
		sort.Strings(available)
		label := step.Name
		if label == "" {
			label = fmt.Sprintf("step[%d]", stepIdx)
		}
		d := diagnostic.ModuleNotFoundError(step.Module, label, available).
			WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}).
			WithSource(source)
		return append(diags, d)
	}

	schemaDiags := validateModuleConfigFields(mod, step.Module, step.Config, stepAST, stepIdx, step.Name, stepPos, sourceName, source)
	diags = append(diags, schemaDiags...)

	if len(schemaDiags) == 0 && !hasTemplates(step.Config) {
		cfgCopy := make(map[string]any, len(step.Config)+1)
		for k, v := range step.Config {
			cfgCopy[k] = v
		}
		if err := mod.Validate(cfgCopy); err != nil {
			l, c := stepPos(stepIdx, step.Name, "config")
			diags = append(diags, wrapWithLocation(err, sourceName, l, c, source))
		}
	}
	return diags
}

// validateInvocationConflicts checks raw `use:` steps before expansion removes
// the invocation fields (module/playbook/config) from the expanded result.
func validateInvocationConflicts(steps []Step, pbNode *ast.MappingNode, sourceName, source string) []*diagnostic.Diagnostic {
	stepASTNodes := stepASTNodesFor(pbNode)
	var diags []*diagnostic.Diagnostic
	for i := range steps {
		s := &steps[i]
		if s.Use == "" {
			continue
		}
		var stepAST *ast.MappingNode
		if i < len(stepASTNodes) {
			stepAST = stepASTNodes[i]
		}
		pos := func(field string) (int, int) {
			if stepAST != nil {
				if field != "" {
					if mv := findMapValue(stepAST, field); mv != nil {
						return nodePos(mv.Key)
					}
				}
				return nodePos(stepAST)
			}
			if stepsMV := findMapValue(pbNode, "steps"); stepsMV != nil {
				return nodePos(stepsMV.Key)
			}
			return 1, 1
		}
		add := func(field, msg string) {
			l, c := pos(field)
			diags = append(diags, diagnostic.PlaybookValidationError(sourceName, msg, source).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
		}
		if s.Module != "" {
			add("use", "step cannot specify both 'use' and 'module'")
		}
		if s.Playbook != nil {
			add("use", "step cannot specify both 'use' and 'playbook'")
		}
		if len(s.Config) > 0 {
			add("config", "step with 'use' cannot have a 'config' block")
		}
	}
	return diags
}

func validateStepDetailed(
	s *Step,
	stepIdx int,
	stepPos func(int, string, string) (int, int),
	sourceName, source string,
) []*diagnostic.Diagnostic {
	var diags []*diagnostic.Diagnostic

	add := func(field, msg string) {
		l, c := stepPos(stepIdx, s.Name, field)
		diags = append(diags,
			diagnostic.PlaybookValidationError(sourceName, msg, source).
				WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}))
	}

	hasModule := s.Module != ""
	hasPlaybook := s.Playbook != nil
	hasUse := s.Use != ""

	if hasModule && hasPlaybook {
		add("playbook", "step cannot specify both 'module' and 'playbook'")
	}
	if !hasModule && !hasPlaybook && !hasUse {
		add("", "step must specify either 'module' or 'playbook'")
	}
	if hasUse && hasModule {
		add("use", "step cannot specify both 'use' and 'module'")
	}
	if hasUse && hasPlaybook {
		add("use", "step cannot specify both 'use' and 'playbook'")
	}
	if hasUse && len(s.Config) > 0 {
		add("config", "step with 'use' cannot have a 'config' block")
	}
	if !hasUse {
		if s.Args != nil {
			add("args", "step cannot specify 'args' without 'use'")
		}
		if s.WithItems != nil {
			add("with_items", "step cannot specify 'with_items' without 'use'")
		}
	}
	if hasPlaybook && len(s.Config) > 0 {
		add("config", "step with 'playbook' cannot have a 'config' block")
	}
	if s.Loop != nil && s.Use != "" {
		add("loop", "step cannot specify both 'loop' and 'use' (use macro with_items instead)")
	}
	if s.Loop != nil && s.Loop.Items == nil {
		add("loop", "loop requires 'items' field")
	}
	if hasPlaybook && !hasTemplates(s.Playbook) {
		if _, err := s.ParsePlaybookRef(); err != nil {
			add("playbook", err.Error())
		}
	}
	if !hasTemplates(s.As) {
		if err := validateAs(s.As); err != nil {
			add("as", fmt.Sprintf("invalid 'as': %v", err))
		}
	}
	if err := validateMaxFailPercentage(s.MaxFailPercentage); err != nil {
		add("max_fail_percentage", fmt.Sprintf("invalid 'max_fail_percentage': %v", err))
	}
	if strings.TrimSpace(s.When) != "" && !strings.Contains(s.When, "{{") {
		if err := condition.Validate(s.When); err != nil {
			add("when", fmt.Sprintf("invalid 'when' condition %q: %v", s.When, err))
		}
	}

	return diags
}

// validateModuleConfigFields checks a step's `config` keys against the
// module's declared ConfigSchema (when the module implements
// module.ConfigSchemaProvider). Unlike value validation, key names are static
// YAML structure and are checked even when field values contain `{{ ... }}`
// templates. Each unknown key is reported with its exact YAML key position
// when the pre-expansion step AST is available.
func validateModuleConfigFields(
	mod module.Module,
	moduleName string,
	cfg map[string]any,
	stepAST *ast.MappingNode,
	stepIdx int,
	stepName string,
	stepPos func(int, string, string) (int, int),
	sourceName, source string,
) []*diagnostic.Diagnostic {
	provider, ok := mod.(module.ConfigSchemaProvider)
	if !ok || len(cfg) == 0 {
		return nil
	}
	findings := module.FindUnknownFields(cfg, provider.ConfigSchema())
	if len(findings) == 0 {
		return nil
	}

	var configAST *ast.MappingNode
	if stepAST != nil {
		if cfgMV := findMapValue(stepAST, "config"); cfgMV != nil {
			configAST, _ = unwrapMapping(cfgMV.Value)
		}
	}

	diags := make([]*diagnostic.Diagnostic, 0, len(findings))
	for _, f := range findings {
		line, col := stepPos(stepIdx, stepName, "config")
		if configAST != nil {
			if f.ListField == "" {
				if mv := findMapValue(configAST, f.Key); mv != nil {
					line, col = nodePos(mv.Key)
				}
			} else if listMV := findMapValue(configAST, f.ListField); listMV != nil {
				if seq, ok := unwrapSequence(listMV.Value); ok && f.ListIndex < len(seq.Values) {
					if itemMap, ok := unwrapMapping(seq.Values[f.ListIndex]); ok {
						if mv := findMapValue(itemMap, f.Key); mv != nil {
							line, col = nodePos(mv.Key)
						}
					}
				}
			}
		}
		d := diagnostic.ModuleUnsupportedFieldsError(moduleName, []string{f.Path}, f.Supported).
			WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col}).
			WithSource(source)
		diags = append(diags, d)
	}
	return diags
}

// hasTemplates reports whether any string value contains a `{{` template
// expression. Static validation skips templated values because they are only
// resolved at runtime or during macro/loop expansion.
func hasTemplates(v any) bool {
	switch val := v.(type) {
	case string:
		return strings.Contains(val, "{{")
	case map[string]any:
		for _, elem := range val {
			if hasTemplates(elem) {
				return true
			}
		}
	case []any:
		for _, elem := range val {
			if hasTemplates(elem) {
				return true
			}
		}
	}
	return false
}

// detectDependsOnCycle finds a dependency cycle among named steps using DFS.
// Returns the cycle path (e.g. ["a", "b", "a"]) or nil if acyclic.
func detectDependsOnCycle(steps []Step, indexByName map[string]int) []string {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(indexByName))
	var stack []string

	var dfs func(name string) []string
	dfs = func(name string) []string {
		state[name] = visiting
		stack = append(stack, name)

		idx, ok := indexByName[name]
		if ok {
			for _, dep := range steps[idx].DependsOn {
				if dep == name {
					continue // self-dependency already reported as error
				}
				if _, exists := indexByName[dep]; !exists {
					continue
				}
				switch state[dep] {
				case visiting:
					start := slices.Index(stack, dep)
					cycle := make([]string, 0, len(stack)-start+1)
					cycle = append(cycle, stack[start:]...)
					cycle = append(cycle, dep)
					return cycle
				case unvisited:
					if c := dfs(dep); len(c) > 0 {
						return c
					}
				}
			}
		}

		stack = stack[:len(stack)-1]
		state[name] = visited
		return nil
	}

	for _, step := range steps {
		if step.Name == "" || state[step.Name] != unvisited {
			continue
		}
		if c := dfs(step.Name); len(c) > 0 {
			return c
		}
	}
	return nil
}
