// Package workflow reads a GitHub Actions workflow file into a typed model
// and says what is wrong with it, by line.
package workflow

import (
	"fmt"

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
// with its keys in file order, a sequence an array. A nil node is null.
func (n *Node) Eval(c *expr.Context) (expr.Value, error) {
	if n == nil {
		return nil, nil
	}
	switch n.Kind {
	case Sequence:
		arr := &expr.Array{}
		for _, item := range n.Items {
			v, err := item.Eval(c)
			if err != nil {
				return nil, err
			}
			arr.Items = append(arr.Items, v)
		}
		return arr, nil
	case Mapping:
		obj := expr.NewObject()
		for _, e := range n.Entries {
			v, err := e.Value.Eval(c)
			if err != nil {
				return nil, err
			}
			obj.Set(e.Key, v)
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
