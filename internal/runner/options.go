// Package runner runs a workflow on this machine: it decides which jobs run
// and in what order, runs their steps, and reports all of it as events.
package runner

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/host"
	"github.com/dil-eight/ions/internal/workflow"
)

// Options say what to run and with what.
type Options struct {
	Workflow *workflow.Workflow
	// Dir is the folder of the repository the run is for. It is read: what
	// the workflow is, what git says about it, and what a checkout step
	// puts into the workspace of a job.
	Dir string
	// InPlace makes Dir itself the workspace of every job, so the steps
	// write to it, and a checkout of the repository does nothing. Without
	// it every job gets an empty folder of its own, as on GitHub.
	InPlace bool
	// Event is the name of the event that starts the run, such as push.
	Event string
	// Payload is the payload of the event: github.event.
	Payload *expr.Object
	// Artifacts is a folder that keeps the artifacts of runs, each run in
	// a folder named by its id, with a folder for every artifact in it.
	// The run gets the next id that is free there, unless GitHub names a
	// run_id, and download-artifact finds the earlier runs by run-id. Empty
	// means the artifacts are among the files of the run and go with them.
	Artifacts string
	// Changed are the files the event changed, with paths from the root of
	// the repository, for the paths filters of on. Nil means they are not
	// given: they are then asked of git, with the commits the payload
	// names, and a filter on them lets the workflow start when git cannot
	// tell.
	Changed []string
	// Always runs the workflow also when the event would not start it on
	// GitHub.
	Always bool
	// GitHub overrides values of the github context by key, such as
	// repository, ref, sha and actor.
	GitHub map[string]string
	// Secrets, Vars and Inputs fill the contexts of those names.
	Secrets, Vars, Inputs map[string]string
	// Environments are the secrets and variables of the environments a job
	// may name with its environment key, by the name of the environment.
	// A job that names one reads them over Secrets and Vars. ions keeps no
	// environment of its own: one that is not here adds nothing.
	Environments map[string]Environment
	// Env is the environment the steps start from, as NAME=value. Nil means
	// the environment of this process.
	Env []string
	// Jobs limits the run to these jobs and the jobs they need. Empty means
	// all jobs.
	Jobs []string
	// Parallel is how many jobs may run at the same time. The jobs share
	// one workspace, so the default is 1.
	Parallel int
	// HostLabels are runner labels this machine answers to besides its own.
	HostLabels []string
	// NoHost keeps the jobs off this machine itself: it answers to no label
	// of its own, only to HostLabels, and the other jobs run only in a
	// container, their own or one of Platforms.
	NoHost bool
	// Platforms run a job whose runs-on has one of these labels, by the
	// label in lower case, in a Linux container of the image given for it,
	// as if it had that container: key. A job with a container of its own
	// runs in that one.
	Platforms map[string]string
	// Containers are settings for every container ions starts: those of
	// jobs, services and Docker actions.
	Containers ContainerSettings
	// TempDir is where the files of the run are kept. Empty means a new
	// folder, removed at the end.
	TempDir string
	// Actions keeps the actions the steps use, Node, and what the steps
	// keep between runs. Nil means a store in the cache folder of the
	// user, which asks GitHub with no token.
	Actions *action.Store

	// Emit takes the events of the run.
	Emit event.Sink
	// Hard, when it is done, stops the run at once: also the jobs and steps
	// that go on after a cancel because their condition says so. Nil means
	// never.
	Hard context.Context

	// Minute is how long one minute of timeout-minutes lasts. Zero means a
	// minute; a test that compares timeouts with GitHub makes it shorter.
	Minute time.Duration

	// callInputs are the inputs of a workflow that a job called, and depth
	// how many workflows deep it is.
	callInputs *expr.Object
	depth      int
	// called says which file a called workflow is, for the job context of
	// its jobs; nil for the workflow the run is for.
	called *calledWorkflow
	// allowed is what the job that called this workflow may do, the most
	// its jobs may ask for; nil when the caller sets no permissions.
	allowed *workflow.Permissions
	// artifacts are those of the run that has this one as a called
	// workflow.
	artifacts *artifactStore

	// For tests.
	goos, goarch                   string
	now                            func() time.Time
	interruptGrace, terminateGrace time.Duration
}

// ContainerSettings apply to every container ions starts.
type ContainerSettings struct {
	// Labels are put on the containers and their networks, as KEY=VALUE or
	// KEY, so that what a run leaves can be found.
	Labels []string
	// CPUs and Memory limit each container, in the notation of docker's
	// --cpus and --memory; "" is no limit.
	CPUs, Memory string
	// NoDockerSocket keeps the socket of Docker out of the containers. By
	// default it is mounted, as a step on GitHub's runner can use Docker.
	NoDockerSocket bool
	// Strict refuses what the container: or services: of a job ask for
	// that would weaken the isolation of a container from this machine:
	// --privileged, added capabilities, devices, security options, the
	// namespaces of this machine, folders of this machine as volumes, and
	// files of this machine that docker would read or write (--env-file and
	// the like). A named volume is one of the job's own, made for it and
	// removed with its containers, never one this machine has already.
	Strict bool
	// PullMissing pulls an image only when this machine does not have it.
	// By default every image is pulled before it is used, as GitHub's
	// runner does, which asks the registry also for an image it has.
	PullMissing bool
}

// refused says what a container asks for that Strict refuses, or "".
func (c ContainerSettings) refused(spec *containerSpec) string {
	if !c.Strict {
		return ""
	}
	for _, v := range spec.volumes {
		if hostVolume(v) {
			return "the volume " + v + ", a folder of this machine"
		}
	}
	args := splitArgs(spec.options)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		next := func() string {
			if hasValue {
				return value
			}
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch name {
		case "--privileged":
			if !hasValue || value != "false" {
				return "--privileged"
			}
		case "--cap-add", "--device", "--device-cgroup-rule", "--security-opt", "--volumes-from", "--volume-driver", "--link",
			// Files of this machine that docker reads, or writes.
			"--env-file", "--label-file", "--cidfile":
			return name
		case "--pid", "--network", "--net", "--ipc", "--uts", "--userns", "--cgroupns":
			v := next()
			if v == "host" || strings.HasPrefix(v, "container:") {
				return name + " " + v
			}
			// Another network than Docker's own is one of this machine,
			// where its containers may be reached.
			if (name == "--network" || name == "--net") && v != "bridge" && v != "none" && v != "default" {
				return name + " " + v + ", a network of this machine"
			}
		case "-v", "--volume":
			if v := next(); hostVolume(v) {
				return "the volume " + v + ", a folder of this machine"
			}
		case "--mount":
			// A volume with options of its driver can be a folder of this
			// machine too (volume-opt=o=bind,volume-opt=device=/...).
			if v := next(); mountKind(v) != "tmpfs" && (mountKind(v) != "volume" || mountDriven(v)) {
				return "--mount " + v
			}
		default:
			if v, ok := strings.CutPrefix(arg, "-v"); ok && v != "" && hostVolume(v) {
				return "the volume " + v + ", a folder of this machine"
			}
		}
	}
	return ""
}

// mountKind gives the type of a --mount of docker, which is a volume when it
// says none.
func mountKind(v string) string {
	for _, field := range strings.Split(v, ",") {
		if key, value, _ := strings.Cut(field, "="); strings.TrimSpace(key) == "type" {
			return strings.TrimSpace(value)
		}
	}
	return "volume"
}

// mountDriven says whether a --mount of docker gives a driver of volumes,
// or options for it.
func mountDriven(v string) bool {
	for _, field := range strings.Split(v, ",") {
		key, _, _ := strings.Cut(field, "=")
		if key = strings.TrimSpace(key); key == "volume-driver" || key == "volume-opt" {
			return true
		}
	}
	return false
}

// hostVolume says whether a volume of docker's -v names a folder of this
// machine rather than a volume of Docker.
func hostVolume(v string) bool {
	source, _, ok := strings.Cut(v, ":")
	if !ok {
		return false
	}
	return strings.HasPrefix(source, "/") || strings.HasPrefix(source, "~") || strings.HasPrefix(source, ".") ||
		strings.Contains(source, `\`) || (len(source) == 1 && ((source[0] >= 'a' && source[0] <= 'z') || (source[0] >= 'A' && source[0] <= 'Z')))
}

// args are the options of docker create and docker run for these settings.
func (c ContainerSettings) args() []string {
	var out []string
	for _, label := range c.Labels {
		out = append(out, "--label", label)
	}
	if c.CPUs != "" {
		out = append(out, "--cpus", c.CPUs)
	}
	if c.Memory != "" {
		out = append(out, "--memory", c.Memory)
	}
	return out
}

// labelArgs are the labels alone, for a network.
func (c ContainerSettings) labelArgs() []string {
	var out []string
	for _, label := range c.Labels {
		out = append(out, "--label", label)
	}
	return out
}

// dockerSocket is the socket of Docker to mount into a container, or "".
func (c ContainerSettings) dockerSocket() string {
	if c.NoDockerSocket {
		return ""
	}
	if _, err := os.Stat("/var/run/docker.sock"); err != nil {
		return ""
	}
	return "/var/run/docker.sock"
}

// Environment is what an environment of the repository holds for the jobs
// that name it.
type Environment struct {
	Secrets, Vars map[string]string
}

// run is one run of a workflow.
type run struct {
	o      Options
	w      *workflow.Workflow
	temp   string
	masker *host.Masker
	labels map[string]bool
	hard   context.Context

	github, secrets, vars, inputs *expr.Object

	jobs  map[string]*jobState
	order []*jobState
	// planOnly is set when the jobs are only worked out, not run.
	planOnly bool
	// cancelled is set once the run is being cancelled.
	cancelled bool

	// groups are the concurrency groups that jobs of the run are in, by
	// name. topGroup is the group of the workflow itself, or "".
	groups   map[string]*group
	topGroup string

	// loadedActions are the actions from GitHub that jobs have set up, by
	// the uses key; loading are those being downloaded, which other jobs
	// wait for.
	actionsMu     sync.Mutex
	loadedActions map[string]*loaded
	loading       map[string]*loadCall

	// artifacts are what upload-artifact kept in this run.
	artifacts *artifactStore

	// dockerOnce and dockerMsg tell once whether Docker can run containers:
	// dockerMsg is why not, or "".
	dockerOnce sync.Once
	dockerMsg  string
	// dockerArch is the architecture of the containers Docker runs, in
	// the names of Go.
	dockerArch string
}

func newRun(o Options) (*run, error) {
	if o.Workflow == nil {
		return nil, fmt.Errorf("there is no workflow to run")
	}
	if o.Emit == nil {
		o.Emit = func(event.Event) {}
	}
	if o.Parallel < 1 {
		o.Parallel = 1
	}
	if o.Env == nil {
		o.Env = os.Environ()
	}
	if o.goos == "" {
		o.goos, o.goarch = runtime.GOOS, runtime.GOARCH
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.Hard == nil {
		o.Hard = context.Background()
	}
	workspace, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", workspace)
	}
	// A folder behind a link is named by its real path, as a step sees it.
	if real, err := filepath.EvalSymlinks(workspace); err == nil {
		workspace = real
	}
	o.Dir = workspace
	if o.Event == "" {
		o.Event = defaultEvent(o.Workflow)
	}

	if o.Actions == nil {
		dir, err := os.UserCacheDir()
		if err != nil {
			dir = os.TempDir()
		}
		o.Actions = &action.Store{Dir: filepath.Join(dir, "ions")}
	}

	r := &run{o: o, w: o.Workflow, hard: o.Hard, jobs: map[string]*jobState{}, loadedActions: map[string]*loaded{}, loading: map[string]*loadCall{}}
	r.labels = hostLabels(o.goos, o.goarch, o.HostLabels)
	if o.NoHost {
		r.labels = map[string]bool{}
		for _, label := range o.HostLabels {
			if label = strings.ToLower(strings.TrimSpace(label)); label != "" {
				r.labels[label] = true
			}
		}
	}
	r.artifacts = o.artifacts

	var secretValues []string
	for _, v := range o.Secrets {
		secretValues = append(secretValues, v)
	}
	// The secrets of every environment are hidden in the whole run.
	for _, env := range o.Environments {
		for _, v := range env.Secrets {
			secretValues = append(secretValues, v)
		}
	}
	r.masker = host.NewMasker(secretValues...)
	r.secrets = objectOf(o.Secrets)
	r.vars = objectOf(o.Vars)
	if o.callInputs != nil {
		r.inputs = o.callInputs
	} else if err := r.readInputs(); err != nil {
		return nil, err
	}

	selected, err := selection(o.Workflow, o.Jobs)
	if err != nil {
		return nil, err
	}
	for _, job := range o.Workflow.Jobs {
		if !selected[job.ID] {
			continue
		}
		js := &jobState{job: job}
		r.jobs[job.ID] = js
		r.order = append(r.order, js)
	}
	return r, nil
}

// defaultEvent picks the event of a run that names none: the only one the
// workflow has, or push.
func defaultEvent(w *workflow.Workflow) string {
	if len(w.Events) == 1 {
		return w.Events[0]
	}
	return "push"
}

// selection gives the ids of the jobs to run: the named ones and all they
// need, or every job when none is named.
func selection(w *workflow.Workflow, ids []string) (map[string]bool, error) {
	selected := map[string]bool{}
	if len(ids) == 0 {
		for _, job := range w.Jobs {
			selected[job.ID] = true
		}
		return selected, nil
	}
	var add func(id string) error
	add = func(id string) error {
		job := w.Job(id)
		if job == nil {
			return fmt.Errorf("the workflow has no job '%s'", id)
		}
		if selected[id] {
			return nil
		}
		selected[id] = true
		for _, need := range job.Needs {
			if err := add(need); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range ids {
		if err := add(id); err != nil {
			return nil, err
		}
	}
	return selected, nil
}

func objectOf(m map[string]string) *expr.Object {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	o := expr.NewObject()
	for _, k := range keys {
		o.Set(k, m[k])
	}
	return o
}

// minutes turns a number of timeout-minutes into a time. GitHub takes whole
// minutes: 1.5 is one, and 0.5 is none, which is no limit.
func (o *Options) minutes(n float64) time.Duration {
	n = math.Floor(n)
	unit := o.Minute
	if unit <= 0 {
		unit = time.Minute
	}
	return time.Duration(n * float64(unit))
}

// readInputs fills the inputs context from the inputs of workflow_dispatch,
// the way GitHub does for a run started without a form: what was given,
// else the default, as text; a boolean as a boolean, and false when there is
// neither; and no key at all for any other input with neither.
func (r *run) readInputs() error {
	r.inputs = expr.NewObject()
	// A workflow that is run for the event workflow_call is run as if a job
	// called it: the inputs are those of its workflow_call.
	if r.o.Event == "workflow_call" && r.w.Call != nil {
		given := expr.NewObject()
		for name, value := range r.o.Inputs {
			given.Set(name, value)
		}
		inputs, err := callInputs(r.w.Call, given, &expr.Context{Named: expr.NewObject().Set("vars", r.vars)})
		if err != nil {
			return err
		}
		r.inputs = inputs
		return nil
	}
	known := map[string]bool{}
	for _, in := range r.w.Inputs {
		known[in.Name] = true
		given, has := r.o.Inputs[in.Name]
		var value expr.Value = given
		if !has && in.Default != nil {
			value, has = in.Default.Literal, true
			if in.Default.IsExpression() {
				// Only the variables are known at this point.
				ctx := &expr.Context{Named: expr.NewObject().Set("vars", r.vars).Set("inputs", r.inputs)}
				if v, err := in.Default.Eval(ctx); err == nil {
					value = v
				}
			}
		}
		if in.Required && !has && r.o.Event == "workflow_dispatch" {
			return fmt.Errorf("the input '%s' is required", in.Name)
		}
		switch in.Type {
		case "boolean":
			if !has {
				value = false
			}
			switch v := value.(type) {
			case bool:
			case string:
				b, err := strconv.ParseBool(v)
				if err != nil {
					return fmt.Errorf("the input '%s' is a boolean, and '%s' is not one", in.Name, v)
				}
				value = b
			default:
				value = expr.Truthy(value)
			}
			has = true
		case "number":
			text := expr.ToString(value)
			if _, err := strconv.ParseFloat(strings.TrimSpace(text), 64); has && err != nil {
				return fmt.Errorf("the input '%s' is a number, and '%s' is not one", in.Name, text)
			}
			value = text
		case "choice":
			text := expr.ToString(value)
			if has && len(in.Options) > 0 && !containsString(in.Options, text) {
				return fmt.Errorf("the input '%s' must be one of %s, and it is '%s'", in.Name, strings.Join(in.Options, ", "), text)
			}
			value = text
		default:
			value = expr.ToString(value)
		}
		if has {
			r.inputs.Set(in.Name, value)
		}
	}
	for name := range r.o.Inputs {
		if !known[name] {
			return fmt.Errorf("the workflow has no input '%s'", name)
		}
	}
	return nil
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// hostLabels gives the runner labels this machine answers to, in lower
// case. A label that ends in * stands for every label that starts so.
func hostLabels(goos, goarch string, extra []string) map[string]bool {
	labels := map[string]bool{"self-hosted": true}
	switch goos {
	case "darwin":
		labels["macos"], labels["macos-*"] = true, true
	case "linux":
		labels["linux"], labels["ubuntu-*"] = true, true
	case "windows":
		labels["windows"], labels["windows-*"] = true, true
	}
	switch goarch {
	case "arm64":
		labels["arm64"] = true
	case "amd64":
		labels["x64"] = true
	case "386":
		labels["x86"] = true
	case "arm":
		labels["arm"] = true
	}
	for _, label := range extra {
		if label = strings.ToLower(strings.TrimSpace(label)); label != "" {
			labels[label] = true
		}
	}
	return labels
}

// answersTo reports whether this machine has a runner label.
func (r *run) answersTo(label string) bool {
	label = strings.ToLower(label)
	if r.labels[label] {
		return true
	}
	for known := range r.labels {
		if strings.HasSuffix(known, "*") && strings.HasPrefix(label, strings.TrimSuffix(known, "*")) {
			return true
		}
	}
	return false
}

func (r *run) emit(e event.Event) {
	e.Time = r.o.now().UTC()
	r.o.Emit(e)
}

func (r *run) mask(s string) string {
	masked, _ := r.masker.Mask(s)
	return masked
}
