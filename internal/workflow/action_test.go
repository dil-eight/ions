package workflow

import (
	"strings"
	"testing"

	"github.com/dil-eight/ions/internal/expr"
)

func TestParseNodeAction(t *testing.T) {
	a, err := ParseAction("action.yml", []byte(`
name: Setup
description: x
inputs:
  version:
    description: v
    required: true
  token:
    default: ${{ github.token }}
  plain:
    default: yes
    deprecationMessage: use another
outputs:
  path:
    description: where
runs:
  using: node24
  main: dist/main.js
  post: dist/post.js
  post-if: success()
`))
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "Setup" || len(a.Inputs) != 3 || !a.Inputs[0].Required || a.Inputs[0].Default != nil {
		t.Errorf("inputs = %+v", a.Inputs)
	}
	if !a.Inputs[1].Default.IsExpression() || a.Inputs[2].Default.Raw != "yes" || a.Inputs[2].Deprecation != "use another" {
		t.Errorf("defaults = %+v %+v", a.Inputs[1].Default, a.Inputs[2])
	}
	r := a.Runs
	if !r.IsNode() || r.NodeVersion() != 24 || r.Main != "dist/main.js" || r.Pre != "" || r.Post != "dist/post.js" {
		t.Errorf("runs = %+v", r)
	}
	// The status of the job decides: after a failure pre-if holds, post-if
	// does not.
	failed := &expr.Context{Status: expr.StatusFailure}
	if ok, _ := r.PreIf.Holds(failed); !ok {
		t.Error("the default pre-if does not hold after a failure")
	}
	if ok, _ := r.PostIf.Holds(failed); ok {
		t.Error("post-if success() holds after a failure")
	}
	if len(a.Outputs) != 1 || a.Outputs[0].Name != "path" || a.Outputs[0].Value != nil {
		t.Errorf("outputs = %+v", a.Outputs)
	}
}

func TestParseCompositeAction(t *testing.T) {
	a, err := ParseAction("action.yaml", []byte(`
name: Both
inputs:
  who:
    default: world
outputs:
  greeting:
    description: g
    value: ${{ steps.say.outputs.text }}
runs:
  using: composite
  steps:
    - id: say
      shell: bash
      run: echo "text=hello ${{ inputs.who }}" >> "$GITHUB_OUTPUT"
    - uses: ./nested
      with:
        a: ${{ steps.say.outputs.text }}
`))
	if err != nil {
		t.Fatal(err)
	}
	r := a.Runs
	if r.Using != UsingComposite || len(r.Steps) != 2 || r.Steps[0].ID != "say" || r.Steps[1].Uses != "./nested" {
		t.Fatalf("runs = %+v", r)
	}
	if a.Outputs[0].Value == nil || !a.Outputs[0].Value.IsExpression() {
		t.Errorf("outputs = %+v", a.Outputs)
	}
}

func TestParseActionProblems(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"name: x\n", "Required property is missing: runs"},
		{"runs:\n  main: a.js\n", "Required property is missing: using"},
		{"runs:\n  using: node20\n", "Required property is missing: main"},
		{"runs:\n  using: docker\n", "Required property is missing: image"},
		{"runs:\n  using: python\n", "not one of node12"},
		{"runs:\n  using: composite\n", "Required property is missing: steps"},
		{"runs:\n  using: composite\n  steps:\n    - run: echo\n", "Required property is missing: shell"},
		{"runs:\n  using: composite\n  steps:\n    - run: echo ${{ nope.x }}\n      shell: bash\n", "Unrecognized named-value: 'nope'"},
	} {
		_, err := ParseAction("action.yml", []byte(c.src))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: err = %v, want %q", c.src, err, c.want)
		}
	}
}
