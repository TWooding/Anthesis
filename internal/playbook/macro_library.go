package playbook

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/module"
)

// macroLibrary is the standalone document shape accepted by import_macros.
// Metadata, targets, and steps are not required: a library only needs macros.
type macroLibrary struct {
	APIVersion string           `yaml:"apiVersion,omitempty"`
	Kind       string           `yaml:"kind,omitempty"`
	Metadata   Metadata         `yaml:"metadata,omitempty"`
	Macros     map[string]Macro `yaml:"macros"`
}

// parseMacroLibraryDocument parses and validates an imported macro library using
// the same AST validation pipeline as Playbook documents, with diagnostics
// pointing at the library file rather than the importing playbook.
func parseMacroLibraryDocument(data []byte, sourceName string, registry *module.Registry) (*macroLibrary, []*diagnostic.Diagnostic) {
	source := string(data)
	if strings.TrimSpace(source) == "" {
		return nil, []*diagnostic.Diagnostic{
			diagnostic.PlaybookMacroFileError(sourceName, "macro file is empty", 1, 1, source),
		}
	}

	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil, []*diagnostic.Diagnostic{yamlParseError(sourceName, err, source)}
	}

	root := selectMacroLibraryRoot(file)
	if root == nil {
		return nil, []*diagnostic.Diagnostic{
			diagnostic.PlaybookMacroFileError(sourceName, "no macro library document found (expected a mapping with 'macros')", 1, 1, source),
		}
	}

	diags := validateMacroLibraryASTUnknownFields(root, sourceName, source)

	var lib macroLibrary
	if decodeDiags := decodeYAMLNode(root, &lib, sourceName, source); len(decodeDiags) > 0 {
		return nil, append(diags, decodeDiags...)
	}

	diags = append(diags, validateDocumentHeader(lib.APIVersion, lib.Kind, root, sourceName, source)...)

	if findMapValue(root, "macros") == nil {
		line, col := nodePos(root)
		diags = append(diags,
			diagnostic.PlaybookMacroFileError(sourceName, "macro file must define a 'macros' mapping", line, col, source))
		return &lib, diags
	}

	diags = append(diags, validateMacroDefinitions(root, lib.Macros, sourceName, source, registry)...)
	return &lib, diags
}

func selectMacroLibraryRoot(file *ast.File) *ast.MappingNode {
	var firstMapping *ast.MappingNode
	for _, doc := range file.Docs {
		if doc == nil || doc.Body == nil {
			continue
		}
		mapping, ok := unwrapMapping(doc.Body)
		if !ok {
			continue
		}
		if kindVal := findMapValue(mapping, "kind"); kindVal != nil {
			if kindStr, ok := scalarString(kindVal.Value); ok && kindStr == "Inventory" {
				continue
			}
		}
		if findMapValue(mapping, "macros") != nil {
			return mapping
		}
		if firstMapping == nil {
			firstMapping = mapping
		}
	}
	return firstMapping
}

// validateMacroDefinitions validates every macro body up front so imported
// library problems are reported in the library file even when the macro is
// never invoked by the importing playbook.
func validateMacroDefinitions(root *ast.MappingNode, macros map[string]Macro, sourceName, source string, registry *module.Registry) []*diagnostic.Diagnostic {
	var diags []*diagnostic.Diagnostic

	var macroASTNodes map[string]*ast.MappingNode
	macroKeyPos := make(map[string]astPos, len(macros))
	if macrosMV := findMapValue(root, "macros"); macrosMV != nil {
		if macrosMap, ok := unwrapMapping(macrosMV.Value); ok {
			macroASTNodes = make(map[string]*ast.MappingNode, len(macrosMap.Values))
			for _, mv := range macrosMap.Values {
				name, _ := scalarString(mv.Key)
				l, c := nodePos(mv.Key)
				macroKeyPos[name] = astPos{line: l, col: c}
				if macroMap, ok := unwrapMapping(mv.Value); ok {
					macroASTNodes[name] = macroMap
				}
			}
		}
	}

	names := make([]string, 0, len(macros))
	for name := range macros {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		macro := macros[name]
		macroAST := macroASTNodes[name]

		if len(macro.Steps) == 0 {
			line, col := 1, 1
			if p, ok := macroKeyPos[name]; ok {
				line, col = p.line, p.col
			}
			if macroAST != nil {
				if stepsMV := findMapValue(macroAST, "steps"); stepsMV != nil {
					line, col = nodePos(stepsMV.Key)
				}
			}
			diags = append(diags,
				diagnostic.PlaybookMacroFileError(sourceName, fmt.Sprintf("macro '%s' has no steps defined", name), line, col, source))
			continue
		}

		var stepASTNodes []*ast.MappingNode
		if macroAST != nil {
			stepASTNodes = stepASTNodesFor(macroAST)
		}

		stepPos := func(stepIdx int, stepName, field string) (int, int) {
			if stepIdx >= 0 && stepIdx < len(stepASTNodes) && stepASTNodes[stepIdx] != nil {
				if field != "" {
					if mv := findMapValue(stepASTNodes[stepIdx], field); mv != nil {
						return nodePos(mv.Key)
					}
				}
				return nodePos(stepASTNodes[stepIdx])
			}
			if macroAST != nil {
				if stepsMV := findMapValue(macroAST, "steps"); stepsMV != nil {
					return nodePos(stepsMV.Key)
				}
				return nodePos(macroAST)
			}
			return 1, 1
		}

		for i := range macro.Steps {
			step := &macro.Steps[i]
			diags = append(diags, validateStepDetailed(step, i, stepPos, sourceName, source)...)

			// Module names may be macro parameters substituted before invocation;
			// leave templated module names to post-expansion validation.
			if registry != nil && step.Module != "" && !strings.Contains(step.Module, "{{") {
				var stepAST *ast.MappingNode
				if i < len(stepASTNodes) {
					stepAST = stepASTNodes[i]
				}
				diags = append(diags, validateStepModule(step, stepAST, i, stepPos, sourceName, source, registry)...)
			}
		}
	}

	return diags
}

// resolveImportMacros loads and AST-validates each import_macros entry and
// merges the library macros into pb. Local macros take precedence; earlier
// imports take precedence over later ones.
func resolveImportMacros(pb *Playbook, opts ParseOptions, sourceName, source string, loc *astLocationIndex) []*diagnostic.Diagnostic {
	if len(pb.ImportMacros) == 0 {
		return nil
	}
	if pb.Macros == nil {
		pb.Macros = make(map[string]Macro)
	}

	baseDir := "."
	if pb.Filename != "" && pb.Filename != "playbook.yaml" {
		baseDir = filepath.Dir(pb.Filename)
	}
	defaultImportLine, defaultImportCol := loc.fieldPos("import_macros", 1, 1)

	var diags []*diagnostic.Diagnostic
	for i, importPath := range pb.ImportMacros {
		importLine, importCol := defaultImportLine, defaultImportCol
		if i < len(loc.importItems) {
			importLine, importCol = loc.importItems[i].line, loc.importItems[i].col
		}
		data, importedSource, err := readImportedMacroFile(importPath, baseDir, pb.Filename, opts.ImportFS)
		if err != nil {
			d := diagnostic.PlaybookMacroError(sourceName, err.Error(), source).
				WithLocation(diagnostic.Location{File: sourceName, Line: importLine, Column: importCol})
			diags = append(diags, d)
			continue
		}

		lib, libDiags := parseMacroLibraryDocument(data, importedSource, opts.Registry)
		if len(libDiags) > 0 {
			diags = append(diags, libDiags...)
			continue
		}

		for name, macro := range lib.Macros {
			if _, exists := pb.Macros[name]; !exists {
				pb.Macros[name] = macro
			}
		}
	}
	return diags
}

func readImportedMacroFile(importPath, baseDir, pbFilename string, importFS fs.FS) (data []byte, sourceName string, err error) {
	if importFS != nil {
		if strings.Contains(importPath, "\\") {
			return nil, "", fmt.Errorf("imported macro file '%s' must use forward slashes", importPath)
		}
		base := strings.TrimLeft(filepath.ToSlash(pbFilename), "/")
		rel := importPath
		fullPath := path.Clean(path.Join(path.Dir(base), rel))
		if path.IsAbs(rel) || !fs.ValidPath(fullPath) {
			return nil, "", fmt.Errorf("imported macro file '%s' escapes the source root", importPath)
		}
		data, err = fs.ReadFile(importFS, fullPath)
		if err != nil {
			return nil, "", fmt.Errorf("failed to read imported macro file '%s': %v", importPath, err)
		}
		return data, fullPath, nil
	}

	fullPath := importPath
	if !filepath.IsAbs(importPath) {
		fullPath = filepath.Join(baseDir, importPath)
	}
	data, err = os.ReadFile(fullPath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to read imported macro file '%s': %v", importPath, err)
	}
	return data, fullPath, nil
}
