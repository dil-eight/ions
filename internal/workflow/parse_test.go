package workflow

import (
	"strings"
	"testing"

	"github.com/dil-eight/ions/internal/expr"
)

const full = `name: CI
run-name: Build ${{ github.ref }}
on:
  push:
    branches: [main]
  workflow_dispatch:
    inputs:
      level:
        description: How loud
        type: choice
        options: [quiet, loud]
        default: quiet
      dry:
        type: boolean
        required: true
      count:
        type: number
        default: 3
permissions:
  contents: read
concurrency:
  group: ci-${{ github.ref }}
  cancel-in-progress: true
env:
  ROOT: ${{ github.workspace }}
  VERSION: 1.10
  FLAG: true
defaults:
  run:
    shell: bash
    working-directory: core
jobs:
  build:
    name: Build on ${{ matrix.os }}
    runs-on: ${{ matrix.os }}
    strategy:
      fail-fast: false
      max-parallel: 2
      matrix:
        os: [ubuntu-latest, macos-latest]
        go: [1.26, 1.27]
        include:
          - os: ubuntu-latest
            experimental: true
    env:
      GOFLAGS: -mod=mod
    outputs:
      version: ${{ steps.ver.outputs.version }}
      second: two
    timeout-minutes: 30
    continue-on-error: ${{ matrix.experimental == true }}
    steps:
      - id: ver
        name: Version
        run: echo "version=1" >> "$GITHUB_OUTPUT"
      - run: |
          go test ./...
          echo done
        shell: bash
        working-directory: ${{ env.ROOT }}
        env:
          KEY: ${{ hashFiles('**/go.sum') }}
        if: success() && matrix.go != 1.26
        timeout-minutes: 5
        continue-on-error: true
  test:
    needs: build
    if: ${{ needs.build.result == 'success' }}
    runs-on: [self-hosted, macOS]
    defaults:
      run:
        shell: sh
    steps:
      - run: echo ${{ needs.build.outputs.version }}
  deploy:
    needs: [build, test]
    if: always()
    runs-on: ubuntu-latest
    steps:
      - run: "true"
`

func mustParse(t *testing.T, src string) *Workflow {
	t.Helper()
	w, err := Parse("ci.yml", []byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return w
}

func text(t *testing.T, n *Node) string {
	t.Helper()
	if n == nil {
		t.Fatal("node is nil")
	}
	s, err := n.Text(&expr.Context{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParse(t *testing.T) {
	w := mustParse(t, full)

	if w.Path != "ci.yml" || w.Name != "CI" {
		t.Errorf("Path, Name = %q, %q", w.Path, w.Name)
	}
	if got := strings.Join(w.Events, ","); got != "push,workflow_dispatch" {
		t.Errorf("Events = %s", got)
	}
	if !w.RunName.IsExpression() {
		t.Error("run-name is not an expression")
	}
	if got := text(t, w.Defaults.Shell); got != "bash" {
		t.Errorf("default shell = %q", got)
	}
	if got := text(t, w.Defaults.WorkingDirectory); got != "core" {
		t.Errorf("default working directory = %q", got)
	}

	// Scalars keep their type, and turn into text as the runner does it.
	if got := text(t, w.Env.Get("VERSION")); got != "1.1" {
		t.Errorf("VERSION = %q", got)
	}
	if got := text(t, w.Env.Get("FLAG")); got != "true" {
		t.Errorf("FLAG = %q", got)
	}
	if w.Env.Entries[0].Key != "ROOT" || w.Env.Entries[2].Key != "FLAG" {
		t.Errorf("env keys out of order: %+v", w.Env.Entries)
	}

	if len(w.Inputs) != 3 {
		t.Fatalf("Inputs = %+v", w.Inputs)
	}
	level, dry, count := w.Inputs[0], w.Inputs[1], w.Inputs[2]
	if level.Name != "level" || level.Type != "choice" || strings.Join(level.Options, ",") != "quiet,loud" || text(t, level.Default) != "quiet" || level.Description != "How loud" {
		t.Errorf("level = %+v", level)
	}
	if dry.Type != "boolean" || !dry.Required || dry.Default != nil {
		t.Errorf("dry = %+v", dry)
	}
	if count.Type != "number" || count.Default.Literal != 3.0 {
		t.Errorf("count = %+v", count)
	}

	if len(w.Jobs) != 3 || w.Jobs[0].ID != "build" || w.Jobs[1].ID != "test" || w.Jobs[2].ID != "deploy" {
		t.Fatalf("Jobs = %+v", w.Jobs)
	}
	build, test, deploy := w.Jobs[0], w.Jobs[1], w.Jobs[2]
	if w.Job("test") != test || w.Job("nope") != nil {
		t.Error("Job lookup")
	}

	if build.Line != 33 {
		t.Errorf("build.Line = %d", build.Line)
	}
	if !build.Name.IsExpression() || !build.RunsOn.IsExpression() {
		t.Error("build name and runs-on are not expressions")
	}
	if build.Strategy.Matrix == nil || build.Strategy.Matrix.Kind != Mapping || len(build.Strategy.Matrix.Entries) != 3 {
		t.Errorf("matrix = %+v", build.Strategy.Matrix)
	}
	if build.Strategy.FailFast.Literal != false || build.Strategy.MaxParallel.Literal != 2.0 {
		t.Errorf("strategy = %+v", build.Strategy)
	}
	if got := build.Strategy.Matrix.Get("go").Items[0].Literal; got != 1.26 {
		t.Errorf("matrix.go[0] = %v", got)
	}
	if len(build.Outputs) != 2 || build.Outputs[0].Name != "version" || build.Outputs[1].Name != "second" || text(t, build.Outputs[1].Value) != "two" {
		t.Errorf("outputs = %+v", build.Outputs)
	}
	if build.TimeoutMinutes.Literal != 30.0 || !build.ContinueOnError.IsExpression() {
		t.Errorf("timeout, continue-on-error = %+v, %+v", build.TimeoutMinutes, build.ContinueOnError)
	}
	if len(build.Needs) != 0 || len(build.Unsupported) != 0 {
		t.Errorf("build needs, unsupported = %v, %v", build.Needs, build.Unsupported)
	}
	if ok, err := build.If.Holds(&expr.Context{}); err != nil || !ok {
		t.Errorf("a job without if: %v, %v", ok, err)
	}

	if len(build.Steps) != 2 {
		t.Fatalf("steps = %+v", build.Steps)
	}
	first, second := build.Steps[0], build.Steps[1]
	if first.Index != 0 || first.ID != "ver" || text(t, first.Name) != "Version" || text(t, first.Run) != `echo "version=1" >> "$GITHUB_OUTPUT"` || first.Line != 53 {
		t.Errorf("first step = %+v", first)
	}
	if second.Index != 1 || text(t, second.Run) != "go test ./...\necho done\n" || text(t, second.Shell) != "bash" {
		t.Errorf("second step = %+v", second)
	}
	if !second.WorkingDirectory.IsExpression() || !second.Env.Get("KEY").IsExpression() {
		t.Error("second step: working-directory and env are not expressions")
	}
	if second.TimeoutMinutes.Literal != 5.0 || second.ContinueOnError.Literal != true {
		t.Errorf("second step timeout, continue-on-error = %+v, %+v", second.TimeoutMinutes, second.ContinueOnError)
	}
	if second.If.Src != "success() && matrix.go != 1.26" {
		t.Errorf("second step if = %q", second.If.Src)
	}

	if strings.Join(test.Needs, ",") != "build" || strings.Join(deploy.Needs, ",") != "build,test" {
		t.Errorf("needs = %v, %v", test.Needs, deploy.Needs)
	}
	if test.RunsOn.Kind != Sequence || len(test.RunsOn.Items) != 2 {
		t.Errorf("test runs-on = %+v", test.RunsOn)
	}
	if text(t, test.Defaults.Shell) != "sh" {
		t.Error("test default shell")
	}
	if ok, err := deploy.If.Holds(&expr.Context{Status: expr.StatusFailure}); err != nil || !ok {
		t.Errorf("deploy if: %v, %v", ok, err)
	}
}

func TestParseOnForms(t *testing.T) {
	jobs := "\njobs:\n  a:\n    runs-on: x\n    steps:\n      - run: echo\n"
	for src, want := range map[string]string{
		"on: push":                 "push",
		"on: [push, pull_request]": "push,pull_request",
		"on:\n  pull_request:\n  schedule:\n    - cron: '0 0 * * *'": "pull_request,schedule",
		"\"on\": push": "push",
	} {
		w := mustParse(t, src+jobs)
		if got := strings.Join(w.Events, ","); got != want {
			t.Errorf("%q: Events = %s, want %s", src, got, want)
		}
	}
}

func TestParseAnchors(t *testing.T) {
	w := mustParse(t, `on: push
jobs:
  a:
    runs-on: x
    env: &shared
      A: 1
    steps: &steps
      - run: echo one
  b:
    runs-on: x
    env: *shared
    steps: *steps
`)
	b := w.Job("b")
	if text(t, b.Env.Get("A")) != "1" || len(b.Steps) != 1 || text(t, b.Steps[0].Run) != "echo one" {
		t.Errorf("job b = %+v", b)
	}
}

func TestParseContainers(t *testing.T) {
	w := mustParse(t, `on: push
jobs:
  call:
    uses: ./.github/workflows/other.yml
    with:
      a: b
    secrets: inherit
  boxed:
    runs-on: ubuntu-latest
    container: node:22
    services:
      db:
        image: postgres
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
      - run: echo
      - uses: ./local
`)
	call, boxed := w.Job("call"), w.Job("boxed")
	if len(call.Unsupported) != 0 || call.Uses != "./.github/workflows/other.yml" || call.UsesLine != 4 ||
		!call.InheritSecrets || text(t, call.With.Get("a")) != "b" {
		t.Errorf("call = %+v", call)
	}
	if len(boxed.Unsupported) != 0 {
		t.Errorf("unsupported = %+v", boxed.Unsupported)
	}
	if boxed.Container == nil || boxed.Container.Raw != "node:22" {
		t.Errorf("container = %+v", boxed.Container)
	}
	if len(boxed.Services) != 1 || boxed.Services[0].ID != "db" || boxed.Services[0].Line != 12 ||
		text(t, boxed.Services[0].Spec.Get("image")) != "postgres" {
		t.Errorf("services = %+v", boxed.Services)
	}
	if boxed.Steps[0].Uses != "actions/checkout@v7" || boxed.Steps[0].Run != nil || boxed.Steps[0].With.Get("fetch-depth").Literal != 0.0 {
		t.Errorf("uses step = %+v", boxed.Steps[0])
	}
}

func TestParseProblems(t *testing.T) {
	head := "on: push\njobs:\n"
	cases := []struct {
		name, src, want string
	}{
		{"not YAML", "on: push\njobs:\n  a: [1\n  b: 2\n", "1: yaml: did not find expected"},
		{"empty", "", "empty"},
		{"a list", "- a\n", "A mapping was expected"},
		{"no on", "jobs:\n  a:\n    runs-on: x\n    steps:\n      - run: echo\n", "Required property is missing: on"},
		{"no jobs", "on: push\n", "Required property is missing: jobs"},
		{"empty jobs", "on: push\njobs: {}\n", "at least one job"},
		{"unknown top key", "on: push\nfoo: 1\njobs:\n  a:\n    runs-on: x\n    steps:\n      - run: echo\n", "ci.yml:2:1: Unexpected value 'foo'"},
		{"unknown job key", head + "  a:\n    runs-on: x\n    stepz: []\n    steps:\n      - run: echo\n", "ci.yml:5:5: Unexpected value 'stepz'"},
		{"text for a boolean", head + "  a:\n    runs-on: x\n    continue-on-error: ${{ 'true' }}\n    steps:\n      - run: echo\n", "ci.yml:5:24: Unexpected value 'true'"},
		{"text for a number", head + "  a:\n    runs-on: x\n    steps:\n      - run: echo\n        timeout-minutes: ${{ '1' }}\n", "Unexpected value '1'"},
		{"unknown step key", head + "  a:\n    runs-on: x\n    steps:\n      - run: echo\n        nope: 1\n", "Unexpected value 'nope'"},
		{"duplicate key", head + "  a:\n    runs-on: x\n    runs-on: y\n    steps:\n      - run: echo\n", "'runs-on' is already defined"},
		{"bad job id", head + "  1a:\n    runs-on: x\n    steps:\n      - run: echo\n", "The identifier '1a' is invalid"},
		{"no runs-on", head + "  a:\n    steps:\n      - run: echo\n", "Required property is missing: runs-on"},
		{"no steps", head + "  a:\n    runs-on: x\n", "Required property is missing: steps"},
		{"empty steps", head + "  a:\n    runs-on: x\n    steps: []\n", "at least one step"},
		{"run and uses", head + "  a:\n    runs-on: x\n    steps:\n      - run: echo\n        uses: a/b@v1\n", "both 'run' and 'uses'"},
		{"neither run nor uses", head + "  a:\n    runs-on: x\n    steps:\n      - name: x\n", "'run' or 'uses'"},
		{"duplicate step id", head + "  a:\n    runs-on: x\n    steps:\n      - id: s\n        run: echo\n      - id: s\n        run: echo\n", "The identifier 's' may not be used more than once"},
		{"unknown need", head + "  a:\n    needs: b\n    runs-on: x\n    steps:\n      - run: echo\n", "Job 'a' depends on unknown job 'b'"},
		{"cycle", head + "  a:\n    needs: b\n    runs-on: x\n    steps:\n      - run: echo\n  b:\n    needs: [a]\n    runs-on: x\n    steps:\n      - run: echo\n", "cycle"},
		{"bad expression", head + "  a:\n    runs-on: x\n    steps:\n      - run: echo ${{ 1 + }}\n", "ci.yml:6:14: Unexpected symbol: '+'"},
		{"bad condition", head + "  a:\n    if: github.ref ==\n    runs-on: x\n    steps:\n      - run: echo\n", "ci.yml:4:9: Unexpected end of the expression"},
		{"matrix in a job if", head + "  a:\n    if: matrix.os == 'x'\n    runs-on: x\n    steps:\n      - run: echo\n", "Unrecognized named-value: 'matrix'"},
		{"secrets in a step if", head + "  a:\n    runs-on: x\n    steps:\n      - run: echo\n        if: secrets.TOKEN != ''\n", "Unrecognized named-value: 'secrets'"},
		{"steps in runs-on", head + "  a:\n    runs-on: ${{ steps.x.outputs.y }}\n    steps:\n      - run: echo\n", "Unrecognized named-value: 'steps'"},
		{"unknown name", head + "  a:\n    runs-on: x\n    steps:\n      - run: echo ${{ nope.x }}\n", "Unrecognized named-value: 'nope'"},
		{"status function outside if", head + "  a:\n    runs-on: x\n    steps:\n      - run: echo ${{ success() }}\n", "Unrecognized function: 'success'"},
		{"hashFiles outside steps", head + "  a:\n    runs-on: ${{ hashFiles('x') }}\n    steps:\n      - run: echo\n", "Unrecognized function: 'hashFiles'"},
		{"timeout not a number", head + "  a:\n    runs-on: x\n    timeout-minutes: soon\n    steps:\n      - run: echo\n", "A number was expected"},
		{"continue-on-error not a boolean", head + "  a:\n    runs-on: x\n    continue-on-error: 3\n    steps:\n      - run: echo\n", "A boolean was expected"},
		{"needs not a list of strings", head + "  a:\n    needs: {b: c}\n    runs-on: x\n    steps:\n      - run: echo\n", "A sequence was expected"},
		{"matrix is a list", head + "  a:\n    runs-on: x\n    strategy:\n      matrix: [1, 2]\n    steps:\n      - run: echo\n", "A mapping was expected"},
		{"matrix key is not a list", head + "  a:\n    runs-on: x\n    strategy:\n      matrix:\n        os: linux\n    steps:\n      - run: echo\n", "A sequence was expected"},
		{"run is a mapping", head + "  a:\n    runs-on: x\n    steps:\n      - run: {a: b}\n", "A string was expected"},
		{"input type", "on:\n  workflow_dispatch:\n    inputs:\n      a:\n        type: date\njobs:\n  a:\n    runs-on: x\n    steps:\n      - run: echo\n", "Unexpected value 'date'"},
	}
	for _, c := range cases {
		_, err := Parse("ci.yml", []byte(c.src))
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		if _, ok := err.(*Error); !ok {
			t.Errorf("%s: error is %T", c.name, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s:\n  %v\nwant it to mention\n  %s", c.name, err, c.want)
		}
	}
}

func TestParseReportsEveryProblem(t *testing.T) {
	_, err := Parse("ci.yml", []byte("on: push\nfoo: 1\njobs:\n  a:\n    steps:\n      - run: echo ${{ nope }}\n"))
	e, ok := err.(*Error)
	if !ok {
		t.Fatalf("error is %T: %v", err, err)
	}
	if len(e.Problems) != 3 {
		t.Errorf("problems = %+v", e.Problems)
	}
	for i := 1; i < len(e.Problems); i++ {
		if e.Problems[i].Line < e.Problems[i-1].Line {
			t.Errorf("problems are not in file order: %+v", e.Problems)
		}
	}
}

func TestNodeEval(t *testing.T) {
	w := mustParse(t, `on: push
jobs:
  a:
    runs-on: x
    strategy:
      matrix:
        os: [linux, "${{ github.event_name }}"]
        include: >-
          ${{ fromJSON('[{"os": "mac", "n": 1}]') }}
    steps:
      - run: echo
`)
	named := expr.NewObject().Set("github", expr.NewObject().Set("event_name", "push"))
	v, err := w.Jobs[0].Strategy.Matrix.Eval(&expr.Context{Named: named})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"os":["linux","push"],"include":[{"os":"mac","n":1}]}`
	got := strings.NewReplacer(" ", "", "\n", "").Replace(expr.ToJSON(v))
	if got != want {
		t.Errorf("matrix = %s, want %s", got, want)
	}

	if _, err := w.Jobs[0].Strategy.Matrix.Eval(&expr.Context{}); err == nil || !strings.Contains(err.Error(), "line 7") {
		t.Errorf("an error of evaluation does not name the line: %v", err)
	}
}

func TestParseWorkflowCall(t *testing.T) {
	w := mustParse(t, `on:
  workflow_call:
    inputs:
      who:
        type: string
        default: world
      count:
        type: number
        required: true
    outputs:
      result:
        value: ${{ jobs.build.outputs.value }}
    secrets:
      token:
        required: true
jobs:
  build:
    runs-on: ubuntu-latest
    outputs:
      value: ${{ steps.s.outputs.value }}
    steps:
      - id: s
        run: echo "value=${{ inputs.who }}" >> "$GITHUB_OUTPUT"
  call:
    needs: build
    uses: o/r/.github/workflows/x.yml@v1
    with:
      a: ${{ needs.build.outputs.value }}
    secrets:
      token: ${{ secrets.TOKEN }}
`)
	if w.Call == nil || len(w.Call.Inputs) != 2 || w.Call.Inputs[1].Type != "number" || !w.Call.Inputs[1].Required {
		t.Fatalf("call = %+v", w.Call)
	}
	if len(w.Call.Outputs) != 1 || w.Call.Outputs[0].Name != "result" || w.Call.Outputs[0].Value == nil {
		t.Errorf("outputs = %+v", w.Call.Outputs)
	}
	if len(w.Call.Secrets) != 1 || w.Call.Secrets[0].Name != "token" || !w.Call.Secrets[0].Required {
		t.Errorf("secrets = %+v", w.Call.Secrets)
	}
	call := w.Job("call")
	if call.Uses != "o/r/.github/workflows/x.yml@v1" || call.Secrets == nil || call.InheritSecrets || call.With == nil {
		t.Errorf("job = %+v", call)
	}
	if w.Inputs != nil {
		t.Errorf("a call has no dispatch inputs: %+v", w.Inputs)
	}
}

func TestConcurrencyKeys(t *testing.T) {
	for src, want := range map[string]string{
		"concurrency: a": "",
		"concurrency:\n  group: a\n  cancel-in-progress: true": "",
		"concurrency:\n  group: a\n  other: 1":                 "Unexpected value 'other'",
		"concurrency:\n  cancel-in-progress: true":             "Required property is missing: group",
		"concurrency: [a]":                                     "A mapping was expected",
	} {
		_, err := Parse("ci.yml", []byte("on: push\n"+src+"\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n"))
		switch {
		case want == "" && err != nil:
			t.Errorf("%q: %v", src, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%q: %v, want %q", src, err, want)
		}
	}
}

func TestPermissionsKeys(t *testing.T) {
	for src, want := range map[string]string{
		"permissions: read-all":  "",
		"permissions: write-all": "",
		"permissions: {}":        "",
		"permissions:\n  contents: read\n  id-token: write\n  checks: none": "",
		"permissions:\n  a-scope-of-tomorrow: read":                         "",
		"permissions: everything":                                           "Unexpected value 'everything'",
		"permissions:\n  contents: admin":                                   "Unexpected value 'admin'",
		"permissions:\n  id-token: read":                                    "Unexpected value 'read'",
		"permissions: [contents]":                                           "A sequence was not expected",
	} {
		for _, text := range []string{
			"on: push\n" + src + "\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n",
			"on: push\njobs:\n  a:\n    " + strings.ReplaceAll(src, "\n", "\n    ") + "\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n",
		} {
			_, err := Parse("ci.yml", []byte(text))
			switch {
			case want == "" && err != nil:
				t.Errorf("%q: %v", src, err)
			case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
				t.Errorf("%q: %v, want %q", src, err, want)
			}
		}
	}
}
