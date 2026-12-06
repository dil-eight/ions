// Package expr implements the expression language of GitHub Actions
// workflows: the text between ${{ and }}.
//
// The behaviour follows GitHub's own runner: loose comparisons, names and
// string comparisons that ignore case, and the same conversions between
// types. Where it is known to differ, docs/differences.md says so.
package expr

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Value is a value of the expression language: nil (null), bool, float64,
// string, *Array or *Object. No other Go type is a Value.
type Value = any

// Kind tells the six kinds of Value apart.
type Kind int

const (
	KindNull Kind = iota
	KindBool
	KindNumber
	KindString
	KindArray
	KindObject
)

// KindOf returns the kind of v. It panics on a Go value that is not a Value,
// which is a mistake of the caller, never of a workflow.
func KindOf(v Value) Kind {
	switch v.(type) {
	case nil:
		return KindNull
	case bool:
		return KindBool
	case float64:
		return KindNumber
	case string:
		return KindString
	case *Array:
		return KindArray
	case *Object:
		return KindObject
	}
	panic(fmt.Sprintf("expr: %T is not a Value", v))
}

func isPrimitive(v Value) bool {
	k := KindOf(v)
	return k != KindArray && k != KindObject
}

// Array is a list of values. Two arrays are equal only when they are the
// same array, so it is always handled by pointer.
type Array struct {
	Items []Value
	// filtered marks the result of an object filter (a.*): a later property
	// or index is applied to every item, not to the array.
	filtered bool
}

// NewArray returns an array of the given items.
func NewArray(items ...Value) *Array {
	return &Array{Items: items}
}

// Object is a set of named values. It keeps the order in which names were
// first set, and looks names up without regard to case, as GitHub does.
type Object struct {
	keys  []string
	vals  []Value
	index map[string]int
}

// NewObject returns an empty object.
func NewObject() *Object {
	return &Object{index: map[string]int{}}
}

// foldKey is the form of a name used to compare it without regard to case.
func foldKey(s string) string {
	return strings.ToUpper(s)
}

// Set gives the name a value. A name that differs only in case from an
// existing one replaces its value and keeps its place and spelling.
func (o *Object) Set(key string, v Value) *Object {
	f := foldKey(key)
	if i, ok := o.index[f]; ok {
		o.vals[i] = v
		return o
	}
	o.index[f] = len(o.keys)
	o.keys = append(o.keys, key)
	o.vals = append(o.vals, v)
	return o
}

// Get returns the value of the name, ignoring case.
func (o *Object) Get(key string) (Value, bool) {
	i, ok := o.index[foldKey(key)]
	if !ok {
		return nil, false
	}
	return o.vals[i], true
}

// Keys returns the names in the order they were first set. The caller must
// not change the slice.
func (o *Object) Keys() []string {
	return o.keys
}

// Values returns the values in the order of Keys. The caller must not change
// the slice.
func (o *Object) Values() []Value {
	return o.vals
}

// Len returns the number of names.
func (o *Object) Len() int {
	return len(o.keys)
}

// Truthy reports how a value counts in a condition: false, 0, NaN, the empty
// string and null are false, everything else is true.
func Truthy(v Value) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case float64:
		return v != 0 && !math.IsNaN(v)
	case string:
		return v != ""
	}
	KindOf(v)
	return true
}

// ToString converts a value the way GitHub does when it puts one into text:
// null is empty, an array is "Array" and an object is "Object".
func ToString(v Value) string {
	switch v := v.(type) {
	case nil:
		return ""
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return formatNumber(v)
	case string:
		return v
	case *Array:
		return "Array"
	case *Object:
		return "Object"
	}
	panic(fmt.Sprintf("expr: %T is not a Value", v))
}

// formatNumber prints a number with up to 15 significant digits, which is
// the runner's "G15" format.
func formatNumber(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return strconv.FormatFloat(f, 'G', 15, 64)
}

// ToNumber converts a value for a comparison: null and false are 0, true is
// 1, a string is the number it spells (empty is 0) or NaN, and arrays and
// objects are NaN.
func ToNumber(v Value) float64 {
	switch v := v.(type) {
	case nil:
		return 0
	case bool:
		if v {
			return 1
		}
		return 0
	case float64:
		return v
	case string:
		return parseNumber(v)
	}
	KindOf(v)
	return math.NaN()
}

var (
	decimalNumber = regexp.MustCompile(`^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$`)
	hexNumber     = regexp.MustCompile(`^0x[0-9a-fA-F]+$`)
	octalNumber   = regexp.MustCompile(`^0o[0-7]+$`)
)

// parseNumber reads the number a string spells: decimal with an optional
// sign, fraction and exponent, 0x hexadecimal, 0o octal, Infinity or
// -Infinity. Anything else is NaN.
func parseNumber(s string) float64 {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return 0
	case decimalNumber.MatchString(s):
		// An out-of-range number comes back as an infinity, which is what
		// the runner gives too.
		f, _ := strconv.ParseFloat(s, 64)
		return f
	case hexNumber.MatchString(s):
		if n, err := strconv.ParseUint(s[2:], 16, 64); err == nil {
			return float64(n)
		}
	case octalNumber.MatchString(s):
		if n, err := strconv.ParseUint(s[2:], 8, 64); err == nil {
			return float64(n)
		}
	case s == "Infinity":
		return math.Inf(1)
	case s == "-Infinity":
		return math.Inf(-1)
	}
	return math.NaN()
}

// FromGo turns plain Go data into a Value: nil, booleans, strings, numbers,
// slices and string-keyed maps, nested to any depth. Map names are sorted,
// since a Go map has no order. It panics on any other type.
func FromGo(v any) Value {
	switch v := v.(type) {
	case nil, bool, string, float64, *Array, *Object:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int8:
		return float64(v)
	case int16:
		return float64(v)
	case int32:
		return float64(v)
	case int64:
		return float64(v)
	case uint:
		return float64(v)
	case uint8:
		return float64(v)
	case uint16:
		return float64(v)
	case uint32:
		return float64(v)
	case uint64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	case []any:
		a := &Array{Items: make([]Value, len(v))}
		for i, item := range v {
			a.Items[i] = FromGo(item)
		}
		return a
	case []string:
		a := &Array{Items: make([]Value, len(v))}
		for i, item := range v {
			a.Items[i] = item
		}
		return a
	case map[string]any:
		o := NewObject()
		for _, k := range sortedKeys(v) {
			o.Set(k, FromGo(v[k]))
		}
		return o
	case map[string]string:
		o := NewObject()
		for _, k := range sortedKeys(v) {
			o.Set(k, v[k])
		}
		return o
	}
	panic(fmt.Sprintf("expr: cannot turn %T into a Value", v))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ParseJSON reads one JSON value. Objects keep the order of their names.
func ParseJSON(s string) (Value, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	v, err := decodeJSON(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected text after the JSON value")
	}
	return v, nil
}

func decodeJSON(dec *json.Decoder) (Value, error) {
	tok, err := dec.Token()
	if err == io.EOF {
		return nil, errors.New("the JSON text is empty or cut short")
	}
	if err != nil {
		return nil, err
	}
	switch tok := tok.(type) {
	case json.Delim:
		switch tok {
		case '{':
			o := NewObject()
			for dec.More() {
				name, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := name.(string)
				if !ok {
					return nil, fmt.Errorf("unexpected %v where a name was expected", name)
				}
				v, err := decodeJSON(dec)
				if err != nil {
					return nil, err
				}
				o.Set(key, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, jsonCutShort(err)
			}
			return o, nil
		case '[':
			a := &Array{}
			for dec.More() {
				v, err := decodeJSON(dec)
				if err != nil {
					return nil, err
				}
				a.Items = append(a.Items, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, jsonCutShort(err)
			}
			return a, nil
		}
		return nil, fmt.Errorf("unexpected %v", tok)
	case json.Number:
		f, err := tok.Float64()
		if err != nil && math.IsInf(f, 0) {
			return f, nil
		}
		return f, err
	case string, bool, nil:
		return tok, nil
	}
	return nil, fmt.Errorf("unexpected %v", tok)
}

func jsonCutShort(err error) error {
	if err == io.EOF {
		return errors.New("the JSON text is empty or cut short")
	}
	return err
}

// ToJSON prints a value as JSON indented by two spaces, as toJSON does.
func ToJSON(v Value) string {
	var b strings.Builder
	writeJSON(&b, v, 0)
	return b.String()
}

func writeJSON(b *strings.Builder, v Value, depth int) {
	switch v := v.(type) {
	case nil:
		b.WriteString("null")
	case bool, float64:
		b.WriteString(ToString(v))
	case string:
		writeJSONString(b, v)
	case *Array:
		if len(v.Items) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, item := range v.Items {
			writeIndent(b, depth+1)
			writeJSON(b, item, depth+1)
			if i < len(v.Items)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		writeIndent(b, depth)
		b.WriteByte(']')
	case *Object:
		if v.Len() == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, key := range v.keys {
			writeIndent(b, depth+1)
			writeJSONString(b, key)
			b.WriteString(": ")
			writeJSON(b, v.vals[i], depth+1)
			if i < len(v.keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		writeIndent(b, depth)
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("expr: %T is not a Value", v))
	}
}

func writeIndent(b *strings.Builder, depth int) {
	for i := 0; i < depth; i++ {
		b.WriteString("  ")
	}
}

// writeJSONString escapes what JSON requires and the line separators that
// break JavaScript, and leaves every other character as it is.
func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x85 || r == 0x2028 || r == 0x2029 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}
