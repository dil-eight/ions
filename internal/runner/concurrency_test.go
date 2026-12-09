package runner

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// runParallel runs a workflow with several jobs at a time, as GitHub does.
func runParallel(t *testing.T, src string) result {
	t.Helper()
	h := prepare(t, src)
	h.o.Parallel = 8
	return h.run(context.Background())
}

func hasAll(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(" "+got+" ", " "+w+" ") {
			t.Errorf("%s lacks %q:\n  %s", what, w, got)
		}
	}
}

func TestConcurrencyOneWaitsAndTheLastTakesItsPlace(t *testing.T) {
	r := runParallel(t, `on: push
jobs:
  wait-a:
    runs-on: ubuntu-latest
    steps:
      - run: "true"
  wait-b:
    needs: wait-a
    runs-on: ubuntu-latest
    steps:
      - run: "true"
  first:
    runs-on: ubuntu-latest
    concurrency: queue
    steps:
      - run: sleep 3
  second:
    needs: wait-a
    runs-on: ubuntu-latest
    concurrency: queue
    steps:
      - run: echo second ran
  third:
    needs: wait-b
    runs-on: ubuntu-latest
    concurrency:
      group: queue
    steps:
      - run: echo third ran
  behind:
    needs: second
    runs-on: ubuntu-latest
    steps:
      - run: echo behind ran
`)
	hasAll(t, "jobs", r.jobs(), "first=success", "second=cancelled", "third=success", "behind=skipped")
	check(t, "run", r.conclusion, "cancelled")
	if !strings.Contains(r.annotations("second"), "Canceling since a higher priority waiting request for queue exists") {
		t.Errorf("annotations of second: %s", r.annotations("second"))
	}
	if strings.Contains(r.lines("second"), "second ran") || !strings.Contains(r.lines("third"), "third ran") {
		t.Errorf("second ran, or third did not")
	}
	// The third job starts after the first has finished.
	order := r.jobs()
	if strings.Index(order, "first=") > strings.Index(order, "third=") {
		t.Errorf("third finished before first: %s", order)
	}
}

func TestConcurrencyCancelInProgress(t *testing.T) {
	r := runParallel(t, `on: push
jobs:
  wait:
    runs-on: ubuntu-latest
    steps:
      - run: sleep 1
  first:
    runs-on: ubuntu-latest
    concurrency: replace
    steps:
      - run: sleep 60
      - run: echo went on
      - if: always()
        run: echo "always ${{ job.status }}"
  second:
    needs: wait
    runs-on: ubuntu-latest
    concurrency:
      group: replace
      cancel-in-progress: ${{ github.event_name == 'push' }}
    steps:
      - run: echo second ran
`)
	hasAll(t, "jobs", r.jobs(), "first=cancelled", "second=success")
	if out := r.lines("first"); !strings.Contains(out, "always cancelled") || strings.Contains(out, "went on") {
		t.Errorf("log of first:\n%s", out)
	}
	for _, want := range []string{"Canceling since a higher priority waiting request for replace exists", "The operation was canceled."} {
		if !strings.Contains(r.annotations("first"), want) {
			t.Errorf("annotations of first lack %q: %s", want, r.annotations("first"))
		}
	}
	if !strings.Contains(r.lines("second"), "second ran") {
		t.Errorf("second did not run")
	}
}

func TestConcurrencyInAMatrix(t *testing.T) {
	r := runWorkflow(t, `on: push
jobs:
  together:
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix:
        v: [1, 2, 3]
    concurrency: together
    steps:
      - run: echo "ran ${{ matrix.v }}"
  apart:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        v: [1, 2]
    concurrency: apart-${{ matrix.v }}
    steps:
      - run: echo "ran ${{ matrix.v }}"
  after:
    needs: together
    if: always()
    runs-on: ubuntu-latest
    steps:
      - run: echo "after ${{ needs.together.result }}"
`)
	hasAll(t, "jobs", r.jobs(), "together[0]=success", "together[1]=cancelled", "together[2]=success", "apart[0]=success", "apart[1]=success")
	if !strings.Contains(r.lines("after"), "after cancelled") {
		t.Errorf("log of after:\n%s", r.lines("after"))
	}
}

func TestConcurrencyGroupOfTheWorkflowItself(t *testing.T) {
	r := runWorkflow(t, `on: push
concurrency: dead
jobs:
  free:
    runs-on: ubuntu-latest
    steps:
      - run: echo free ran
  same:
    runs-on: ubuntu-latest
    concurrency: dead
    steps:
      - run: echo same ran
`)
	hasAll(t, "jobs", r.jobs(), "free=success", "same=failure")
	check(t, "run", r.conclusion, "failure")
	if !strings.Contains(r.annotations(""), "Canceling since a deadlock was detected for concurrency group: 'dead' between a top level workflow and 'same'") {
		t.Errorf("annotations: %s", r.annotations(""))
	}
}

// max-parallel above 1 lets that many jobs of a matrix run together and no
// more, which GitHub did for a matrix of four with max-parallel 2 (the
// recording fidelity-max-parallel).
func TestMaxParallelTwo(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	h := prepare(t, `on: push
jobs:
  two:
    runs-on: ubuntu-latest
    strategy:
      max-parallel: 2
      matrix:
        n: [1, 2, 3, 4]
    steps:
      - run: |
          d='`+dir+`'
          mkdir "$d/running.${{ matrix.n }}"
          ls "$d" | grep -c '^running' >> "$d/seen"
          sleep 0.5
          rmdir "$d/running.${{ matrix.n }}"
`)
	h.o.Parallel = 8
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := h.run(ctx)
	check(t, "conclusion", r.conclusion, "success")
	seen, err := os.ReadFile(filepath.Join(dir, "seen"))
	if err != nil {
		t.Fatal(err)
	}
	most := 0
	for _, line := range strings.Fields(string(seen)) {
		n, _ := strconv.Atoi(line)
		if n > most {
			most = n
		}
	}
	if most != 2 {
		t.Errorf("most jobs together: %d, want 2 (seen %q)", most, strings.Fields(string(seen)))
	}
}
