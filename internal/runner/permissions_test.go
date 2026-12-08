package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestACalledWorkflowMayNotAskForMoreThanItsCaller(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  call:
    permissions:
      contents: read
    uses: ./.github/workflows/middle.yml
  free:
    uses: ./.github/workflows/writes.yml
`)
	dir := filepath.Join(h.o.Dir, ".github", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The workflow in the middle asks for nothing: what its caller may do
	// is the most the one it calls may ask for.
	files := map[string]string{
		"middle.yml": "on: workflow_call\njobs:\n  deeper:\n    uses: ./.github/workflows/writes.yml\n",
		"writes.yml": "on: workflow_call\njobs:\n  inner:\n    permissions:\n      contents: write\n      issues: write\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo wrote\n",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := h.run(t.Context())
	check(t, "run", r.conclusion, "failure")
	hasAll(t, "jobs", r.jobs(), "call/deeper=failure", "free/inner=success")
	want := "The nested job 'inner' is requesting 'contents: write, issues: write', but is only allowed 'contents: read, issues: none'."
	if got := r.annotations("call/deeper"); !strings.Contains(got, want) {
		t.Errorf("annotations: %s", got)
	}
}
