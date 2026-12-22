package expr

import (
	"io"
	"math"
	"strings"
)

// Status is what success(), failure() and cancelled() answer from: the state
// of the job so far for a step, of the jobs it needs for a job.
type Status int

const (
	// StatusSuccess: nothing before has failed.
	StatusSuccess Status = iota
	// StatusFailure: something before has failed.
	StatusFailure
	// StatusCancelled: the run is being cancelled.
	StatusCancelled
	// StatusSkipped: nothing failed, but not everything before ran. None of
	// success(), failure() and cancelled() holds; always() does.
	StatusSkipped
)

// Context is what an expression can read.
type Context struct {
	// Named holds the top-level names: github, env, matrix and so on. A name
	// that is not in it is an error, as on GitHub.
	Named *Object
	// Status answers the status functions.
	Status Status
	// Workspace is the folder hashFiles looks in.
	Workspace string
	// Open, if set, is how hashFiles opens a file it reads; else it uses
	// os.Open.
	Open func(name string) (io.ReadCloser, error)
}

// EvalString parses and evaluates an expression.
func EvalString(src string, c *Context) (Value, error) {
	n, err := Parse(src)
	if err != nil {
		return nil, err
	}
	v, err := Eval(n, c)
	if e, ok := err.(*Error); ok && e.Expr == "" {
		e.Expr = src
	}
	return v, err
}

// Eval evaluates a parsed expression.
func Eval(n Node, c *Context) (Value, error) {
	if c == nil {
		c = &Context{}
	}
	switch n := n.(type) {
	case *Literal:
		return n.Value, nil
	case *Named:
		if c.Named != nil {
			if v, ok := c.Named.Get(n.Name); ok {
				return v, nil
			}
		}
		return nil, errorAt(n.At, "Unrecognized named-value: '%s'", n.Name)
	case *Index:
		return evalIndex(n, c)
	case *Not:
		x, err := Eval(n.X, c)
		if err != nil {
			return nil, err
		}
		return !Truthy(x), nil
	case *Binary:
		return evalBinary(n, c)
	case *Call:
		args := make([]Value, len(n.Args))
		for i, arg := range n.Args {
			v, err := Eval(arg, c)
			if err != nil {
				return nil, err
			}
			args[i] = v
		}
		v, err := functions[n.Name].call(c, args)
		if err != nil {
			if _, ok := err.(*Error); !ok {
				err = errorAt(n.At, "%s", err.Error())
			}
			return nil, err
		}
		return v, nil
	}
	panic("expr: unknown node")
}

func evalBinary(n *Binary, c *Context) (Value, error) {
	x, err := Eval(n.X, c)
	if err != nil {
		return nil, err
	}
	// && and || give back one of their operands, and leave the right one
	// alone when the left one decides.
	switch n.Op {
	case "&&":
		if !Truthy(x) {
			return x, nil
		}
		return Eval(n.Y, c)
	case "||":
		if Truthy(x) {
			return x, nil
		}
		return Eval(n.Y, c)
	}
	y, err := Eval(n.Y, c)
	if err != nil {
		return nil, err
	}
	switch n.Op {
	case "==":
		return Equal(x, y), nil
	case "!=":
		return !Equal(x, y), nil
	}
	return compare(n.Op, x, y), nil
}

// coerce makes two values comparable the way the runner does: a string next
// to a number becomes a number, and a boolean or null becomes a number next
// to anything. Arrays and objects are left alone.
func coerce(a, b Value) (Value, Value) {
	ka, kb := KindOf(a), KindOf(b)
	switch {
	case ka == kb:
	case ka == KindNumber && kb == KindString:
		b = ToNumber(b)
	case ka == KindString && kb == KindNumber:
		a = ToNumber(a)
	case ka == KindBool || ka == KindNull:
		return coerce(ToNumber(a), b)
	case kb == KindBool || kb == KindNull:
		return coerce(a, ToNumber(b))
	}
	return a, b
}

// Equal is the == of the language: loose between types, blind to case in
// strings, and true for arrays and objects only when both are the same one.
func Equal(a, b Value) bool {
	a, b = coerce(a, b)
	if KindOf(a) != KindOf(b) {
		return false
	}
	switch a := a.(type) {
	case nil:
		return true
	case bool:
		return a == b.(bool)
	case float64:
		return a == b.(float64)
	case string:
		return strings.EqualFold(a, b.(string))
	case *Array:
		return a == b.(*Array)
	case *Object:
		return a == b.(*Object)
	}
	return false
}

// compare answers < <= > >=. Values that cannot be ordered, such as a NaN or
// an object, make every one of them false.
func compare(op string, a, b Value) bool {
	a, b = coerce(a, b)
	if KindOf(a) != KindOf(b) {
		return false
	}
	var order int
	switch a := a.(type) {
	case nil:
		order = 0
	case bool:
		order = int(ToNumber(a) - ToNumber(b))
	case float64:
		b := b.(float64)
		switch {
		case math.IsNaN(a) || math.IsNaN(b):
			return false
		case a < b:
			order = -1
		case a > b:
			order = 1
		}
	case string:
		order = strings.Compare(foldKey(a), foldKey(b.(string)))
	default:
		return false
	}
	switch op {
	case "<":
		return order < 0
	case "<=":
		return order <= 0
	case ">":
		return order > 0
	case ">=":
		return order >= 0
	}
	panic("expr: unknown operator " + op)
}

func evalIndex(n *Index, c *Context) (Value, error) {
	x, err := Eval(n.X, c)
	if err != nil {
		return nil, err
	}
	if n.Star {
		return filter(x), nil
	}
	key, err := Eval(n.Key, c)
	if err != nil {
		return nil, err
	}
	if a, ok := x.(*Array); ok && a.filtered {
		// After an object filter the key is read from every item.
		out := &Array{filtered: true}
		for _, item := range a.Items {
			if v, ok := lookup(item, key); ok {
				out.Items = append(out.Items, v)
			}
		}
		return out, nil
	}
	v, _ := lookup(x, key)
	return v, nil
}

// filter is X.*: the items of an array or the values of an object. Applied
// to the result of another filter it takes the items of every item.
func filter(x Value) *Array {
	out := &Array{filtered: true}
	switch x := x.(type) {
	case *Array:
		if !x.filtered {
			out.Items = append(out.Items, x.Items...)
			break
		}
		for _, item := range x.Items {
			switch item := item.(type) {
			case *Array:
				out.Items = append(out.Items, item.Items...)
			case *Object:
				out.Items = append(out.Items, item.vals...)
			}
		}
	case *Object:
		out.Items = append(out.Items, x.vals...)
	}
	return out
}

// lookup reads a property of an object or an item of an array. Anything that
// is not there is null, never an error.
func lookup(x, key Value) (Value, bool) {
	if !isPrimitive(key) {
		return nil, false
	}
	switch x := x.(type) {
	case *Object:
		return x.Get(ToString(key))
	case *Array:
		f := ToNumber(key)
		if math.IsNaN(f) || f < 0 {
			return nil, false
		}
		f = math.Floor(f)
		if f >= float64(len(x.Items)) {
			return nil, false
		}
		return x.Items[int(f)], true
	}
	return nil, false
}
