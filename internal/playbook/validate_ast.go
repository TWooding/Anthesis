package playbook

import (
	"fmt"

	"github.com/goccy/go-yaml/ast"
	"github.com/twooding/anthesis/internal/diagnostic"
)

// astFieldChecker walks a mapping AST and reports every unrecognized key with
// its exact token position. It is shared by playbook and macro-library
// validation so both document types enforce the same field rules.
type astFieldChecker struct {
	sourceName string
	source     string
	diags      []*diagnostic.Diagnostic
}

func (c *astFieldChecker) checkMap(m *ast.MappingNode, allowed map[string]struct{}, contextName string) {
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
			d := diagnostic.PlaybookUnknownFieldError(c.sourceName, key, line, col, c.source)
			if contextName != "" {
				d.WithNote(fmt.Sprintf("Context: %s", contextName))
			}
			c.diags = append(c.diags, d)
		}
	}
}

func (c *astFieldChecker) checkMetadata(root *ast.MappingNode) {
	if metaMV := findMapValue(root, "metadata"); metaMV != nil {
		if metaMap, ok := unwrapMapping(metaMV.Value); ok {
			c.checkMap(metaMap, metadataAllowedFields, "metadata")
		}
	}
}

func (c *astFieldChecker) checkSteps(seqNode ast.Node, ctxPrefix string) {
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
		c.checkMap(stepMap, stepAllowedFields, stepCtx)

		if loopMV := findMapValue(stepMap, "loop"); loopMV != nil {
			if loopMap, ok := unwrapMapping(loopMV.Value); ok {
				c.checkMap(loopMap, loopAllowedFields, stepCtx+" loop")
			}
		}
	}
}

func (c *astFieldChecker) checkMacros(root *ast.MappingNode) {
	macrosMV := findMapValue(root, "macros")
	if macrosMV == nil {
		return
	}
	macrosMap, ok := unwrapMapping(macrosMV.Value)
	if !ok {
		return
	}
	for _, mv := range macrosMap.Values {
		macroName, _ := scalarString(mv.Key)
		macroMap, ok := unwrapMapping(mv.Value)
		if !ok {
			continue
		}
		c.checkMap(macroMap, macroAllowedFields, fmt.Sprintf("macro '%s'", macroName))
		if mSteps := findMapValue(macroMap, "steps"); mSteps != nil {
			c.checkSteps(mSteps.Value, fmt.Sprintf("macro '%s' step", macroName))
		}
	}
}

func validateASTUnknownFieldsWithRoot(root *ast.MappingNode, rootAllowed map[string]struct{}, rootContext string, checkRootSteps bool, sourceName, source string) []*diagnostic.Diagnostic {
	checker := &astFieldChecker{sourceName: sourceName, source: source}
	checker.checkMap(root, rootAllowed, rootContext)
	checker.checkMetadata(root)
	if checkRootSteps {
		if stepsMV := findMapValue(root, "steps"); stepsMV != nil {
			checker.checkSteps(stepsMV.Value, "step")
		}
	}
	checker.checkMacros(root)
	return checker.diags
}

// validateASTUnknownFields walks the playbook AST and reports every unrecognized
// key at playbook, metadata, macro, step, loop, playbook-ref, and `as` levels
// using the exact source token position of each unknown key.
func validateASTUnknownFields(pbNode *ast.MappingNode, sourceName, source string) []*diagnostic.Diagnostic {
	return validateASTUnknownFieldsWithRoot(pbNode, playbookAllowedFields, "playbook root", true, sourceName, source)
}

// validateMacroLibraryASTUnknownFields applies the macro-library schema to its root.
func validateMacroLibraryASTUnknownFields(libNode *ast.MappingNode, sourceName, source string) []*diagnostic.Diagnostic {
	return validateASTUnknownFieldsWithRoot(libNode, macroLibraryAllowedFields, "macro library root", false, sourceName, source)
}
