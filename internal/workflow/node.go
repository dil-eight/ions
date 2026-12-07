// Package workflow reads a GitHub Actions workflow file into a typed model
// and says what is wrong with it, by line.
package workflow

import (
	"fmt"
	"strings"

	"github.com/dil-eight/ions/internal/expr"
)

// Kind is the shape of a Node.
type Kind int

const (
	Scalar Kind = iota
	Sequence
	Mapping
)

// Node is a value from the workflow file whose strings may hold expressions:
// an env map, a matrix, the text of a run step.
type Node struct {
	Kind         Kind
	Line, Column int

	// Raw is the text of a scalar as written, without its quotes.
	Raw string
	// Literal is the value of a scalar: null, a boolean, a number or a string.
	Literal expr.Value
	// Template is set for a string that holds an expression.
	Template *expr.Template

	// Items are the items of a sequence.
	Items []*Node
	// Entries are the keys of a mapping with their values, in file order.
	Entries []Entry
}

// Entry is one key of a mapping.
type Entry struct {
	Key          string
	Line, Column int
	Value        *Node
	// KeyTemplate is set for a key that holds an expression: the key is what
	// it gives.
	KeyTemplate *expr.Template
	// Insert is set for the key ${{ insert }}, whose value, a mapping, is
	// put into the mapping at that place.
	Insert bool
}

// IsInsert reports whether a key of a mapping is the insert directive.
func IsInsert(key string) bool {
	k := strings.TrimSpace(key)
	if !strings.HasPrefix(k, "${{") || !strings.HasSuffix(k, "}}") {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(k[3:len(k)-2]), "insert")
}

// Get gives the value of a key of a mapping, or nil.
func (n *Node) Get(key string) *Node {
	if n == nil {
		return nil
	}
	for _, e := range n.Entries {
		if e.Key == key {
			return e.Value
		}
	}
	return nil
}

// IsExpression reports whether the node is a string that holds an expression.
func (n *Node) IsExpression() bool {
	return n != nil && n.Kind == Scalar && n.Template != nil
}

// Eval gives the value of the node in a context: a mapping becomes an object
// with its keys in file order, a sequence an array. A nil node is null. A key
// that is an expression is worked out, and the key ${{ insert }} puts the
// mapping it has for a value into the object.
func (n *Node) Eval(c *expr.Context) (expr.Value, error) {
	return n.eval(c, false)
}

// EvalMatrix is Eval for a matrix, where an item of a sequence that is an
// expression giving an array stands for the items of that array.
func (n *Node) EvalMatrix(c *expr.Context) (expr.Value, error) {
	return n.eval(c, true)
}

func (n *Node) eval(c *expr.Context, splice bool) (expr.Value, error) {
	if n == nil {
		return nil, nil
	}
	switch n.Kind {
	case Sequence:
		arr := &expr.Array{}
		for _, item := range n.Items {
			v, err := item.eval(c, splice)
			if err != nil {
				return nil, err
			}
			if inner, ok := v.(*expr.Array); ok && splice && item.IsExpression() {
				arr.Items = append(arr.Items, inner.Items...)
				continue
			}
			arr.Items = append(arr.Items, v)
		}
		return arr, nil
	case Mapping:
		obj := expr.NewObject()
		for _, e := range n.Entries {
			v, err := e.Value.eval(c, splice)
			if err != nil {
				return nil, err
			}
			switch {
			case e.Insert:
				inner, ok := v.(*expr.Object)
				if !ok {
					return nil, fmt.Errorf("line %d: ${{ insert }} needs a mapping", e.Line)
				}
				for _, key := range inner.Keys() {
					item, _ := inner.Get(key)
					obj.Set(key, item)
				}
			case e.KeyTemplate != nil:
				key, err := e.KeyTemplate.Eval(c)
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", e.Line, err)
				}
				obj.Set(expr.ToString(key), v)
			default:
				obj.Set(e.Key, v)
			}
		}
		return obj, nil
	}
	if n.Template == nil {
		return n.Literal, nil
	}
	v, err := n.Template.Eval(c)
	if err != nil {
		return nil, fmt.Errorf("line %d: %w", n.Line, err)
	}
	return v, nil
}

// Text gives the value of the node in a context as a string, the way the
// runner turns values into text: null is "", a number is written without a
// trailing ".0".
func (n *Node) Text(c *expr.Context) (string, error) {
	v, err := n.Eval(c)
	if err != nil {
		return "", err
	}
	return expr.ToString(v), nil
}

// Templates calls visit for every string in the node that holds an
// expression.
func (n *Node) Templates(visit func(*Node)) {
	if n == nil {
		return
	}
	if n.Template != nil {
		visit(n)
	}
	for _, item := range n.Items {
		item.Templates(visit)
	}
	for _, e := range n.Entries {
		e.Value.Templates(visit)
	}
}
