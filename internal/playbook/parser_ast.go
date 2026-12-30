package playbook

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"github.com/twooding/anthesis/internal/diagnostic"
)

// astPos is a 1-based YAML source location.
type astPos struct {
	line int
	col  int
}

// astLocationIndex records field and step positions from the pre-expansion AST
// so semantic diagnostics point at the original YAML lines.
type astLocationIndex struct {
	fields        map[string]astPos
	metaFields    map[string]astPos
	targetItems   []astPos
	importItems   []astPos
	stepPositions []astPos
	stepByName    map[string]astPos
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

	if importsMV := findMapValue(pbNode, "import_macros"); importsMV != nil {
		if seq, ok := unwrapSequence(importsMV.Value); ok {
			for _, item := range seq.Values {
				l, c := nodePos(item)
				idx.importItems = append(idx.importItems, astPos{line: l, col: c})
			}
		}
	}

	if stepsMV := findMapValue(pbNode, "steps"); stepsMV != nil {
		if seq, ok := unwrapSequence(stepsMV.Value); ok {
			for _, item := range seq.Values {
				l, c := nodePos(item)
				pos := astPos{line: l, col: c}
				idx.stepPositions = append(idx.stepPositions, pos)
				if sm, ok := unwrapMapping(item); ok {
					for _, mv := range sm.Values {
						if k, ok := scalarString(mv.Key); ok {
							kl, kc := nodePos(mv.Key)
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

// decodeYAMLNode converts an AST node into a typed value, returning diagnostics
// with exact source positions for type/syntax errors.
func decodeYAMLNode(node ast.Node, out any, sourceName, source string) (diags []*diagnostic.Diagnostic) {
	// goccy/go-yaml's NodeToValue panics on some malformed node shapes, such as
	// a tagged scalar targeting a sequence field (TagNode.ArrayRange returns a
	// nil iterator). Treat decoder panics as parse errors so hostile YAML cannot
	// crash callers.
	defer func() {
		if r := recover(); r != nil {
			line, col := nodePos(node)
			diags = []*diagnostic.Diagnostic{
				diagnostic.PlaybookParseError(sourceName, line, col, fmt.Errorf("invalid YAML structure: %v", r), source),
			}
		}
	}()
	if err := yaml.NodeToValue(node, out); err != nil {
		line, col := extractYamlErrorInfo(err)
		return []*diagnostic.Diagnostic{
			diagnostic.PlaybookParseError(sourceName, line, col, err, source),
		}
	}
	return nil
}

// stepASTNodesFor extracts the step mapping nodes from a parent's `steps` sequence.
func stepASTNodesFor(parent *ast.MappingNode) []*ast.MappingNode {
	if parent == nil {
		return nil
	}
	stepsMV := findMapValue(parent, "steps")
	if stepsMV == nil {
		return nil
	}
	seq, ok := unwrapSequence(stepsMV.Value)
	if !ok {
		return nil
	}
	nodes := make([]*ast.MappingNode, 0, len(seq.Values))
	for _, item := range seq.Values {
		if sm, ok := unwrapMapping(item); ok {
			nodes = append(nodes, sm)
		} else {
			nodes = append(nodes, nil)
		}
	}
	return nodes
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

var yamlErrorPosRe = regexp.MustCompile(`\[(\d+):(\d+)\]`)

// extractYamlErrorInfo extracts a line/col position from a goccy/go-yaml
// error. Syntax errors carry a token with position info.
func extractYamlErrorInfo(err error) (line int, col int) {
	line, col = 1, 1

	// goccy errors implement the Error interface with GetToken().
	type goccyError interface {
		GetToken() *token.Token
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

	// If no token position, try to parse [line:col] from the error text.
	if line == 1 && col == 1 {
		if m := yamlErrorPosRe.FindStringSubmatch(err.Error()); len(m) > 2 {
			if l, e := strconv.Atoi(m[1]); e == nil && l > 0 {
				line = l
			}
			if c, e := strconv.Atoi(m[2]); e == nil && c > 0 {
				col = c
			}
		}
	}

	return line, col
}

// wrapWithLocation attaches a location/source to a diagnostic error or wraps a
// plain error as a playbook validation diagnostic. Kept here with the shared
// diagnostic helpers.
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

func yamlParseError(sourceName string, err error, source string) *diagnostic.Diagnostic {
	line, col := extractYamlErrorInfo(err)
	return diagnostic.PlaybookParseError(sourceName, line, col, err, source)
}
