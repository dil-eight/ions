package expr

import (
	"strings"
	"testing"
)

func TestTemplate(t *testing.T) {
	cases := []struct {
		src  string
		want string // JSON
	}{
		{"", `""`},
		{"plain text", `"plain text"`},
		{"braces { } and $ { stay", `"braces { } and $ { stay"`},
		// One expression and nothing else keeps the type of its value.
		{"${{ matrix.node }}", "20"},
		{"${{ matrix.experimental }}", "true"},
		{"${{ github.event.null-value }}", "null"},
		{"${{github.event_name}}", `"push"`},
		// Anything around it makes a string.
		{" ${{ matrix.node }}", `" 20"`},
		{"node-${{ matrix.node }}-${{ matrix.os }}", `"node-20-macos-15"`},
		{"${{ matrix.node }}${{ matrix.node }}", `"2020"`},
		{"is ${{ github.event.null-value }}.", `"is ."`},
		{"{0} ${{ env.NAME }} {{x}}", `"{0} Runnir {{x}}"`},
		{"${{ github.event.commits }} and ${{ github.event }}", `"Array and Object"`},
		// A }} inside a string of the expression does not close it.
		{"${{ format('{0}}}', 'a') }}!", `"a}!"`},
		{"${{ '}}' }}", `"}}"`},
		{"${{ 'it''s }}' }} ok", `"it's }} ok"`},
	}
	ctx := testCtx(t)
	for _, c := range cases {
		tmpl, err := ParseTemplate(c.src)
		if err != nil {
			t.Errorf("ParseTemplate(%q): %v", c.src, err)
			continue
		}
		got, err := tmpl.Eval(ctx)
		if err != nil {
			t.Errorf("%q: %v", c.src, err)
			continue
		}
		if ToJSON(got) != c.want {
			t.Errorf("%q = %s, want %s", c.src, ToJSON(got), c.want)
		}
	}
}

func TestTemplateIsLiteral(t *testing.T) {
	for src, want := range map[string]bool{
		"":                true,
		"text":            true,
		"$ {{ x }}":       true,
		"${{ env.NAME }}": false,
		"a ${{ 1 }}":      false,
	} {
		tmpl, err := ParseTemplate(src)
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		if tmpl.IsLiteral() != want {
			t.Errorf("IsLiteral(%q) = %v, want %v", src, !want, want)
		}
	}
}

func TestTemplateString(t *testing.T) {
	tmpl, err := ParseTemplate("${{ matrix.node }}")
	if err != nil {
		t.Fatal(err)
	}
	got, err := tmpl.String(testCtx(t))
	if err != nil || got != "20" {
		t.Errorf("String = %q, %v", got, err)
	}
}

func TestTemplateErrors(t *testing.T) {
	cases := map[string]string{
		"${{ env.NAME":         "not closed",
		"a ${{ 'x }} b":        "not closed",
		"${{ }}":               "empty",
		"x ${{ 1 + 2 }}":       "Unexpected symbol: '+'",
		"${{ nope('x') }} end": "Unrecognized function: 'nope'",
	}
	for src, want := range cases {
		_, err := ParseTemplate(src)
		if err == nil {
			t.Errorf("ParseTemplate(%q): no error", src)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("ParseTemplate(%q): %v, want it to mention %q", src, err, want)
		}
	}
}

func TestTemplateErrorNamesTheExpression(t *testing.T) {
	_, err := ParseTemplate("x ${{ 1 + 2 }}")
	e, ok := err.(*Error)
	if !ok {
		t.Fatalf("error is %T", err)
	}
	if e.Expr != " 1 + 2 " {
		t.Errorf("Expr = %q", e.Expr)
	}
	if !strings.HasSuffix(e.Error(), "within expression:  1 + 2 ") {
		t.Errorf("Error() = %q", e.Error())
	}

	tmpl, err := ParseTemplate("v${{ nope.x }}")
	if err != nil {
		t.Fatal(err)
	}
	_, err = tmpl.Eval(testCtx(t))
	e, ok = err.(*Error)
	if !ok {
		t.Fatalf("error is %T: %v", err, err)
	}
	if e.Expr != "v${{ nope.x }}" {
		t.Errorf("Expr = %q", e.Expr)
	}
}

func TestCondition(t *testing.T) {
	cases := []struct {
		src    string
		status Status
		want   bool
	}{
		// No condition is success().
		{"", StatusSuccess, true},
		{"", StatusFailure, false},
		{"  ", StatusCancelled, false},
		// A condition that calls no status function gets success() && in front.
		{"true", StatusSuccess, true},
		{"true", StatusFailure, false},
		{"github.event_name == 'push'", StatusSuccess, true},
		{"github.event_name == 'push'", StatusFailure, false},
		{"github.event_name == 'pull_request'", StatusSuccess, false},
		{"${{ github.event_name == 'push' }}", StatusSuccess, true},
		{"${{ github.event_name == 'push' }}", StatusCancelled, false},
		{"env.EMPTY", StatusSuccess, false},
		{"env.NAME", StatusSuccess, true},
		// One that calls a status function is left alone.
		{"always()", StatusFailure, true},
		{"always()", StatusCancelled, true},
		{"failure()", StatusFailure, true},
		{"failure()", StatusSuccess, false},
		{"cancelled()", StatusCancelled, true},
		{"${{ failure() && env.NAME == 'Runnir' }}", StatusFailure, true},
		{"!cancelled()", StatusFailure, true},
		{"success() || failure()", StatusFailure, true},
		{"contains(fromJSON('[\"a\"]'), 'a') && always()", StatusFailure, true},
		// The well-known trap: text around ${{ }} makes a string, and a string
		// that is not empty is true.
		{"${{ github.event_name }} == 'nothing'", StatusSuccess, true},
		{"${{ github.event_name }} == 'nothing'", StatusFailure, false},
	}
	for _, c := range cases {
		cond, err := ParseCondition(c.src)
		if err != nil {
			t.Errorf("ParseCondition(%q): %v", c.src, err)
			continue
		}
		ctx := testCtx(t)
		ctx.Status = c.status
		got, err := cond.Holds(ctx)
		if err != nil {
			t.Errorf("%q: %v", c.src, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q with status %d = %v, want %v", c.src, c.status, got, c.want)
		}
	}
}

func TestConditionErrors(t *testing.T) {
	for _, src := range []string{"github.event ==", "${{ x", "nope()"} {
		if _, err := ParseCondition(src); err == nil {
			t.Errorf("ParseCondition(%q): no error", src)
		}
	}
}

func TestNamedValues(t *testing.T) {
	tmpl, err := ParseTemplate("${{ github.ref }} ${{ format('{0}', Matrix.os) || env['X'] }} ${{ github.sha }}")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(tmpl.NamedValues(), ",")
	if got != "github,Matrix,env" {
		t.Errorf("NamedValues = %s", got)
	}
}
