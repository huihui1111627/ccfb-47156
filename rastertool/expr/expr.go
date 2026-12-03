// Package expr parses and evaluates per-pixel arithmetic expressions such as
// "(b5 - b4) / (b5 + b4)". Symbols name input bands or outputs of earlier
// steps, so expressions can be nested arbitrarily through the job file.
package expr

import (
	"fmt"
	"math"
	"strings"
	"unicode"
)

type tokKind int

const (
	tEOF tokKind = iota
	tNum
	tIdent
	tPlus
	tMinus
	tMul
	tDiv
	tPow
	tLParen
	tRParen
	tComma
)

type token struct {
	kind tokKind
	num  float64
	text string
}

func lex(s string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(s) {
		ch := s[i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r':
			i++
		case ch == '+':
			toks = append(toks, token{kind: tPlus})
			i++
		case ch == '-':
			toks = append(toks, token{kind: tMinus})
			i++
		case ch == '*':
			toks = append(toks, token{kind: tMul})
			i++
		case ch == '/':
			toks = append(toks, token{kind: tDiv})
			i++
		case ch == '^':
			toks = append(toks, token{kind: tPow})
			i++
		case ch == '(':
			toks = append(toks, token{kind: tLParen})
			i++
		case ch == ')':
			toks = append(toks, token{kind: tRParen})
			i++
		case ch == ',':
			toks = append(toks, token{kind: tComma})
			i++
		case ch >= '0' && ch <= '9' || ch == '.':
			j := i
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.') {
				j++
			}
			if j < len(s) && (s[j] == 'e' || s[j] == 'E') {
				j++
				if j < len(s) && (s[j] == '+' || s[j] == '-') {
					j++
				}
				for j < len(s) && s[j] >= '0' && s[j] <= '9' {
					j++
				}
			}
			var v float64
			_, err := fmt.Sscanf(s[i:j], "%g", &v)
			if err != nil {
				return nil, fmt.Errorf("bad number %q", s[i:j])
			}
			toks = append(toks, token{kind: tNum, num: v})
			i = j
		case isIdentStart(ch):
			j := i
			for j < len(s) && isIdentPart(s[j]) {
				j++
			}
			toks = append(toks, token{kind: tIdent, text: s[i:j]})
			i = j
		default:
			return nil, fmt.Errorf("unexpected character %q", ch)
		}
	}
	toks = append(toks, token{kind: tEOF})
	return toks, nil
}

func isIdentStart(ch byte) bool {
	return ch == '_' || unicode.IsLetter(rune(ch))
}
func isIdentPart(ch byte) bool {
	return ch == '_' || unicode.IsLetter(rune(ch)) || unicode.IsDigit(rune(ch))
}

// Node is an AST node.
type Node interface {
	eval(resolver) (float64, bool)
}

// resolver looks up a variable's value at the current pixel.
type resolver interface {
	resolve(name string) (float64, bool)
}

type numNode struct{ v float64 }
type varNode struct{ name string }
type unaryNode struct {
	op      byte
	operand Node
}
type binaryNode struct {
	op          byte
	left, right Node
}
type callNode struct {
	fn   string
	args []Node
}

type parser struct {
	toks []token
	pos  int
}

func (p *parser) peek() token { return p.toks[p.pos] }
func (p *parser) next() token {
	t := p.toks[p.pos]
	p.pos++
	return t
}

// Parse builds an AST and returns every variable name referenced.
func Parse(s string) (Node, []string, error) {
	toks, err := lex(strings.TrimSpace(s))
	if err != nil {
		return nil, nil, err
	}
	p := &parser{toks: toks}
	node, err := p.parseExpr()
	if err != nil {
		return nil, nil, err
	}
	if p.peek().kind != tEOF {
		return nil, nil, fmt.Errorf("unexpected token after expression")
	}
	var names []string
	seen := map[string]bool{}
	walk(node, func(n Node) {
		if v, ok := n.(*varNode); ok && !seen[v.name] {
			seen[v.name] = true
			names = append(names, v.name)
		}
	})
	return node, names, nil
}

func walk(n Node, f func(Node)) {
	f(n)
	switch t := n.(type) {
	case *unaryNode:
		walk(t.operand, f)
	case *binaryNode:
		walk(t.left, f)
		walk(t.right, f)
	case *callNode:
		for _, a := range t.args {
			walk(a, f)
		}
	}
}

// Grammar (lowest to highest precedence):
//
//	expr   := term (('+'|'-') term)*
//	term   := power (('*'|'/') power)*
//	power  := unary ('^' power)?        // right associative
//	unary  := ('-'|'+') unary | primary
//	primary:= number | ident | ident '(' args ')' | '(' expr ')'
func (p *parser) parseExpr() (Node, error) {
	left, err := p.parseTerm()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tPlus || p.peek().kind == tMinus {
		op := p.next().kind
		right, err := p.parseTerm()
		if err != nil {
			return nil, err
		}
		left = &binaryNode{op: opByte(op), left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseTerm() (Node, error) {
	left, err := p.parsePower()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tMul || p.peek().kind == tDiv {
		op := p.next().kind
		right, err := p.parsePower()
		if err != nil {
			return nil, err
		}
		left = &binaryNode{op: opByte(op), left: left, right: right}
	}
	return left, nil
}

func (p *parser) parsePower() (Node, error) {
	base, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == tPow {
		p.next()
		exp, err := p.parsePower()
		if err != nil {
			return nil, err
		}
		return &binaryNode{op: '^', left: base, right: exp}, nil
	}
	return base, nil
}

func (p *parser) parseUnary() (Node, error) {
	if p.peek().kind == tMinus || p.peek().kind == tPlus {
		op := p.next().kind
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &unaryNode{op: opByte(op), operand: inner}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (Node, error) {
	t := p.peek()
	switch t.kind {
	case tNum:
		p.next()
		return &numNode{v: t.num}, nil
	case tLParen:
		p.next()
		n, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.next().kind != tRParen {
			return nil, fmt.Errorf("missing closing parenthesis")
		}
		return n, nil
	case tIdent:
		p.next()
		if p.peek().kind != tLParen {
			return &varNode{name: t.text}, nil
		}
		p.next() // '('
		var args []Node
		if p.peek().kind != tRParen {
			for {
				a, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if p.peek().kind == tComma {
					p.next()
					continue
				}
				break
			}
		}
		if p.next().kind != tRParen {
			return nil, fmt.Errorf("missing ')' in call to %s", t.text)
		}
		return &callNode{fn: strings.ToLower(t.text), args: args}, nil
	default:
		return nil, fmt.Errorf("unexpected token in expression")
	}
}

func opByte(k tokKind) byte {
	switch k {
	case tPlus:
		return '+'
	case tMinus:
		return '-'
	case tMul:
		return '*'
	case tDiv:
		return '/'
	case tPow:
		return '^'
	default:
		return 0
	}
}

var arity = map[string]int{
	"sqrt": 1, "abs": 1, "exp": 1, "log": 1, "ln": 1,
	"sin": 1, "cos": 1, "tan": 1, "asin": 1, "acos": 1, "atan": 1,
	"floor": 1, "ceil": 1, "round": 1, "max": 2, "min": 2, "atan2": 2,
	"pow": 2,
}

func (n *numNode) eval(e resolver) (float64, bool) { return n.v, true }
func (n *varNode) eval(e resolver) (float64, bool) { return e.resolve(n.name) }
func (n *unaryNode) eval(e resolver) (float64, bool) {
	v, ok := n.operand.eval(e)
	if !ok {
		return 0, false
	}
	if n.op == '-' {
		return -v, true
	}
	return v, true
}
func (n *binaryNode) eval(e resolver) (float64, bool) {
	a, ok := n.left.eval(e)
	if !ok {
		return 0, false
	}
	b, ok := n.right.eval(e)
	if !ok {
		return 0, false
	}
	switch n.op {
	case '+':
		return a + b, true
	case '-':
		return a - b, true
	case '*':
		return a * b, true
	case '/':
		if b == 0 {
			return math.NaN(), false
		}
		return a / b, true
	case '^':
		return math.Pow(a, b), true
	}
	return 0, false
}
func (n *callNode) eval(e resolver) (float64, bool) {
	want, known := arity[n.fn]
	if !known {
		panic(fmt.Sprintf("unknown function %q", n.fn))
	}
	if len(n.args) != want {
		panic(fmt.Sprintf("function %s takes %d args, got %d", n.fn, want, len(n.args)))
	}
	vs := make([]float64, len(n.args))
	for i, a := range n.args {
		v, ok := a.eval(e)
		if !ok {
			return 0, false
		}
		vs[i] = v
	}
	return callBuiltin(n.fn, vs)
}

func callBuiltin(fn string, v []float64) (float64, bool) {
	switch fn {
	case "sqrt":
		if v[0] < 0 {
			return 0, false
		}
		return math.Sqrt(v[0]), true
	case "abs":
		return math.Abs(v[0]), true
	case "exp":
		return math.Exp(v[0]), true
	case "log", "ln":
		if v[0] <= 0 {
			return 0, false
		}
		return math.Log(v[0]), true
	case "sin":
		return math.Sin(v[0]), true
	case "cos":
		return math.Cos(v[0]), true
	case "tan":
		return math.Tan(v[0]), true
	case "asin":
		return math.Asin(v[0]), true
	case "acos":
		return math.Acos(v[0]), true
	case "atan":
		return math.Atan(v[0]), true
	case "floor":
		return math.Floor(v[0]), true
	case "ceil":
		return math.Ceil(v[0]), true
	case "round":
		return math.Round(v[0]), true
	case "max":
		return math.Max(v[0], v[1]), true
	case "min":
		return math.Min(v[0], v[1]), true
	case "atan2":
		return math.Atan2(v[0], v[1]), true
	case "pow":
		return math.Pow(v[0], v[1]), true
	}
	return 0, false
}
