package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/host"
	"github.com/dil-eight/ions/internal/workflow"
)

// Phases of a step that uses an action: the step itself, and the pre and post
// of the action, which run before the first step and after the last.
const (
	phaseMain = ""
	phasePre  = "pre"
	phasePost = "post"
	// phasePull is the step that pulls the image of a container action
	// before the first step.
	phasePull = "pull"
	// phaseBuild is the step that builds the image of a container action
	// from GitHub that has a Dockerfile, before the first step of the job.
	phaseBuild = "build"
	// phaseInit and phaseStop are the steps that start and remove the
	// containers of a job.
	phaseInit = "init-containers"
	phaseStop = "stop-containers"
)

// stepRun is one step while it runs.
type stepRun struct {
	j *jobRun
	f *frame
	// outer is the step that uses the composite action this step is a part
	// of, or nil.
	outer *stepRun
	step  *workflow.Step
	phase string
	// act is the action of a step that uses one.
	act *actionRun
	// boxed is set while the step runs a process in the container of the job.
	boxed bool
	// ownImage is set for a step that runs the container of a Docker
	// action, which gets the environment of the step and not that of this
	// machine.
	ownImage bool
	// number is the number the events of the step carry; a step of a
	// composite action has that of the step that uses it. uid is
	// different for every step that runs, and names its files.
	number, uid int
	name        string
	action      string
	ctx         *expr.Context

	mu      sync.Mutex
	outputs *expr.Object
	// saved is what the step asked to keep for the post of its action.
	saved map[string]string
	// stopToken is set while the step has switched workflow commands off;
	// the same token as a command switches them on again.
	stopToken string
	// errored is set once the step has reported an error.
	errored bool
	// inner is what the steps of the composite action this step uses wrote
	// to GITHUB_STEP_SUMMARY: GitHub shows it in the summary of the job,
	// so it is told with the summary of this step.
	inner strings.Builder
}

// emits reports whether the step has events of its own: those of a composite
// action are told as lines of the step that uses it.
func (s *stepRun) emits() bool { return s.outer == nil }

// statusOf is what success(), failure() and cancelled() answer from for a
// step of a frame.
func (j *jobRun) statusOf(f *frame) expr.Status {
	switch {
	case j.in.soft.Err() != nil:
		return expr.StatusCancelled
	case f.failed:
		return expr.StatusFailure
	}
	return expr.StatusSuccess
}

// containerStep is the step of the job that starts or removes its containers:
// one the workflow does not have.
func containerStep() *workflow.Step {
	cond, _ := expr.ParseCondition("always()")
	return &workflow.Step{If: cond}
}

// runSteps runs the pre of the actions, the steps, and the post of the
// actions.
func (j *jobRun) runSteps() {
	containers := j.wantsContainers()
	if containers {
		j.runStep(j.root, containerStep(), nil, phaseInit, nil)
	}
	j.pre()
	for _, step := range j.in.js.job.Steps {
		j.runStep(j.root, step, nil, phaseMain, nil)
	}
	j.post()
	if containers && !j.noStop {
		j.runStep(j.root, containerStep(), nil, phaseStop, nil)
	}
}

// runStep runs a step, or skips it, records its result in the steps context
// of its frame, and gives its conclusion.
func (j *jobRun) runStep(f *frame, step *workflow.Step, outer *stepRun, phase string, act *actionRun) string {
	in, r := j.in, j.in.r
	start := r.o.now()
	// The pre and post of an action answer to the state of the job.
	status := j.statusOf(f)
	if phase != phaseMain {
		status = j.statusOf(j.root)
	}
	if f == j.root || phase != phaseMain {
		j.job.Set("status", statusText(j.statusOf(j.root)))
	}

	j.seq++
	s := &stepRun{j: j, f: f, outer: outer, step: step, phase: phase, act: act, uid: j.seq, outputs: expr.NewObject()}
	switch {
	case outer != nil:
		s.number = outer.number
	case phase != phaseMain:
		j.extra++
		s.number = len(in.js.job.Steps) + j.extra
	default:
		s.number = step.Index + 1
	}

	// The env of the step is worked out before its name and its condition,
	// which may read it.
	env := copyObject(f.env)
	named := copyObject(f.named)
	named.Set("env", env)
	github := expr.NewObject()
	if g, ok := named.Get("github"); ok {
		github = copyObject(g.(*expr.Object))
	}
	if f.actionPath != "" {
		github.Set("action_path", j.exprPath(f.actionPath))
	}
	github.Set("action_repository", f.actionRepo)
	github.Set("action_ref", f.actionRef)
	named.Set("github", github)
	s.ctx = &expr.Context{Named: named, Status: status, Workspace: j.workspace, Open: j.openForHash}
	envErr := addEnv(env, step.Env, s.ctx)

	// GitHub works the name out twice over. A name that reads only what the
	// job knows from the start is worked out then, when the step has no
	// github.action yet, and the job has no id and no status; a name that
	// reads env, steps or runner is worked out as the step starts.
	deferred := readsRuntime(step)
	script, scriptErr := "", error(nil)
	nameCtx := s.ctx
	if !deferred {
		nameCtx = atJobStart(s.ctx)
	}
	if step.Run != nil {
		script, scriptErr = step.Run.Text(nameCtx)
	}
	s.setName(script, scriptErr, nameCtx, phase, act)

	// github.action is the id of the step; a step without one is __run, then
	// __run_2, __run_3, or a name made of the action it uses.
	switch {
	case phase == phaseInit || phase == phaseStop:
		s.action = ""
	case s.outer != nil:
		// The steps of a composite action all have the name of the step that
		// uses it.
		s.action = s.outer.action
	case act != nil && act.contextName != "":
		s.action = act.contextName
	case step.ID != "":
		s.action = step.ID
	case step.Run != nil:
		s.action = f.contextName("__run")
	default:
		s.action = f.contextName(contextNameOf(step.Uses))
	}
	if act != nil && act.contextName == "" {
		act.contextName = s.action
	}
	github.Set("action", s.action)
	if step.Run != nil {
		script, scriptErr = step.Run.Text(s.ctx)
	}
	if deferred {
		s.setName(script, scriptErr, s.ctx, phase, act)
	}

	cond := step.If
	switch {
	case phase == phasePre && act != nil:
		cond = act.loaded.action.Runs.PreIf
	case phase == phasePost && act != nil:
		cond = act.loaded.action.Runs.PostIf
	case phase == phasePull, phase == phaseBuild, phase == phaseInit:
		cond, _ = expr.ParseCondition("success()")
	case phase == phaseStop:
		cond, _ = expr.ParseCondition("always()")
	}

	outcome, exitCode := "", (*int)(nil)
	condCtx := s.ctx
	if (phase == phasePre || phase == phasePost) && act != nil {
		// The condition of the pre and the post of an action reads the
		// inputs of the action.
		if inputs, ierr := s.inputs(act.loaded, false); ierr == nil {
			named := copyObject(s.ctx.Named)
			named.Set("inputs", inputs)
			condCtx = &expr.Context{Named: named, Status: s.ctx.Status, Workspace: s.ctx.Workspace, Open: s.ctx.Open}
		}
	}
	holds, err := cond.Holds(condCtx)
	switch {
	case envErr != nil:
		outcome = s.fail("The env of the step: " + r.mask(envErr.Error()))
	case err != nil:
		outcome = s.fail("The condition of the step: " + r.mask(err.Error()))
	case !holds:
		outcome = event.Skipped
		if s.emits() {
			r.emit(event.Event{Kind: event.StepFinished, Job: in.js.job.ID, Key: in.key, Step: s.number, StepID: step.ID,
				Name: s.name, Conclusion: event.Skipped, Outcome: event.Skipped})
		}
	case scriptErr != nil:
		outcome = s.fail(r.mask(scriptErr.Error()))
	default:
		s.begin()
		outcome, exitCode = s.execute(script, env)
	}

	conclusion := outcome
	if outcome == event.Failure && step.ContinueOnError != nil {
		// Only the boolean true lets a step fail: GitHub takes 1, 'true'
		// and null for no, and says the value is not valid.
		v, err := step.ContinueOnError.Eval(s.ctx)
		if err == nil && v == true {
			conclusion = event.Success
		} else if _, ok := v.(bool); err == nil && !ok {
			in.annotate(s.number, "error", "The step failed and an error occurred when attempting to determine whether to continue on error.")
			in.annotate(s.number, "error", r.mask(fmt.Sprintf("The template is not valid. %s (Line: %d, Col: %d): Unexpected value '%s'",
				r.workflowFile(), step.ContinueOnError.Line, step.ContinueOnError.Column, expr.ToString(v))))
		}
	}
	if conclusion == event.Failure {
		f.failed = true
		if phase != phaseMain {
			// A pre or post of an action that failed fails the job, whatever
			// action it was a step of.
			j.root.failed = true
		}
	}
	if outcome == event.Cancelled {
		f.cancelled = true
		if phase != phaseMain {
			j.root.cancelled = true
		}
	}

	ms := r.o.now().Sub(start).Milliseconds()
	if outcome != event.Skipped {
		s.end(conclusion, outcome, exitCode, ms)
	}
	if s.emits() {
		in.steps = append(in.steps, event.StepSummary{Step: s.number, StepID: step.ID, Name: s.name,
			Conclusion: conclusion, Outcome: outcome, ExitCode: exitCode, DurationMS: ms})
	}
	if step.ID != "" && phase == phaseMain {
		f.steps.Set(step.ID, expr.NewObject().
			Set("outputs", s.outputs).
			Set("outcome", outcome).
			Set("conclusion", conclusion))
	}
	return conclusion
}

// begin tells that the step starts.
func (s *stepRun) begin() {
	in := s.j.in
	if s.emits() {
		in.r.emit(event.Event{Kind: event.StepStarted, Job: in.js.job.ID, Key: in.key, Step: s.number, StepID: s.step.ID, Name: s.name})
		return
	}
	in.r.emit(event.Event{Kind: event.Log, Job: in.js.job.ID, Key: in.key, Step: s.number, Line: s.name, Group: "start"})
}

// end tells how the step ended.
func (s *stepRun) end(conclusion, outcome string, exitCode *int, ms int64) {
	in, r := s.j.in, s.j.in.r
	if !s.emits() {
		if summary := s.summary(); summary != "" {
			top := s.outer
			for top.outer != nil {
				top = top.outer
			}
			top.mu.Lock()
			top.inner.WriteString(summary)
			top.mu.Unlock()
		}
		r.emit(event.Event{Kind: event.Log, Job: in.js.job.ID, Key: in.key, Step: s.number, Group: "end"})
		return
	}
	finished := event.Event{Kind: event.StepFinished, Job: in.js.job.ID, Key: in.key, Step: s.number, StepID: s.step.ID,
		Name: s.name, Conclusion: conclusion, Outcome: outcome, ExitCode: exitCode, DurationMS: &ms}
	s.mu.Lock()
	inner := s.inner.String()
	s.mu.Unlock()
	finished.Outputs, finished.StepSummary = s.maskedOutputs(), s.summary()+inner
	r.emit(finished)
}

// setName gives the step its name, with Pre, Post or Pull in front for the
// steps of an action that are not its main one.
func (s *stepRun) setName(script string, scriptErr error, ctx *expr.Context, phase string, act *actionRun) {
	s.name = s.displayName(script, scriptErr, ctx)
	switch phase {
	case phasePre:
		s.name = "Pre " + s.name
	case phasePost:
		s.name = "Post " + s.name
	case phasePull:
		s.name = "Pull " + strings.TrimPrefix(act.loaded.action.Runs.Image, "docker://")
	case phaseBuild:
		s.name = "Build " + s.step.Uses
	case phaseInit:
		s.name = "Initialize containers"
	case phaseStop:
		s.name = "Stop containers"
	}
}

// readsRuntime reports whether the name of a step reads a context that is
// only there when the step runs: env, steps or runner.
func readsRuntime(step *workflow.Step) bool {
	node := step.Name
	if node == nil {
		node = step.Run
	}
	found := false
	node.Templates(func(n *workflow.Node) {
		for _, name := range n.Template.NamedValues() {
			switch strings.ToLower(name) {
			case "env", "steps", "runner":
				found = true
			}
		}
	})
	return found
}

// atJobStart gives the contexts as the job has them before its first step:
// github without the action and the job, and a job that knows its workflow
// file and has no status.
func atJobStart(ctx *expr.Context) *expr.Context {
	named := copyObject(ctx.Named)
	if g, ok := named.Get("github"); ok {
		github := copyObject(g.(*expr.Object))
		github.Set("action", "")
		github.Set("job", "")
		named.Set("github", github)
	}
	// The job knows which file it is of, and not yet how it goes.
	job := expr.NewObject()
	if j, ok := named.Get("job"); ok {
		if jo, ok := j.(*expr.Object); ok {
			for _, key := range jo.Keys() {
				if strings.HasPrefix(key, "workflow_") {
					v, _ := jo.Get(key)
					job.Set(key, v)
				}
			}
		}
	}
	named.Set("job", job)
	c := *ctx
	c.Named = named
	return &c
}

// displayName is the name GitHub shows for a step: its name key, or "Run"
// and the first line of its script.
func (s *stepRun) displayName(script string, scriptErr error, ctx *expr.Context) string {
	r, step := s.j.in.r, s.step
	if step.Name != nil {
		if name, err := step.Name.Text(ctx); err == nil && name != "" {
			return r.mask(name)
		}
		return step.Name.Raw
	}
	switch {
	case step.Run == nil:
		return "Run " + strings.TrimPrefix(step.Uses, "docker://")
	case scriptErr != nil:
		return "Run " + firstLine(step.Run.Raw)
	}
	return r.mask("Run " + firstLine(script))
}

// fail reports a step that fails before it starts.
func (s *stepRun) fail(message string) string {
	s.begin()
	s.annotateError(message)
	return event.Failure
}

// annotateError reports an error of the step.
func (s *stepRun) annotateError(message string) {
	s.mu.Lock()
	s.errored = true
	s.mu.Unlock()
	s.j.in.annotate(s.number, "error", message)
}

// text evaluates a key of the step that falls back to the defaults of the
// job and of the workflow.
func (s *stepRun) text(nodes ...*workflow.Node) (string, error) {
	for _, node := range nodes {
		if node != nil {
			return node.Text(s.ctx)
		}
	}
	return "", nil
}

// execute runs the step. It gives the outcome and, when a process ran to its
// end, its exit code.
func (s *stepRun) execute(script string, env *expr.Object) (string, *int) {
	if s.step.Run == nil {
		return s.executeUses(env)
	}
	j, in := s.j, s.j.in
	r, job, step := in.r, in.js.job, s.step
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}

	shellName, err := s.text(step.Shell, job.Defaults.Shell, r.w.Defaults.Shell)
	if err != nil {
		return fail("The shell of the step: %v", err)
	}
	if j.contSpec != nil {
		return s.executeInBox(shellName, script, env)
	}
	dir, err := s.text(step.WorkingDirectory, job.Defaults.WorkingDirectory, r.w.Defaults.WorkingDirectory)
	if err != nil {
		return fail("The working directory of the step: %v", err)
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(j.workspace, dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fail("The working directory '%s' does not exist.", dir)
	}
	return s.supervise(env, nil, func(ctx context.Context, penv []string) (int, error) {
		// The program of the shell is looked for where the PATH of the step
		// says: an earlier step may have put it there.
		shell, err := host.ResolveShellIn(shellName, shellFamily(in.runsOn, r.o.goos), penv)
		if err != nil {
			return -1, err
		}
		return host.Script{
			Shell:          shell,
			Body:           script,
			Dir:            dir,
			Env:            penv,
			TempDir:        j.files,
			Output:         s.output,
			InterruptGrace: r.o.interruptGrace,
			TerminateGrace: r.o.terminateGrace,
		}.Run(ctx)
	}, "Process completed with exit code %d.")
}

// executeInBox runs the script of a step in the container of the job.
func (s *stepRun) executeInBox(shellName, script string, env *expr.Object) (string, *int) {
	j, in := s.j, s.j.in
	r, job, step := in.r, in.js.job, s.step
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}
	c := j.inBox()
	if c == nil {
		return fail("Value cannot be null. (Parameter 'ContainerId')")
	}
	shell, err := host.ResolveShellInContainer(shellName)
	if err != nil {
		return fail("%v", err)
	}
	dir, err := s.text(step.WorkingDirectory, job.Defaults.WorkingDirectory, r.w.Defaults.WorkingDirectory)
	if err != nil {
		return fail("The working directory of the step: %v", err)
	}
	dir = strings.ReplaceAll(dir, `\`, "/")
	if !strings.HasPrefix(dir, "/") {
		dir = path.Join(c.toBox(j.workspace), dir)
	}
	s.boxed = true
	return s.supervise(env, nil, func(ctx context.Context, penv []string) (int, error) {
		file, err := host.WriteScript(j.files, shell, script)
		if err != nil {
			return -1, err
		}
		defer os.Remove(file)
		program, args := shell.Command(c.toBox(file))
		return s.execInBox(ctx, dir, program, args, penv)
	}, "Process completed with exit code %d.")
}

// supervise runs what a step starts with the limits of the step: its time,
// the cancelling of the job, and the files for the runner. start runs the
// process with the environment it is given. It gives the outcome and, when
// the process ran to its end, its exit code.
func (s *stepRun) supervise(env *expr.Object, extra [][2]string, start func(ctx context.Context, penv []string) (int, error), exitText string) (string, *int) {
	j, in := s.j, s.j.in
	r, step := in.r, s.step
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}

	var timeout time.Duration
	var limit int
	if step.TimeoutMinutes != nil {
		v, err := step.TimeoutMinutes.Eval(s.ctx)
		if err != nil {
			return fail("The time limit of the step: %v", err)
		}
		// A value that is not a number is no limit, and GitHub says so.
		if _, ok := v.(float64); !ok {
			in.annotate(s.number, "error", "An error occurred when attempting to determine the step timeout.")
			in.annotate(s.number, "error", r.mask(fmt.Sprintf("The template is not valid. %s (Line: %d, Col: %d): Unexpected value '%s'",
				r.workflowFile(), step.TimeoutMinutes.Line, step.TimeoutMinutes.Column, expr.ToString(v))))
		} else if minutes := expr.ToNumber(v); !math.IsNaN(minutes) && minutes > 0 {
			timeout = r.o.minutes(minutes)
			limit = int(math.Floor(minutes))
		}
	}

	files, err := j.commandFiles(s.uid)
	if err != nil {
		return fail("%v", err)
	}
	// The step is stopped when the job is, unless its condition held with
	// the job already stopped: then it is one that runs because of that.
	// A job that is stopped between the condition and this point stops the
	// step at once.
	ctx, cancel := context.WithCancel(r.hard)
	defer cancel()
	if s.ctx.Status != expr.StatusCancelled {
		stop := context.AfterFunc(in.soft, cancel)
		defer stop()
	}
	var timedOut atomic.Bool
	if timeout > 0 {
		timer := time.AfterFunc(timeout, func() {
			timedOut.Store(true)
			cancel()
		})
		defer timer.Stop()
	}

	code, runErr := start(ctx, j.processEnv(s, env, files, extra))

	outcome, exitCode := event.Success, (*int)(nil)
	switch {
	case timedOut.Load():
		outcome = event.Failure
		s.annotateError(fmt.Sprintf("The action '%s' has timed out after %d minutes.", s.name, limit))
	case errors.Is(runErr, context.Canceled):
		outcome = event.Cancelled
		s.annotateError("The operation was canceled.")
	case runErr != nil:
		outcome = event.Failure
		s.annotateError(r.mask(runErr.Error()))
	default:
		exitCode = &code
		if code != 0 {
			outcome = event.Failure
			s.mu.Lock()
			said := s.errored
			s.mu.Unlock()
			// An action tells why it failed; a script only that it did. A
			// container action that fails says nothing more on GitHub.
			if exitText != "" && (!said || s.step.Run != nil) {
				s.annotateError(fmt.Sprintf(exitText, code))
			}
		}
	}

	// What the step wrote for the runner counts also when it failed.
	if err := s.readFiles(files); err != nil {
		s.annotateError(r.mask(err.Error()))
		if outcome == event.Success {
			outcome = event.Failure
		}
	}
	s.checkSummary(files.summary)
	return outcome, exitCode
}

// summaryLimit is the size GitHub takes a step summary up to, in bytes.
const summaryLimit = 1024 * 1024

// checkSummary drops a summary that is larger than GitHub takes, with the
// error GitHub gives; the step does not fail for it.
func (s *stepRun) checkSummary(file string) {
	info, err := os.Stat(file)
	if err != nil || info.Size() <= summaryLimit {
		return
	}
	s.annotateError(fmt.Sprintf("$GITHUB_STEP_SUMMARY upload aborted, supports content up to a size of %dk, got %dk. "+
		"For more information see: https://docs.github.com/actions/using-workflows/workflow-commands-for-github-actions#adding-a-markdown-summary",
		summaryLimit/1024, info.Size()/1024))
	_ = os.Remove(file)
}

// output takes a line the process wrote: a workflow command, or a line of
// the log.
func (s *stepRun) output(line string) {
	in := s.j.in
	r := in.r
	s.mu.Lock()
	defer s.mu.Unlock()

	log := event.Event{Kind: event.Log, Job: in.js.job.ID, Key: in.key, Step: s.number}
	plainLine := func() {
		log.Line, log.Masked = r.masker.Mask(line)
		r.emit(log)
	}

	cmd := host.ParseCommand(line)
	if s.stopToken != "" {
		if cmd != nil && cmd.Name == strings.ToLower(s.stopToken) {
			s.stopToken = ""
			return
		}
		plainLine()
		return
	}
	if cmd == nil {
		plainLine()
		return
	}
	switch cmd.Name {
	case "error", "warning", "notice":
		number := func(key string) int {
			n, _ := strconv.Atoi(cmd.Props[key])
			return n
		}
		if cmd.Name == "error" {
			s.errored = true
		}
		if cmd.Message == "" {
			// GitHub keeps no annotation without a message.
			break
		}
		file := cmd.Props["file"]
		line, endLine, col, endCol := number("line"), number("endLine"), number("col"), number("endColumn")
		line, endLine, col, endCol = annotationPlace(file != "", line, endLine, col, endCol)
		r.emit(event.Event{Kind: event.Annotation, Job: in.js.job.ID, Key: in.key, Step: s.number,
			Level: cmd.Name, Message: r.mask(cmd.Message), Title: r.mask(cmd.Props["title"]), File: file,
			StartLine: line, EndLine: endLine, StartCol: col, EndCol: endCol})
	case "debug":
		log.Debug = true
		log.Line, log.Masked = r.masker.Mask(cmd.Message)
		r.emit(log)
	case "group":
		log.Group = "start"
		log.Line, log.Masked = r.masker.Mask(cmd.Message)
		r.emit(log)
	case "endgroup":
		log.Group = "end"
		r.emit(log)
	case "add-mask":
		r.masker.Add(cmd.Message)
	case "stop-commands":
		s.stopToken = cmd.Message
	case "echo":
		// Commands are not echoed.
	case "save-state":
		s.deprecatedCommand(cmd.Name)
		if name := cmd.Props["name"]; name != "" {
			if s.saved == nil {
				s.saved = map[string]string{}
			}
			s.saved[name] = cmd.Message
		}
	case "set-output":
		s.deprecatedCommand(cmd.Name)
		if name := cmd.Props["name"]; name != "" {
			s.outputs.Set(name, cmd.Message)
		}
	case "set-env", "add-path":
		r.emit(event.Event{Kind: event.Annotation, Job: in.js.job.ID, Key: in.key, Step: s.number, Level: "error",
			Message: fmt.Sprintf("The `%s` command is disabled. Please upgrade to using Environment Files.", cmd.Name)})
	default:
		plainLine()
	}
}

func (s *stepRun) maskedOutputs() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	outputs := stringMap(s.outputs)
	for name, value := range outputs {
		outputs[name] = s.j.in.r.mask(value)
	}
	return outputs
}

// commandFiles are the files a step writes to for the runner.
type commandFiles struct {
	env, output, path, summary, state string
}

func (j *jobRun) commandFiles(uid int) (commandFiles, error) {
	var f commandFiles
	for name, target := range map[string]*string{
		"set_env": &f.env, "set_output": &f.output, "add_path": &f.path, "step_summary": &f.summary, "save_state": &f.state,
	} {
		file := fmt.Sprintf("%s_%d", name, uid)
		*target = filepath.Join(j.files, file)
		if j.filesRoot == nil {
			if err := os.WriteFile(*target, nil, 0o600); err != nil {
				return f, err
			}
			continue
		}
		// The container may have put a link there already, to a file of
		// this machine: it is replaced, not written through.
		j.filesRoot.Remove(file)
		out, err := j.filesRoot.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return f, err
		}
		// The user of the container is not the user of this machine.
		err = out.Chmod(0o666)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return f, err
		}
	}
	return f, nil
}

// readRunnerFile reads a file of the runner that a step wrote. In a job in a
// container it is read through the folder's os.Root, and only if it is still
// a regular file: a link a step put in its place is not followed.
func (j *jobRun) readRunnerFile(file string) ([]byte, error) {
	if j.filesRoot == nil {
		return os.ReadFile(file)
	}
	name := filepath.Base(file)
	info, err := j.filesRoot.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not the file it was: a step put a link or something else in its place, which ions does not read", j.seenPath(file))
	}
	f, err := j.filesRoot.OpenFile(name, os.O_RDONLY|openNoWait, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not the file it was: a step put something else in its place, which ions does not read", j.seenPath(file))
	}
	return io.ReadAll(f)
}

// stepSummaries keeps what the steps wrote to GITHUB_STEP_SUMMARY.
func (s *stepRun) summary() string {
	data, err := s.j.readRunnerFile(filepath.Join(s.j.files, fmt.Sprintf("step_summary_%d", s.uid)))
	if err != nil {
		return ""
	}
	return s.j.in.r.mask(host.DecodeText(data))
}

// readFiles takes in what the step wrote to GITHUB_ENV, GITHUB_OUTPUT,
// GITHUB_PATH and GITHUB_STATE.
func (s *stepRun) readFiles(files commandFiles) error {
	j := s.j
	read := func(file, command string) ([]host.Pair, error) {
		data, err := j.readRunnerFile(file)
		if err != nil {
			return nil, err
		}
		pairs, err := host.ParseEnvFile(host.DecodeText(data))
		if err != nil {
			return nil, fmt.Errorf("Unable to process file command '%s' successfully: %v", command, err)
		}
		return pairs, nil
	}

	env, err := read(files.env, "env")
	if err != nil {
		return err
	}
	for _, p := range env {
		s.f.setEnv(p.Name, p.Value)
	}
	outputs, err := read(files.output, "output")
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, p := range outputs {
		s.outputs.Set(p.Name, p.Value)
	}
	s.mu.Unlock()
	state, err := read(files.state, "save-state")
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, p := range state {
		if s.saved == nil {
			s.saved = map[string]string{}
		}
		s.saved[p.Name] = p.Value
	}
	if s.act != nil {
		for name, value := range s.saved {
			s.act.state[name] = value
		}
	}
	s.mu.Unlock()
	data, err := os.ReadFile(files.path)
	if err != nil {
		return err
	}
	for _, p := range host.ParsePathFile(host.DecodeText(data)) {
		j.paths = append([]string{p}, j.paths...)
	}
	return nil
}

// processEnv is the environment of a process of a step: that of ions, the
// variables GitHub sets, the env context, what the step is given besides,
// and PATH with what steps added.
func (j *jobRun) processEnv(s *stepRun, env *expr.Object, files commandFiles, extra [][2]string) []string {
	in := j.in
	r := in.r
	// Windows does not tell Path from PATH, so there a name stands for all
	// its spellings, and the last one written is the one that is kept.
	key := func(name string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(name)
		}
		return name
	}
	values, names := map[string]string{}, map[string]string{}
	var order []string
	set := func(name, value string) {
		k := key(name)
		if _, ok := values[k]; !ok {
			order = append(order, k)
		}
		values[k], names[k] = value, name
	}
	boxed := s.boxed && j.inBox() != nil
	if !boxed && !s.ownImage {
		// A process in a container has what the image gives it, not the
		// environment of this machine.
		for _, kv := range r.o.Env {
			if name, value, ok := strings.Cut(kv, "="); ok && name != "" {
				set(name, value)
			}
		}
	}

	github := func(key string) string {
		g, _ := j.named.Get("github")
		v, _ := g.(*expr.Object).Get(key)
		return expr.ToString(v)
	}
	set("CI", "true")
	set("GITHUB_ACTIONS", "true")
	for name, key := range map[string]string{
		"GITHUB_WORKFLOW": "workflow", "GITHUB_RUN_ID": "run_id", "GITHUB_RUN_NUMBER": "run_number",
		"GITHUB_RUN_ATTEMPT": "run_attempt", "GITHUB_JOB": "job", "GITHUB_ACTOR": "actor",
		"GITHUB_TRIGGERING_ACTOR": "triggering_actor", "GITHUB_REPOSITORY": "repository",
		"GITHUB_REPOSITORY_OWNER": "repository_owner", "GITHUB_EVENT_NAME": "event_name",
		"GITHUB_SHA": "sha",
		"GITHUB_REF": "ref", "GITHUB_REF_NAME": "ref_name", "GITHUB_REF_TYPE": "ref_type",
		"GITHUB_HEAD_REF": "head_ref", "GITHUB_BASE_REF": "base_ref", "GITHUB_SERVER_URL": "server_url",
		"GITHUB_API_URL": "api_url", "GITHUB_GRAPHQL_URL": "graphql_url",
	} {
		set(name, github(key))
	}
	// The paths of this machine, which are those of the container below for
	// a job in one.
	set("GITHUB_EVENT_PATH", j.eventHost)
	set("GITHUB_WORKSPACE", j.workspace)
	set("GITHUB_REF_PROTECTED", "false")
	set("GITHUB_ACTION", s.action)
	if s.f.actionPath != "" {
		set("GITHUB_ACTION_PATH", s.f.actionPath)
	}
	// Where the action of the step is from, for those from GitHub.
	actionRepo, actionRef := s.f.actionRepo, s.f.actionRef
	if s.act != nil && s.act.loaded != nil && s.act.loaded.ref.Kind == action.Remote {
		actionRepo, actionRef = s.act.loaded.ref.Repository(), s.act.loaded.ref.Version
	}
	set("GITHUB_ACTION_REPOSITORY", actionRepo)
	set("GITHUB_ACTION_REF", actionRef)
	set("GITHUB_ENV", files.env)
	set("GITHUB_OUTPUT", files.output)
	set("GITHUB_PATH", files.path)
	set("GITHUB_STEP_SUMMARY", files.summary)
	set("GITHUB_STATE", files.state)
	set("RUNNER_NAME", "ions")
	set("RUNNER_OS", runnerOS(r.o.goos))
	set("RUNNER_ARCH", runnerArch(r.o.goarch))
	set("RUNNER_ENVIRONMENT", "self-hosted")
	set("RUNNER_TEMP", j.temp)
	set("RUNNER_TOOL_CACHE", j.toolCache)
	// The same folder, under the name that older tools and the setup scripts
	// of the tool cache look for.
	set("AGENT_TOOLSDIRECTORY", j.toolCache)
	// The folder that holds the workspace of the job.
	set("RUNNER_WORKSPACE", filepath.Dir(j.workspace))
	set("GITHUB_WORKFLOW_REF", github("workflow_ref"))
	set("GITHUB_WORKFLOW_SHA", github("workflow_sha"))
	set("GITHUB_RETENTION_DAYS", "90")
	if boxed {
		c := j.inBox()
		for _, name := range []string{"GITHUB_WORKSPACE", "GITHUB_ACTION_PATH", "GITHUB_ENV", "GITHUB_OUTPUT", "GITHUB_PATH",
			"GITHUB_STEP_SUMMARY", "GITHUB_STATE", "RUNNER_TEMP", "RUNNER_TOOL_CACHE", "AGENT_TOOLSDIRECTORY"} {
			if v, ok := values[key(name)]; ok {
				set(name, c.toBox(v))
			}
		}
		set("RUNNER_WORKSPACE", path.Dir(c.toBox(j.workspace)))
		if values[key("GITHUB_EVENT_PATH")] != "" {
			set("GITHUB_EVENT_PATH", boxEvent)
		}
		set("HOME", boxHome)
		set("RUNNER_OS", "Linux")
		set("RUNNER_ARCH", runnerArch(r.dockerArch))
	}

	for _, name := range env.Keys() {
		v, _ := env.Get(name)
		set(name, expr.ToString(v))
	}
	for _, kv := range extra {
		set(kv[0], kv[1])
	}
	if len(j.paths) > 0 {
		list := append([]string{}, j.paths...)
		sep := string(os.PathListSeparator)
		rest := values[key("PATH")]
		if boxed {
			sep = ":"
			if rest == "" {
				rest = j.inBox().path
			}
		}
		if rest != "" {
			list = append(list, rest)
		}
		set("PATH", strings.Join(list, sep))
	}

	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, names[k]+"="+values[k])
	}
	return out
}

// annotationPlace is the place GitHub keeps for an annotation, as recorded in
// fidelity-annotations.yml. Without a file there is no place. A line alone is
// the end line too, an end line alone is the line, and an end line before the
// line leaves no line at all. Columns need a line: a column alone is the end
// column too (and an end column alone the start), and a place over several
// lines keeps no columns.
func annotationPlace(hasFile bool, line, endLine, col, endCol int) (int, int, int, int) {
	if !hasFile {
		return 0, 0, 0, 0
	}
	if line == 0 {
		line = endLine
	}
	if endLine == 0 {
		endLine = line
	}
	if line == 0 || endLine < line {
		return 0, 0, 0, 0
	}
	if line != endLine {
		return line, endLine, 0, 0
	}
	if col == 0 {
		col = endCol
	}
	if endCol == 0 {
		endCol = col
	}
	return line, endLine, col, endCol
}

// deprecatedCommand warns, every time, about a command GitHub still takes
// but means to switch off.
func (s *stepRun) deprecatedCommand(name string) {
	in := s.j.in
	in.r.emit(event.Event{Kind: event.Annotation, Job: in.js.job.ID, Key: in.key, Step: s.number, Level: "warning",
		Message: fmt.Sprintf("The `%s` command is deprecated and will be disabled soon. Please upgrade to using Environment Files. "+
			"For more information see: https://github.blog/changelog/2022-10-11-github-actions-deprecating-save-state-and-set-output-commands/", name)})
}
