package runner

import (
	"context"
	"testing"

	"github.com/dil-eight/ions/internal/expr"
)

// A workflow_run runs on the default branch, whatever branch the run it
// follows was on, and its filters are held to that run: recorded on GitHub
// with the probes of dil-eight/ions-fidelity.
func TestWorkflowRun(t *testing.T) {
	src := `on:
  workflow_run:
    workflows: [build*]
    branches: [other]
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo "${{ github.ref }} ${{ github.event.workflow_run.head_branch }}"
`
	payload := func(name, branch string) *expr.Object {
		v, err := expr.ParseJSON(`{"action":"completed","workflow_run":{"name":"` + name + `","head_branch":"` + branch +
			`"},"repository":{"default_branch":"trunk"}}`)
		if err != nil {
			t.Fatal(err)
		}
		return v.(*expr.Object)
	}
	h := prepare(t, src)
	h.o.Event, h.o.Payload = "workflow_run", payload("Build", "other")
	delete(h.o.GitHub, "ref")
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	check(t, "log", r.lines("a"), "refs/heads/trunk other")

	for _, p := range [][2]string{{"Build", "main"}, {"Test", "other"}} {
		h := prepare(t, src)
		h.o.Event, h.o.Payload = "workflow_run", payload(p[0], p[1])
		r := h.run(context.Background())
		check(t, "jobs of "+p[0]+" on "+p[1], r.jobs(), "")
	}
}
