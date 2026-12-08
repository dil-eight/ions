package expr

import (
	"strconv"
	"strings"
)

// Template is a string from a workflow file that may hold expressions
// between ${{ and }}.
type Template struct {
	// Src is the string as written.
	Src string
	// node is nil when the string holds no expression.
	node Node
}

// ParseTemplate reads a string that may hold expressions.
//
// A string that is one expression and nothing else gives the value of that
// expression, whatever its type. A string with text around an expression, or
// with several, gives a string: it is read as a call of format, as the runner
// does it.
func ParseTemplate(src string) (*Template, error) {
	var (
		format strings.Builder
		args   []Node
		text   bool
	)
	rest := src
	for {
		open := strings.Index(rest, "${{")
		if open < 0 {
			open = len(rest)
		}
		if open > 0 {
			text = true
			format.WriteString(strings.NewReplacer("{", "{{", "}", "}}").Replace(rest[:open]))
		}
		if open == len(rest) {
			break
		}
		body := rest[open+3:]
		end := closing(body)
		if end < 0 {
			return nil, &Error{
				Pos:  len(src) - len(rest) + open,
				Msg:  "The expression is not closed. An unescaped ${{ sequence was found, but the closing }} sequence was not found",
				Expr: src,
			}
		}
		n, err := Parse(body[:end])
		if err != nil {
			return nil, err
		}
		format.WriteString("{" + strconv.Itoa(len(args)) + "}")
		args = append(args, n)
		rest = body[end+2:]
	}

	t := &Template{Src: src}
	switch {
	case len(args) == 0:
	case len(args) == 1 && !text:
		t.node = args[0]
	default:
		call := &Call{Name: "format", Args: []Node{&Literal{Value: format.String()}}}
		call.Args = append(call.Args, args...)
		t.node = call
	}
	return t, nil
}

// closing finds the }} that ends an expression, skipping the ones inside its
// strings. It returns -1 when there is none.
func closing(s string) int {
	inString := false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\'':
			inString = !inString
		case !inString && s[i] == '}' && i+1 < len(s) && s[i+1] == '}':
			return i
		}
	}
	return -1
}

// IsLiteral reports whether the string holds no expression.
func (t *Template) IsLiteral() bool {
	return t.node == nil
}

// Constant gives the value of a string that is one expression made of a
// literal alone, such as ${{ 'true' }}: GitHub knows it when it reads the
// file.
func (t *Template) Constant() (Value, bool) {
	if lit, ok := t.node.(*Literal); ok {
		return lit.Value, true
	}
	return nil, false
}

// Eval gives the value of the string in a context.
func (t *Template) Eval(c *Context) (Value, error) {
	if t.node == nil {
		return t.Src, nil
	}
	v, err := Eval(t.node, c)
	if err != nil {
		return nil, t.named(err)
	}
	return v, nil
}

// String gives the value of the string in a context as text.
func (t *Template) String(c *Context) (string, error) {
	v, err := t.Eval(c)
	if err != nil {
		return "", err
	}
	return ToString(v), nil
}

// Holds reports whether the value of the string in a context counts as true.
func (t *Template) Holds(c *Context) (bool, error) {
	v, err := t.Eval(c)
	if err != nil {
		return false, err
	}
	return Truthy(v), nil
}

// named puts the whole string into an error of evaluation that does not say
// which expression it is about.
func (t *Template) named(err error) error {
	if e, ok := err.(*Error); ok && e.Expr == "" {
		return &Error{Pos: e.Pos, Msg: e.Msg, Expr: t.Src}
	}
	return err
}

// NamedValues lists the top-level names the string reads, such as github or
// env, each once, in the order they come and as they are written.
func (t *Template) NamedValues() []string {
	var names []string
	seen := map[string]bool{}
	Walk(t.node, func(n Node) bool {
		if named, ok := n.(*Named); ok && !seen[foldKey(named.Name)] {
			seen[foldKey(named.Name)] = true
			names = append(names, named.Name)
		}
		return true
	})
	return names
}

// UsesFunction reports whether the string calls the function, whose name is
// given in lower case.
func (t *Template) UsesFunction(name string) bool {
	found := false
	Walk(t.node, func(n Node) bool {
		if call, ok := n.(*Call); ok && call.Name == name {
			found = true
		}
		return !found
	})
	return found
}

// ParseCondition reads the value of an if key. It may be written with or
// without ${{ }}. No condition means success(), and a condition that calls
// none of success, failure, cancelled and always gets "success() &&" in front
// of it, so that it only holds while nothing has failed.
func ParseCondition(src string) (*Template, error) {
	trimmed := strings.TrimSpace(src)
	var node Node
	switch {
	case trimmed == "":
		node = &Call{Name: "success"}
	case strings.Contains(trimmed, "${{"):
		t, err := ParseTemplate(trimmed)
		if err != nil {
			return nil, err
		}
		node = t.node
	default:
		n, err := Parse(trimmed)
		if err != nil {
			return nil, err
		}
		node = n
	}
	if !UsesStatusFunction(node) {
		node = &Binary{Op: "&&", X: &Call{Name: "success"}, Y: node}
	}
	return &Template{Src: src, node: node}, nil
}
