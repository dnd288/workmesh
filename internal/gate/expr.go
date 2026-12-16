package gate

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokLParen
	tokRParen
	tokAnd
	tokOr
	tokNot
	tokMinus
	tokEq
	tokNeq
	tokGte
	tokLte
	tokGt
	tokLt
	tokIdent
	tokNumber
	tokString
	tokBool
	tokNull
)

type token struct {
	kind tokenKind
	lit  string
	num  float64
	bval bool
	pos  int
}

func tokenize(input string) ([]token, error) {
	var tokens []token
	i := 0
	n := len(input)

	for i < n {
		ch := input[i]
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}

		pos := i
		switch ch {
		case '(':
			tokens = append(tokens, token{kind: tokLParen, lit: "(", pos: pos})
			i++
		case ')':
			tokens = append(tokens, token{kind: tokRParen, lit: ")", pos: pos})
			i++
		case '&':
			if i+1 < n && input[i+1] == '&' {
				tokens = append(tokens, token{kind: tokAnd, lit: "&&", pos: pos})
				i += 2
			} else {
				return nil, fmt.Errorf("unexpected '&' at position %d (expected '&&')", pos)
			}
		case '|':
			if i+1 < n && input[i+1] == '|' {
				tokens = append(tokens, token{kind: tokOr, lit: "||", pos: pos})
				i += 2
			} else {
				return nil, fmt.Errorf("unexpected '|' at position %d (expected '||')", pos)
			}
		case '=':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, token{kind: tokEq, lit: "==", pos: pos})
				i += 2
			} else {
				return nil, fmt.Errorf("unexpected '=' at position %d (expected '==')", pos)
			}
		case '!':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, token{kind: tokNeq, lit: "!=", pos: pos})
				i += 2
			} else {
				tokens = append(tokens, token{kind: tokNot, lit: "!", pos: pos})
				i++
			}
		case '>':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, token{kind: tokGte, lit: ">=", pos: pos})
				i += 2
			} else {
				tokens = append(tokens, token{kind: tokGt, lit: ">", pos: pos})
				i++
			}
		case '<':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, token{kind: tokLte, lit: "<=", pos: pos})
				i += 2
			} else {
				tokens = append(tokens, token{kind: tokLt, lit: "<", pos: pos})
				i++
			}
		case '-':
			tokens = append(tokens, token{kind: tokMinus, lit: "-", pos: pos})
			i++
		case '\'', '"':
			quote := ch
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				c := input[i]
				if c == '\\' {
					if i+1 >= n {
						return nil, fmt.Errorf("unterminated escape sequence at position %d", i)
					}
					next := input[i+1]
					switch next {
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					case 'r':
						sb.WriteByte('\r')
					case '\\', '\'', '"':
						sb.WriteByte(next)
					default:
						sb.WriteByte(next)
					}
					i += 2
					continue
				}
				if c == quote {
					closed = true
					i++
					break
				}
				sb.WriteByte(c)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string literal starting at position %d", pos)
			}
			tokens = append(tokens, token{kind: tokString, lit: sb.String(), pos: pos})
		default:
			if isDigit(ch) || (ch == '.' && i+1 < n && isDigit(input[i+1])) {
				start := i
				hasDot := false
				if ch == '.' {
					hasDot = true
					i++
				}
				for i < n {
					c := input[i]
					if isDigit(c) {
						i++
						continue
					}
					if c == '.' && !hasDot {
						hasDot = true
						i++
						continue
					}
					break
				}
				if i < n && (input[i] == 'e' || input[i] == 'E') {
					expPos := i
					i++
					if i < n && (input[i] == '+' || input[i] == '-') {
						i++
					}
					if i >= n || !isDigit(input[i]) {
						return nil, fmt.Errorf("invalid scientific number at position %d", expPos)
					}
					for i < n && isDigit(input[i]) {
						i++
					}
				}
				raw := input[start:i]
				num, err := strconv.ParseFloat(raw, 64)
				if err != nil {
					return nil, fmt.Errorf("invalid number %q at position %d: %w", raw, start, err)
				}
				tokens = append(tokens, token{kind: tokNumber, lit: raw, num: num, pos: pos})
				continue
			}

			if isIdentStart(ch) {
				start := i
				for i < n && isIdentPart(input[i]) {
					i++
				}
				for i < n && input[i] == '.' {
					if i+1 >= n || !isIdentStart(input[i+1]) {
						return nil, fmt.Errorf("invalid identifier trailing '.' at position %d", i)
					}
					i++
					for i < n && isIdentPart(input[i]) {
						i++
					}
				}
				raw := input[start:i]
				switch raw {
				case "true":
					tokens = append(tokens, token{kind: tokBool, lit: raw, bval: true, pos: pos})
				case "false":
					tokens = append(tokens, token{kind: tokBool, lit: raw, bval: false, pos: pos})
				case "null", "nil":
					tokens = append(tokens, token{kind: tokNull, lit: raw, pos: pos})
				default:
					tokens = append(tokens, token{kind: tokIdent, lit: raw, pos: pos})
				}
				continue
			}

			return nil, fmt.Errorf("unexpected character %q at position %d", ch, pos)
		}
	}

	tokens = append(tokens, token{kind: tokEOF, pos: n})
	return tokens, nil
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || isDigit(c)
}

type exprNode interface {
	eval(env map[string]any) (any, error)
}

type literalNode struct {
	val any
}

func (n literalNode) eval(_ map[string]any) (any, error) {
	return n.val, nil
}

type identNode struct {
	raw   string
	parts []string
}

func (n identNode) eval(env map[string]any) (any, error) {
	if env == nil {
		return nil, nil
	}
	if val, ok := lookupPath(env, n.parts); ok {
		return val, nil
	}
	if len(n.parts) > 1 {
		if val, ok := env[n.raw]; ok {
			return val, nil
		}
	}
	return nil, nil
}

func lookupPath(root any, parts []string) (any, bool) {
	cur := root
	for _, part := range parts {
		if cur == nil {
			return nil, false
		}
		switch m := cur.(type) {
		case map[string]any:
			v, ok := m[part]
			if !ok {
				return nil, false
			}
			cur = v
		case map[string]string:
			v, ok := m[part]
			if !ok {
				return nil, false
			}
			cur = v
		case map[string]bool:
			v, ok := m[part]
			if !ok {
				return nil, false
			}
			cur = v
		case map[string]int:
			v, ok := m[part]
			if !ok {
				return nil, false
			}
			cur = v
		case map[string]int64:
			v, ok := m[part]
			if !ok {
				return nil, false
			}
			cur = v
		case map[string]float64:
			v, ok := m[part]
			if !ok {
				return nil, false
			}
			cur = v
		default:
			rv := reflect.ValueOf(cur)
			if rv.Kind() == reflect.Pointer {
				if rv.IsNil() {
					return nil, false
				}
				rv = rv.Elem()
			}
			if rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
				mv := rv.MapIndex(reflect.ValueOf(part))
				if !mv.IsValid() {
					return nil, false
				}
				cur = mv.Interface()
			} else {
				return nil, false
			}
		}
	}
	return cur, true
}

type notNode struct {
	inner exprNode
}

func (n notNode) eval(env map[string]any) (any, error) {
	v, err := n.inner.eval(env)
	if err != nil {
		return nil, err
	}
	b, err := evalAsBool(v)
	if err != nil {
		return nil, err
	}
	return !b, nil
}

type negNode struct {
	inner exprNode
}

func (n negNode) eval(env map[string]any) (any, error) {
	v, err := n.inner.eval(env)
	if err != nil {
		return nil, err
	}
	f, ok := toFloat64(v)
	if !ok {
		return nil, fmt.Errorf("cannot negate non-numeric value %v (%T)", v, v)
	}
	return -f, nil
}

type logicalNode struct {
	op    tokenKind
	left  exprNode
	right exprNode
}

func (n logicalNode) eval(env map[string]any) (any, error) {
	lv, err := n.left.eval(env)
	if err != nil {
		return nil, err
	}
	lb, err := evalAsBool(lv)
	if err != nil {
		return nil, err
	}
	if n.op == tokAnd {
		if !lb {
			return false, nil
		}
		rv, err := n.right.eval(env)
		if err != nil {
			return nil, err
		}
		return evalAsBool(rv)
	}
	if lb {
		return true, nil
	}
	rv, err := n.right.eval(env)
	if err != nil {
		return nil, err
	}
	return evalAsBool(rv)
}

type cmpNode struct {
	op    tokenKind
	left  exprNode
	right exprNode
}

func (n cmpNode) eval(env map[string]any) (any, error) {
	lv, err := n.left.eval(env)
	if err != nil {
		return nil, err
	}
	rv, err := n.right.eval(env)
	if err != nil {
		return nil, err
	}
	return compareValues(n.op, lv, rv)
}

func compareValues(op tokenKind, lv, rv any) (bool, error) {
	if lv == nil || rv == nil {
		switch op {
		case tokEq:
			return lv == nil && rv == nil, nil
		case tokNeq:
			return !(lv == nil && rv == nil), nil
		default:
			// Fail closed on ordering comparisons against missing/nil values.
			return false, nil
		}
	}

	if lf, lok := toFloat64(lv); lok {
		if rf, rok := toFloat64(rv); rok {
			switch op {
			case tokEq:
				return lf == rf, nil
			case tokNeq:
				return lf != rf, nil
			case tokGte:
				return lf >= rf, nil
			case tokLte:
				return lf <= rf, nil
			case tokGt:
				return lf > rf, nil
			case tokLt:
				return lf < rf, nil
			}
		}
	}

	if lb, lok := lv.(bool); lok {
		if rb, rok := rv.(bool); rok {
			switch op {
			case tokEq:
				return lb == rb, nil
			case tokNeq:
				return lb != rb, nil
			default:
				return false, fmt.Errorf("cannot apply ordering comparison to booleans")
			}
		}
	}

	if ls, lok := lv.(string); lok {
		if rs, rok := rv.(string); rok {
			switch op {
			case tokEq:
				return ls == rs, nil
			case tokNeq:
				return ls != rs, nil
			case tokGte:
				return ls >= rs, nil
			case tokLte:
				return ls <= rs, nil
			case tokGt:
				return ls > rs, nil
			case tokLt:
				return ls < rs, nil
			}
		}
	}

	switch op {
	case tokEq:
		return false, nil
	case tokNeq:
		return true, nil
	default:
		return false, fmt.Errorf("cannot compare incompatible types %T and %T", lv, rv)
	}
}

func evalAsBool(v any) (bool, error) {
	if v == nil {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("expected boolean expression value, got %T (%v)", v, v)
	}
	return b, nil
}

func toFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

type exprParser struct {
	tokens []token
	pos    int
}

func (p *exprParser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *exprParser) next() token {
	t := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return t
}

func (p *exprParser) parseOr() (exprNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = logicalNode{op: tokOr, left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parseAnd() (exprNode, error) {
	left, err := p.parseCmp()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseCmp()
		if err != nil {
			return nil, err
		}
		left = logicalNode{op: tokAnd, left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parseCmp() (exprNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	switch p.peek().kind {
	case tokEq, tokNeq, tokGte, tokLte, tokGt, tokLt:
		op := p.next().kind
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return cmpNode{op: op, left: left, right: right}, nil
	}
	return left, nil
}

func (p *exprParser) parseUnary() (exprNode, error) {
	switch p.peek().kind {
	case tokNot:
		p.next()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return notNode{inner: inner}, nil
	case tokMinus:
		p.next()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return negNode{inner: inner}, nil
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (exprNode, error) {
	tok := p.peek()
	switch tok.kind {
	case tokLParen:
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			return nil, fmt.Errorf("expected ')' at position %d, got %q", p.peek().pos, p.peek().lit)
		}
		p.next()
		return inner, nil
	case tokNumber:
		p.next()
		return literalNode{val: tok.num}, nil
	case tokString:
		p.next()
		return literalNode{val: tok.lit}, nil
	case tokBool:
		p.next()
		return literalNode{val: tok.bval}, nil
	case tokNull:
		p.next()
		return literalNode{val: nil}, nil
	case tokIdent:
		p.next()
		return identNode{raw: tok.lit, parts: strings.Split(tok.lit, ".")}, nil
	case tokEOF:
		return nil, fmt.Errorf("unexpected end of expression")
	default:
		return nil, fmt.Errorf("unexpected token %q at position %d", tok.lit, tok.pos)
	}
}

// EvaluateExpr parses and evaluates a boolean expression against env.
// Supports &&, ||, !, parentheses, ==, !=, >=, <=, >, <, dotted identifiers,
// numbers, booleans, null/nil, and single- or double-quoted strings.
func EvaluateExpr(expr string, env map[string]any) (bool, error) {
	if strings.TrimSpace(expr) == "" {
		return false, fmt.Errorf("empty expression")
	}
	tokens, err := tokenize(expr)
	if err != nil {
		return false, err
	}
	p := &exprParser{tokens: tokens}
	ast, err := p.parseOr()
	if err != nil {
		return false, err
	}
	if p.peek().kind != tokEOF {
		return false, fmt.Errorf("unexpected trailing token %q at position %d", p.peek().lit, p.peek().pos)
	}
	val, err := ast.eval(env)
	if err != nil {
		return false, err
	}
	return evalAsBool(val)
}
