package playbook

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/module"
)

// ParseOptions configures AST-based Anthesis playbook parsing and validation.
type ParseOptions struct {
	// SourceName is the filename shown in diagnostics (defaults to "playbook.yaml").
	SourceName string
	// AllowMissingTargets allows omitted `targets` (used by nested child playbooks).
	AllowMissingTargets bool
	// AllowFileImports enables resolving `import_macros` from disk.
	AllowFileImports bool
	// ImportFS, when non-nil, resolves `import_macros` within this filesystem
	// using slash-separated paths relative to the playbook's directory. Paths
	// cannot escape the filesystem root.
	ImportFS fs.FS
	// Registry enables static module existence and config validation when non-nil.
	Registry *module.Registry
}

// ParseResult contains the parsed Playbook (when structurally usable) along with
// all error and warning diagnostics discovered across the YAML AST.
type ParseResult struct {
	Playbook    *Playbook
	Diagnostics []*diagnostic.Diagnostic
	Warnings    []*diagnostic.Diagnostic
}

// Valid reports whether parsing and validation produced zero error diagnostics.
func (r *ParseResult) Valid() bool {
	return r != nil && len(r.Diagnostics) == 0
}

// FirstError returns the first error diagnostic as an error, or nil if valid.
func (r *ParseResult) FirstError() error {
	if r == nil || len(r.Diagnostics) == 0 {
		return nil
	}
	return r.Diagnostics[0]
}

// allowed key sets mirror the yaml struct tags on Playbook, Metadata, Macro,
// Step, LoopConfig, and PlaybookRef.
var (
	playbookAllowedFields = map[string]struct{}{
		"apiVersion":          {},
		"kind":                {},
		"metadata":            {},
		"vars":                {},
		"import_macros":       {},
		"macros":              {},
		"targets":             {},
		"parallel":            {},
		"fail_fast":           {},
		"max_fail_percentage": {},
		"as":                  {},
		"steps":               {},
	}
	metadataAllowedFields = map[string]struct{}{
		"name":        {},
		"version":     {},
		"description": {},
		"labels":      {},
	}
	macroAllowedFields = map[string]struct{}{
		"params": {},
		"steps":  {},
		"expose": {},
	}
	stepAllowedFields = map[string]struct{}{
		"name":                {},
		"module":              {},
		"playbook":            {},
		"use":                 {},
		"args":                {},
		"with_items":          {},
		"loop":                {},
		"targets":             {},
		"depends_on":          {},
		"when":                {},
		"register":            {},
		"config":              {},
		"fail_fast":           {},
		"max_fail_percentage": {},
		"as":                  {},
	}
	loopAllowedFields = map[string]struct{}{
		"items": {},
		"label": {},
		"index": {},
	}
)

// ParseBytes parses and validates Anthesis playbook YAML using goccy/go-yaml's
// AST parser, preserving exact source line/column locations and collecting all
// diagnostics in a single pass.
func ParseBytes(data []byte, opts ParseOptions) *ParseResult {
	res := &ParseResult{}
	sourceName := opts.SourceName
	if sourceName == "" {
		sourceName = "playbook.yaml"
	}
	source := string(data)

	if strings.TrimSpace(source) == "" {
		res.Diagnostics = append(res.Diagnostics,
			diagnostic.PlaybookParseError(sourceName, 1, 1, fmt.Errorf("no Playbook document found in YAML"), source))
		return res
	}

	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		_, line, col := extractYamlErrorInfo(err)
		res.Diagnostics = append(res.Diagnostics,
			diagnostic.PlaybookParseError(sourceName, line, col, err, source))
		return res
	}

	// Find the Playbook document AST node while skipping Inventory docs.
	var (
		pbNode      *ast.MappingNode
		invalidKind string
		invalidLine = 1
		invalidCol  = 1
	)

	for _, doc := range file.Docs {
		if doc == nil || doc.Body == nil {
			continue
		}
		mapping, ok := unwrapMapping(doc.Body)
		if !ok {
			continue
		}

		if kindVal := findMapValue(mapping, "kind"); kindVal != nil {
			kindStr, isStr := scalarString(kindVal.Value)
			if isStr {
				switch kindStr {
				case "Playbook":
					pbNode = mapping
				case "Inventory":
					continue
				default:
					if invalidKind == "" {
						invalidKind = kindStr
						invalidLine, invalidCol = nodePos(kindVal.Value)
					}
					continue
				}
			} else {
				// Non-string kind field on a mapping: treat as playbook candidate so
				// type validation reports an exact location error.
				pbNode = mapping
			}
		} else {
			if findMapValue(mapping, "metadata") == nil {
				continue
			}
			if findMapValue(mapping, "targets") == nil && !opts.AllowMissingTargets {
				continue
			}
			if findMapValue(mapping, "steps") == nil {
				continue
			}
			pbNode = mapping
		}

		if pbNode != nil {
			break
		}
	}

	if pbNode == nil {
		if invalidKind != "" {
			diag := diagnostic.PlaybookInvalidKindError(sourceName, invalidKind, invalidLine, source)
			diag.WithLocation(diagnostic.Location{File: sourceName, Line: invalidLine, Column: invalidCol})
			res.Diagnostics = append(res.Diagnostics, diag)
			return res
		}
		res.Diagnostics = append(res.Diagnostics,
			diagnostic.PlaybookParseError(sourceName, 1, 1, fmt.Errorf("no Playbook document found in YAML"), source))
		return res
	}

	// Walk AST first to collect ALL unknown fields with exact source positions.
	res.Diagnostics = append(res.Diagnostics, validateASTUnknownFields(pbNode, sourceName, source)...)

	// Decode the AST directly into Playbook (preserving original node positions on type errors).
	var pb Playbook
	pb.source = data
	if !opts.AllowFileImports || opts.ImportFS != nil {
		// Non-disk playbooks keep sourceName only for diagnostics and ImportFS resolution.
		pb.Filename = sourceName
	} else if filepath.IsAbs(sourceName) {
		pb.Filename = sourceName
	} else if abs, err := filepath.Abs(sourceName); err == nil {
		pb.Filename = abs
	} else {
		pb.Filename = sourceName
	}
	pb.allowMissingTargets = opts.AllowMissingTargets

	if err := yaml.NodeToValue(pbNode, &pb); err != nil {
		fieldName, line, col := extractYamlErrorInfo(err)
		if fieldName != "" {
			res.Diagnostics = append(res.Diagnostics,
				diagnostic.PlaybookUnknownFieldError(sourceName, fieldName, line, col, source))
		} else {
			res.Diagnostics = append(res.Diagnostics,
				diagnostic.PlaybookParseError(sourceName, line, col, err, source))
		}
		return res
	}

	// Build a step position index from the pre-expansion AST so semantic errors
	// (including steps generated from macros/loops) point to their exact YAML lines.
	locIndex := buildASTLocationIndex(pbNode)

	// Validate top-level fields (metadata, apiVersion, kind, targets, parallel, as, max_fail_percentage).
	res.Diagnostics = append(res.Diagnostics, validateTopLevel(&pb, pbNode, locIndex, sourceName, source, opts)...)

	// Expand import_macros and macros/loops into concrete steps.
	macroErr := false
	if len(pb.ImportMacros) > 0 && !opts.AllowFileImports && opts.ImportFS == nil {
		line, col := locIndex.fieldPos("import_macros", 1, 1)
		res.Diagnostics = append(res.Diagnostics,
			diagnostic.PlaybookValidationError(sourceName, "import_macros is only supported when loading playbooks from a local file", source).
				WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col}))
		macroErr = true
	} else if err := resolveImportMacros(&pb, opts.ImportFS); err != nil {
		line, col := locIndex.fieldPos("import_macros", 1, 1)
		res.Diagnostics = append(res.Diagnostics, wrapWithLocation(err, sourceName, line, col, source))
		macroErr = true
	}

	// Record raw step count & mapping before macro expansion so we can still
	// locate raw steps accurately even if macros expand 1 -> N steps.
	rawStepLocs := locIndex.stepPositions
	rawStepNameLocs := locIndex.stepByName

	if !macroErr {
		if err := ExpandMacros(&pb); err != nil {
			line, col := locIndex.firstMacroUsePos()
			res.Diagnostics = append(res.Diagnostics, wrapWithLocation(err, sourceName, line, col, source))
			macroErr = true
		}
	}

	// Validate steps (even if top-level had errors) so the user sees all step issues at once.
	if !macroErr {
		if len(pb.Steps) == 0 {
			line, col := locIndex.fieldPos("steps", 1, 1)
			res.Diagnostics = append(res.Diagnostics,
				diagnostic.PlaybookNoStepsError(sourceName, source).
					WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col}))
		} else {
			stepDiags, stepWarnings := validateSteps(&pb, pbNode, rawStepLocs, rawStepNameLocs, sourceName, source, opts.Registry)
			res.Diagnostics = append(res.Diagnostics, stepDiags...)
			res.Warnings = append(res.Warnings, stepWarnings...)
		}
	}

	sortDiagnosticsByLocation(res.Diagnostics)
	sortDiagnosticsByLocation(res.Warnings)

	if len(res.Diagnostics) == 0 {
		if opts.ImportFS != nil {
			pb.SourceFS = opts.ImportFS
			pb.SourceDir = path.Dir(filepath.ToSlash(sourceName))
		}
		if !opts.AllowFileImports {
			pb.Filename = ""
		}
		res.Playbook = &pb
	}
	return res
}

func sortDiagnosticsByLocation(diags []*diagnostic.Diagnostic) {
	sort.SliceStable(diags, func(i, j int) bool {
		li, ci := diagPos(diags[i])
		lj, cj := diagPos(diags[j])
		if li != lj {
			return li < lj
		}
		return ci < cj
	})
}

func diagPos(d *diagnostic.Diagnostic) (int, int) {
	if d == nil || d.Location == nil {
		return 1 << 30, 1 << 30
	}
	return d.Location.Line, d.Location.Column
}

// validateASTUnknownFields walks the playbook AST and reports every unrecognized
// key at playbook, metadata, macro, step, loop, playbook-ref, and `as` levels
// using the exact source token position of each unknown key.
func validateASTUnknownFields(pbNode *ast.MappingNode, sourceName, source string) []*diagnostic.Diagnostic {
	var diags []*diagnostic.Diagnostic

	checkMap := func(m *ast.MappingNode, allowed map[string]struct{}, contextName string) {
		if m == nil {
			return
		}
		for _, mv := range m.Values {
			key, ok := scalarString(mv.Key)
			if !ok {
				continue
			}
			if _, valid := allowed[key]; !valid {
				line, col := nodePos(mv.Key)
				d := diagnostic.PlaybookUnknownFieldError(sourceName, key, line, col, source)
				if contextName != "" {
					d.WithNote(fmt.Sprintf("Context: %s", contextName))
				}
				diags = append(diags, d)
			}
		}
	}

	checkMap(pbNode, playbookAllowedFields, "playbook root")

	if metaMV := findMapValue(pbNode, "metadata"); metaMV != nil {
		if metaMap, ok := unwrapMapping(metaMV.Value); ok {
			checkMap(metaMap, metadataAllowedFields, "metadata")
		}
	}

	checkStepsSeq := func(seqNode ast.Node, ctxPrefix string) {
		seq, ok := unwrapSequence(seqNode)
		if !ok {
			return
		}
		for i, item := range seq.Values {
			stepMap, ok := unwrapMapping(item)
			if !ok {
				continue
			}
			stepCtx := fmt.Sprintf("%s[%d]", ctxPrefix, i)
			if nameMV := findMapValue(stepMap, "name"); nameMV != nil {
				if n, ok := scalarString(nameMV.Value); ok && n != "" {
					stepCtx = fmt.Sprintf("%s '%s'", ctxPrefix, n)
				}
			}
			checkMap(stepMap, stepAllowedFields, stepCtx)

			if loopMV := findMapValue(stepMap, "loop"); loopMV != nil {
				if loopMap, ok := unwrapMapping(loopMV.Value); ok {
					checkMap(loopMap, loopAllowedFields, stepCtx+" loop")
				}
			}
		}
	}

	if stepsMV := findMapValue(pbNode, "steps"); stepsMV != nil {
		checkStepsSeq(stepsMV.Value, "step")
	}

	if macrosMV := findMapValue(pbNode, "macros"); macrosMV != nil {
		if macrosMap, ok := unwrapMapping(macrosMV.Value); ok {
			for _, mv := range macrosMap.Values {
				macroName, _ := scalarString(mv.Key)
				macroMap, ok := unwrapMapping(mv.Value)
				if !ok {
					continue
				}
				checkMap(macroMap, macroAllowedFields, fmt.Sprintf("macro '%s'", macroName))
				if mSteps := findMapValue(macroMap, "steps"); mSteps != nil {
					checkStepsSeq(mSteps.Value, fmt.Sprintf("macro '%s' step", macroName))
				}
			}
		}
	}

	return diags
}

type astPos struct {
	line int
	col  int
}

type astLocationIndex struct {
	fields        map[string]astPos
	metaFields    map[string]astPos
	targetItems   []astPos
	stepPositions []astPos
	stepByName    map[string]astPos
	stepFieldPos  []map[string]astPos
	macroUsePos   []astPos
}

func buildASTLocationIndex(pbNode *ast.MappingNode) *astLocationIndex {
	idx := &astLocationIndex{
		fields:     make(map[string]astPos),
		metaFields: make(map[string]astPos),
		stepByName: make(map[string]astPos),
	}

	for _, mv := range pbNode.Values {
		key, ok := scalarString(mv.Key)
		if !ok {
			continue
		}
		l, c := nodePos(mv.Key)
		idx.fields[key] = astPos{line: l, col: c}
	}

	if metaMV := findMapValue(pbNode, "metadata"); metaMV != nil {
		if metaMap, ok := unwrapMapping(metaMV.Value); ok {
			for _, mv := range metaMap.Values {
				if key, ok := scalarString(mv.Key); ok {
					l, c := nodePos(mv.Key)
					idx.metaFields[key] = astPos{line: l, col: c}
				}
			}
		}
	}

	if targetsMV := findMapValue(pbNode, "targets"); targetsMV != nil {
		if seq, ok := unwrapSequence(targetsMV.Value); ok {
			for _, item := range seq.Values {
				l, c := nodePos(item)
				idx.targetItems = append(idx.targetItems, astPos{line: l, col: c})
			}
		}
	}

	if stepsMV := findMapValue(pbNode, "steps"); stepsMV != nil {
		if seq, ok := unwrapSequence(stepsMV.Value); ok {
			for _, item := range seq.Values {
				l, c := nodePos(item)
				pos := astPos{line: l, col: c}
				idx.stepPositions = append(idx.stepPositions, pos)
				fields := make(map[string]astPos)
				if sm, ok := unwrapMapping(item); ok {
					for _, mv := range sm.Values {
						if k, ok := scalarString(mv.Key); ok {
							kl, kc := nodePos(mv.Key)
							fields[k] = astPos{line: kl, col: kc}
							if k == "name" {
								if nameStr, ok := scalarString(mv.Value); ok && nameStr != "" {
									if _, exists := idx.stepByName[nameStr]; !exists {
										idx.stepByName[nameStr] = astPos{line: kl, col: kc}
									}
								}
							}
							if k == "use" {
								idx.macroUsePos = append(idx.macroUsePos, astPos{line: kl, col: kc})
							}
						}
					}
				}
				idx.stepFieldPos = append(idx.stepFieldPos, fields)
			}
		}
	}

	return idx
}

func (idx *astLocationIndex) fieldPos(name string, defLine, defCol int) (int, int) {
	if p, ok := idx.fields[name]; ok && p.line > 0 {
		return p.line, p.col
	}
	return defLine, defCol
}

func (idx *astLocationIndex) firstMacroUsePos() (int, int) {
	if len(idx.macroUsePos) > 0 {
		return idx.macroUsePos[0].line, idx.macroUsePos[0].col
	}
	return idx.fieldPos("macros", 1, 1)
}

func validateTopLevel(pb *Playbook, pbNode *ast.MappingNode, loc *astLocationIndex, sourceName, source string, opts ParseOptions) []*diagnostic.Diagnostic {
	var diags []*diagnostic.Diagnostic

	if pb.APIVersion != "" && pb.APIVersion != "anthesis/v1" {
		line, col := loc.fieldPos("apiVersion", 1, 1)
		if mv := findMapValue(pbNode, "apiVersion"); mv != nil {
			line, col = nodePos(mv.Value)
		}
		d := diagnostic.PlaybookInvalidAPIVersionError(sourceName, pb.APIVersion, line, source)
		d.WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col})
		diags = append(diags, d)
	}

	if pb.Kind != "" && pb.Kind != "Playbook" {
		line, col := loc.fieldPos("kind", 1, 1)
		if mv := findMapValue(pbNode, "kind"); mv != nil {
			line, col = nodePos(mv.Value)
		}
		d := diagnostic.PlaybookInvalidKindError(sourceName, pb.Kind, line, source)
		d.WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col})
		diags = append(diags, d)
	}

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

	// Build raw step field position lookup when step count matches AST directly.
	var stepASTNodes []*ast.MappingNode
	if stepsMV := findMapValue(pbNode, "steps"); stepsMV != nil {
		if seq, ok := unwrapSequence(stepsMV.Value); ok {
			for _, item := range seq.Values {
				if sm, ok := unwrapMapping(item); ok {
					stepASTNodes = append(stepASTNodes, sm)
				} else {
					stepASTNodes = append(stepASTNodes, nil)
				}
			}
		}
	}

	stepPos := func(stepIdx int, stepName string, field string) (int, int) {
		if stepIdx < len(stepASTNodes) && len(stepASTNodes) == len(pb.Steps) && stepASTNodes[stepIdx] != nil {
			if field != "" {
				if mv := findMapValue(stepASTNodes[stepIdx], field); mv != nil {
					return nodePos(mv.Key)
				}
			}
			return nodePos(stepASTNodes[stepIdx])
		}
		if stepName != "" {
			if p, ok := rawStepNameLocs[stepName]; ok {
				return p.line, p.col
			}
		}
		if stepIdx < len(rawStepLocs) {
			return rawStepLocs[stepIdx].line, rawStepLocs[stepIdx].col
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
			mod, err := registry.Get(step.Module)
			if err != nil {
				l, c := stepPos(i, step.Name, "module")
				available := registry.List()
				sort.Strings(available)
				label := step.Name
				if label == "" {
					label = fmt.Sprintf("step[%d]", i)
				}
				d := diagnostic.ModuleNotFoundError(step.Module, label, available).
					WithLocation(diagnostic.Location{File: sourceName, Line: l, Column: c}).
					WithSource(source)
				diags = append(diags, d)
			} else {
				var stepAST *ast.MappingNode
				if i < len(stepASTNodes) && len(stepASTNodes) == len(pb.Steps) {
					stepAST = stepASTNodes[i]
				}
				schemaDiags := validateModuleConfigFields(mod, step.Module, step.Config, stepAST, i, step.Name, stepPos, sourceName, source)
				diags = append(diags, schemaDiags...)

				if len(schemaDiags) == 0 && !configHasTemplates(step.Config) {
					cfgCopy := make(map[string]any, len(step.Config)+1)
					for k, v := range step.Config {
						cfgCopy[k] = v
					}
					if err := mod.Validate(cfgCopy); err != nil {
						l, c := stepPos(i, step.Name, "config")
						diags = append(diags, wrapWithLocation(err, sourceName, l, c, source))
					}
				}
			}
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

	if hasModule && hasPlaybook {
		add("playbook", "step cannot specify both 'module' and 'playbook'")
	}
	if !hasModule && !hasPlaybook {
		add("", "step must specify either 'module' or 'playbook'")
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
	if hasPlaybook {
		if _, err := s.ParsePlaybookRef(); err != nil {
			add("playbook", err.Error())
		}
	}
	if err := validateAs(s.As); err != nil {
		add("as", fmt.Sprintf("invalid 'as': %v", err))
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

// configHasTemplates reports whether any string value inside config contains
// a `{{` template expression. Static module validation skips templated configs
// because values like `state: "{{ pkg_state }}"` or `mode: "{{ file_mode }}"`
// are only resolved at runtime.
func configHasTemplates(v any) bool {
	switch val := v.(type) {
	case string:
		return strings.Contains(val, "{{")
	case map[string]any:
		for _, elem := range val {
			if configHasTemplates(elem) {
				return true
			}
		}
	case []any:
		for _, elem := range val {
			if configHasTemplates(elem) {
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

// --- AST Helpers ---

func unwrapMapping(n ast.Node) (*ast.MappingNode, bool) {
	if n == nil {
		return nil, false
	}
	switch v := n.(type) {
	case *ast.MappingNode:
		return v, true
	case *ast.AnchorNode:
		return unwrapMapping(v.Value)
	case *ast.TagNode:
		return unwrapMapping(v.Value)
	}
	return nil, false
}

func unwrapSequence(n ast.Node) (*ast.SequenceNode, bool) {
	if n == nil {
		return nil, false
	}
	switch v := n.(type) {
	case *ast.SequenceNode:
		return v, true
	case *ast.AnchorNode:
		return unwrapSequence(v.Value)
	case *ast.TagNode:
		return unwrapSequence(v.Value)
	}
	return nil, false
}

func findMapValue(m *ast.MappingNode, key string) *ast.MappingValueNode {
	if m == nil {
		return nil
	}
	for _, mv := range m.Values {
		if k, ok := scalarString(mv.Key); ok && k == key {
			return mv
		}
	}
	return nil
}

func scalarString(n ast.Node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch v := n.(type) {
	case *ast.StringNode:
		return v.Value, true
	case *ast.LiteralNode:
		if v.Value != nil {
			return v.Value.Value, true
		}
	case *ast.AnchorNode:
		return scalarString(v.Value)
	case *ast.TagNode:
		return scalarString(v.Value)
	}
	return "", false
}

func nodePos(n ast.Node) (int, int) {
	if n == nil {
		return 1, 1
	}
	return tokenPos(n.GetToken())
}

func tokenPos(tk *token.Token) (int, int) {
	if tk == nil || tk.Position == nil {
		return 1, 1
	}
	line := tk.Position.Line
	col := tk.Position.Column
	if line <= 0 {
		line = 1
	}
	if col <= 0 {
		col = 1
	}
	return line, col
}

func wrapWithLocation(err error, sourceName string, line, col int, source string) *diagnostic.Diagnostic {
	if diag, ok := diagnostic.As(err); ok {
		if diag.Location == nil || (diag.Location.Line <= 1 && diag.Location.Column <= 1 && (line > 1 || col > 1)) {
			diag.WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col})
		}
		if diag.Source == "" && source != "" {
			diag.WithSource(source)
		}
		return diag
	}
	return diagnostic.PlaybookValidationError(sourceName, err.Error(), source).
		WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col})
}
