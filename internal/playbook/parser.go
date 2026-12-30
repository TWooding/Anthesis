package playbook

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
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
	macroLibraryAllowedFields = map[string]struct{}{
		"apiVersion": {},
		"kind":       {},
		"metadata":   {},
		"macros":     {},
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
		res.Diagnostics = append(res.Diagnostics, yamlParseError(sourceName, err, source))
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

	if decodeDiags := decodeYAMLNode(pbNode, &pb, sourceName, source); len(decodeDiags) > 0 {
		res.Diagnostics = append(res.Diagnostics, decodeDiags...)
		return res
	}

	// Build a step position index from the pre-expansion AST so semantic errors
	// (including steps generated from macros/loops) point to their exact YAML lines.
	locIndex := buildASTLocationIndex(pbNode)

	// Validate top-level fields (metadata, apiVersion, kind, targets, parallel, as, max_fail_percentage).
	res.Diagnostics = append(res.Diagnostics, validateTopLevel(&pb, pbNode, locIndex, sourceName, source, opts)...)

	// Validate inline macros up front too, so unused macros are checked and
	// errors point at the macro body rather than a later invocation.
	macroErr := false
	if len(pb.Macros) > 0 {
		if macroDiags := validateMacroDefinitions(pbNode, pb.Macros, sourceName, source, opts.Registry); len(macroDiags) > 0 {
			res.Diagnostics = append(res.Diagnostics, macroDiags...)
			macroErr = true
		}
	}

	// Expand import_macros and macros/loops into concrete steps.
	if len(pb.ImportMacros) > 0 && !opts.AllowFileImports && opts.ImportFS == nil {
		line, col := locIndex.fieldPos("import_macros", 1, 1)
		res.Diagnostics = append(res.Diagnostics,
			diagnostic.PlaybookValidationError(sourceName, "import_macros is only supported when loading playbooks from a local file", source).
				WithLocation(diagnostic.Location{File: sourceName, Line: line, Column: col}))
		macroErr = true
	} else if len(pb.ImportMacros) > 0 {
		if importDiags := resolveImportMacros(&pb, opts, sourceName, source, locIndex); len(importDiags) > 0 {
			res.Diagnostics = append(res.Diagnostics, importDiags...)
			macroErr = true
		}
	}

	// Record raw step count & mapping before macro expansion so we can still
	// locate raw steps accurately even if macros expand 1 -> N steps.
	rawStepLocs := locIndex.stepPositions
	rawStepNameLocs := locIndex.stepByName

	if conflictDiags := validateInvocationConflicts(pb.Steps, pbNode, sourceName, source); len(conflictDiags) > 0 {
		res.Diagnostics = append(res.Diagnostics, conflictDiags...)
		macroErr = true
	}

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

	sortDiagnosticsByLocation(res.Diagnostics, sourceName)
	sortDiagnosticsByLocation(res.Warnings, sourceName)

	if len(res.Diagnostics) == 0 {
		if opts.ImportFS != nil {
			pb.SourceFS = opts.ImportFS
			pb.SourceDir = path.Dir(filepath.ToSlash(sourceName))
		}
		if !opts.AllowFileImports || opts.ImportFS != nil {
			pb.Filename = ""
		}
		res.Playbook = &pb
	}
	return res
}
