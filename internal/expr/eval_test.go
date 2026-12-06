package expr

import (
	"math"
	"strings"
	"testing"
)

// testContext is what the expressions in these tests can read.
const testContext = `{
  "github": {
    "event_name": "push",
    "ref": "refs/heads/main",
    "event": {
      "commits": [
        {"id": "c1", "author": {"name": "Ann"}, "files": ["a.go", "b.go"]},
        {"id": "c2", "author": {"name": "Bo"}, "files": ["c.md"]},
        {"id": "c3"}
      ],
      "labels": {"first": {"name": "bug"}, "second": {"name": "docs"}},
      "number": 7,
      "draft": false,
      "null-value": null,
      "body": ""
    }
  },
  "env": {"NAME": "Runnir", "EMPTY": "", "COUNT": "3"},
  "matrix": {"os": "macos-15", "node": 20, "experimental": true},
  "steps": {"build": {"outputs": {"json": "{\"a\": [1, 2], \"b\": {\"c\": \"d\"}}"}, "outcome": "success"}},
  "list": ["one", "Two", 3, true, null]
}`

func testCtx(t *testing.T) *Context {
	t.Helper()
	v, err := ParseJSON(testContext)
	if err != nil {
		t.Fatal(err)
	}
	return &Context{Named: v.(*Object)}
}

// same reports whether two values print as the same JSON.
func same(a, b Value) bool {
	return ToJSON(a) == ToJSON(b)
}

func TestEval(t *testing.T) {
	cases := []struct {
		src  string
		want string // JSON
	}{
		// Literals.
		{"null", "null"},
		{"true", "true"},
		{"false", "false"},
		{"711", "711"},
		{"-9.2", "-9.2"},
		{"0xff", "255"},
		{"-2.99e-2", "-0.0299"},
		{".5", "0.5"},
		{"'Mona the Octocat'", `"Mona the Octocat"`},
		{"'It''s open source!'", `"It's open source!"`},
		{"''", `""`},
		{"  ( 'x' )  ", `"x"`},

		// Reading the context.
		{"github.event_name", `"push"`},
		{"GITHUB.Event_Name", `"push"`},
		{"github['event_name']", `"push"`},
		{"github.event.number", "7"},
		{"github.event.commits[0].id", `"c1"`},
		{"github.event.commits[1].author.name", `"Bo"`},
		{"github.event.commits[3]", "null"},
		{"github.event.commits[-1]", "null"},
		{"github.event.commits['1'].id", `"c2"`},
		{"github.event.commits[1.9].id", `"c2"`},
		{"github.event.missing", "null"},
		{"github.event.missing.deeper.still", "null"},
		{"github.event_name.length", "null"},
		{"github.event['null-value']", "null"},
		{"github.event.null-value", "null"},
		{"env.NAME", `"Runnir"`},
		{"env['na' ]", "null"},
		{"matrix.node", "20"},
		{"list[env.COUNT]", "true"},

		// Object filters.
		{"github.event.commits.*.id", `["c1", "c2", "c3"]`},
		{"github.event.commits.*.author.name", `["Ann", "Bo"]`},
		{"github.event.commits.*.files.*", `["a.go", "b.go", "c.md"]`},
		{"github.event.commits.*.files[0]", `["a.go", "c.md"]`},
		{"github.event.labels.*.name", `["bug", "docs"]`},
		{"github.event.commits[*].id", `["c1", "c2", "c3"]`},
		{"github.event_name.*", "[]"},

		// Not.
		{"!true", "false"},
		{"!null", "true"},
		{"!''", "true"},
		{"!'a'", "false"},
		{"!!github.event.commits", "true"},
		{"!0", "true"},

		// Equality is loose and ignores case in strings.
		{"1 == 1", "true"},
		{"'abc' == 'ABC'", "true"},
		{"'abc' != 'ABD'", "true"},
		{"1 == '1'", "true"},
		{"'1.0' == 1", "true"},
		{"true == 1", "true"},
		{"true == '1'", "true"},
		{"false == ''", "true"},
		{"null == 0", "true"},
		{"null == ''", "true"},
		{"null == false", "true"},
		{"null == null", "true"},
		{"'a' == 1", "false"},
		{"'a' != 1", "true"},
		{"github.event.missing == ''", "true"},
		{"github.event.draft == false", "true"},
		{"github.event.commits == github.event.commits", "true"},
		{"github.event.commits == github.event.labels", "false"},
		{"github.event.commits.*.id == github.event.commits.*.id", "false"},
		{"github.event.commits == null", "false"},
		{"github.event.commits != null", "true"},
		{"matrix.os == 'macOS-15'", "true"},

		// Ordering.
		{"1 < 2", "true"},
		{"2 <= 2", "true"},
		{"3 > 2", "true"},
		{"2 >= 3", "false"},
		{"'a' < 'B'", "true"},
		{"'B' > 'a'", "true"},
		{"'a' >= 'A'", "true"},
		{"'10' > 9", "true"},
		{"'abc' > 1", "false"},
		{"'abc' < 1", "false"},
		{"'abc' >= 1", "false"},
		{"true > false", "true"},
		{"null >= null", "true"},
		{"null < 1", "true"},
		{"github.event.commits > 0", "false"},
		{"github.event.commits <= 0", "false"},

		// Precedence: !, then < <= > >=, then == !=, then &&, then ||.
		{"1 < 2 == true", "true"},
		{"!true == false", "true"},
		{"true || false && false", "true"},
		{"(true || false) && false", "false"},
		{"false && true || true", "true"},
		{"1 == 1 && 2 == 2", "true"},
		{"!(1 == 2)", "true"},

		// && and || give back one of their operands.
		{"'a' && 'b'", `"b"`},
		{"'' && 'b'", `""`},
		{"0 && 'b'", "0"},
		{"null || 'fallback'", `"fallback"`},
		{"'first' || 'second'", `"first"`},
		{"github.event.body || 'no body'", `"no body"`},
		{"false || 0", "0"},
		{"matrix.experimental && 'yes' || 'no'", `"yes"`},
		{"github.event.draft && 'yes' || 'no'", `"no"`},
		// The right side is not evaluated when the left decides.
		{"true || fromJSON('not json')", "true"},
		{"false && fromJSON('not json')", "false"},

		// contains
		{"contains('Hello world', 'llo')", "true"},
		{"contains('Hello world', 'LLO')", "true"},
		{"contains('Hello world', 'bye')", "false"},
		{"contains(github.ref, 'heads')", "true"},
		{"contains('abc123', 123)", "true"},
		{"contains(list, 'two')", "true"},
		{"contains(list, 'three')", "false"},
		{"contains(list, 3)", "true"},
		{"contains(list, '3')", "true"},
		{"contains(list, null)", "true"},
		{"contains(github.event.commits.*.id, 'C2')", "true"},
		{"contains(fromJSON('[\"push\", \"pull_request\"]'), github.event_name)", "true"},
		{"contains(null, 'a')", "false"},
		{"contains(null, '')", "true"},
		{"contains('abc', list)", "false"},
		{"contains(github.event, 'commits')", "false"},

		// startsWith and endsWith
		{"startsWith('Hello world', 'he')", "true"},
		{"startsWith('Hello world', 'world')", "false"},
		{"startsWith(github.ref, 'refs/heads/')", "true"},
		{"startsWith(123, 12)", "true"},
		{"startsWith(list, 'one')", "false"},
		{"startsWith('abc', '')", "true"},
		{"endsWith('Hello world', 'LD')", "true"},
		{"endsWith('Hello world', 'Hello')", "false"},
		{"endsWith(github.ref, '/main')", "true"},
		{"endsWith('abc', list)", "false"},

		// format
		{"format('Hello {0} {1} {2}', 'Mona', 'the', 'Octocat')", `"Hello Mona the Octocat"`},
		{"format('{{Hello {0} {1} {2}!}}', 'Mona', 'the', 'Octocat')", `"{Hello Mona the Octocat!}"`},
		{"format('{0}{0}', 'ab')", `"abab"`},
		{"format('{1}-{0}', 1, true)", `"true-1"`},
		{"format('no arguments')", `"no arguments"`},
		{"format('{0}', null)", `""`},
		{"format('{0}', list)", `"Array"`},
		{"format('{0}', github.event)", `"Object"`},
		{"format('unused', 'x')", `"unused"`},

		// join
		{"join(github.event.labels.*.name, ', ')", `"bug, docs"`},
		{"join(github.event.labels.*.name)", `"bug,docs"`},
		{"join(list, '-')", `"one-Two-3-true-"`},
		{"join('single', '-')", `"single"`},
		{"join(github.event, '-')", `""`},
		{"join(fromJSON('[]'))", `""`},
		{"join(fromJSON('[[1], \"a\"]'), '+')", `"Array+a"`},
		{"join(list, list)", `"one,Two,3,true,"`},

		// toJSON and fromJSON
		{"toJSON(github.event.labels)", `"{\n  \"first\": {\n    \"name\": \"bug\"\n  },\n  \"second\": {\n    \"name\": \"docs\"\n  }\n}"`},
		{"toJSON('a')", `"\"a\""`},
		{"toJSON(null)", `"null"`},
		{"toJSON(12)", `"12"`},
		{"fromJSON(steps.build.outputs.json).a[1]", "2"},
		{"fromJSON(steps.build.outputs.json).b.c", `"d"`},
		{"fromJSON('true')", "true"},
		{"fromJSON('1.5') == 1.5", "true"},
		{"fromJSON(toJSON(github.event.commits))[0].id", `"c1"`},
		{"FROMJSON('[1,2]')[1]", "2"},
	}
	for _, c := range cases {
		want, err := ParseJSON(c.want)
		if err != nil {
			t.Fatalf("%s: bad expectation %s: %v", c.src, c.want, err)
		}
		got, err := EvalString(c.src, testCtx(t))
		if err != nil {
			t.Errorf("%s: unexpected error: %v", c.src, err)
			continue
		}
		if !same(got, want) {
			t.Errorf("%s = %s, want %s", c.src, ToJSON(got), ToJSON(want))
		}
	}
}

func TestEvalNaNAndInfinity(t *testing.T) {
	got, err := EvalString("NaN", testCtx(t))
	if err != nil || !math.IsNaN(got.(float64)) {
		t.Errorf("NaN = %v, %v", got, err)
	}
	got, err = EvalString("Infinity", testCtx(t))
	if err != nil || !math.IsInf(got.(float64), 1) {
		t.Errorf("Infinity = %v, %v", got, err)
	}
	for _, src := range []string{"NaN == NaN", "NaN < 1", "NaN > 1", "NaN >= NaN", "'x' == NaN"} {
		got, err := EvalString(src, testCtx(t))
		if err != nil || got != false {
			t.Errorf("%s = %v, %v; want false", src, got, err)
		}
	}
	if got, err := EvalString("NaN != NaN", testCtx(t)); err != nil || got != true {
		t.Errorf("NaN != NaN = %v, %v; want true", got, err)
	}
}

func TestStatusFunctions(t *testing.T) {
	cases := []struct {
		status Status
		src    string
		want   bool
	}{
		{StatusSuccess, "success()", true},
		{StatusSuccess, "failure()", false},
		{StatusSuccess, "cancelled()", false},
		{StatusSuccess, "always()", true},
		{StatusFailure, "success()", false},
		{StatusFailure, "failure()", true},
		{StatusFailure, "cancelled()", false},
		{StatusFailure, "always()", true},
		{StatusCancelled, "success()", false},
		{StatusCancelled, "failure()", false},
		{StatusCancelled, "cancelled()", true},
		{StatusCancelled, "always()", true},
		{StatusSkipped, "success()", false},
		{StatusSkipped, "failure()", false},
		{StatusSkipped, "cancelled()", false},
		{StatusSkipped, "always()", true},
		{StatusFailure, "!cancelled()", true},
		{StatusFailure, "Failure() && github.event_name == 'push'", true},
	}
	for _, c := range cases {
		ctx := testCtx(t)
		ctx.Status = c.status
		got, err := EvalString(c.src, ctx)
		if err != nil || got != c.want {
			t.Errorf("status %d: %s = %v, %v; want %v", c.status, c.src, got, err, c.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		src  string
		want string // part of the message
	}{
		{"", "empty"},
		{"   ", "empty"},
		{"1 +", "Unexpected symbol: '+'"},
		{"\"double\"", "Unexpected symbol: '\"'"},
		{"'open", "not closed"},
		{"a b", "Unexpected symbol: 'b'"},
		{"(1", "missing ')'"},
		{"1)", "Unexpected symbol: ')'"},
		{"a[1", "missing ']'"},
		{"a.", "end of the expression"},
		{"a..b", "Unexpected symbol: '.'"},
		{"a.[1]", "Unexpected symbol: '['"},
		{"== 1", "Unexpected symbol: '=='"},
		{"1 ==", "end of the expression"},
		{"1 = 1", "Unexpected symbol: '='"},
		{"a & b", "Unexpected symbol: '&'"},
		{"a | b", "Unexpected symbol: '|'"},
		{"!", "end of the expression"},
		{"nope()", "Unrecognized function: 'nope'"},
		{"contains('a')", "Too few parameters supplied: 'contains'"},
		{"contains('a', 'b', 'c')", "Too many parameters supplied: 'contains'"},
		{"success(1)", "Too many parameters supplied: 'success'"},
		{"format()", "Too few parameters supplied: 'format'"},
		{"toJSON(1,)", "Unexpected symbol: ')'"},
		{"toJSON(,1)", "Unexpected symbol: ','"},
		{"1e", "Unexpected symbol: '1e'"},
		{"1.2.3", "Unexpected symbol: '1.2.3'"},
		{"True", ""},
		{"a.*b", "Unexpected symbol: 'b'"},
		{"$x", "Unexpected symbol: '$'"},
		{strings.Repeat("(", 60) + "1" + strings.Repeat(")", 60), "depth"},
		{"'" + strings.Repeat("a", 21000) + "'", "length"},
	}
	for _, c := range cases {
		_, err := Parse(c.src)
		if c.src == "True" {
			// A name, not a keyword: keywords are lower case. It parses and
			// fails when evaluated, as any unknown name does.
			if err != nil {
				t.Errorf("Parse(True) failed: %v", err)
			}
			continue
		}
		if err == nil {
			t.Errorf("Parse(%.40q) gave no error", c.src)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("Parse(%.40q) error = %q, want it to contain %q", c.src, err, c.want)
		}
	}
}

func TestEvalErrors(t *testing.T) {
	cases := []struct {
		src  string
		want string
	}{
		{"nope", "Unrecognized named-value: 'nope'"},
		{"True", "Unrecognized named-value: 'True'"},
		{"nope.a.b == 1", "Unrecognized named-value: 'nope'"},
		{"fromJSON('{')", "fromJSON"},
		{"fromJSON('')", "fromJSON"},
		{"fromJSON(github.event.missing)", "fromJSON"},
		{"format('{0} {1}', 'a')", "references more arguments than were supplied"},
		{"format('{0', 'a')", "format string is invalid"},
		{"format('}', 'a')", "format string is invalid"},
		{"format('{a}', 'a')", "format string is invalid"},
		{"format('{}', 'a')", "format string is invalid"},
	}
	for _, c := range cases {
		_, err := EvalString(c.src, testCtx(t))
		if err == nil {
			t.Errorf("%s gave no error", c.src)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s error = %q, want it to contain %q", c.src, err, c.want)
		}
	}
}

func TestErrorsCarryThePosition(t *testing.T) {
	_, err := Parse("github.event ==  ?")
	e, ok := err.(*Error)
	if !ok {
		t.Fatalf("got %T, want *Error", err)
	}
	if e.Pos != 17 {
		t.Errorf("Pos = %d, want 17", e.Pos)
	}
}

func TestUsesStatusFunction(t *testing.T) {
	cases := map[string]bool{
		"success()":                         true,
		"always() && github.ref == 'x'":     true,
		"!cancelled()":                      true,
		"contains(github.ref, failure())":   true,
		"github.event.commits[always()]":    true,
		"github.ref == 'refs/heads/main'":   false,
		"contains(github.ref, 'success()')": false,
		"format('{0}', 'failure')":          false,
	}
	for src, want := range cases {
		n, err := Parse(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if got := UsesStatusFunction(n); got != want {
			t.Errorf("UsesStatusFunction(%s) = %v, want %v", src, got, want)
		}
	}
}
