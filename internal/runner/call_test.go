package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dil-eight/ions/internal/event"
)

const callee = `on:
  workflow_call:
    inputs:
      who:
        type: string
        required: true
      flag:
        type: boolean
        default: false
      count:
        type: number
        default: 3
    outputs:
      result:
        value: ${{ jobs.b.outputs.out }}
    secrets:
      token:
        required: true
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo "a who=${{ inputs.who }} flag=${{ inputs.flag }} count=${{ inputs.count }} event=${{ github.event_name }} secret=${{ secrets.token }}"
  b:
    needs: a
    runs-on: ubuntu-latest
    outputs:
      out: ${{ steps.s.outputs.out }}
    steps:
      - id: s
        run: echo "out=made-by-b" >> "$GITHUB_OUTPUT"
`

func TestReusableWorkflow(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  prep:
    runs-on: ubuntu-latest
    outputs:
      v: ${{ steps.s.outputs.v }}
    steps:
      - id: s
        run: echo "v=seven" >> "$GITHUB_OUTPUT"
  call:
    needs: prep
    uses: ./.github/workflows/callee.yml
    with:
      who: ${{ needs.prep.outputs.v }}
      flag: true
    secrets:
      token: ${{ secrets.TOKEN }}
  after:
    needs: call
    runs-on: ubuntu-latest
    steps:
      - run: echo "got ${{ needs.call.outputs.result }}"
`)
	h.o.Secrets = map[string]string{"TOKEN": "s3cr3t-value"}
	writeFile(t, h.o.Dir, ".github/workflows/callee.yml", callee)
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "prep=success call/a=success call/b=success call=success after=success")
	if got := r.lines("call/a"); got != "a who=seven flag=true count=3 event=push secret=***" {
		t.Errorf("call/a:\n%s", got)
	}
	if got := r.lines("after"); got != "got made-by-b" {
		t.Errorf("after:\n%s", got)
	}
	var names []string
	for _, e := range r.find(event.JobPlanned, "") {
		names = append(names, e.Name)
	}
	check(t, "names", strings.Join(names, ","), "prep,call,call / a,call / b,after")
	if jobs := r.summary().Jobs; len(jobs) != 5 || jobs[2].Key != "call/a" || jobs[2].Name != "call / a" || jobs[4].Key != "after" {
		t.Errorf("summary jobs = %+v", jobs)
	}
}

func TestReusableWorkflowFailure(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  call:
    uses: ./.github/workflows/callee.yml
    with:
      who: me
    secrets: inherit
  after:
    needs: call
    runs-on: ubuntu-latest
    steps:
      - run: echo never
`)
	h.o.Secrets = map[string]string{"token": "x"}
	writeFile(t, h.o.Dir, ".github/workflows/callee.yml", strings.Replace(callee, `echo "out=made-by-b"`, `exit 1; echo "out=made-by-b"`, 1))
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "call/a=success call/b=failure call=failure after=skipped")
	if r.summary().Conclusion != event.Failure {
		t.Errorf("run = %s", r.summary().Conclusion)
	}
}

func TestReusableWorkflowInputs(t *testing.T) {
	cases := []struct{ name, with, want string }{
		{"missing", "", "Input required and not supplied: who"},
		{"unknown", "who: a\n      nope: 1", "Invalid input, nope is not defined in the referenced workflow."},
		{"boolean", "who: a\n      flag: maybe", "flag is a boolean"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			with := ""
			if c.with != "" {
				with = "\n    with:\n      " + c.with
			}
			h := prepare(t, "on: push\njobs:\n  call:\n    uses: ./.github/workflows/callee.yml"+with+"\n    secrets:\n      token: x\n")
			writeFile(t, h.o.Dir, ".github/workflows/callee.yml", callee)
			withActions(t, h, nil)
			r := h.run(context.Background())
			check(t, "jobs", r.jobs(), "call=failure")
			if !strings.Contains(r.annotations("call"), c.want) {
				t.Errorf("annotations:\n%s\nwant %q", r.annotations("call"), c.want)
			}
		})
	}
}

func TestReusableWorkflowFromGitHub(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  call:
    uses: o/shared/.github/workflows/ci.yml@v1
    with:
      who: remote
    secrets:
      token: y
`)
	withActions(t, h, map[string]map[string]string{"o/shared": {".github/workflows/ci.yml": callee}})
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "call/a=success call/b=success call=success")
	if !strings.Contains(r.lines("call/a"), "who=remote") {
		t.Errorf("log:\n%s", r.lines("call/a"))
	}
}

func TestReusableWorkflowMissing(t *testing.T) {
	h := prepare(t, "on: push\njobs:\n  call:\n    uses: ./.github/workflows/nowhere.yml\n")
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "call=failure")
	if !strings.Contains(r.annotations("call"), "nowhere.yml") {
		t.Errorf("annotations: %s", r.annotations("call"))
	}
}

// A plan shows the jobs of a called workflow after the job that calls it.
func TestPlanOfACalledWorkflow(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  call:
    strategy:
      matrix:
        who: [x, y]
    uses: ./.github/workflows/callee.yml
    with:
      who: ${{ matrix.who }}
    secrets:
      token: t
  missing:
    uses: ./.github/workflows/nothing.yml
`)
	writeFile(t, h.o.Dir, ".github/workflows/callee.yml", callee)
	if err := Plan(h.o); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range h.events {
		switch e.Kind {
		case event.JobPlanned:
			got = append(got, e.Key+" = "+e.Name+" needs "+strings.Join(e.Needs, ","))
		case event.Annotation:
			got = append(got, e.Key+" "+e.Level+": "+e.Message)
		}
	}
	check(t, "the plan", strings.Join(got, "\n"), `call[0] = call (x) needs 
call[0]/a = call (x) / a needs 
call[0]/b = call (x) / b needs call/a
call[1] = call (y) needs 
call[1]/a = call (y) / a needs 
call[1]/b = call (y) / b needs call/a
missing = missing needs 
missing warning: The workflow './.github/workflows/nothing.yml' was not found in the repository.`)
}
