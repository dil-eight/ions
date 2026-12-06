package expr

import (
	"fmt"
	"math"
	"strings"
)

type function struct {
	min, max int
	call     func(c *Context, args []Value) (Value, error)
}

// functions are the built-in functions by their lower-case names. It is
// filled in init because hashFiles and others refer back to the evaluator.
var functions map[string]function

func init() {
	functions = map[string]function{
		"contains":   {2, 2, fnContains},
		"startswith": {2, 2, fnStartsWith},
		"endswith":   {2, 2, fnEndsWith},
		"format":     {1, math.MaxInt32, fnFormat},
		"join":       {1, 2, fnJoin},
		"tojson":     {1, 1, fnToJSON},
		"fromjson":   {1, 1, fnFromJSON},
		"success":    {0, 0, status(func(s Status) bool { return s == StatusSuccess })},
		"failure":    {0, 0, status(func(s Status) bool { return s == StatusFailure })},
		"cancelled":  {0, 0, status(func(s Status) bool { return s == StatusCancelled })},
		"always":     {0, 0, status(func(Status) bool { return true })},
		"hashfiles":  {1, 255, fnHashFiles},
	}
}

func status(test func(Status) bool) func(*Context, []Value) (Value, error) {
	return func(c *Context, _ []Value) (Value, error) {
		return test(c.Status), nil
	}
}

// fnContains looks for an item in an array, by ==, or for text in a string,
// ignoring case.
func fnContains(_ *Context, args []Value) (Value, error) {
	search, item := args[0], args[1]
	if a, ok := search.(*Array); ok {
		for _, v := range a.Items {
			if Equal(v, item) {
				return true, nil
			}
		}
		return false, nil
	}
	if !isPrimitive(search) || !isPrimitive(item) {
		return false, nil
	}
	return strings.Contains(foldKey(ToString(search)), foldKey(ToString(item))), nil
}

func fnStartsWith(_ *Context, args []Value) (Value, error) {
	if !isPrimitive(args[0]) || !isPrimitive(args[1]) {
		return false, nil
	}
	return strings.HasPrefix(foldKey(ToString(args[0])), foldKey(ToString(args[1]))), nil
}

func fnEndsWith(_ *Context, args []Value) (Value, error) {
	if !isPrimitive(args[0]) || !isPrimitive(args[1]) {
		return false, nil
	}
	return strings.HasSuffix(foldKey(ToString(args[0])), foldKey(ToString(args[1]))), nil
}

// fnFormat replaces {0}, {1} and so on with the arguments after the first.
// {{ and }} stand for one brace.
func fnFormat(_ *Context, args []Value) (Value, error) {
	f := ToString(args[0])
	invalid := fmt.Errorf("The following format string is invalid: %s", f)
	var b strings.Builder
	for i := 0; i < len(f); {
		switch c := f[i]; {
		case c == '{' && i+1 < len(f) && f[i+1] == '{':
			b.WriteByte('{')
			i += 2
		case c == '}' && i+1 < len(f) && f[i+1] == '}':
			b.WriteByte('}')
			i += 2
		case c == '{':
			end := strings.IndexByte(f[i:], '}')
			if end < 2 {
				return nil, invalid
			}
			n := 0
			for _, d := range []byte(f[i+1 : i+end]) {
				if !isDigit(d) || n > len(args) {
					return nil, invalid
				}
				n = n*10 + int(d-'0')
			}
			if n+1 >= len(args) {
				return nil, fmt.Errorf("The following format string references more arguments than were supplied: %s", f)
			}
			b.WriteString(ToString(args[n+1]))
			i += end + 1
		case c == '}':
			return nil, invalid
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), nil
}

// fnJoin joins the items of an array with a separator, "," unless given.
// Items that are arrays or objects add nothing.
func fnJoin(_ *Context, args []Value) (Value, error) {
	a, ok := args[0].(*Array)
	if !ok {
		if isPrimitive(args[0]) {
			return ToString(args[0]), nil
		}
		return "", nil
	}
	sep := ","
	if len(args) > 1 && isPrimitive(args[1]) {
		sep = ToString(args[1])
	}
	var b strings.Builder
	for i, item := range a.Items {
		if i > 0 {
			b.WriteString(sep)
		}
		// An array or an object in the list is written as its kind, which
		// is what GitHub does.
		b.WriteString(ToString(item))
	}
	return b.String(), nil
}

func fnToJSON(_ *Context, args []Value) (Value, error) {
	return ToJSON(args[0]), nil
}

func fnFromJSON(_ *Context, args []Value) (Value, error) {
	v, err := ParseJSON(ToString(args[0]))
	if err != nil {
		return nil, fmt.Errorf("fromJSON: the text is not valid JSON: %v", err)
	}
	return v, nil
}
