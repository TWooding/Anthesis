package condition

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

// ConditionEvaluator handles evaluation of conditional expressions.
type ConditionEvaluator struct {
	variables map[string]any
	mutex     sync.RWMutex
	logger    logger.Logger
}

type syntaxError struct{ msg string }

func (e *syntaxError) Error() string { return e.msg }

func syntaxErrorf(format string, args ...any) error {
	return &syntaxError{msg: fmt.Sprintf(format, args...)}
}

func wrapConditionError(condition string, err error) error {
	if err == nil {
		return nil
	}
	if diag, ok := diagnostic.As(err); ok {
		return diag
	}
	var se *syntaxError
	if errors.As(err, &se) {
		return diagnostic.ConditionSyntaxError(condition, err)
	}
	return diagnostic.ConditionEvaluationError(condition, err)
}

// NewConditionEvaluator creates a new condition evaluator.
func NewConditionEvaluator(logger logger.Logger) *ConditionEvaluator {
	return &ConditionEvaluator{
		variables: make(map[string]any),
		logger:    logger,
	}
}

// RegisterVariable registers a variable for use in conditions.
func (ce *ConditionEvaluator) RegisterVariable(name string, value any) {
	ce.mutex.Lock()
	defer ce.mutex.Unlock()
	ce.variables[name] = value
	if ce.logger != nil {
		ce.logger.Debug("Registered condition variable", "name", name)
	}
}

// GetVariable retrieves a variable value.
func (ce *ConditionEvaluator) GetVariable(name string) (any, bool) {
	ce.mutex.RLock()
	defer ce.mutex.RUnlock()
	val, exists := ce.variables[name]
	return val, exists
}

// Evaluate evaluates a condition expression using registered variables.
func (ce *ConditionEvaluator) Evaluate(condition string) (bool, error) {
	ce.mutex.RLock()
	defer ce.mutex.RUnlock()

	if strings.TrimSpace(condition) == "" {
		return true, nil
	}

	tokens, err := tokenize(condition)
	if err != nil {
		return false, wrapConditionError(condition, err)
	}

	p := &parser{tokens: tokens, pos: 0, ce: ce}
	val, err := p.parseOr(true)
	if err != nil {
		return false, wrapConditionError(condition, err)
	}
	if p.current().typ != tokEOF {
		return false, wrapConditionError(condition, syntaxErrorf("unexpected token: %v", p.current().val))
	}
	return val, nil
}

// Validate validates expression syntax without evaluating variables.
func Validate(condition string) error {
	if strings.TrimSpace(condition) == "" {
		return nil
	}

	tokens, err := tokenize(condition)
	if err != nil {
		return diagnostic.ConditionSyntaxError(condition, err)
	}

	p := &parser{tokens: tokens, pos: 0}
	_, err = p.parseOr(false)
	if err != nil {
		if diag, ok := diagnostic.As(err); ok {
			return diag
		}
		return diagnostic.ConditionSyntaxError(condition, err)
	}

	if p.current().typ != tokEOF {
		return diagnostic.ConditionSyntaxError(condition, syntaxErrorf("unexpected token: %v", p.current().val))
	}

	return nil
}

// EvaluateWithVariables evaluates an expression against an explicit variable map.
func EvaluateWithVariables(condition string, variables map[string]any) (bool, error) {
	ce := &ConditionEvaluator{variables: variables}
	if ce.variables == nil {
		ce.variables = make(map[string]any)
	}
	return ce.Evaluate(condition)
}

// resolveVariable resolves a dot-notation path to a value.
func (ce *ConditionEvaluator) resolveVariable(path string) (any, error) {
	parts := strings.Split(path, ".")
	var current any = ce.variables

	for i, part := range parts {
		currentMap, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("cannot traverse into non-map field '%s' (at '%s')", parts[i-1], part)
		}

		val, exists := currentMap[part]
		if !exists {
			return nil, diagnostic.VariableNotFoundError(strings.Join(parts[:i+1], "."), "condition evaluation")
		}
		current = val
	}
	return current, nil
}

type parser struct {
	tokens []token
	pos    int
	ce     *ConditionEvaluator
}

func (p *parser) parseOr(evaluate bool) (bool, error) {
	left, err := p.parseAnd(evaluate)
	if err != nil {
		return false, err
	}

	for p.current().typ == tokOr {
		p.advance()
		shouldEvaluateRight := evaluate && !left
		right, err := p.parseAnd(shouldEvaluateRight)
		if err != nil {
			return false, err
		}
		if evaluate {
			left = left || right
		}
	}
	return left, nil
}

func (p *parser) parseAnd(evaluate bool) (bool, error) {
	left, err := p.parseUnary(evaluate)
	if err != nil {
		return false, err
	}

	for p.current().typ == tokAnd {
		p.advance()
		shouldEvaluateRight := evaluate && left
		right, err := p.parseUnary(shouldEvaluateRight)
		if err != nil {
			return false, err
		}
		if evaluate {
			left = left && right
		}
	}
	return left, nil
}

func (p *parser) parseUnary(evaluate bool) (bool, error) {
	if p.current().typ == tokNot {
		p.advance()
		val, err := p.parseUnary(evaluate)
		if err != nil {
			return false, err
		}
		return !val, nil
	}
	return p.parseComparison(evaluate)
}

func (p *parser) parseComparison(evaluate bool) (bool, error) {
	var leftVal any
	var err error

	if p.current().typ == tokLparen {
		p.advance()
		val, err := p.parseOr(evaluate)
		if err != nil {
			return false, err
		}
		if p.current().typ != tokRparen {
			return false, syntaxErrorf("expected closing parenthesis")
		}
		p.advance()
		leftVal = val
	} else {
		leftVal, err = p.parseValue(evaluate)
		if err != nil {
			return false, err
		}
	}

	op := p.current()
	if !isOperator(op.typ) {
		if !evaluate {
			return false, nil
		}
		return p.toBool(leftVal)
	}

	p.advance()
	var rightVal any
	if p.current().typ == tokLparen {
		p.advance()
		val, err := p.parseOr(evaluate)
		if err != nil {
			return false, err
		}
		if p.current().typ != tokRparen {
			return false, syntaxErrorf("expected closing parenthesis")
		}
		p.advance()
		rightVal = val
	} else {
		rightVal, err = p.parseValue(evaluate)
		if err != nil {
			return false, err
		}
	}

	if !evaluate {
		return false, nil
	}

	return p.evaluateOp(op.val, leftVal, rightVal)
}

func (p *parser) parseValue(evaluate bool) (any, error) {
	tok := p.current()
	p.advance()

	switch tok.typ {
	case tokIdent:
		if !evaluate {
			return nil, nil
		}

		switch strings.ToLower(tok.val) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}

		val, err := p.ce.resolveVariable(tok.val)
		if err != nil {
			return nil, err
		}
		return val, nil
	case tokString:
		return tok.val, nil
	case tokNumber:
		return strconv.ParseFloat(tok.val, 64)
	default:
		return nil, syntaxErrorf("unexpected token: %v", tok)
	}
}

func (p *parser) toBool(val any) (bool, error) {
	if b, ok := val.(bool); ok {
		return b, nil
	}
	if s, ok := val.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return false, fmt.Errorf("cannot convert string %q to bool", s)
	}
	return false, fmt.Errorf("cannot convert %v to bool", val)
}

func (p *parser) evaluateOp(op string, left, right any) (bool, error) {
	lStr := valueToString(left)
	rStr := valueToString(right)

	switch op {
	case "==":
		return lStr == rStr, nil
	case "!=":
		return lStr != rStr, nil
	case "contains":
		return strings.Contains(lStr, rStr), nil
	case ">", "<", ">=", "<=":
		return compareNumeric(lStr, rStr, op)
	default:
		return false, fmt.Errorf("unknown operator %s", op)
	}
}

func (p *parser) current() token {
	if p.pos >= len(p.tokens) {
		return token{typ: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) advance() {
	p.pos++
}

type token struct {
	typ tokenType
	val string
}

type tokenType int

const (
	tokEOF tokenType = iota
	tokIdent
	tokString
	tokNumber
	tokEq
	tokNeq
	tokGt
	tokLt
	tokGte
	tokLte
	tokAnd
	tokOr
	tokLparen
	tokRparen
	tokContains
	tokNot
)

func isOperator(t tokenType) bool {
	switch t {
	case tokEq, tokNeq, tokGt, tokLt, tokGte, tokLte, tokContains:
		return true
	default:
		return false
	}
}

func tokenize(input string) ([]token, error) {
	var tokens []token

	cursor := 0
	length := len(input)

	for cursor < length {
		ch := input[cursor]

		if unicode.IsSpace(rune(ch)) {
			cursor++
			continue
		}

		if cursor+1 < length {
			twoChars := input[cursor : cursor+2]
			switch twoChars {
			case "==":
				tokens = append(tokens, token{typ: tokEq, val: "=="})
				cursor += 2
				continue
			case "!=":
				tokens = append(tokens, token{typ: tokNeq, val: "!="})
				cursor += 2
				continue
			case "&&":
				tokens = append(tokens, token{typ: tokAnd, val: "&&"})
				cursor += 2
				continue
			case "||":
				tokens = append(tokens, token{typ: tokOr, val: "||"})
				cursor += 2
				continue
			case ">=":
				tokens = append(tokens, token{typ: tokGte, val: ">="})
				cursor += 2
				continue
			case "<=":
				tokens = append(tokens, token{typ: tokLte, val: "<="})
				cursor += 2
				continue
			}
		}

		switch ch {
		case '!':
			tokens = append(tokens, token{typ: tokNot, val: "!"})
			cursor++
			continue
		case '>':
			tokens = append(tokens, token{typ: tokGt, val: ">"})
			cursor++
			continue
		case '<':
			tokens = append(tokens, token{typ: tokLt, val: "<"})
			cursor++
			continue
		case '(':
			tokens = append(tokens, token{typ: tokLparen, val: "("})
			cursor++
			continue
		case ')':
			tokens = append(tokens, token{typ: tokRparen, val: ")"})
			cursor++
			continue
		case '\'', '"':
			endQuote := ch
			cursor++
			var sb strings.Builder
			for cursor < length && input[cursor] != endQuote {
				if input[cursor] == '\\' && cursor+1 < length {
					next := input[cursor+1]
					if next == endQuote || next == '\\' {
						sb.WriteByte(next)
						cursor += 2
						continue
					}
				}
				sb.WriteByte(input[cursor])
				cursor++
			}
			if cursor >= length {
				return nil, syntaxErrorf("unterminated string literal")
			}
			tokens = append(tokens, token{typ: tokString, val: sb.String()})
			cursor++
			continue
		}

		// Signed or unsigned numeric literals (integers and floats, e.g. 42, -1, 1.5, -0.25)
		if (ch >= '0' && ch <= '9') || (ch == '-' && cursor+1 < length && input[cursor+1] >= '0' && input[cursor+1] <= '9') {
			start := cursor
			if ch == '-' {
				cursor++
			}
			for cursor < length && input[cursor] >= '0' && input[cursor] <= '9' {
				cursor++
			}
			if cursor < length && input[cursor] == '.' && cursor+1 < length && input[cursor+1] >= '0' && input[cursor+1] <= '9' {
				cursor++
				for cursor < length && input[cursor] >= '0' && input[cursor] <= '9' {
					cursor++
				}
			}
			// Only treat as a number if not immediately followed by identifier/dot characters (e.g. "10.0.0.1" or "1115475-ubuntu")
			if cursor >= length || (!isIdentChar(input[cursor]) && input[cursor] != '.') {
				val := input[start:cursor]
				if _, err := strconv.ParseFloat(val, 64); err == nil {
					tokens = append(tokens, token{typ: tokNumber, val: val})
					continue
				}
			}
			cursor = start
		}

		if isIdentChar(ch) {
			start := cursor
			for cursor < length && (isIdentChar(input[cursor]) || input[cursor] == '.') {
				cursor++
			}
			val := input[start:cursor]
			lowerVal := strings.ToLower(val)

			switch lowerVal {
			case "contains":
				tokens = append(tokens, token{typ: tokContains, val: "contains"})
			case "and":
				tokens = append(tokens, token{typ: tokAnd, val: "&&"})
			case "or":
				tokens = append(tokens, token{typ: tokOr, val: "||"})
			case "not":
				tokens = append(tokens, token{typ: tokNot, val: "!"})
			default:
				tokens = append(tokens, token{typ: tokIdent, val: val})
			}
			continue
		}

		return nil, syntaxErrorf("unexpected character: %c", ch)
	}

	tokens = append(tokens, token{typ: tokEOF})
	return tokens, nil
}

func isIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-'
}

func valueToString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func compareNumeric(actual, expected, op string) (bool, error) {
	a, err := strconv.ParseFloat(strings.TrimSpace(actual), 64)
	if err != nil {
		return false, fmt.Errorf("invalid number: %s", actual)
	}
	b, err := strconv.ParseFloat(strings.TrimSpace(expected), 64)
	if err != nil {
		return false, fmt.Errorf("invalid number: %s", expected)
	}
	switch op {
	case ">":
		return a > b, nil
	case "<":
		return a < b, nil
	case ">=":
		return a >= b, nil
	case "<=":
		return a <= b, nil
	}
	return false, nil
}
