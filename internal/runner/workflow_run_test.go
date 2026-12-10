package runner

import (
	"context"
	"strings"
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

// The ref of a run of other events, as GitHub gave it in
// dil-eight/ions-fidelity with fidelity-events.yml: the default branch, the
// ref that was created, or the tag of the release.
func TestEventRefs(t *testing.T) {
	for _, c := range []struct{ event, payload, ref string }{
		{"issues", `{"action":"opened","repository":{"default_branch":"trunk"}}`, "refs/heads/trunk"},
		{"issue_comment", `{"action":"created","repository":{"default_branch":"trunk"}}`, "refs/heads/trunk"},
		{"repository_dispatch", `{"action":"probe","repository":{"default_branch":"trunk"}}`, "refs/heads/trunk"},
		{"schedule", `{"schedule":"*/5 * * * *","workflow":".github/workflows/probe.yml","repository":{"default_branch":"trunk"}}`, "refs/heads/trunk"},
		{"delete", `{"ref":"probe-tag","ref_type":"tag","repository":{"default_branch":"trunk"}}`, "refs/heads/trunk"},
		{"create", `{"ref":"probe-tag","ref_type":"tag","repository":{"default_branch":"trunk"}}`, "refs/tags/probe-tag"},
		{"create", `{"ref":"probe-branch","ref_type":"branch","repository":{"default_branch":"trunk"}}`, "refs/heads/probe-branch"},
		{"release", `{"action":"published","release":{"tag_name":"v1"},"repository":{"default_branch":"trunk"}}`, "refs/tags/v1"},
		{"merge_group", `{"action":"checks_requested","merge_group":{"base_ref":"refs/heads/trunk","head_ref":"refs/heads/gh-readonly-queue/trunk/pr-1-abc","head_sha":"5c25b6e"}}`, "refs/heads/gh-readonly-queue/trunk/pr-1-abc"},
	} {
		h := prepare(t, `on: [issues, issue_comment, repository_dispatch, schedule, delete, create, release, merge_group]
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo "${{ github.ref }} $GITHUB_REF_NAME"
      - if: github.event_name == 'merge_group'
        run: echo "sha ${{ github.sha }}"
`)
		v, err := expr.ParseJSON(c.payload)
		if err != nil {
			t.Fatal(err)
		}
		h.o.Event, h.o.Payload = c.event, v.(*expr.Object)
		delete(h.o.GitHub, "ref")
		delete(h.o.GitHub, "sha")
		r := h.run(context.Background())
		want := c.ref + " " + c.ref[strings.LastIndex(c.ref, "/")+1:]
		if c.event == "merge_group" {
			want = c.ref + " " + strings.TrimPrefix(c.ref, "refs/heads/") + "\nsha 5c25b6e"
		}
		check(t, c.event+" "+c.payload, r.lines("a"), want)
	}
}
