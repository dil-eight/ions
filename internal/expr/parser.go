package expr

import "strings"

const (
	// maxLength and maxDepth are the runner's limits on an expression.
	maxLength = 21000
	maxDepth  = 50
)

// Node is a parsed expression or a part of one.
type Node interface {
	// Pos is the byte offset in the expression where the node starts.
	Pos() int
}

// Literal is null, a boolean, a number or a string.
type Literal struct {
	At    int
	Value Value
}

// Named is a top-level name such as github or env.
type Named struct {
	At   int
	Name string
}

// Index reads a property or an item: X.name, X[Key], or with Star the
// object filter X.* that takes every item.
type Index struct {
	At   int
	X    Node
	Key  Node
	Star bool
}

// Not is !X.
type Not struct {
	At int
	X  Node
}

// Binary is X Op Y, where Op is one of == != < <= > >= && ||.
type Binary struct {
	At   int
	Op   string
	X, Y Node
}

// Call is a function call. Name is in lower case.
type Call struct {
	At   int
	Name string
	Args []Node
}

func (n *Literal) Pos() int { return n.At }
func (n *Named) Pos() int   { return n.At }
func (n *Index) Pos() int   { return n.At }
func (n *Not) Pos() int     { return n.At }
func (n *Binary) Pos() int  { return n.At }
func (n *Call) Pos() int    { return n.At }

// Parse reads an expression: the text between ${{ and }}, without them.
func Parse(src string) (Node, error) {
	n, err := parse(src)
	if e, ok := err.(*Error); ok {
		e.Expr = src
	}
	return n, err
}

func parse(src string) (Node, error) {
	if len(src) > maxLength {
		return nil, errorAt(0, "Exceeded max expression length %d", maxLength)
	}
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	if toks[0].kind == tkEOF {
		return nil, errorAt(0, "The expression is empty")
	}
	p := &parser{toks: toks}
	n, err := p.expression()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tkEOF {
		return nil, unexpected(p.peek())
	}
	return n, nil
}

type parser struct {
	toks  []token
	i     int
	depth int
}

func (p *parser) peek() token {
	return p.toks[p.i]
}

func (p *parser) take() token {
	t := p.toks[p.i]
	if t.kind != tkEOF {
		p.i++
	}
	return t
}

func (p *parser) isOp(ops ...string) bool {
	t := p.peek()
	if t.kind != tkOp {
		return false
	}
	for _, op := range ops {
		if t.text == op {
			return true
		}
	}
	return false
}

func unexpected(t token) error {
	if t.kind == tkEOF {
		return errorAt(t.pos, "Unexpected end of the expression")
	}
	return errorAt(t.pos, "Unexpected symbol: '%s'", t.text)
}

// expect takes the closing token of a group, an index or a call.
func (p *parser) expect(kind tokenKind, text string) error {
	t := p.peek()
	if t.kind == kind {
		p.take()
		return nil
	}
	if t.kind == tkEOF {
		return errorAt(t.pos, "Unexpected end of the expression: missing '%s'", text)
	}
	return unexpected(t)
}

// expression reads a whole expression, lowest precedence first:
// || then && then == != then < <= > >= then !.
func (p *parser) expression() (Node, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxDepth {
		return nil, errorAt(p.peek().pos, "Exceeded max expression depth %d", maxDepth)
	}
	return p.binary(0)
}

var precedence = [][]string{
	{"||"},
	{"&&"},
	{"==", "!="},
	{"<", "<=", ">", ">="},
}

func (p *parser) binary(level int) (Node, error) {
	if level == len(precedence) {
		return p.unary()
	}
	x, err := p.binary(level + 1)
	if err != nil {
		return nil, err
	}
	for p.isOp(precedence[level]...) {
		op := p.take()
		y, err := p.binary(level + 1)
		if err != nil {
			return nil, err
		}
		x = &Binary{At: op.pos, Op: op.text, X: x, Y: y}
	}
	return x, nil
}

func (p *parser) unary() (Node, error) {
	if p.peek().kind != tkNot {
		return p.postfix()
	}
	not := p.take()
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxDepth {
		return nil, errorAt(not.pos, "Exceeded max expression depth %d", maxDepth)
	}
	x, err := p.unary()
	if err != nil {
		return nil, err
	}
	return &Not{At: not.pos, X: x}, nil
}

// postfix reads a value and what is read from it: .name, .*, [key], [*].
func (p *parser) postfix() (Node, error) {
	x, err := p.primary()
	if err != nil {
		return nil, err
	}
	for {
		switch p.peek().kind {
		case tkDot:
			dot := p.take()
			t := p.take()
			switch t.kind {
			case tkIdent:
				x = &Index{At: dot.pos, X: x, Key: &Literal{At: t.pos, Value: t.text}}
			case tkStar:
				x = &Index{At: dot.pos, X: x, Star: true}
			default:
				return nil, unexpected(t)
			}
		case tkLBracket:
			open := p.take()
			if p.peek().kind == tkStar {
				p.take()
				x = &Index{At: open.pos, X: x, Star: true}
			} else {
				key, err := p.expression()
				if err != nil {
					return nil, err
				}
				x = &Index{At: open.pos, X: x, Key: key}
			}
			if err := p.expect(tkRBracket, "]"); err != nil {
				return nil, err
			}
		default:
			return x, nil
		}
	}
}

func (p *parser) primary() (Node, error) {
	t := p.take()
	switch t.kind {
	case tkNull, tkBool, tkNumber, tkString:
		return &Literal{At: t.pos, Value: t.value}, nil
	case tkLParen:
		x, err := p.expression()
		if err != nil {
			return nil, err
		}
		if err := p.expect(tkRParen, ")"); err != nil {
			return nil, err
		}
		return x, nil
	case tkIdent:
		if p.peek().kind != tkLParen {
			return &Named{At: t.pos, Name: t.text}, nil
		}
		return p.call(t)
	}
	return nil, unexpected(t)
}

func (p *parser) call(name token) (Node, error) {
	fn, ok := functions[strings.ToLower(name.text)]
	if !ok {
		return nil, errorAt(name.pos, "Unrecognized function: '%s'", name.text)
	}
	p.take() // (
	call := &Call{At: name.pos, Name: strings.ToLower(name.text)}
	for p.peek().kind != tkRParen {
		if len(call.Args) > 0 {
			if p.peek().kind != tkComma {
				if p.peek().kind == tkEOF {
					return nil, errorAt(p.peek().pos, "Unexpected end of the expression: missing ')'")
				}
				return nil, unexpected(p.peek())
			}
			p.take()
		}
		arg, err := p.expression()
		if err != nil {
			return nil, err
		}
		call.Args = append(call.Args, arg)
	}
	p.take() // )
	if len(call.Args) < fn.min {
		return nil, errorAt(name.pos, "Too few parameters supplied: '%s'", name.text)
	}
	if len(call.Args) > fn.max {
		return nil, errorAt(name.pos, "Too many parameters supplied: '%s'", name.text)
	}
	return call, nil
}

// Walk calls visit for n and every node inside it, parents first. When visit
// returns false the nodes inside that one are not visited.
func Walk(n Node, visit func(Node) bool) {
	if n == nil || !visit(n) {
		return
	}
	switch n := n.(type) {
	case *Index:
		Walk(n.X, visit)
		if n.Key != nil {
			Walk(n.Key, visit)
		}
	case *Not:
		Walk(n.X, visit)
	case *Binary:
		Walk(n.X, visit)
		Walk(n.Y, visit)
	case *Call:
		for _, arg := range n.Args {
			Walk(arg, visit)
		}
	}
}

// UsesStatusFunction reports whether the expression calls success, failure,
// cancelled or always. A condition that calls none of them gets
// "success() &&" put in front of it.
func UsesStatusFunction(n Node) bool {
	found := false
	Walk(n, func(n Node) bool {
		if call, ok := n.(*Call); ok {
			switch call.Name {
			case "success", "failure", "cancelled", "always":
				found = true
			}
		}
		return !found
	})
	return found
}
