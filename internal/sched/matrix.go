// Package sched works out what a workflow run consists of: the combinations
// of a matrix and the order the needs of the jobs allow.
package sched

import (
	"fmt"
	"strings"

	"github.com/dil-eight/ions/internal/expr"
)

// MaxCombinations is the most jobs one matrix may make.
const MaxCombinations = 256

// Combination is one job of a matrix.
type Combination struct {
	// Values is the matrix context of the job.
	Values *expr.Object
	// Label is what GitHub puts in brackets after the name of the job: the
	// values of the keys of the matrix, without what include added to them.
	// A combination that include made on its own is labelled by all its
	// values.
	Label string
}

// ExpandMatrix gives the combinations of a matrix, in the order GitHub lists
// them: the keys with their lists multiplied out, the first key changing
// slowest; without the combinations exclude describes; and with what include
// adds. An include entry is added to every combination it fits without
// changing a value of the original keys, and makes a combination of its own
// when it fits none.
func ExpandMatrix(matrix expr.Value) ([]Combination, error) {
	m, ok := matrix.(*expr.Object)
	if !ok {
		return nil, fmt.Errorf("the matrix must be a mapping, and it is %s", describe(matrix))
	}

	var keys []string
	var lists [][]expr.Value
	var include, exclude []*expr.Object
	for _, key := range m.Keys() {
		value, _ := m.Get(key)
		switch key {
		case "include", "exclude":
			entries, err := objects(key, value)
			if err != nil {
				return nil, err
			}
			if key == "include" {
				include = entries
			} else {
				exclude = entries
			}
		default:
			list, ok := value.(*expr.Array)
			if !ok || len(list.Items) == 0 {
				return nil, fmt.Errorf("the matrix key '%s' must be a list with at least one value, and it is %s", key, describe(value))
			}
			keys = append(keys, key)
			lists = append(lists, list.Items)
		}
	}
	if len(keys) == 0 && len(include) == 0 {
		return nil, fmt.Errorf("the matrix must have at least one key or an include")
	}
	for _, entry := range exclude {
		for _, key := range entry.Keys() {
			if !contains(keys, key) {
				return nil, fmt.Errorf("the exclude key '%s' is not a key of the matrix", key)
			}
		}
	}

	var combos []Combination
	used := make([]bool, len(include))
	if len(keys) > 0 {
		total := 1
		for _, list := range lists {
			total *= len(list)
			if total > MaxCombinations*MaxCombinations {
				break
			}
		}
		index := make([]int, len(keys))
	product:
		for n := 0; n < total; n++ {
			combo := expr.NewObject()
			for i, key := range keys {
				combo.Set(key, lists[i][index[i]])
			}
			// The last key changes fastest.
			for i := len(index) - 1; i >= 0; i-- {
				index[i]++
				if index[i] < len(lists[i]) {
					break
				}
				index[i] = 0
			}

			for _, entry := range exclude {
				if fits(entry, combo, true) {
					continue product
				}
			}
			original := combo
			combo = copyOf(original)
			for i, entry := range include {
				if !fits(entry, original, false) {
					continue
				}
				used[i] = true
				for _, key := range entry.Keys() {
					if _, isOriginal := original.Get(key); !isOriginal {
						value, _ := entry.Get(key)
						combo.Set(key, value)
					}
				}
			}
			combos = append(combos, Combination{Values: combo, Label: MatrixLabel(original)})
		}
	}
	for i, entry := range include {
		if !used[i] {
			combos = append(combos, Combination{Values: copyOf(entry), Label: MatrixLabel(entry)})
		}
	}

	switch {
	case len(combos) == 0:
		return nil, fmt.Errorf("the matrix has no combinations left after exclude")
	case len(combos) > MaxCombinations:
		return nil, fmt.Errorf("the matrix makes %d jobs, and the most is %d", len(combos), MaxCombinations)
	}
	return combos, nil
}

// objects reads the value of include or exclude: a list of mappings.
func objects(key string, value expr.Value) ([]*expr.Object, error) {
	list, ok := value.(*expr.Array)
	if !ok {
		return nil, fmt.Errorf("the matrix key %s must be a list of mappings, and it is %s", key, describe(value))
	}
	var out []*expr.Object
	for _, item := range list.Items {
		entry, ok := item.(*expr.Object)
		if !ok {
			return nil, fmt.Errorf("every item of the matrix key %s must be a mapping, and one is %s", key, describe(item))
		}
		out = append(out, entry)
	}
	return out, nil
}

func describe(v expr.Value) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case float64:
		return "a number"
	case string:
		return "a string"
	case *expr.Array:
		return "a list"
	}
	return "a mapping"
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if strings.EqualFold(item, s) {
			return true
		}
	}
	return false
}

func copyOf(o *expr.Object) *expr.Object {
	c := expr.NewObject()
	for _, key := range o.Keys() {
		value, _ := o.Get(key)
		c.Set(key, value)
	}
	return c
}

// fits reports whether every key of entry that combo has too holds the same
// value there. For exclude a mapping needs to match only in the keys it
// names.
func fits(entry, combo *expr.Object, partial bool) bool {
	for _, key := range entry.Keys() {
		theirs, ok := combo.Get(key)
		if !ok {
			continue
		}
		ours, _ := entry.Get(key)
		if !same(ours, theirs, partial) {
			return false
		}
	}
	return true
}

// same compares two values in depth. With partial, a mapping of a matches
// one of b that has more keys.
func same(a, b expr.Value, partial bool) bool {
	switch a := a.(type) {
	case *expr.Array:
		b, ok := b.(*expr.Array)
		if !ok || len(a.Items) != len(b.Items) {
			return false
		}
		for i := range a.Items {
			if !same(a.Items[i], b.Items[i], partial) {
				return false
			}
		}
		return true
	case *expr.Object:
		b, ok := b.(*expr.Object)
		if !ok || (!partial && a.Len() != b.Len()) {
			return false
		}
		for _, key := range a.Keys() {
			theirs, ok := b.Get(key)
			if !ok {
				return false
			}
			ours, _ := a.Get(key)
			if !same(ours, theirs, partial) {
				return false
			}
		}
		return true
	}
	return a == b
}

// MatrixLabel joins the values of a combination, without the empty ones,
// the way GitHub writes them after the name of a matrix job.
func MatrixLabel(combo *expr.Object) string {
	var parts []string
	var walk func(v expr.Value)
	walk = func(v expr.Value) {
		switch v := v.(type) {
		case *expr.Array:
			for _, item := range v.Items {
				walk(item)
			}
		case *expr.Object:
			for _, item := range v.Values() {
				walk(item)
			}
		default:
			if s := expr.ToString(v); s != "" {
				parts = append(parts, s)
			}
		}
	}
	walk(combo)
	return strings.Join(parts, ", ")
}
