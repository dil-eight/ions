package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/host"
	"github.com/dil-eight/ions/internal/workflow"
)

// defaultJobTimeout is the time limit of a job that sets none: 360 minutes.
const defaultJobTimeout = 360 * time.Minute

// jobRun is what a job keeps while its steps run.
type jobRun struct {
	in *instance
	// named are the contexts of the job; env, job and steps change as the
	// steps run.
	named *expr.Object
	// root is the frame of the steps of the workflow; env and steps are its
	// env and steps contexts, and job is the job context.
	root *frame
	// noStop is set when the containers were refused, and so there is no
	// step that stops them.
	noStop     bool
	env, steps *expr.Object
	job        *expr.Object
	// paths are the folders steps added to PATH, the latest first.
	paths []string
	// seq numbers the steps that run; extra the pre and post steps.
	seq, extra int
	// posts are the actions whose steps have run and that have a post.
	posts []*actionRun
	// oldNode are the actions, as the steps name them, that ran and ask for
	// a Node before 24.
	oldNodeMu sync.Mutex
	oldNode   map[string]bool
	// acts are the actions the steps use, by step and by the use of the
	// composite actions around it.
	acts map[actKey]*actionRun
	// pulled are the images already pulled for steps of the pre phase.
	pulled map[string]bool
	// images are the images the Build steps made, by the folder of the
	// action.
	images map[string]string
	// workspace is the folder the steps run in: github.workspace.
	workspace string
	// temp is RUNNER_TEMP; files is where scripts and the files behind
	// GITHUB_ENV and the like are written.
	temp, files string
	// filesRoot is files opened as an os.Root, for a job in a container,
	// which writes there too (see shared.go).
	filesRoot *os.Root
	// private is a folder of the job that no container sees.
	private string
	// standIn is set for a job whose container stands in for the runner,
	// an image given for a label of runs-on: on GitHub its steps run on
	// the runner, so the paths of the expressions are those its steps see.
	standIn bool
	// eventHost is the file of the event on this machine, which
	// github.event_path names unless the job is a stand-in: the job's own
	// copy, as on GitHub, where it is on the machine of the job.
	eventHost string
	// home is the folder that is /github/home in the containers of the
	// job. GitHub's runner has it in the temp folder; for a job in a
	// container it is outside the folders the container shares with this
	// machine, since Docker mounts it into the container of a Docker action
	// later, and would mount the folder of this machine that a link put in
	// its place named.
	home string
	// actionsView is the folder of the actions from GitHub that the
	// container of the job sees: those the job uses, not every one this
	// machine keeps, which may be of other repositories, private ones too.
	// "" for a job without a container.
	actionsView string
	viewMu      sync.Mutex
	// toolCache is where setup actions install tools: a folder of the
	// job's own for a job in a container, as a GitHub-hosted runner starts
	// with none, else the cache folder's, shared as on a self-hosted runner.
	toolCache string
	// cont are the containers of the job, nil before they are started and
	// for a job that has none.
	cont *containers
	// seenUses are the uses of the steps whose actions have been looked at.
	seenUses map[string]bool
	// contSpec and svcSpecs are the container and the services of the job once
	// their expressions are worked out; nil and empty for those that are left out.
	contSpec *containerSpec
	svcSpecs []*containerSpec
	// nodeAhead fetches the Node of the JavaScript actions once, before
	// their steps; prefetching is that download, which the job waits for
	// when it ends, so that it leaves nothing half written.
	nodeAhead   sync.Once
	prefetching sync.WaitGroup
}

var unsafeInPath = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// run runs the steps of the job and reports them.
func (in *instance) run() {
	if in.js.job.Uses != "" {
		in.runCall()
		return
	}
	r, job := in.r, in.js.job
	start := r.o.now()
	j := &jobRun{in: in, acts: map[actKey]*actionRun{}, pulled: map[string]bool{}, images: map[string]string{}}
	// After in.cancel below, which stops a download that is still going.
	defer j.prefetching.Wait()
	defer j.closeShares()
	j.named = r.named(in.js, in)
	var envErr error
	if job.Environment != nil {
		in.environment, envErr = job.Environment.Text(&expr.Context{Named: j.named})
	}
	r.emit(event.Event{Kind: event.JobStarted, Job: job.ID, Key: in.key, Name: in.name, Environment: in.environment})
	defer in.cancel()

	conclusion := ""
	if envErr != nil {
		in.annotate(0, "error", "The template is not valid. "+r.mask(envErr.Error()))
		conclusion = event.Failure
	} else {
		j.enterEnvironment()
		conclusion = in.prepare(j)
	}
	if conclusion == "" {
		timeout, limit := defaultJobTimeout, defaultJobTimeout
		if in.timeout > 0 {
			// The message tells the limit as it was set, not as it was
			// shortened for a test.
			timeout, limit = in.timeout, time.Duration(in.timeoutMinutes)*time.Minute
		}
		timer := time.AfterFunc(timeout, func() {
			in.timedOut.Store(true)
			in.cancel()
		})
		j.runSteps()
		timer.Stop()
		j.warnOldNode()

		switch {
		case in.soft.Err() != nil:
			conclusion = event.Cancelled
			if in.timedOut.Load() {
				in.annotate(0, "error", fmt.Sprintf("The job has exceeded the maximum execution time of %s", limit))
			}
		case j.root.failed:
			conclusion = event.Failure
		default:
			conclusion = event.Success
		}
		in.outputs = j.jobOutputs()
		if job.EnvironmentURL != nil && in.environment != "" {
			// A url that cannot be worked out, or that holds a secret, is
			// not told.
			url, err := job.EnvironmentURL.Text(&expr.Context{Named: j.named, Status: j.status(), Workspace: j.workspace, Open: j.openForHash})
			if err == nil && !r.masker.Holds(url) {
				in.environmentURL = url
			}
		}
	}

	// A job that may fail still ends as a failure, as GitHub shows it; but
	// it counts as a success for the run and for the jobs behind it.
	if conclusion == event.Failure && in.mayFail {
		in.allowedFailure = true
	}
	in.conclusion = conclusion
	in.durationMS = r.o.now().Sub(start).Milliseconds()
	r.emit(event.Event{Kind: event.JobFinished, Job: job.ID, Key: in.key, Name: in.name, Conclusion: conclusion,
		AllowedFailure: in.allowedFailure, Outputs: stringMap(in.outputs), DurationMS: &in.durationMS,
		EnvironmentURL: in.environmentURL})
}

// enterEnvironment puts the secrets and the variables of the environment
// the job names over those of the run. The contexts the job was planned
// with do not have them: on GitHub too a job gets its environment only when
// it starts.
func (j *jobRun) enterEnvironment() {
	r := j.in.r
	for name, env := range r.o.Environments {
		if j.in.environment == "" || !strings.EqualFold(name, j.in.environment) {
			continue
		}
		secrets, vars := copyObject(r.secrets), copyObject(r.vars)
		for _, k := range sortedKeys(env.Secrets) {
			secrets.Set(k, env.Secrets[k])
		}
		for _, k := range sortedKeys(env.Vars) {
			vars.Set(k, env.Vars[k])
		}
		j.named.Set("secrets", secrets).Set("vars", vars)
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// prepare makes the folders and the contexts of the job. It gives a
// conclusion when the job cannot start.
func (in *instance) prepare(j *jobRun) string {
	r, job := in.r, in.js.job
	fail := func(format string, args ...any) string {
		in.annotate(0, "error", fmt.Sprintf(format, args...))
		return event.Failure
	}

	base := filepath.Join(r.temp, unsafeInPath.ReplaceAllString(in.key, "_"))
	j.temp, j.files = filepath.Join(base, "temp"), filepath.Join(base, "files")
	j.private = filepath.Join(base, "private")
	j.home = filepath.Join(j.temp, "_github_home")
	j.workspace = r.o.Dir
	j.toolCache = filepath.Join(r.cacheDir(), "tool-cache")
	if !r.o.InPlace {
		// As on GitHub, where it is work/<name>/<name>: tools take the name
		// of the folder for the name of the project.
		j.workspace = filepath.Join(base, "work", r.repositoryName())
	}
	for _, dir := range []string{j.workspace, j.temp, j.files, j.private, j.toolCache} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fail("%v", err)
		}
	}

	osName, archName := runnerOS(r.o.goos), runnerArch(r.o.goarch)
	if err := j.evalSpecs(); err != nil {
		return fail("The template is not valid. %s", r.mask(err.Error()))
	}
	if j.contSpec == nil && in.platform != "" {
		// The image given for a label of runs-on stands in for the runner.
		j.contSpec = &containerSpec{image: in.platform}
		j.standIn = true
	}
	if j.contSpec != nil {
		// Parallel jobs in containers would install the same tool into one
		// folder at once and break each other's copy.
		j.toolCache = filepath.Join(base, "tool-cache")
		j.actionsView = filepath.Join(base, "actions")
		j.home = filepath.Join(base, "home")
		for _, dir := range []string{j.toolCache, j.actionsView} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fail("%v", err)
			}
		}
	}
	// A job with containers on a runner of macOS fails before its first
	// step, as on GitHub, where there is no docker.
	if (j.contSpec != nil || len(j.svcSpecs) > 0) && runnerSystem(in.runsOn) == "macos" {
		return fail("docker: command not found")
	}
	if j.contSpec != nil {
		root, err := os.OpenRoot(j.files)
		if err != nil {
			return fail("%v", err)
		}
		j.filesRoot = root
		// The user of the container is not the user of this machine: the
		// folders that are mounted into it are open to everybody.
		dirs := []string{j.temp, j.files, j.toolCache}
		if !r.o.InPlace {
			dirs = append(dirs, j.workspace)
		}
		for _, dir := range dirs {
			os.Chmod(dir, 0o777)
		}
		// Read-only in the container, which reads it as anybody.
		os.Chmod(j.actionsView, 0o755)
	}
	if j.contSpec != nil && r.dockerProblem() == "" {
		// The steps run in a Linux container.
		osName, archName = "Linux", runnerArch(r.dockerArch)
	}
	github := expr.NewObject()
	if g, ok := j.named.Get("github"); ok {
		github = copyObject(g.(*expr.Object))
	}
	value := func(key string) string {
		v, _ := github.Get(key)
		return expr.ToString(v)
	}
	if run := value("event_path"); run != "" {
		// A job has a copy of its own, so that what one writes there another
		// does not read: in the temp folder, as on GitHub, or for a job in a
		// container outside the folders it shares with this machine, which
		// Docker mounts it from.
		dir := filepath.Join(j.temp, "_github_workflow")
		if j.contSpec != nil {
			dir = filepath.Join(base, "workflow")
		}
		data, err := os.ReadFile(run)
		if err == nil {
			err = os.MkdirAll(dir, 0o755)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, "event.json"), data, 0o644)
		}
		if err != nil {
			return fail("%v", err)
		}
		j.eventHost = filepath.Join(dir, "event.json")
	}
	temp, toolCache, workspace, eventPath := j.temp, j.toolCache, j.workspace, j.eventHost
	if j.standIn {
		temp, toolCache, workspace = boxTemp, boxToolCache, boxWorkspace(r.repositoryName())
		if eventPath != "" {
			eventPath = boxEvent
		}
	}
	j.named.Set("runner", expr.NewObject().
		Set("name", "ions").
		Set("os", osName).
		Set("arch", archName).
		Set("temp", temp).
		Set("tool_cache", toolCache).
		Set("environment", "self-hosted"))
	github.Set("workspace", workspace)
	if j.eventHost != "" {
		github.Set("event_path", eventPath)
	}
	j.named.Set("github", github)
	// GitHub also has check_run_id here, the id of the job in its API. In a
	// called workflow these are about its own file, while github.workflow_ref
	// stays that of the workflow the run is for.
	j.job = expr.NewObject().
		Set("workflow_ref", value("workflow_ref")).
		Set("workflow_sha", value("workflow_sha")).
		Set("workflow_repository", value("repository")).
		Set("workflow_file_path", r.workflowFile()).
		Set("status", event.Success)
	if c := r.o.called; c != nil {
		j.job.Set("workflow_ref", c.workflowRef()).
			Set("workflow_sha", c.sha).
			Set("workflow_repository", c.repository).
			Set("workflow_file_path", c.path)
	}
	j.named.Set("job", j.job)
	j.root = newFrame(nil, j.named)
	j.env, j.steps = j.root.env, j.root.steps

	// The env of the workflow, then that of the job over it. Neither can
	// read the env context.
	for _, layer := range []struct {
		what string
		node *workflow.Node
	}{{"the env of the workflow", r.w.Env}, {"the env of the job", job.Env}} {
		if err := addEnv(j.env, layer.node, &expr.Context{Named: j.named}); err != nil {
			return fail("%s: %s", layer.what, r.mask(err.Error()))
		}
	}
	return j.setUp()
}

// addEnv evaluates an env key and puts its names over the ones in env.
func addEnv(env *expr.Object, node *workflow.Node, ctx *expr.Context) error {
	if node == nil {
		return nil
	}
	value, err := node.Eval(ctx)
	if err != nil {
		return err
	}
	switch value := value.(type) {
	case nil:
	case *expr.Object:
		for _, key := range value.Keys() {
			v, _ := value.Get(key)
			env.Set(key, expr.ToString(v))
		}
	default:
		return fmt.Errorf("line %d: env must be a mapping", node.Line)
	}
	return nil
}

// shellFamily says which kind of runner a job asks for with its labels, for
// the shell of a step that names none: PowerShell for a Windows runner and
// bash for another, wherever ions runs. Labels that do not tell, such as
// self-hosted alone, mean this machine.
// runnerSystem is the system of the runner of GitHub the labels ask for,
// "macos" or "windows", or "" for Linux and other runners. GitHub's runners
// of macOS have no Docker, and those of Windows no Linux containers.
func runnerSystem(labels []string) string {
	for _, label := range labels {
		label = strings.ToLower(label)
		switch {
		case strings.HasPrefix(label, "macos"):
			return "macos"
		case strings.HasPrefix(label, "windows"):
			return "windows"
		}
	}
	return ""
}

func shellFamily(labels []string, goos string) string {
	for _, label := range labels {
		label = strings.ToLower(label)
		switch {
		case strings.HasPrefix(label, "windows"):
			return host.Windows
		case strings.HasPrefix(label, "ubuntu"), strings.HasPrefix(label, "macos"), label == "linux":
			return "linux"
		}
	}
	return goos
}

func runnerOS(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	}
	return "Linux"
}

func runnerArch(goarch string) string {
	switch goarch {
	case "arm64":
		return "ARM64"
	case "arm":
		return "ARM"
	case "386":
		return "X86"
	}
	return "X64"
}

// status is the state of the job between steps.
func (j *jobRun) status() expr.Status {
	return j.statusOf(j.root)
}

func statusText(s expr.Status) string {
	switch s {
	case expr.StatusFailure:
		return event.Failure
	case expr.StatusCancelled:
		return event.Cancelled
	}
	return event.Success
}

// jobOutputs evaluates the outputs of the job. An output that is empty or
// holds a secret is left out, as on GitHub.
func (j *jobRun) jobOutputs() *expr.Object {
	in := j.in
	outputs := expr.NewObject()
	ctx := &expr.Context{Named: j.named, Status: j.status(), Workspace: j.workspace, Open: j.openForHash}
	for _, output := range in.js.job.Outputs {
		text, err := output.Value.Text(ctx)
		switch {
		case err != nil:
			in.annotate(0, "error", fmt.Sprintf("The output '%s': %s", output.Name, in.r.mask(err.Error())))
		case in.r.masker.Holds(text):
			in.annotate(0, "warning", fmt.Sprintf("Skip output '%s' since it may contain secret.", output.Name))
		case text == "":
			// An output without a value is not there for the jobs behind.
		default:
			outputs.Set(output.Name, text)
		}
	}
	return outputs
}

// annotate reports an error, a warning or a notice of the job itself.
func (in *instance) annotate(step int, level, message string) {
	in.r.emit(event.Event{Kind: event.Annotation, Job: in.js.job.ID, Key: in.key, Step: step, Level: level, Message: message})
}

// firstLine gives the first line of a script, for the name of its step.
func firstLine(s string) string {
	s = strings.TrimLeft(s, "\r\n")
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// ranOldNode notes that a step ran an action that asks for a Node before 24.
func (j *jobRun) ranOldNode(uses string) {
	j.oldNodeMu.Lock()
	defer j.oldNodeMu.Unlock()
	if j.oldNode == nil {
		j.oldNode = map[string]bool{}
	}
	j.oldNode[uses] = true
}

// warnOldNode says, as GitHub does once for a job, which of the actions that
// ran ask for a Node before 24, which GitHub runs with Node 24 all the same.
func (j *jobRun) warnOldNode() {
	j.oldNodeMu.Lock()
	defer j.oldNodeMu.Unlock()
	if len(j.oldNode) == 0 {
		return
	}
	names := make([]string, 0, len(j.oldNode))
	for name := range j.oldNode {
		names = append(names, name)
	}
	sort.Strings(names)
	j.in.annotate(0, "warning", "Node.js 20 is deprecated. The following actions target Node.js 20 but are being forced to run on Node.js 24: "+
		strings.Join(names, ", ")+". For more information see: https://github.blog/changelog/2025-09-19-deprecation-of-node-20-on-github-actions-runners/")
}
