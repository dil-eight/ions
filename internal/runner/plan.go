package runner

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/sched"
	"github.com/dil-eight/ions/internal/workflow"
)

// jobState is a job of the workflow in a run.
type jobState struct {
	job *workflow.Job
	// planned is set once the job has been worked out; done once all of it
	// has finished.
	planned, done bool
	// result is the conclusion of the job as a whole, which is what
	// needs.<id>.result gives.
	result  string
	outputs *expr.Object

	instances   []*instance
	failFast    bool
	maxParallel int
	// survives is set for a job whose condition holds while the run is
	// being cancelled: such a job is not stopped.
	survives bool
}

// instance is one job to run: a job without a matrix, or one combination of
// its matrix.
type instance struct {
	r     *run
	js    *jobState
	index int
	total int
	key   string
	name  string
	// matrix is nil for a job without one; label is what its name gets in
	// brackets.
	matrix *expr.Object
	label  string
	runsOn []string
	// platform is the image of Options.Platforms the job runs in when it
	// has no container of its own, "" when it runs on this machine.
	platform string

	started, finished bool
	// conclusion is failure also for a job that may fail; allowedFailure
	// tells that case apart.
	allowedFailure bool
	conclusion     string
	reason, detail string
	outputs        *expr.Object
	steps          []event.StepSummary
	durationMS     int64
	// nested are the jobs of the workflow a job calls, for the summary.
	nested []event.JobSummary

	// soft ends when the job is told to stop: the run is cancelled, its
	// time is up, or another job of its matrix failed.
	// timeout is the time limit of the job, 0 when it sets none; mayFail is
	// its continue-on-error.
	timeout time.Duration
	// timeoutMinutes is that limit in whole minutes, for the message.
	timeoutMinutes int
	mayFail        bool
	// group is the concurrency group of the job, or ""; replaces is its
	// cancel-in-progress.
	group    string
	replaces bool
	// environment is the environment the job names, or "", and
	// environmentURL the url it gives for it.
	environment, environmentURL string

	soft     context.Context
	cancel   context.CancelFunc
	timedOut atomic.Bool
}

// needsDone reports whether every job this one needs has finished.
func (r *run) needsDone(js *jobState) bool {
	for _, need := range js.job.Needs {
		if !r.jobs[need].done {
			return false
		}
	}
	return true
}

// ancestors gives every job this one waits for, through its needs and
// theirs.
func (r *run) ancestors(js *jobState) []*jobState {
	var out []*jobState
	seen := map[string]bool{}
	var walk func(js *jobState)
	walk = func(js *jobState) {
		for _, need := range js.job.Needs {
			if seen[need] {
				continue
			}
			seen[need] = true
			out = append(out, r.jobs[need])
			walk(r.jobs[need])
		}
	}
	walk(js)
	return out
}

// needsStatus is what success(), failure() and cancelled() answer from in
// the condition of a job: success when every job before it succeeded,
// failure when one failed, and neither when one was skipped or stopped.
func (r *run) needsStatus(js *jobState) expr.Status {
	if r.cancelled {
		return expr.StatusCancelled
	}
	status := expr.StatusSuccess
	for _, a := range r.ancestors(js) {
		switch a.result {
		case event.Success:
		case event.Failure:
			return expr.StatusFailure
		default:
			status = expr.StatusSkipped
		}
	}
	return status
}

// named gives the contexts a job can read before its steps: github, needs,
// vars, inputs and secrets, and for one job of a matrix also matrix and
// strategy.
func (r *run) named(js *jobState, in *instance) *expr.Object {
	github := copyObject(r.github)
	github.Set("job", js.job.ID)

	needs := expr.NewObject()
	for _, need := range js.job.Needs {
		n := r.jobs[need]
		outputs := n.outputs
		if outputs == nil {
			outputs = expr.NewObject()
		}
		needs.Set(need, expr.NewObject().Set("result", n.result).Set("outputs", outputs))
	}

	named := expr.NewObject().
		Set("github", github).
		Set("needs", needs).
		Set("vars", r.vars).
		Set("inputs", r.inputs).
		Set("secrets", r.secrets)
	if in != nil {
		var matrix expr.Value
		if in.matrix != nil {
			matrix = in.matrix
		}
		named.Set("matrix", matrix)
		named.Set("strategy", expr.NewObject().
			Set("fail-fast", js.failFast).
			Set("job-index", float64(in.index)).
			Set("job-total", float64(in.total)).
			Set("max-parallel", float64(js.maxParallel)))
	}
	return named
}

// refersToNeeds reports whether what decides how a job is planned reads the
// results of the jobs before it.
func refersToNeeds(job *workflow.Job) bool {
	uses := func(t *expr.Template) bool {
		for _, name := range t.NamedValues() {
			if strings.EqualFold(name, "needs") {
				return true
			}
		}
		return false
	}
	found := uses(job.If)
	for _, n := range []*workflow.Node{job.Strategy.Matrix, job.Strategy.FailFast, job.Strategy.MaxParallel, job.RunsOn, job.Name, job.With, job.Secrets} {
		n.Templates(func(n *workflow.Node) {
			found = found || uses(n.Template)
		})
	}
	return found
}

// plan works out a job whose needs have finished: whether it runs, and as
// which jobs. It reports each of them with job.planned.
func (r *run) plan(js *jobState) {
	js.planned = true
	job := js.job

	if len(job.Unsupported) > 0 {
		var list []event.Unsupported
		for _, u := range job.Unsupported {
			list = append(list, event.Unsupported{Feature: u.Feature, Line: u.Line, Reason: u.Reason})
		}
		r.leaveOut(js, event.NotSupported, event.ReasonNotSupported, "", list)
		return
	}
	for _, need := range job.Needs {
		if r.jobs[need].result == event.NotSupported {
			r.leaveOut(js, event.NotSupported, event.ReasonNeeds, fmt.Sprintf("it needs the job %s, which was not run", need), nil)
			return
		}
	}
	if r.planOnly && len(job.Needs) > 0 && refersToNeeds(job) {
		r.emit(event.Event{Kind: event.JobPlanned, Job: job.ID, Key: job.ID, Name: r.staticName(js), Needs: job.Needs,
			Reason: event.ReasonDeferred, Detail: "it reads the results of the jobs it needs"})
		js.done, js.result = true, event.Success
		return
	}

	status := r.needsStatus(js)
	ctx := &expr.Context{Named: r.named(js, nil), Status: status}
	holds, err := job.If.Holds(ctx)
	if err != nil {
		r.leaveOut(js, event.Failure, event.ReasonInvalid, "its condition: "+r.mask(err.Error()), nil)
		return
	}
	if !holds {
		switch {
		case status == expr.StatusCancelled:
			r.leaveOut(js, event.Cancelled, event.ReasonCancelled, "the run was cancelled", nil)
		case status != expr.StatusSuccess && r.holdsOnSuccess(js):
			r.leaveOut(js, event.Skipped, event.ReasonNeeds, r.unsuccessfulNeeds(js), nil)
		default:
			r.leaveOut(js, event.Skipped, event.ReasonCondition, "if: "+strings.TrimSpace(job.If.Src), nil)
		}
		return
	}
	cancelCtx := &expr.Context{Named: ctx.Named, Status: expr.StatusCancelled}
	js.survives, _ = job.If.Holds(cancelCtx)

	// The matrix.
	combos := []sched.Combination{{}}
	js.failFast, js.maxParallel = true, 1
	if job.Strategy.Matrix != nil {
		value, err := job.Strategy.Matrix.EvalMatrix(ctx)
		if err == nil {
			combos, err = sched.ExpandMatrix(value)
		}
		if err != nil {
			r.leaveOut(js, event.Failure, event.ReasonInvalid, r.mask(err.Error()), nil)
			return
		}
		js.maxParallel = len(combos)
	}
	// GitHub does not make a job whose strategy gives a value of another type
	// than the key takes: the run fails without it.
	wrong := func(key string, node *workflow.Node, v expr.Value) {
		r.leaveOut(js, event.Failure, event.ReasonInvalid, r.mask(r.unexpected(key, job, node, v)), nil)
	}
	if job.Strategy.FailFast != nil {
		v, err := job.Strategy.FailFast.Eval(ctx)
		if err != nil {
			r.leaveOut(js, event.Failure, event.ReasonInvalid, "fail-fast: "+r.mask(err.Error()), nil)
			return
		}
		fast, ok := v.(bool)
		if !ok {
			wrong("strategy", job.Strategy.FailFast, v)
			return
		}
		js.failFast = fast
	}
	if job.Strategy.MaxParallel != nil {
		v, err := job.Strategy.MaxParallel.Eval(ctx)
		if err != nil {
			r.leaveOut(js, event.Failure, event.ReasonInvalid, "max-parallel: "+r.mask(err.Error()), nil)
			return
		}
		n, ok := v.(float64)
		if !ok {
			wrong("strategy", job.Strategy.MaxParallel, v)
			return
		}
		// A part of a job is dropped, and less than one is no limit. More
		// than there are jobs stays what it is in the strategy context.
		if !math.IsNaN(n) && n >= 1 {
			js.maxParallel = int(n)
		}
	}

	for i, combo := range combos {
		in := &instance{r: r, js: js, index: i, total: len(combos), key: job.ID, matrix: combo.Values, label: combo.Label}
		if in.matrix != nil {
			in.key = fmt.Sprintf("%s[%d]", job.ID, i)
		}
		in.soft, in.cancel = context.WithCancel(context.Background())
		js.instances = append(js.instances, in)

		named := r.named(js, in)
		in.name = r.displayName(js, in, named)
		planned := event.Event{Kind: event.JobPlanned, Job: job.ID, Key: in.key, Name: in.name, Needs: job.Needs}
		if in.matrix != nil {
			planned.Matrix = plain(in.matrix)
		}

		var runsOn expr.Value
		var err error
		if job.Uses == "" {
			runsOn, err = job.RunsOn.Eval(&expr.Context{Named: named, Status: status})
		}
		if job.Uses != "" {
			// A job that calls a workflow runs nothing itself; the jobs of
			// the workflow find their machines.
		} else if err != nil {
			in.conclusion, in.reason, in.detail = event.Failure, event.ReasonInvalid, "runs-on: "+r.mask(err.Error())
		} else if in.runsOn = labelsOf(runsOn); len(in.runsOn) == 0 {
			in.conclusion, in.reason, in.detail = event.Failure, event.ReasonInvalid, "runs-on names no runner"
		} else {
			planned.RunsOn = in.runsOn
			// A label given an image runs the job in a container of it,
			// also where this machine answers to the label itself.
			for _, label := range in.runsOn {
				if image := r.o.Platforms[strings.ToLower(label)]; image != "" {
					in.platform = image
					break
				}
			}
			var foreign []string
			for _, label := range in.runsOn {
				if in.platform != "" && r.o.Platforms[strings.ToLower(label)] != "" {
					continue
				}
				if !r.answersTo(label) {
					foreign = append(foreign, label)
				}
			}
			if job.Container != nil || in.platform != "" {
				// The steps run in a Linux container, wherever this machine is.
				var rest []string
				for _, label := range foreign {
					if l := strings.ToLower(label); !strings.HasPrefix(l, "ubuntu") && l != "linux" {
						rest = append(rest, label)
					}
				}
				foreign = rest
			}
			if job.Container == nil {
				planned.Image = in.platform
			}
			if len(foreign) > 0 {
				in.conclusion, in.reason = event.NotSupported, event.ReasonRunner
				in.detail = fmt.Sprintf("runs-on asks for %s, and this machine is %s", strings.Join(foreign, ", "), r.machine())
				if r.o.NoHost {
					in.detail = fmt.Sprintf("runs-on asks for %s, and jobs run here only in containers", strings.Join(foreign, ", "))
				}
			}
		}

		// The time limit of the job and whether it may fail are worked out
		// with the job, and a value of another type means there is no job.
		jobCtx := &expr.Context{Named: named, Status: status}
		if in.conclusion == "" && job.TimeoutMinutes != nil {
			v, err := job.TimeoutMinutes.Eval(jobCtx)
			if minutes, ok := v.(float64); err != nil {
				in.conclusion, in.reason, in.detail = event.Failure, event.ReasonInvalid, "timeout-minutes: "+r.mask(err.Error())
			} else if !ok {
				in.conclusion, in.reason, in.detail = event.Failure, event.ReasonInvalid, r.mask(r.unexpected("timeout-minutes", job, job.TimeoutMinutes, v))
			} else if !math.IsNaN(minutes) && minutes > 0 {
				in.timeout = r.o.minutes(minutes)
				in.timeoutMinutes = int(math.Floor(minutes))
			}
		}
		if in.conclusion == "" && job.ContinueOnError != nil {
			v, err := job.ContinueOnError.Eval(jobCtx)
			if may, ok := v.(bool); err != nil {
				in.conclusion, in.reason, in.detail = event.Failure, event.ReasonInvalid, "continue-on-error: "+r.mask(err.Error())
			} else if !ok {
				in.conclusion, in.reason, in.detail = event.Failure, event.ReasonInvalid, r.mask(r.unexpected("continue-on-error", job, job.ContinueOnError, v))
			} else {
				in.mayFail = may
			}
		}

		if in.conclusion == "" && job.Concurrency != nil {
			group, replaces, err := concurrencyOf(job.Concurrency, jobCtx)
			if err != nil {
				in.conclusion, in.reason, in.detail = event.Failure, event.ReasonInvalid, "concurrency: "+r.mask(err.Error())
			} else {
				in.group, in.replaces = group, replaces
			}
		}

		if in.conclusion != "" {
			planned.Skipped, planned.Reason, planned.Detail = true, in.reason, in.detail
			r.emit(planned)
			r.finishUnstarted(in, in.conclusion, in.reason, in.detail)
			continue
		}
		r.emit(planned)
		if !r.planOnly {
			r.enter(in)
		}
		if r.planOnly {
			in.finished, in.conclusion = true, event.Success
			if job.Uses != "" {
				r.planCall(in)
			}
		}
	}
	r.aggregate(js)
}

// group is a concurrency group: the job that has it, and the one that waits
// for it. GitHub lets one job wait, the last that asked.
type group struct {
	holder, pending *instance
}

// concurrencyOf gives the group a concurrency key names and whether a job
// with it stops the one that has the group.
func concurrencyOf(n *workflow.Node, ctx *expr.Context) (name string, replaces bool, err error) {
	v, err := n.Eval(ctx)
	if err != nil {
		return "", false, err
	}
	obj, ok := v.(*expr.Object)
	if !ok {
		return expr.ToString(v), false, nil
	}
	g, _ := obj.Get("group")
	if c, ok := obj.Get("cancel-in-progress"); ok {
		replaces, ok = c.(bool)
		if !ok {
			return "", false, fmt.Errorf("Unexpected value '%s'", expr.ToString(c))
		}
	}
	return expr.ToString(g), replaces, nil
}

// enter puts a job that has been worked out into its concurrency group, as
// GitHub does when it queues the job. The job has the group when no other
// has it. Otherwise it waits, in the place of the job that waited before,
// which is cancelled; and with cancel-in-progress the job that has the
// group is stopped.
func (r *run) enter(in *instance) {
	if in.group == "" {
		return
	}
	if in.group == r.topGroup {
		// The run has the group, and waits for the job that waits for it.
		msg := fmt.Sprintf("Canceling since a deadlock was detected for concurrency group: '%s' between a top level workflow and '%s'", in.group, in.js.job.ID)
		r.emit(event.Event{Kind: event.Annotation, Level: "error", Message: r.mask(msg)})
		r.finishUnstarted(in, event.Failure, event.ReasonConcurrency, msg)
		return
	}
	if r.groups == nil {
		r.groups = map[string]*group{}
	}
	g := r.groups[in.group]
	if g == nil {
		g = &group{}
		r.groups[in.group] = g
	}
	if g.holder == nil {
		g.holder = in
		return
	}
	msg := "Canceling since a higher priority waiting request for " + in.group + " exists"
	stop := func(other *instance) {
		other.annotate(0, "error", r.mask(msg))
		if other.started {
			other.cancel()
			return
		}
		r.finishUnstarted(other, event.Cancelled, event.ReasonConcurrency, msg)
		r.aggregate(other.js)
	}
	if waiting := g.pending; waiting != nil {
		stop(waiting)
	}
	g.pending = in
	if in.replaces {
		stop(g.holder)
	}
}

// leave takes a job that has finished out of its concurrency group, and
// gives the group to the job that waits for it.
func (r *run) leave(in *instance) {
	g := r.groups[in.group]
	switch {
	case g == nil:
	case g.holder == in:
		g.holder, g.pending = g.pending, nil
	case g.pending == in:
		g.pending = nil
	}
}

// waits reports whether a job waits for its concurrency group.
func (r *run) waits(in *instance) bool {
	g := r.groups[in.group]
	return g != nil && g.holder != in
}

// planCall plans the jobs of the workflow a job calls, for a plan: they are
// reported after the job that calls them, with it in front of their names.
// A workflow that cannot be read is told as a warning of that job.
func (r *run) planCall(in *instance) {
	sub, _, err := in.subRun()
	if err != nil {
		in.annotate(0, "warning", r.mask(err.Error()))
		return
	}
	sub.planOnly = true
	sub.planReady()
}

// unexpected is what GitHub says of a key of a job whose expression gives a
// value of a type the key does not take.
func (r *run) unexpected(key string, job *workflow.Job, node *workflow.Node, v expr.Value) string {
	return fmt.Sprintf("Error when evaluating '%s' for job '%s'. %s (Line: %d, Col: %d): Unexpected value '%s'",
		key, job.ID, r.workflowFile(), node.Line, node.Column, expr.ToString(v))
}

// holdsOnSuccess reports whether the condition of a job would hold if every
// job before it had succeeded: then it is those jobs that rule it out.
func (r *run) holdsOnSuccess(js *jobState) bool {
	holds, err := js.job.If.Holds(&expr.Context{Named: r.named(js, nil), Status: expr.StatusSuccess})
	return err == nil && holds
}

// unsuccessfulNeeds names the jobs before this one that did not succeed.
func (r *run) unsuccessfulNeeds(js *jobState) string {
	var parts []string
	for _, a := range r.ancestors(js) {
		if a.result != event.Success {
			parts = append(parts, fmt.Sprintf("%s (%s)", a.job.ID, a.result))
		}
	}
	return strings.Join(parts, ", ")
}

func (r *run) machine() string {
	names := map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "Windows"}
	name := names[r.o.goos]
	if name == "" {
		name = r.o.goos
	}
	return fmt.Sprintf("%s (%s)", name, r.o.goarch)
}

// labelsOf reads what runs-on gives: a label, a list of labels, or a
// mapping with labels.
func labelsOf(v expr.Value) []string {
	var out []string
	switch v := v.(type) {
	case nil:
	case *expr.Array:
		for _, item := range v.Items {
			out = append(out, labelsOf(item)...)
		}
	case *expr.Object:
		labels, _ := v.Get("labels")
		out = labelsOf(labels)
	default:
		if s := strings.TrimSpace(expr.ToString(v)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// staticName is the name of a job that is not expanded into its matrix.
func (r *run) staticName(js *jobState) string {
	job := js.job
	if job.Name == nil {
		return job.ID
	}
	if job.Name.Template == nil {
		return expr.ToString(job.Name.Literal)
	}
	name, err := job.Name.Text(&expr.Context{Named: r.named(js, nil)})
	if err != nil || name == "" {
		return job.ID
	}
	return r.mask(name)
}

// displayName is the name GitHub shows for a job: its name key, or its id;
// and for a job of a matrix whose name holds no expression, the values of
// the keys of its matrix in brackets.
func (r *run) displayName(js *jobState, in *instance, named *expr.Object) string {
	job := js.job
	name := job.ID
	if job.Name != nil {
		text, err := job.Name.Text(&expr.Context{Named: named})
		if err == nil && text != "" {
			name = text
		}
		if job.Name.Template != nil {
			return r.mask(name)
		}
	}
	if in.label != "" {
		name += " (" + in.label + ")"
	}
	return r.mask(name)
}

// leaveOut finishes a whole job that does not run.
func (r *run) leaveOut(js *jobState, conclusion, reason, detail string, unsupported []event.Unsupported) {
	job := js.job
	in := &instance{r: r, js: js, total: 1, key: job.ID, name: r.staticName(js)}
	js.instances = []*instance{in}
	r.emit(event.Event{Kind: event.JobPlanned, Job: job.ID, Key: in.key, Name: in.name, Needs: job.Needs,
		Skipped: true, Reason: reason, Detail: detail, Unsupported: unsupported})
	r.finishUnstarted(in, conclusion, reason, detail)
	r.aggregate(js)
}

// finishUnstarted gives a job that never started its conclusion.
func (r *run) finishUnstarted(in *instance, conclusion, reason, detail string) {
	in.finished = true
	r.leave(in)
	in.conclusion, in.reason, in.detail = conclusion, reason, detail
	if !r.planOnly {
		r.emit(event.Event{Kind: event.JobFinished, Job: in.js.job.ID, Key: in.key, Name: in.name,
			Conclusion: conclusion, Reason: reason, Detail: detail})
	}
}

// aggregate gives a job its result once all its jobs have finished: failure
// if one failed, else cancelled if one was stopped, else not supported if
// one was not run here, else skipped if none ran, else success. A job that
// failed and was allowed to counts as a success.
func (r *run) aggregate(js *jobState) {
	counts := map[string]int{}
	for _, in := range js.instances {
		if !in.finished {
			return
		}
		if in.allowedFailure {
			counts[event.Success]++
			continue
		}
		counts[in.conclusion]++
	}
	switch {
	case counts[event.Failure] > 0:
		js.result = event.Failure
	case counts[event.Cancelled] > 0:
		js.result = event.Cancelled
	case counts[event.NotSupported] > 0:
		js.result = event.NotSupported
	case counts[event.Success] == 0:
		js.result = event.Skipped
	default:
		js.result = event.Success
	}
	js.outputs = expr.NewObject()
	for _, in := range js.instances {
		if in.outputs == nil {
			continue
		}
		for _, key := range in.outputs.Keys() {
			v, _ := in.outputs.Get(key)
			if _, has := js.outputs.Get(key); !has || expr.ToString(v) != "" {
				js.outputs.Set(key, v)
			}
		}
	}
	js.done = true
}
