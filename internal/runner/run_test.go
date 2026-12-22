package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/workflow"
)

// result is what a run in a test left behind.
type result struct {
	conclusion string
	events     []event.Event
}

type harness struct {
	t      *testing.T
	o      Options
	mu     sync.Mutex
	events []event.Event
}

// prepare reads a workflow and makes the options to run it in a new folder,
// on a machine that answers to ubuntu labels.
func prepare(t *testing.T, src string) *harness {
	t.Helper()
	w, err := workflow.Parse("ci.yml", []byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	h := &harness{t: t}
	h.o = Options{
		Workflow:       w,
		Dir:            t.TempDir(),
		InPlace:        true,
		Event:          "push",
		GitHub:         map[string]string{"repository": "octo/demo", "sha": "abc123", "ref": "refs/heads/main"},
		goos:           "linux",
		goarch:         "amd64",
		interruptGrace: 200 * time.Millisecond,
		terminateGrace: 200 * time.Millisecond,
		Emit: func(e event.Event) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.events = append(h.events, e)
		},
	}
	return h
}

func (h *harness) run(ctx context.Context) result {
	h.t.Helper()
	conclusion, err := Run(ctx, h.o)
	if err != nil {
		h.t.Fatalf("Run: %v", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return result{conclusion, h.events}
}

func runWorkflow(t *testing.T, src string) result {
	t.Helper()
	return prepare(t, src).run(context.Background())
}

// lines gives the log of a job, one line of output per line.
func (r result) lines(key string) string {
	var out []string
	for _, e := range r.events {
		// Git Bash on Windows complains about a fork it was stopped in.
		if e.Kind == event.Log && e.Key == key && !e.Debug && e.Group == "" && !strings.Contains(e.Line, "child_copy:") {
			out = append(out, e.Line)
		}
	}
	return strings.Join(out, "\n")
}

// jobs gives the conclusion of every job as "key=conclusion", in the order
// the jobs finished.
func (r result) jobs() string {
	var out []string
	for _, e := range r.events {
		if e.Kind == event.JobFinished {
			out = append(out, e.Key+"="+e.Conclusion)
		}
	}
	return strings.Join(out, " ")
}

// steps gives the outcome and conclusion of every step of a job.
func (r result) steps(key string) string {
	var out []string
	for _, e := range r.events {
		if e.Kind == event.StepFinished && e.Key == key {
			s := e.Conclusion
			if e.Outcome != e.Conclusion {
				s = e.Outcome + ">" + e.Conclusion
			}
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

func (r result) find(kind event.Kind, key string) []event.Event {
	var out []event.Event
	for _, e := range r.events {
		if e.Kind == kind && (key == "" || e.Key == key) {
			out = append(out, e)
		}
	}
	return out
}

func (r result) annotations(key string) string {
	var out []string
	for _, e := range r.find(event.Annotation, key) {
		out = append(out, e.Level+": "+e.Message)
	}
	return strings.Join(out, "\n")
}

func (r result) summary() event.Event {
	return r.events[len(r.events)-1]
}

func check(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n  %s\nwant\n  %s", what, strings.ReplaceAll(got, "\n", "\n  "), strings.ReplaceAll(want, "\n", "\n  "))
	}
}

func TestStepsPassValuesOn(t *testing.T) {
	r := runWorkflow(t, `
name: Values
on: push
env:
  TOP: from-workflow
  SHARED: workflow
jobs:
  build:
    runs-on: ubuntu-latest
    env:
      SHARED: job
      JOB_ONLY: ${{ github.event_name }}
    outputs:
      version: ${{ steps.ver.outputs.version }}
      text: ${{ steps.ver.outputs.text }}
      fixed: always-this
      empty: ${{ steps.ver.outputs.nope }}
    steps:
      - id: ver
        run: |
          echo "version=1.2.3" >> "$GITHUB_OUTPUT"
          {
            echo 'text<<END'
            echo 'two'
            echo 'lines'
            echo 'END'
          } >> "$GITHUB_OUTPUT"
          echo "FROM_STEP=set by a step" >> "$GITHUB_ENV"
          mkdir -p "$RUNNER_TEMP/bin"
          printf '#!/bin/sh\necho tool ran\n' > "$RUNNER_TEMP/bin/ions-test-tool"
          chmod +x "$RUNNER_TEMP/bin/ions-test-tool"
          echo "$RUNNER_TEMP/bin" >> "$GITHUB_PATH"
          echo "## Done" >> "$GITHUB_STEP_SUMMARY"
      - name: Read ${{ steps.ver.outputs.version }}
        env:
          SHARED: step
          STEP_ONLY: ${{ env.FROM_STEP }}!
        run: |
          echo "$TOP $SHARED $JOB_ONLY"
          echo "$FROM_STEP / $STEP_ONLY"
          echo "${{ steps.ver.outputs.version }} ${{ steps.ver.outcome }} ${{ steps.ver.conclusion }}"
          echo "${{ env.SHARED }} ${{ job.status }} ${{ runner.os }}"
          ions-test-tool
      - run: echo "$SHARED $STEP_ONLY."
  use:
    needs: build
    runs-on: ubuntu-latest
    steps:
      - run: |
          echo "${{ needs.build.result }} ${{ needs.build.outputs.version }} ${{ needs.build.outputs.fixed }}"
          echo '${{ toJSON(needs.build.outputs.text) }}'
`)
	check(t, "conclusion", r.conclusion, "success")
	check(t, "jobs", r.jobs(), "build=success use=success")
	check(t, "build log", r.lines("build"), `from-workflow step push
set by a step / set by a step!
1.2.3 success success
step success Linux
tool ran
job .`)
	check(t, "use log", r.lines("use"), `success 1.2.3 always-this
"two\nlines"`)

	finished := r.find(event.StepFinished, "build")
	if len(finished) != 3 {
		t.Fatalf("steps of build: %+v", finished)
	}
	first := finished[0]
	if first.Step != 1 || first.StepID != "ver" || first.Outputs["version"] != "1.2.3" || first.Outputs["text"] != "two\nlines" ||
		first.StepSummary != "## Done\n" || first.ExitCode == nil || *first.ExitCode != 0 || first.DurationMS == nil {
		t.Errorf("first step = %+v", first)
	}
	check(t, "name of a step with an expression", finished[1].Name, "Read 1.2.3")
	check(t, "name of a step without a name", finished[2].Name, `Run echo "$SHARED $STEP_ONLY."`)

	job := r.find(event.JobFinished, "build")[0]
	if _, has := job.Outputs["empty"]; has {
		t.Errorf("an output without a value is there: %v", job.Outputs)
	}
	if job.Outputs["version"] != "1.2.3" || job.Outputs["fixed"] != "always-this" || job.Outputs["text"] != "two\nlines" {
		t.Errorf("outputs of build = %v", job.Outputs)
	}

	// The stream: run.started first, with the schema; the summary last.
	first0 := r.events[0]
	if first0.Kind != event.RunStarted || first0.Schema != event.Schema || first0.Workflow != "Values" || first0.Event != "push" || first0.Path != "ci.yml" {
		t.Errorf("first event = %+v", first0)
	}
	s := r.summary()
	if s.Kind != event.Summary || s.Conclusion != "success" || len(s.Jobs) != 2 || s.Jobs[0].Key != "build" || len(s.Jobs[0].Steps) != 3 ||
		s.Jobs[0].Outputs["version"] != "1.2.3" || s.Jobs[1].Conclusion != "success" {
		t.Errorf("summary = %+v", s)
	}
	if e := r.events[len(r.events)-2]; e.Kind != event.RunFinished || e.Conclusion != "success" {
		t.Errorf("event before the summary = %+v", e)
	}
	planned := r.find(event.JobPlanned, "use")
	if len(planned) != 1 || planned[0].Skipped || strings.Join(planned[0].RunsOn, ",") != "ubuntu-latest" || strings.Join(planned[0].Needs, ",") != "build" {
		t.Errorf("job.planned of use = %+v", planned)
	}
}

func TestAFailedStepSkipsTheRest(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - run: echo one
      - id: broken
        run: |
          echo two
          exit 3
      - run: echo three
      - if: failure()
        run: echo "after failure ${{ steps.broken.outcome }} ${{ job.status }}"
      - if: always()
        run: echo always
      - if: success() || failure()
        run: echo either
  after:
    needs: build
    runs-on: ubuntu-latest
    steps:
      - run: echo never
  last:
    needs: after
    runs-on: ubuntu-latest
    steps:
      - run: echo never
  report:
    needs: [build, after]
    if: always()
    runs-on: ubuntu-latest
    steps:
      - run: echo "${{ needs.build.result }} ${{ needs.after.result }}"
  onfailure:
    needs: build
    if: failure()
    runs-on: ubuntu-latest
    steps:
      - run: echo cleaning up
  afteralways:
    needs: report
    runs-on: ubuntu-latest
    steps:
      - run: echo never
`)
	check(t, "conclusion", r.conclusion, "failure")
	check(t, "steps", r.steps("build"), "success failure skipped success success success")
	check(t, "build log", r.lines("build"), "one\ntwo\nafter failure failure failure\nalways\neither")
	check(t, "annotations", r.annotations("build"), "error: Process completed with exit code 3.")
	// A job behind a failed one is skipped, and so is everything behind it,
	// also behind a job that ran because of always(). That one is settled
	// as soon as the job before it ends, ahead of a job still waiting to run.
	check(t, "jobs", r.jobs(), "build=failure after=skipped last=skipped report=success afteralways=skipped onfailure=success")
	check(t, "report log", r.lines("report"), "failure skipped")

	after := r.find(event.JobPlanned, "after")[0]
	if !after.Skipped || after.Reason != event.ReasonNeeds || after.Detail != "build (failure)" {
		t.Errorf("job.planned of after = %+v", after)
	}
	last := r.find(event.JobPlanned, "last")[0]
	if last.Reason != event.ReasonNeeds || last.Detail != "after (skipped), build (failure)" {
		t.Errorf("job.planned of last = %+v", last)
	}
	broken := r.find(event.StepFinished, "build")[1]
	if broken.ExitCode == nil || *broken.ExitCode != 3 {
		t.Errorf("exit code = %v", broken.ExitCode)
	}
	if len(r.find(event.StepStarted, "build")) != 5 {
		t.Error("a skipped step was reported as started")
	}
}

func TestContinueOnError(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  steps:
    runs-on: ubuntu-latest
    steps:
      - id: flaky
        continue-on-error: true
        run: exit 1
      - run: echo "${{ steps.flaky.outcome }} ${{ steps.flaky.conclusion }} ${{ job.status }}"
      - continue-on-error: ${{ github.event_name == 'pull_request' }}
        run: exit 1
  job:
    runs-on: ubuntu-latest
    continue-on-error: true
    steps:
      - run: exit 1
  after:
    needs: job
    runs-on: ubuntu-latest
    steps:
      - run: echo "${{ needs.job.result }}"
`)
	check(t, "steps", r.steps("steps"), "failure>success success failure")
	check(t, "log", r.lines("steps"), "failure success success")
	// A job that may fail ends as a failure, and counts as a success.
	check(t, "jobs", r.jobs(), "steps=failure job=failure after=success")
	check(t, "after log", r.lines("after"), "success")
	check(t, "conclusion", r.conclusion, "failure")
	if job := r.find(event.JobFinished, "job")[0]; !job.AllowedFailure {
		t.Errorf("job.finished of job = %+v", job)
	}
	if steps := r.find(event.JobFinished, "steps")[0]; steps.AllowedFailure {
		t.Errorf("job.finished of steps = %+v", steps)
	}
}

func TestConditions(t *testing.T) {
	r := runWorkflow(t, `
on: push
env:
  MODE: fast
jobs:
  a:
    if: github.event_name == 'pull_request'
    runs-on: ubuntu-latest
    steps:
      - run: echo never
  b:
    if: ${{ github.ref == 'refs/heads/main' && vars.DEPLOY != 'no' }}
    runs-on: ubuntu-latest
    steps:
      - if: env.MODE == 'slow'
        run: echo slow
      - if: env.MODE == 'fast' && env.LOCAL == 'yes'
        env:
          LOCAL: 'yes'
        run: echo fast
      - if: ${{ !startsWith(github.ref, 'refs/tags/') }}
        run: echo not a tag
      - if: hashFiles('missing/**') == ''
        run: echo nothing to hash
`)
	check(t, "jobs", r.jobs(), "a=skipped b=success")
	check(t, "log", r.lines("b"), "fast\nnot a tag\nnothing to hash")
	check(t, "steps", r.steps("b"), "skipped success success success")
	a := r.find(event.JobPlanned, "a")[0]
	if !a.Skipped || a.Reason != event.ReasonCondition || a.Detail != "if: github.event_name == 'pull_request'" {
		t.Errorf("job.planned of a = %+v", a)
	}
	check(t, "conclusion", r.conclusion, "success")
}

func TestMatrix(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  test:
    runs-on: ${{ matrix.os }}
    strategy:
      matrix:
        os: [ubuntu-latest, ubuntu-24.04]
        node: [20, 22]
        exclude:
          - os: ubuntu-24.04
            node: 20
        include:
          - node: 22
            extra: yes
    outputs:
      seen: ${{ steps.s.outputs.seen }}
    steps:
      - id: s
        run: |
          echo "${{ matrix.os }} ${{ matrix.node }} [${{ matrix.extra }}] ${{ strategy.job-index }}/${{ strategy.job-total }}"
          echo "seen=${{ matrix.os }}-${{ matrix.node }}" >> "$GITHUB_OUTPUT"
  named:
    name: Node ${{ matrix.node }}
    runs-on: ubuntu-latest
    strategy:
      matrix:
        node: [20]
    steps:
      - run: echo
  after:
    needs: test
    runs-on: ubuntu-latest
    steps:
      - run: echo "${{ needs.test.result }} ${{ needs.test.outputs.seen }}"
`)
	check(t, "jobs", r.jobs(), "test[0]=success test[1]=success test[2]=success named[0]=success after=success")
	check(t, "first", r.lines("test[0]"), "ubuntu-latest 20 [] 0/3")
	check(t, "second", r.lines("test[1]"), "ubuntu-latest 22 [yes] 1/3")
	check(t, "third", r.lines("test[2]"), "ubuntu-24.04 22 [yes] 2/3")
	check(t, "after", r.lines("after"), "success ubuntu-24.04-22")

	var names []string
	for _, e := range r.find(event.JobPlanned, "") {
		names = append(names, e.Name)
	}
	check(t, "names", strings.Join(names, " | "), "test (ubuntu-latest, 20) | test (ubuntu-latest, 22) | test (ubuntu-24.04, 22) | Node 20 | after")
	planned := r.find(event.JobPlanned, "test[1]")[0]
	if fmt.Sprintf("%s", planned.Matrix) != `{"os":"ubuntu-latest","node":22,"extra":"yes"}` || planned.Job != "test" {
		t.Errorf("job.planned of test[1] = %+v, matrix %s", planned, planned.Matrix)
	}
}

func TestMatrixFromAnotherJob(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  list:
    runs-on: ubuntu-latest
    outputs:
      matrix: ${{ steps.m.outputs.matrix }}
    steps:
      - id: m
        run: echo 'matrix={"include":[{"pkg":"core"},{"pkg":"web"}]}' >> "$GITHUB_OUTPUT"
  build:
    needs: list
    runs-on: ubuntu-latest
    strategy:
      matrix: ${{ fromJSON(needs.list.outputs.matrix) }}
    steps:
      - run: echo "${{ matrix.pkg }}"
`)
	check(t, "jobs", r.jobs(), "list=success build[0]=success build[1]=success")
	check(t, "second", r.lines("build[1]"), "web")
}

func TestFailFast(t *testing.T) {
	src := `
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    strategy:
      fail-fast: %s
      matrix:
        n: [1, 2, 3]
    steps:
      - run: test "${{ matrix.n }}" != 2
`
	r := runWorkflow(t, fmt.Sprintf(src, "true"))
	check(t, "with fail-fast", r.jobs(), "test[0]=success test[1]=failure test[2]=cancelled")
	check(t, "conclusion", r.conclusion, "failure")
	third := r.summary().Jobs[2]
	if third.Reason != event.ReasonCancelled || third.Detail != "another job of its matrix failed" {
		t.Errorf("third job = %+v", third)
	}

	r = runWorkflow(t, fmt.Sprintf(src, "false"))
	check(t, "without fail-fast", r.jobs(), "test[0]=success test[1]=failure test[2]=success")
}

// TestFailFastCancelsRunning: the jobs of the matrix that are running when
// one fails are cancelled too, as GitHub's macOS runner did in the scenario
// matrix-fail-fast, where the other two were still running.
func TestFailFastCancelsRunning(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        n: [1, 2, 3]
    steps:
      - run: if [ "${{ matrix.n }}" = 2 ]; then sleep 1; exit 1; fi; sleep 60
`)
	h.o.Parallel = 3
	start := time.Now()
	r := h.run(context.Background())
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("the run took %s: the running jobs were not stopped", took)
	}
	hasAll(t, "jobs", r.jobs(), "test[0]=cancelled", "test[1]=failure", "test[2]=cancelled")
	check(t, "conclusion", r.conclusion, "failure")
}

func TestNotSupported(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  windows:
    runs-on: windows-latest
    steps:
      - run: echo never
  mixed:
    runs-on: [self-hosted, linux, gpu]
    steps:
      - run: echo never
  after:
    needs: windows
    if: always()
    runs-on: ubuntu-latest
    steps:
      - run: echo never
  fine:
    runs-on: [self-hosted, Linux, X64]
    steps:
      - run: echo runs
`)
	check(t, "jobs", r.jobs(), "windows=not_supported mixed=not_supported after=not_supported fine=success")
	check(t, "conclusion", r.conclusion, "incomplete")
	check(t, "log", r.lines("fine"), "runs")

	windows := r.find(event.JobPlanned, "windows")[0]
	if windows.Reason != event.ReasonRunner || windows.Detail != "runs-on asks for windows-latest, and this machine is Linux (amd64)" {
		t.Errorf("job.planned of windows = %+v", windows)
	}
	mixed := r.find(event.JobPlanned, "mixed")[0]
	if mixed.Detail != "runs-on asks for gpu, and this machine is Linux (amd64)" {
		t.Errorf("job.planned of mixed = %+v", mixed)
	}
	after := r.find(event.JobPlanned, "after")[0]
	if after.Reason != event.ReasonNeeds || after.Detail != "it needs the job windows, which was not run" {
		t.Errorf("job.planned of after = %+v", after)
	}
	if len(r.find(event.StepStarted, "windows")) != 0 {
		t.Error("a step of a job that is not supported ran")
	}
}

func TestHostLabels(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  mac:
    runs-on: [macos-latest, GPU]
    steps:
      - run: echo runs
`)
	h.o.HostLabels = []string{"macos-latest", "gpu"}
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "mac=success")
}

// With NoHost this machine answers only to the labels it is given: a job
// for one of its own labels is not run on it.
func TestNoHost(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  own:
    runs-on: self-hosted
    steps:
      - run: echo never
  given:
    runs-on: [self-hosted, gpu]
    steps:
      - run: echo runs
`)
	h.o.NoHost = true
	h.o.HostLabels = []string{"self-hosted", "GPU"}
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "own=success given=success")

	h = prepare(t, `
on: push
jobs:
  own:
    runs-on: self-hosted
    steps:
      - run: echo never
`)
	h.o.NoHost = true
	r = h.run(context.Background())
	check(t, "jobs", r.jobs(), "own=not_supported")
	for _, e := range r.find(event.JobFinished, "own") {
		check(t, "detail", e.Detail, "runs-on asks for self-hosted, and jobs run here only in containers")
	}
}

func TestSecretsAreMasked(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    outputs:
      leaked: ${{ steps.s.outputs.token }}
      clean: ${{ steps.s.outputs.clean }}
    steps:
      - id: s
        name: Use ${{ secrets.TOKEN }}
        run: |
          echo "the token is ${{ secrets.TOKEN }}"
          echo "missing: [${{ secrets.NOPE }}]"
          echo "::add-mask::made-up-value"
          echo "now made-up-value is hidden"
          echo "::error::broke with ${{ secrets.TOKEN }}"
          echo "token=${{ secrets.TOKEN }}" >> "$GITHUB_OUTPUT"
          echo "clean=fine" >> "$GITHUB_OUTPUT"
      - run: echo "$TOKEN_IN_ENV"
        env:
          TOKEN_IN_ENV: ${{ secrets.token }}
`)
	h.o.Secrets = map[string]string{"TOKEN": "s3cr3t-value"}
	r := h.run(context.Background())
	check(t, "log", r.lines("a"), "the token is ***\nmissing: []\nnow *** is hidden\n***")
	check(t, "annotations", r.annotations("a"), "error: broke with ***\nwarning: Skip output 'leaked' since it may contain secret.")
	for _, e := range r.events {
		if strings.Contains(fmt.Sprintf("%+v", e), "s3cr3t-value") {
			t.Errorf("an event holds the secret: %+v", e)
		}
	}
	job := r.find(event.JobFinished, "a")[0]
	if _, leaked := job.Outputs["leaked"]; leaked || job.Outputs["clean"] != "fine" {
		t.Errorf("outputs = %v", job.Outputs)
	}
	if lines := r.find(event.Log, "a"); !lines[0].Masked || lines[1].Masked {
		t.Errorf("masked flags = %v, %v", lines[0].Masked, lines[1].Masked)
	}
	check(t, "step name", r.find(event.StepStarted, "a")[0].Name, "Use ***")
}

func TestWorkflowCommands(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - id: s
        run: |
          echo "::warning file=app.js,line=10,endLine=12,col=5,endColumn=7,title=Careful::Look at this"
          echo "::notice::FYI%0Asecond line"
          echo "::debug::not shown"
          echo "::group::Build"
          echo inside
          echo "::endgroup::"
          echo "::set-output name=old::way"
          echo "::stop-commands::pause-token"
          echo "::error::not an error now"
          echo "::pause-token::"
          echo "::unknown-command::stays a line"
      - run: echo "${{ steps.s.outputs.old }}"
`)
	check(t, "log", r.lines("a"), "inside\n::error::not an error now\n::unknown-command::stays a line\nway")
	check(t, "annotations", r.annotations("a"), "warning: Look at this\nnotice: FYI\nsecond line\n"+deprecatedCommand("set-output"))
	// A place over several lines keeps no columns, as on GitHub.
	w := r.find(event.Annotation, "a")[0]
	if w.File != "app.js" || w.StartLine != 10 || w.EndLine != 12 || w.StartCol != 0 || w.EndCol != 0 || w.Title != "Careful" || w.Step != 1 {
		t.Errorf("warning = %+v", w)
	}
	var groups, debug []string
	for _, e := range r.find(event.Log, "a") {
		if e.Group != "" {
			groups = append(groups, e.Group+":"+e.Line)
		}
		if e.Debug {
			debug = append(debug, e.Line)
		}
	}
	check(t, "groups", strings.Join(groups, " "), "start:Build end:")
	check(t, "debug", strings.Join(debug, " "), "not shown")
}

func TestBadFileCommandFailsTheStep(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo "no equals sign" >> "$GITHUB_ENV"
`)
	check(t, "steps", r.steps("a"), "failure")
	if !strings.Contains(r.annotations("a"), "Unable to process file command 'env' successfully") {
		t.Errorf("annotations = %s", r.annotations("a"))
	}
}

func TestShellsAndFolders(t *testing.T) {
	h := prepare(t, `
on: push
defaults:
  run:
    working-directory: sub
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          basename "$PWD"
          false | true
          echo "a pipe may fail without a shell key"
      - shell: bash
        continue-on-error: true
        run: |
          false | true
          echo never
      - shell: sh
        working-directory: .
        run: basename "$PWD" > name.txt; cat sub/marker.txt
      - shell: sh -x {0}
        working-directory: ${{ github.workspace }}/sub
        run: cat marker.txt
      - shell: fish
        continue-on-error: true
        run: echo never
      - working-directory: nowhere
        continue-on-error: true
        run: echo never
  b:
    runs-on: ubuntu-latest
    defaults:
      run:
        shell: sh
        working-directory: .
    steps:
      - run: echo "$0" | grep -c '\.sh$'
`)
	// The steps see the workspace by its real path.
	h.o.Dir, _ = filepath.EvalSymlinks(h.o.Dir)
	sub := filepath.Join(h.o.Dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "marker.txt"), []byte("marker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := h.run(context.Background())
	check(t, "steps", r.steps("a"), "success failure>success success success failure>success failure>success")
	check(t, "log", r.lines("a"), "sub\na pipe may fail without a shell key\nmarker\n+ cat marker.txt\nmarker")
	notes := r.annotations("a")
	for _, want := range []string{"invalid shell 'fish'", "The working directory '" + filepath.Join(h.o.Dir, "nowhere") + "' does not exist."} {
		if !strings.Contains(notes, want) {
			t.Errorf("annotations do not mention %q:\n%s", want, notes)
		}
	}
	check(t, "b log", r.lines("b"), "1")
}

func TestTimeouts(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  step:
    runs-on: ubuntu-latest
    steps:
      - name: Slow
        timeout-minutes: 1
        run: sleep 30
      - if: always()
        run: echo "after ${{ job.status }}"
  job:
    runs-on: ubuntu-latest
    timeout-minutes: 1
    steps:
      - run: sleep 30
      - run: echo never
      - if: always()
        run: echo "cleanup ${{ job.status }}"
      - if: cancelled()
        run: echo "was cancelled"
`)
	// GitHub takes whole minutes; a minute of this test lasts 0.3 seconds.
	h.o.Minute = 300 * time.Millisecond
	r := h.run(context.Background())
	check(t, "steps of step", r.steps("step"), "failure success")
	check(t, "log of step", r.lines("step"), "after failure")
	check(t, "annotations of step", r.annotations("step"), "error: The action 'Slow' has timed out after 1 minutes.")
	check(t, "steps of job", r.steps("job"), "cancelled skipped success success")
	check(t, "log of job", r.lines("job"), "cleanup cancelled\nwas cancelled")
	check(t, "jobs", r.jobs(), "step=failure job=cancelled")
	if !strings.Contains(r.annotations("job"), "The job has exceeded the maximum execution time of 1m0s") {
		t.Errorf("annotations of job = %s", r.annotations("job"))
	}
}

func TestCancel(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  first:
    runs-on: ubuntu-latest
    steps:
      - run: |
          echo started
          sleep 30
      - run: echo never
      - if: always()
        run: echo "cleanup ${{ job.status }}"
  second:
    needs: first
    runs-on: ubuntu-latest
    steps:
      - run: echo never
  third:
    needs: first
    if: always()
    runs-on: ubuntu-latest
    steps:
      - run: echo "runs anyway ${{ needs.first.result }} ${{ job.status }}"
      - if: cancelled()
        run: echo never
`)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	emit := h.o.Emit
	var once sync.Once
	h.o.Emit = func(e event.Event) {
		emit(e)
		if e.Kind == event.Log && e.Line == "started" {
			once.Do(func() { close(started) })
		}
	}
	go func() {
		<-started
		cancel()
	}()
	begin := time.Now()
	r := h.run(ctx)
	if took := time.Since(begin); took > 10*time.Second {
		t.Errorf("the run took %v", took)
	}
	check(t, "conclusion", r.conclusion, "cancelled")
	check(t, "steps of first", r.steps("first"), "cancelled skipped success")
	check(t, "log of first", r.lines("first"), "started\ncleanup cancelled")
	check(t, "jobs", r.jobs(), "first=cancelled second=cancelled third=success")
	check(t, "log of third", r.lines("third"), "runs anyway cancelled success")
	check(t, "annotations", r.annotations("first"), "error: The operation was canceled.")
	second := r.find(event.JobPlanned, "second")[0]
	if !second.Skipped || second.Reason != event.ReasonCancelled {
		t.Errorf("job.planned of second = %+v", second)
	}
}

func TestHardStop(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  a:
    if: always()
    runs-on: ubuntu-latest
    steps:
      - run: |
          echo started
          sleep 30
`)
	soft, cancelSoft := context.WithCancel(context.Background())
	hard, cancelHard := context.WithCancel(context.Background())
	h.o.Hard = hard
	emit := h.o.Emit
	h.o.Emit = func(e event.Event) {
		emit(e)
		if e.Kind == event.Log && e.Line == "started" {
			cancelSoft()
			time.AfterFunc(300*time.Millisecond, cancelHard)
		}
	}
	begin := time.Now()
	r := h.run(soft)
	if took := time.Since(begin); took > 10*time.Second {
		t.Errorf("the run took %v", took)
	}
	check(t, "steps", r.steps("a"), "cancelled")
	check(t, "conclusion", r.conclusion, "cancelled")
}

func TestInputs(t *testing.T) {
	src := `
on:
  workflow_dispatch:
    inputs:
      name:
        default: world
      loud:
        type: boolean
      times:
        type: number
        default: 2
      level:
        type: choice
        options: [low, high]
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - if: inputs.loud
        run: echo LOUD
      - if: ${{ !inputs.loud }}
        run: echo quiet
      - run: echo "${{ inputs.name }} ${{ inputs.times }} ${{ inputs.level }} ${{ github.event.inputs.loud }} ${{ github.event_name }}"
`
	h := prepare(t, src)
	h.o.Event = ""
	r := h.run(context.Background())
	// An input with no value and no default is not there, but for a boolean.
	check(t, "defaults", r.lines("a"), "quiet\nworld 2  false workflow_dispatch")

	h = prepare(t, src)
	h.o.Event = "workflow_dispatch"
	h.o.Inputs = map[string]string{"name": "ions", "loud": "true", "times": "5", "level": "high"}
	r = h.run(context.Background())
	check(t, "given", r.lines("a"), "LOUD\nions 5 high true workflow_dispatch")

	for _, inputs := range []map[string]string{{"nope": "x"}, {"loud": "maybe"}, {"times": "many"}, {"level": "middle"}} {
		h = prepare(t, src)
		h.o.Inputs = inputs
		if _, err := Run(context.Background(), h.o); err == nil {
			t.Errorf("inputs %v: no error", inputs)
		}
	}
}

func TestGitHubContextAndEnvironment(t *testing.T) {
	h := prepare(t, `
name: Context
on: pull_request
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - id: named
        run: |
          echo "$GITHUB_REPOSITORY $GITHUB_REPOSITORY_OWNER $GITHUB_SHA $GITHUB_REF $GITHUB_REF_NAME $GITHUB_REF_TYPE"
          echo "$GITHUB_EVENT_NAME $GITHUB_WORKFLOW $GITHUB_JOB $GITHUB_ACTION $GITHUB_ACTOR $CI $GITHUB_ACTIONS"
          echo "$RUNNER_OS $RUNNER_ARCH $GITHUB_HEAD_REF $GITHUB_BASE_REF"
          cd "$GITHUB_WORKSPACE" && test "$PWD" = "$OLDPWD" && echo in the workspace
          test -d "$RUNNER_TEMP" && grep -c '"number": 7' "$GITHUB_EVENT_PATH"
          echo "$FROM_OUTSIDE"
      - run: echo "$GITHUB_ACTION ${{ github.action }}"
      - run: echo "$GITHUB_ACTION" # ${{ github.action }}
      - run: echo "${{ github.event.pull_request.title }} ${{ github.event.number }} ${{ github.repository }} ${{ github.job }} ${{ github.workspace == env.GITHUB_WORKSPACE }}"
`)
	payload, err := expr.ParseJSON(`{"number": 7, "pull_request": {"title": "Fix it"}}`)
	if err != nil {
		t.Fatal(err)
	}
	h.o.Event = "pull_request"
	h.o.Payload = payload.(*expr.Object)
	h.o.GitHub["head_ref"] = "feature"
	h.o.GitHub["base_ref"] = "main"
	h.o.GitHub["ref"] = "refs/pull/7/merge"
	h.o.Env = append(os.Environ(), "FROM_OUTSIDE=kept")
	r := h.run(context.Background())
	check(t, "log", r.lines("a"), `octo/demo octo abc123 refs/pull/7/merge 7/merge branch
pull_request Context a named ions true true
Linux X64 feature main
in the workspace
1
kept
__run __run
__run_2
Fix it 7 octo/demo a false`)
}

func TestSelectedJobs(t *testing.T) {
	src := `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo a
  b:
    needs: a
    runs-on: ubuntu-latest
    steps:
      - run: echo b
  c:
    runs-on: ubuntu-latest
    steps:
      - run: echo c
`
	h := prepare(t, src)
	h.o.Jobs = []string{"b"}
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success b=success")

	h = prepare(t, src)
	h.o.Jobs = []string{"nope"}
	if _, err := Run(context.Background(), h.o); err == nil {
		t.Error("an unknown job: no error")
	}
}

func TestParallelJobs(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          touch a.started
          while [ ! -f b.started ]; do sleep 0.05; done
  b:
    runs-on: ubuntu-latest
    steps:
      - run: |
          touch b.started
          while [ ! -f a.started ]; do sleep 0.05; done
  m:
    needs: [a, b]
    runs-on: ubuntu-latest
    strategy:
      max-parallel: 1
      matrix:
        n: [1, 2]
    steps:
      - run: |
          test ! -f busy
          touch busy
          sleep 0.2
          rm busy
`)
	h.o.Parallel = 2
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r := h.run(ctx)
	check(t, "conclusion", r.conclusion, "success")
}

func TestInvalidAtRunTime(t *testing.T) {
	r := runWorkflow(t, `
on: push
jobs:
  matrix:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        os: ${{ fromJSON('"not a list"') }}
    steps:
      - run: echo never
  condition:
    if: fromJSON('{') == 1
    runs-on: ubuntu-latest
    steps:
      - run: echo never
  step:
    runs-on: ubuntu-latest
    steps:
      - run: echo "${{ fromJSON('{') }}"
      - if: always()
        run: echo "${{ job.status }}"
`)
	check(t, "jobs", r.jobs(), "matrix=failure condition=failure step=failure")
	m := r.find(event.JobPlanned, "matrix")[0]
	if !m.Skipped || m.Reason != event.ReasonInvalid || !strings.Contains(m.Detail, "'os'") {
		t.Errorf("job.planned of matrix = %+v", m)
	}
	check(t, "steps", r.steps("step"), "failure success")
	check(t, "log", r.lines("step"), "failure")
	if !strings.Contains(r.annotations("step"), "fromJSON") {
		t.Errorf("annotations = %s", r.annotations("step"))
	}
}

func TestPlan(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  list:
    runs-on: ubuntu-latest
    outputs:
      m: ${{ steps.x.outputs.m }}
    steps:
      - id: x
        run: echo never
  build:
    needs: list
    runs-on: ubuntu-latest
    strategy:
      matrix: ${{ fromJSON(needs.list.outputs.m) }}
    steps:
      - run: echo never
  test:
    needs: list
    runs-on: ${{ matrix.os }}
    strategy:
      matrix:
        os: [ubuntu-latest, windows-latest]
    steps:
      - run: echo never
  docs:
    if: github.event_name == 'release'
    runs-on: ubuntu-latest
    steps:
      - run: echo never
  action:
    runs-on: windows-latest
    steps:
      - run: echo never
  behind:
    needs: action
    runs-on: ubuntu-latest
    steps:
      - run: echo never
`)
	if err := Plan(h.o); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range h.events {
		switch e.Kind {
		case event.RunStarted:
		case event.JobPlanned:
			s := e.Key + ":"
			if e.Skipped {
				s += "skipped:"
			}
			got = append(got, s+e.Reason)
		default:
			t.Errorf("a plan reported %s", e.Kind)
		}
	}
	check(t, "plan", strings.Join(got, " "),
		"list: build:deferred test[0]: test[1]:skipped:runner docs:skipped:condition action:skipped:runner behind:skipped:needs")
}

func TestRunCannotStart(t *testing.T) {
	h := prepare(t, "on: push\njobs:\n  a:\n    runs-on: x\n    steps:\n      - run: echo\n")
	h.o.Dir = filepath.Join(h.o.Dir, "missing")
	if _, err := Run(context.Background(), h.o); err == nil {
		t.Error("a workspace that is not there: no error")
	}
	if _, err := Run(context.Background(), Options{}); err == nil {
		t.Error("no workflow: no error")
	}
}

func TestEveryJobHasItsOwnWorkspace(t *testing.T) {
	h := prepare(t, `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: |
          ls -A | wc -l | tr -d ' '
          echo made > made-by-a
          basename "$PWD"
      - run: test "$(cat "${{ github.workspace }}/made-by-a")" = made && echo same folder in the next step
  b:
    needs: a
    runs-on: ubuntu-latest
    steps:
      - run: test ! -e made-by-a && echo not here
`)
	h.o.InPlace = false
	if err := os.WriteFile(filepath.Join(h.o.Dir, "in-the-repository"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success b=success")
	// The workspace starts empty and is named after the repository.
	check(t, "a", r.lines("a"), "0\ndemo\nsame folder in the next step")
	check(t, "b", r.lines("b"), "not here")
	if _, err := os.Stat(filepath.Join(h.o.Dir, "made-by-a")); err == nil {
		t.Error("a step wrote to the folder of the repository")
	}
}

// GitHub takes timeout-minutes in whole minutes (recording
// fidelity-timeout-fractions): 0.5 sets no limit, and 1.5 is one minute.
func TestTimeoutFractions(t *testing.T) {
	o := &Options{Minute: time.Second}
	for _, c := range []struct {
		in   float64
		want time.Duration
	}{{0.5, 0}, {0.05, 0}, {1.5, time.Second}, {2, 2 * time.Second}} {
		if got := o.minutes(c.in); got != c.want {
			t.Errorf("minutes(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}
