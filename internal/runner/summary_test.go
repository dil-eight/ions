package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dil-eight/ions/internal/event"
)

// GitHub takes a step summary of a mebibyte and no more; a larger one is
// dropped with an error, and the step succeeds. Recorded on GitHub with
// fidelity-step-summary.yml.
func TestTheSizeOfAStepSummary(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          echo "at the limit" >> "$GITHUB_STEP_SUMMARY"
          yes "$(printf '%1023s' | tr ' ' a)" | head -n 1023 >> "$GITHUB_STEP_SUMMARY"
          printf '%1010s\n' | tr ' ' a >> "$GITHUB_STEP_SUMMARY"
      - run: |
          echo "over the limit" >> "$GITHUB_STEP_SUMMARY"
          yes "$(printf '%1023s' | tr ' ' b)" | head -n 1023 >> "$GITHUB_STEP_SUMMARY"
          printf '%1009s\n' | tr ' ' b >> "$GITHUB_STEP_SUMMARY"
      - run: |
          yes "$(printf '%1023s' | tr ' ' c)" | head -n 3000 >> "$GITHUB_STEP_SUMMARY"
      - run: echo "after" >> "$GITHUB_STEP_SUMMARY"
`)
	check(t, "conclusion", r.conclusion, "success")
	check(t, "steps", r.steps("a"), "success success success success")
	const more = " For more information see: https://docs.github.com/actions/using-workflows/workflow-commands-for-github-actions#adding-a-markdown-summary"
	check(t, "annotations", r.annotations("a"),
		"error: $GITHUB_STEP_SUMMARY upload aborted, supports content up to a size of 1024k, got 1024k."+more+"\n"+
			"error: $GITHUB_STEP_SUMMARY upload aborted, supports content up to a size of 1024k, got 3000k."+more)
	steps := r.find(event.StepFinished, "a")
	if got := len(steps[0].StepSummary); got != 1024*1024 || !strings.HasPrefix(steps[0].StepSummary, "at the limit\n") {
		t.Errorf("the summary at the limit has %d bytes", got)
	}
	check(t, "summary over the limit", steps[1].StepSummary, "")
	check(t, "summary far over the limit", steps[2].StepSummary, "")
	check(t, "summary after", steps[3].StepSummary, "after\n")
}

// GitHub shows what the steps of a composite action wrote in the summary of
// the job, after what the steps before it wrote; ions tells it with the
// summary of the step that uses the action. Each of those steps has a file of
// its own. Recorded on GitHub with fidelity-step-summary.yml.
func TestTheSummaryOfACompositeAction(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo "before" >> "$GITHUB_STEP_SUMMARY"
      - uses: ./sum
      - run: |
          echo "=> after sees $(wc -c < "$GITHUB_STEP_SUMMARY" | tr -d ' ')"
          echo "after" >> "$GITHUB_STEP_SUMMARY"
`)
	writeFile(t, h.o.Dir, "sum/action.yml", `name: Sum
runs:
  using: composite
  steps:
    - shell: bash
      run: echo "first" >> "$GITHUB_STEP_SUMMARY"
    - shell: bash
      run: |
        echo "=> second sees $(grep -c first "$GITHUB_STEP_SUMMARY")"
        echo "second" >> "$GITHUB_STEP_SUMMARY"
    - uses: ./sum/inner
`)
	writeFile(t, h.o.Dir, "sum/inner/action.yml", `name: Inner
runs:
  using: composite
  steps:
    - shell: bash
      run: echo "inner" >> "$GITHUB_STEP_SUMMARY"
`)
	r := h.run(context.Background())
	// The action uses a local action, which GitHub takes to have a post, so
	// it has a post step, which runs nothing (fidelity-composite-post.yml).
	check(t, "steps", r.steps("a"), "success success success success")
	check(t, "log", r.lines("a"), "=> second sees 0\n=> after sees 0")
	steps := r.find(event.StepFinished, "a")
	check(t, "summary before", steps[0].StepSummary, "before\n")
	check(t, "summary of the action", steps[1].StepSummary, "first\nsecond\ninner\n")
	check(t, "summary after", steps[2].StepSummary, "after\n")
	check(t, "post", steps[3].Name+" "+steps[3].StepSummary, "Post Run ./sum ")
}
