package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/host"
	"github.com/dil-eight/ions/internal/workflow"
)

// stepRun is one step while it runs.
type stepRun struct {
	j      *jobRun
	step   *workflow.Step
	number int
	name   string
	action string
	ctx    *expr.Context

	mu      sync.Mutex
	outputs *expr.Object
	// stopToken is set while the step has switched workflow commands off;
	// the same token as a command switches them on again.
	stopToken string
}

// runStep runs a step, or skips it, and records its result in the steps
// context.
func (j *jobRun) runStep(step *workflow.Step) {
	in, r := j.in, j.in.r
	start := r.o.now()
	status := j.status()
	j.job.Set("status", statusText(status))

	s := &stepRun{j: j, step: step, number: step.Index + 1, outputs: expr.NewObject()}

	// The env of the step is worked out before its name and its condition,
	// which may read it.
	env := copyObject(j.env)
	named := copyObject(j.named)
	named.Set("env", env)
	github := expr.NewObject()
	if g, ok := named.Get("github"); ok {
		github = copyObject(g.(*expr.Object))
	}
	named.Set("github", github)
	s.ctx = &expr.Context{Named: named, Status: status, Workspace: r.o.Workspace}
	envErr := addEnv(env, step.Env, s.ctx)

	// GitHub works the name out before the step has its github.action.
	script, scriptErr := "", error(nil)
	if step.Run != nil {
		script, scriptErr = step.Run.Text(s.ctx)
	}
	s.name = s.displayName(script, scriptErr)

	// github.action is the id of the step; a run step without one is __run,
	// and the next ones __run_2, __run_3.
	s.action = step.ID
	if s.action == "" && step.Run != nil {
		j.actions++
		s.action = "__run"
		if j.actions > 1 {
			s.action += "_" + strconv.Itoa(j.actions)
		}
	}
	github.Set("action", s.action)
	if step.Run != nil && readsGitHub(step.Run) {
		script, scriptErr = step.Run.Text(s.ctx)
	}

	outcome, exitCode := "", (*int)(nil)
	holds, err := step.If.Holds(s.ctx)
	switch {
	case envErr != nil:
		outcome = s.fail("The env of the step: " + r.mask(envErr.Error()))
	case err != nil:
		outcome = s.fail("The condition of the step: " + r.mask(err.Error()))
	case !holds:
		outcome = event.Skipped
		r.emit(event.Event{Kind: event.StepFinished, Job: in.js.job.ID, Key: in.key, Step: s.number, StepID: step.ID,
			Name: s.name, Conclusion: event.Skipped, Outcome: event.Skipped})
	case scriptErr != nil:
		outcome = s.fail(r.mask(scriptErr.Error()))
	default:
		r.emit(event.Event{Kind: event.StepStarted, Job: in.js.job.ID, Key: in.key, Step: s.number, StepID: step.ID, Name: s.name})
		outcome, exitCode = s.execute(script, env)
	}

	conclusion := outcome
	if outcome == event.Failure && step.ContinueOnError != nil {
		if v, err := step.ContinueOnError.Eval(s.ctx); err == nil && expr.Truthy(v) {
			conclusion = event.Success
		}
	}
	if conclusion == event.Failure {
		j.failed = true
	}

	ms := r.o.now().Sub(start).Milliseconds()
	if outcome != event.Skipped {
		finished := event.Event{Kind: event.StepFinished, Job: in.js.job.ID, Key: in.key, Step: s.number, StepID: step.ID,
			Name: s.name, Conclusion: conclusion, Outcome: outcome, ExitCode: exitCode, DurationMS: &ms}
		finished.Outputs, finished.StepSummary = s.maskedOutputs(), s.summary()
		r.emit(finished)
	}
	in.steps = append(in.steps, event.StepSummary{Step: s.number, StepID: step.ID, Name: s.name,
		Conclusion: conclusion, Outcome: outcome, ExitCode: exitCode, DurationMS: ms})
	if step.ID != "" {
		j.steps.Set(step.ID, expr.NewObject().
			Set("outputs", s.outputs).
			Set("outcome", outcome).
			Set("conclusion", conclusion))
	}
}

// readsGitHub reports whether a value reads the github context.
func readsGitHub(n *workflow.Node) bool {
	found := false
	n.Templates(func(n *workflow.Node) {
		for _, name := range n.Template.NamedValues() {
			found = found || strings.EqualFold(name, "github")
		}
	})
	return found
}

// displayName is the name GitHub shows for a step: its name key, or "Run"
// and the first line of its script.
func (s *stepRun) displayName(script string, scriptErr error) string {
	r, step := s.j.in.r, s.step
	if step.Name != nil {
		if name, err := step.Name.Text(s.ctx); err == nil && name != "" {
			return r.mask(name)
		}
		return step.Name.Raw
	}
	switch {
	case step.Run == nil:
		return "Run " + step.Uses
	case scriptErr != nil:
		return "Run " + firstLine(step.Run.Raw)
	}
	return r.mask("Run " + firstLine(script))
}

// fail reports a step that fails before its script starts.
func (s *stepRun) fail(message string) string {
	in := s.j.in
	in.r.emit(event.Event{Kind: event.StepStarted, Job: in.js.job.ID, Key: in.key, Step: s.number, StepID: s.step.ID, Name: s.name})
	in.annotate(s.number, "error", message)
	return event.Failure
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

// execute runs the script of the step. It gives the outcome and, when the
// script ran to its end, its exit code.
func (s *stepRun) execute(script string, env *expr.Object) (string, *int) {
	j, in := s.j, s.j.in
	r, job, step := in.r, in.js.job, s.step
	fail := func(format string, args ...any) (string, *int) {
		in.annotate(s.number, "error", r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}

	shellName, err := s.text(step.Shell, job.Defaults.Shell, r.w.Defaults.Shell)
	if err != nil {
		return fail("The shell of the step: %v", err)
	}
	shell, err := host.ResolveShell(shellName, shellFamily(in.runsOn, r.o.goos))
	if err != nil {
		return fail("%v", err)
	}
	dir, err := s.text(step.WorkingDirectory, job.Defaults.WorkingDirectory, r.w.Defaults.WorkingDirectory)
	if err != nil {
		return fail("The working directory of the step: %v", err)
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(r.o.Workspace, dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fail("The working directory '%s' does not exist.", dir)
	}
	var timeout time.Duration
	if step.TimeoutMinutes != nil {
		v, err := step.TimeoutMinutes.Eval(s.ctx)
		if err != nil {
			return fail("The time limit of the step: %v", err)
		}
		if minutes := expr.ToNumber(v); !math.IsNaN(minutes) && minutes > 0 {
			timeout = r.o.minutes(minutes)
		}
	}

	files, err := j.commandFiles(s.number)
	if err != nil {
		return fail("%v", err)
	}
	// The step is stopped when the job is, unless it started after that:
	// then it is one that runs because the job was stopped.
	ctx, cancel := context.WithCancel(r.hard)
	defer cancel()
	if in.soft.Err() == nil {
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

	code, runErr := host.Script{
		Shell:          shell,
		Body:           script,
		Dir:            dir,
		Env:            j.processEnv(env, files, s.action),
		TempDir:        j.files,
		Output:         s.output,
		InterruptGrace: r.o.interruptGrace,
		TerminateGrace: r.o.terminateGrace,
	}.Run(ctx)

	outcome, exitCode := event.Success, (*int)(nil)
	switch {
	case timedOut.Load():
		outcome = event.Failure
		in.annotate(s.number, "error", fmt.Sprintf("The action '%s' has timed out after %s.", s.name, minutesText(timeout)))
	case errors.Is(runErr, context.Canceled):
		outcome = event.Cancelled
		in.annotate(s.number, "error", "The operation was canceled.")
	case runErr != nil:
		outcome = event.Failure
		in.annotate(s.number, "error", r.mask(runErr.Error()))
	default:
		exitCode = &code
		if code != 0 {
			outcome = event.Failure
			in.annotate(s.number, "error", fmt.Sprintf("Process completed with exit code %d.", code))
		}
	}

	// What the step wrote for the runner counts also when it failed.
	if err := s.readFiles(files); err != nil {
		in.annotate(s.number, "error", r.mask(err.Error()))
		if outcome == event.Success {
			outcome = event.Failure
		}
	}
	return outcome, exitCode
}

// output takes a line the script wrote: a workflow command, or a line of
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
		r.emit(event.Event{Kind: event.Annotation, Job: in.js.job.ID, Key: in.key, Step: s.number,
			Level: cmd.Name, Message: r.mask(cmd.Message), Title: r.mask(cmd.Props["title"]), File: cmd.Props["file"],
			StartLine: number("line"), EndLine: number("endLine"), StartCol: number("col"), EndCol: number("endColumn")})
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
	case "echo", "save-state":
		// Nothing to do here: commands are not echoed, and state is for
		// actions.
	case "set-output":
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

func (j *jobRun) commandFiles(step int) (commandFiles, error) {
	var f commandFiles
	for name, target := range map[string]*string{
		"set_env": &f.env, "set_output": &f.output, "add_path": &f.path, "step_summary": &f.summary, "save_state": &f.state,
	} {
		*target = filepath.Join(j.files, fmt.Sprintf("%s_%d", name, step))
		if err := os.WriteFile(*target, nil, 0o600); err != nil {
			return f, err
		}
	}
	return f, nil
}

// stepSummaries keeps what the steps wrote to GITHUB_STEP_SUMMARY.
func (s *stepRun) summary() string {
	data, err := os.ReadFile(filepath.Join(s.j.files, fmt.Sprintf("step_summary_%d", s.number)))
	if err != nil {
		return ""
	}
	return s.j.in.r.mask(host.DecodeText(data))
}

// readFiles takes in what the step wrote to GITHUB_ENV, GITHUB_OUTPUT and
// GITHUB_PATH.
func (s *stepRun) readFiles(files commandFiles) error {
	j := s.j
	read := func(file, command string) ([]host.Pair, error) {
		data, err := os.ReadFile(file)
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
		j.env.Set(p.Name, p.Value)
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
	data, err := os.ReadFile(files.path)
	if err != nil {
		return err
	}
	for _, p := range host.ParsePathFile(host.DecodeText(data)) {
		j.paths = append([]string{p}, j.paths...)
	}
	return nil
}

// processEnv is the environment of the script of a step: that of ions, the
// variables GitHub sets, the env context, and PATH with what steps added.
func (j *jobRun) processEnv(env *expr.Object, files commandFiles, action string) []string {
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
	for _, kv := range r.o.Env {
		if name, value, ok := strings.Cut(kv, "="); ok && name != "" {
			set(name, value)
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
		"GITHUB_EVENT_PATH": "event_path", "GITHUB_WORKSPACE": "workspace", "GITHUB_SHA": "sha",
		"GITHUB_REF": "ref", "GITHUB_REF_NAME": "ref_name", "GITHUB_REF_TYPE": "ref_type",
		"GITHUB_HEAD_REF": "head_ref", "GITHUB_BASE_REF": "base_ref", "GITHUB_SERVER_URL": "server_url",
		"GITHUB_API_URL": "api_url", "GITHUB_GRAPHQL_URL": "graphql_url",
	} {
		set(name, github(key))
	}
	set("GITHUB_REF_PROTECTED", "false")
	set("GITHUB_ACTION", action)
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
	set("RUNNER_TOOL_CACHE", filepath.Join(r.temp, "tool-cache"))

	for _, name := range env.Keys() {
		v, _ := env.Get(name)
		set(name, expr.ToString(v))
	}
	if len(j.paths) > 0 {
		list := append([]string{}, j.paths...)
		if values["PATH"] != "" {
			list = append(list, values["PATH"])
		}
		set("PATH", strings.Join(list, string(os.PathListSeparator)))
	}

	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, names[k]+"="+values[k])
	}
	return out
}
