package sched

import (
	"strings"
	"testing"

	"github.com/dil-eight/ions/internal/expr"
)

func expand(t *testing.T, matrix string) []string {
	t.Helper()
	v, err := expr.ParseJSON(matrix)
	if err != nil {
		t.Fatal(err)
	}
	combos, err := ExpandMatrix(v)
	if err != nil {
		t.Fatalf("ExpandMatrix(%s): %v", matrix, err)
	}
	var out []string
	for _, c := range combos {
		out = append(out, strings.NewReplacer(" ", "", "\n", "").Replace(expr.ToJSON(c.Values)))
	}
	return out
}

func TestCombinationLabels(t *testing.T) {
	// What GitHub showed for this matrix in the run recorded in
	// internal/fidelity/testdata/fidelity.json.
	v, err := expr.ParseJSON(`{"os": ["linux", "mac"], "v": [1.1, 2],
		"exclude": [{"os": "mac", "v": 2}],
		"include": [{"os": "linux", "extra": "yes"}, {"os": "win", "v": 3}]}`)
	if err != nil {
		t.Fatal(err)
	}
	combos, err := ExpandMatrix(v)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, c := range combos {
		labels = append(labels, c.Label)
	}
	if got := strings.Join(labels, " | "); got != "linux, 1.1 | linux, 2 | mac, 1.1 | win, 3" {
		t.Errorf("labels = %s", got)
	}
}

func TestExpandMatrix(t *testing.T) {
	cases := []struct {
		name, matrix string
		want         []string
	}{
		{
			"the first key changes slowest",
			`{"os": ["linux", "mac"], "node": [18, 20]}`,
			[]string{
				`{"os":"linux","node":18}`, `{"os":"linux","node":20}`,
				`{"os":"mac","node":18}`, `{"os":"mac","node":20}`,
			},
		},
		{
			"one key",
			`{"v": [1, "two", true, null, {"a": 1}, [1]]}`,
			[]string{`{"v":1}`, `{"v":"two"}`, `{"v":true}`, `{"v":null}`, `{"v":{"a":1}}`, `{"v":[1]}`},
		},
		{
			"exclude takes away every combination it describes",
			`{"os": ["linux", "mac", "win"], "node": [18, 20], "exclude": [{"os": "win"}, {"os": "mac", "node": 18}]}`,
			[]string{`{"os":"linux","node":18}`, `{"os":"linux","node":20}`, `{"os":"mac","node":20}`},
		},
		{
			"exclude matches a part of an object",
			`{"cfg": [{"name": "a", "x": 1}, {"name": "b", "x": 2}], "exclude": [{"cfg": {"name": "a"}}]}`,
			[]string{`{"cfg":{"name":"b","x":2}}`},
		},
		{
			// The example of GitHub's documentation.
			"include adds to the combinations it fits and makes new ones",
			`{"fruit": ["apple", "pear"], "animal": ["cat", "dog"], "include": [
				{"color": "green"},
				{"color": "pink", "animal": "cat"},
				{"fruit": "apple", "shape": "circle"},
				{"fruit": "banana"},
				{"fruit": "banana", "animal": "cat"}
			]}`,
			[]string{
				`{"fruit":"apple","animal":"cat","color":"pink","shape":"circle"}`,
				`{"fruit":"apple","animal":"dog","color":"green","shape":"circle"}`,
				`{"fruit":"pear","animal":"cat","color":"pink"}`,
				`{"fruit":"pear","animal":"dog","color":"green"}`,
				`{"fruit":"banana"}`,
				`{"fruit":"banana","animal":"cat"}`,
			},
		},
		{
			"include alone lists the combinations",
			`{"include": [{"os": "linux", "node": 18}, {"os": "mac"}]}`,
			[]string{`{"os":"linux","node":18}`, `{"os":"mac"}`},
		},
		{
			"an include that fits only an excluded combination makes a new one",
			`{"os": ["linux", "mac"], "exclude": [{"os": "mac"}], "include": [{"os": "mac", "extra": true}]}`,
			[]string{`{"os":"linux"}`, `{"os":"mac","extra":true}`},
		},
		{
			"numbers written differently are the same",
			`{"v": [1.0, 2], "exclude": [{"v": 1}]}`,
			[]string{`{"v":2}`},
		},
	}
	for _, c := range cases {
		got := expand(t, c.matrix)
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s:\n  %s\nwant\n  %s", c.name, strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
		}
	}
}

func TestExpandMatrixErrors(t *testing.T) {
	cases := map[string]string{
		`"text"`:                             "mapping",
		`{}`:                                 "at least one",
		`{"os": "linux"}`:                    "'os'",
		`{"os": []}`:                         "'os'",
		`{"os": ["a"], "include": {"a": 1}}`: "include",
		`{"os": ["a"], "include": ["x"]}`:    "include",
		`{"os": ["a"], "exclude": [{"node": 1}]}`: "'node'",
		`{"os": ["a"], "exclude": "x"}`:           "exclude",
		`{"os": ["a"], "exclude": [{"os": "a"}]}`: "no combinations",
	}
	for matrix, want := range cases {
		v, err := expr.ParseJSON(matrix)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ExpandMatrix(v)
		if err == nil {
			t.Errorf("%s: no error", matrix)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want it to mention %s", matrix, err, want)
		}
	}
}

func TestExpandMatrixLimit(t *testing.T) {
	var a, b []expr.Value
	for i := 0; i < 17; i++ {
		a = append(a, float64(i))
		b = append(b, float64(i))
	}
	m := expr.NewObject().Set("a", expr.NewArray(a...)).Set("b", expr.NewArray(b...))
	if _, err := ExpandMatrix(m); err == nil || !strings.Contains(err.Error(), "256") {
		t.Errorf("289 combinations: %v", err)
	}
}

func TestMatrixLabel(t *testing.T) {
	cases := map[string]string{
		`{"os": "linux", "node": 18}`:                          "linux, 18",
		`{"os": "linux", "flag": true, "none": null, "e": ""}`: "linux, true",
		`{"cfg": {"name": "a", "list": [1, 2]}, "x": "y"}`:     "a, 1, 2, y",
		`{}`: "",
	}
	for matrix, want := range cases {
		v, err := expr.ParseJSON(matrix)
		if err != nil {
			t.Fatal(err)
		}
		if got := MatrixLabel(v.(*expr.Object)); got != want {
			t.Errorf("MatrixLabel(%s) = %q, want %q", matrix, got, want)
		}
	}
}
