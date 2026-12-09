package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/workflow"
)

// maxCallDepth is how many workflows may call one another: GitHub allows ten
// levels, the first workflow included.
const maxCallDepth = 10

// runCall runs a job that calls a reusable workflow: the jobs of that
// workflow run as a run of their own, inside this one, and their events are
// told with the job as their prefix, as "call / build" on GitHub.
func (in *instance) runCall() {
	r, job := in.r, in.js.job
	start := r.o.now()
	r.emit(event.Event{Kind: event.JobStarted, Job: job.ID, Key: in.key, Name: in.name})
	defer in.cancel()

	conclusion, outputs := in.call()
	if in.soft.Err() != nil && conclusion != event.Failure {
		conclusion = event.Cancelled
	}
	in.outputs = outputs
	in.conclusion = conclusion
	in.durationMS = r.o.now().Sub(start).Milliseconds()
	r.emit(event.Event{Kind: event.JobFinished, Job: job.ID, Key: in.key, Name: in.name, Conclusion: conclusion,
		Outputs: stringMap(in.outputs), DurationMS: &in.durationMS})
}

// subRun makes the run of the workflow a job calls, with the inputs and the
// secrets the job gives it. Its events are told with the job in front.
func (in *instance) subRun() (*run, *workflow.Workflow, error) {
	r, job := in.r, in.js.job
	fail := func(format string, args ...any) (*run, *workflow.Workflow, error) {
		return nil, nil, fmt.Errorf(format, args...)
	}

	if r.o.depth+1 >= maxCallDepth {
		return fail("Workflows are nested too deep: at most %d levels may call one another.", maxCallDepth)
	}
	callee, called, err := r.loadCallee(in.soft, job.Uses)
	if err != nil {
		return fail("%v", err)
	}
	if callee.Call == nil {
		return fail("The workflow %s does not have the trigger workflow_call, so a job cannot call it.", job.Uses)
	}
	// What the caller may do is the most a called workflow may ask for.
	// Without permissions in the caller it is what the repository is set
	// to on GitHub, which is not known here: nothing is checked then.
	allowed := job.Permissions
	if allowed == nil {
		allowed = r.w.Permissions
	}
	if allowed == nil {
		allowed = r.o.allowed
	}
	if msg := asksTooMuch(callee, allowed); msg != "" {
		name := job.Uses
		if called != nil && called.sha != "" {
			name = called.repository + "/" + called.path + "@" + called.sha
		}
		return fail("Error calling workflow '%s'. %s", name, msg)
	}

	ctx := &expr.Context{Named: r.named(in.js, in), Status: r.needsStatus(in.js)}
	given := expr.NewObject()
	if job.With != nil {
		v, err := job.With.Eval(ctx)
		if err != nil {
			return fail("with: %v", err)
		}
		if obj, ok := v.(*expr.Object); ok {
			given = obj
		}
	}
	inputs, err := callInputs(callee.Call, given, ctx)
	if err != nil {
		return fail("%v", err)
	}

	secrets := map[string]string{}
	if job.InheritSecrets {
		for name, value := range r.o.Secrets {
			secrets[name] = value
		}
	} else if job.Secrets != nil {
		v, err := job.Secrets.Eval(ctx)
		if err != nil {
			return fail("secrets: %v", err)
		}
		if obj, ok := v.(*expr.Object); ok {
			for _, name := range obj.Keys() {
				value, _ := obj.Get(name)
				secrets[name] = expr.ToString(value)
			}
		}
	}
	for _, want := range callee.Call.Secrets {
		if _, ok := lookupSecret(secrets, want.Name); want.Required && !ok {
			return fail("Secret %s is required, but not provided while calling.", want.Name)
		}
	}
	// A called workflow gets only the secrets it declares, unless the caller
	// passes them all with inherit.
	declared := map[string]bool{}
	for _, s := range callee.Call.Secrets {
		declared[strings.ToUpper(s.Name)] = true
	}
	if !job.InheritSecrets {
		// GitHub does not start a run whose caller passes a secret that the
		// called workflow does not declare ("startup_failure").
		for name := range secrets {
			if !declared[strings.ToUpper(name)] {
				return fail("Invalid secret, %s is not defined in the referenced workflow: %s", name, job.Uses)
			}
		}
	} else {
		for name := range secrets {
			if !declared[strings.ToUpper(name)] {
				delete(secrets, name)
			}
		}
	}

	// The token of the run reaches every called workflow, declared or not,
	// as GitHub gives it.
	if token, ok := lookupSecret(r.o.Secrets, "GITHUB_TOKEN"); ok {
		if _, given := lookupSecret(secrets, "GITHUB_TOKEN"); !given {
			secrets["GITHUB_TOKEN"] = token
		}
	}
	o := r.o
	o.Workflow = callee
	o.Jobs = nil
	o.Secrets = secrets
	o.callInputs = inputs
	o.depth = r.o.depth + 1
	o.allowed = allowed
	o.called = called
	o.artifacts = r.artifacts
	o.TempDir = filepath.Join(r.temp, "call-"+unsafeInPath.ReplaceAllString(in.key, "_"))
	o.Emit = in.nestedSink()
	sub, err := newRun(o)
	if err != nil {
		return fail("%v", err)
	}
	if err := sub.prepare(); err != nil {
		return fail("%v", err)
	}
	// What a called workflow reads of github is that of its caller.
	sub.github = copyObject(r.github)
	return sub, callee, nil
}

// call does the work of runCall.
func (in *instance) call() (string, *expr.Object) {
	r := in.r
	sub, callee, err := in.subRun()
	if err != nil {
		in.annotate(0, "error", r.mask(err.Error()))
		return event.Failure, nil
	}

	conclusion := sub.execute(in.soft)
	in.nested = in.nest(sub.summary())

	outputs := expr.NewObject()
	jobs := expr.NewObject()
	for _, js := range sub.order {
		out := js.outputs
		if out == nil {
			out = expr.NewObject()
		}
		jobs.Set(js.job.ID, expr.NewObject().Set("result", js.result).Set("outputs", out))
	}
	octx := &expr.Context{Named: expr.NewObject().
		Set("github", sub.github).
		Set("jobs", jobs).
		Set("inputs", sub.inputs).
		Set("vars", sub.vars)}
	for _, output := range callee.Call.Outputs {
		if output.Value == nil {
			continue
		}
		text, err := output.Value.Text(octx)
		switch {
		case err != nil:
			in.annotate(0, "error", fmt.Sprintf("The output '%s': %s", output.Name, r.mask(err.Error())))
		case r.masker.Holds(text):
			in.annotate(0, "warning", fmt.Sprintf("Skip output '%s' since it may contain secret.", output.Name))
		case text != "":
			outputs.Set(output.Name, text)
		}
	}

	switch conclusion {
	case event.Incomplete:
		in.reason, in.detail = event.ReasonNotSupported, "a job of the called workflow is not supported by ions"
		return event.NotSupported, outputs
	case event.Cancelled, event.Failure, event.Success:
		return conclusion, outputs
	}
	return event.Success, outputs
}

func lookupSecret(secrets map[string]string, name string) (string, bool) {
	for k, v := range secrets {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// nestedSink gives the events of a called workflow to the run that has the
// call, with the call in front of the jobs: their id, key and name.
func (in *instance) nestedSink() event.Sink {
	r, call := in.r, in.js.job.ID
	return func(e event.Event) {
		switch e.Kind {
		case event.RunStarted, event.RunFinished, event.Summary:
			return
		}
		e.Job = call + "/" + e.Job
		if e.Key != "" {
			e.Key = in.key + "/" + e.Key
		}
		switch e.Kind {
		case event.JobPlanned, event.JobStarted, event.JobFinished:
			e.Name = in.name + " / " + e.Name
			// The slice belongs to the workflow: make a new one.
			var needs []string
			for _, need := range e.Needs {
				needs = append(needs, call+"/"+need)
			}
			e.Needs = needs
		}
		r.o.Emit(e)
	}
}

// nest gives the jobs of a called workflow for the summary of the run.
func (in *instance) nest(jobs []event.JobSummary) []event.JobSummary {
	for i := range jobs {
		jobs[i].Job = in.js.job.ID + "/" + jobs[i].Job
		jobs[i].Key = in.key + "/" + jobs[i].Key
		jobs[i].Name = in.name + " / " + jobs[i].Name
	}
	return jobs
}

// calledWorkflow is what the job context tells the jobs of a called workflow
// about the file they are in.
type calledWorkflow struct {
	repository, ref, sha, path string
}

// workflowRef is job.workflow_ref: the repository, the file and the ref.
func (c *calledWorkflow) workflowRef() string {
	return c.repository + "/" + c.path + "@" + c.ref
}

var versionTag = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+)*$`)

// loadCallee reads the workflow a job calls: from the repository of the run
// when it is written ./.github/workflows/name.yml, else from GitHub.
func (r *run) loadCallee(ctx context.Context, uses string) (*workflow.Workflow, *calledWorkflow, error) {
	ref, err := action.ParseRef(uses)
	if err != nil {
		return nil, nil, err
	}
	if !ref.IsWorkflow() {
		return nil, nil, fmt.Errorf("A job can only call a workflow of .github/workflows, and '%s' is not one.", uses)
	}
	value := func(key string) string {
		v, _ := r.github.Get(key)
		return expr.ToString(v)
	}
	var path string
	called := &calledWorkflow{}
	switch ref.Kind {
	case action.Local:
		path = filepath.Join(r.o.Dir, filepath.FromSlash(ref.Dir))
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			return nil, nil, fmt.Errorf("The workflow '%s' was not found in the repository.", uses)
		}
		// A workflow of the same repository is that of the commit of the
		// workflow that calls it.
		called.repository, called.ref, called.sha = value("repository"), value("ref"), value("sha")
		if parent := r.o.called; parent != nil {
			called.repository, called.ref, called.sha = parent.repository, parent.ref, parent.sha
		}
		called.path = strings.TrimPrefix(ref.Dir, "./")
	case action.Remote:
		fetched, err := r.store().Fetch(ctx, ref)
		if err != nil {
			return nil, nil, err
		}
		path = fetched.Dir
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			return nil, nil, fmt.Errorf("The workflow '%s' was not found in %s.", ref.Path, ref.Repository())
		}
		// GitHub writes the ref in full. Whether a name is a branch or a
		// tag is not asked: what looks like a version is taken for a tag.
		called.repository, called.sha, called.path = ref.Repository(), fetched.SHA, ref.Path
		switch {
		case fullSHA.MatchString(ref.Version), strings.HasPrefix(ref.Version, "refs/"):
			called.ref = ref.Version
		case versionTag.MatchString(ref.Version):
			called.ref = "refs/tags/" + ref.Version
		default:
			called.ref = "refs/heads/" + ref.Version
		}
	default:
		return nil, nil, fmt.Errorf("'%s' is not a workflow ions can call.", uses)
	}
	w, err := workflow.Load(path)
	if err != nil {
		return nil, nil, fmt.Errorf("The workflow %s: %v", uses, err)
	}
	return w, called, nil
}

var fullSHA = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// callInputs makes the inputs context of a called workflow from what the
// caller passes with with: each takes its type, and a missing one its
// default.
func callInputs(c *workflow.Call, given *expr.Object, ctx *expr.Context) (*expr.Object, error) {
	out := expr.NewObject()
	known := map[string]bool{}
	for _, in := range c.Inputs {
		known[in.Name] = true
		value, has := given.Get(in.Name)
		if !has && in.Default != nil {
			v, err := in.Default.Eval(ctx)
			if err != nil {
				return nil, fmt.Errorf("The default of the input %s: %v", in.Name, err)
			}
			value, has = v, true
		}
		if !has {
			if in.Required {
				return nil, fmt.Errorf("Input required and not supplied: %s", in.Name)
			}
			switch in.Type {
			case "boolean":
				out.Set(in.Name, false)
			case "number":
				out.Set(in.Name, 0.0)
			default:
				out.Set(in.Name, "")
			}
			continue
		}
		switch in.Type {
		case "boolean":
			switch v := value.(type) {
			case bool:
				out.Set(in.Name, v)
			case string:
				b, err := strconv.ParseBool(v)
				if err != nil {
					return nil, fmt.Errorf("Invalid input: %s is a boolean, and '%s' is not one.", in.Name, v)
				}
				out.Set(in.Name, b)
			default:
				return nil, fmt.Errorf("Invalid input: %s is a boolean.", in.Name)
			}
		case "number":
			n := expr.ToNumber(value)
			if n != n {
				return nil, fmt.Errorf("Invalid input: %s is a number, and '%s' is not one.", in.Name, expr.ToString(value))
			}
			out.Set(in.Name, n)
		default:
			switch value.(type) {
			case *expr.Object, *expr.Array:
				return nil, fmt.Errorf("Invalid input: %s is a string.", in.Name)
			}
			out.Set(in.Name, expr.ToString(value))
		}
	}
	var unknown []string
	for _, name := range given.Keys() {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("Invalid input, %s is not defined in the referenced workflow.", strings.Join(unknown, ", "))
	}
	return out, nil
}

// asksTooMuch says, in GitHub's words, where a called workflow asks for
// more than its caller may do, or gives "".
func asksTooMuch(callee *workflow.Workflow, allowed *workflow.Permissions) string {
	if allowed == nil {
		return ""
	}
	rank := map[string]int{"none": 0, "read": 1, "write": 2}
	check := func(who string, asked *workflow.Permissions) string {
		if asked == nil {
			return ""
		}
		var wants, may []string
		for _, scope := range asked.Asked() {
			if rank[asked.Level(scope)] > rank[allowed.Level(scope)] {
				wants = append(wants, scope+": "+asked.Level(scope))
				may = append(may, scope+": "+allowed.Level(scope))
			}
		}
		if len(wants) == 0 {
			return ""
		}
		return fmt.Sprintf("%s is requesting '%s', but is only allowed '%s'.", who, strings.Join(wants, ", "), strings.Join(may, ", "))
	}
	if msg := check("The workflow", callee.Permissions); msg != "" {
		return msg
	}
	for _, job := range callee.Jobs {
		if msg := check(fmt.Sprintf("The nested job '%s'", job.ID), job.Permissions); msg != "" {
			return msg
		}
	}
	return ""
}
