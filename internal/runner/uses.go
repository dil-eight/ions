package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/host"
	"github.com/dil-eight/ions/internal/workflow"
)

// loaded is an action that has been found and read.
type loaded struct {
	ref action.Ref
	// dir is the folder of the action, with its action.yml.
	dir string
	// sha is the commit of a remote action.
	sha    string
	action *workflow.Action
}

// actionRun is a step that uses an action, from its pre to its post. The
// three share what the action asks to keep between them.
type actionRun struct {
	step   *workflow.Step
	f      *frame
	loaded *loaded
	// state is what the action saved, which its later runs get as STATE_*.
	state map[string]string
	// contextName is the github.action of the steps of the action.
	contextName string
	// registered is set once the action has a post to run: see keepPost.
	registered bool
	// posts, for a step that uses a composite action, list the steps whose
	// post its own post runs, the last first, as GitHub lists them: when
	// the composite action starts, those of its steps that use a local
	// action, which GitHub has not read yet and takes to have a post, or an
	// action from GitHub that has one. A local composite action adds its
	// steps to the list of the step of the workflow it is in, not to its
	// own, as GitHub does, so their posts come first there.
	posts []actKey
	// image is the image built from the Dockerfile of the action.
	image string
	// shortcut is set for a step of an action that ions does itself;
	// postFn is its post, or nil for one that does nothing.
	shortcut bool
	postFn   func(s *stepRun) (string, *int)
}

// contextNameOf gives the github.action of a step that uses an action and has
// no id.
func contextNameOf(uses string) string {
	ref, err := action.ParseRef(uses)
	if err != nil {
		return "__run"
	}
	return ref.ContextName()
}

// store is where actions and Node are kept.
func (r *run) store() *action.Store { return r.o.Actions }

// cacheDir is the folder that keeps things between runs.
func (r *run) cacheDir() string { return r.o.Actions.Dir }

// loadCall is the loading of an action, which other jobs that use it wait
// for.
type loadCall struct {
	done chan struct{}
	la   *loaded
	err  error
}

// loadRemote downloads an action from GitHub, or finds it in the cache, and
// reads its action.yml. The same action is read once in a run: jobs that
// ask for it while it is loaded wait for it, and the one that loads it gets
// the note. Actions that differ are loaded at the same time.
func (r *run) loadRemote(ctx context.Context, ref action.Ref) (*loaded, string, error) {
	for {
		r.actionsMu.Lock()
		if la := r.loadedActions[ref.Raw]; la != nil {
			r.actionsMu.Unlock()
			return la, "", nil
		}
		c := r.loading[ref.Raw]
		if c == nil {
			break // with the lock held, to start it
		}
		r.actionsMu.Unlock()
		select {
		case <-c.done:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
		if c.err == nil {
			return c.la, "", nil
		}
		// It failed for the job that loaded it, perhaps because that job
		// was cancelled: this one tries for itself.
	}
	c := &loadCall{done: make(chan struct{})}
	r.loading[ref.Raw] = c
	r.actionsMu.Unlock()

	la, note, err := r.fetchRemote(ctx, ref)
	r.actionsMu.Lock()
	if err == nil {
		r.loadedActions[ref.Raw] = la
	}
	delete(r.loading, ref.Raw)
	r.actionsMu.Unlock()
	c.la, c.err = la, err
	close(c.done)
	return la, note, err
}

func (r *run) fetchRemote(ctx context.Context, ref action.Ref) (*loaded, string, error) {
	fetched, err := r.store().Fetch(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	a, err := workflow.LoadAction(fetched.Dir)
	if err != nil {
		return nil, "", fmt.Errorf("The action %s: %v", ref.Raw, err)
	}
	return &loaded{ref: ref, dir: fetched.Dir, sha: fetched.SHA, action: a}, fetched.Note, nil
}

// remote gives an action that setting up the job has loaded, or nil.
func (r *run) remote(uses string) *loaded {
	r.actionsMu.Lock()
	defer r.actionsMu.Unlock()
	return r.loadedActions[uses]
}

// setUp loads the actions of the steps from GitHub, as the runner does before
// the first step: those of the job, and those the composite actions among them
// use in turn. Local actions wait for their step, since the repository is
// not there before a checkout. It gives a conclusion when the job cannot run.
func (j *jobRun) setUp() string {
	in := j.in
	r := in.r

	// On a runner of macOS or Windows the containers fail as on GitHub,
	// without docker.
	if j.wantsContainers() && runnerSystem(in.runsOn) == "" {
		if msg := r.dockerProblem(); msg != "" {
			in.annotate(0, "error", "The job needs containers: "+msg)
			return event.NotSupported
		}
	}

	// Most actions from GitHub but those ions does itself are JavaScript
	// actions, which run with Node 24. In a container that is a build ions
	// downloads, the slowest part of a first run: its download starts with
	// that of the actions. On this machine Node is mostly on PATH already.
	for _, step := range in.js.job.Steps {
		if j.contSpec == nil {
			break
		}
		if ref, err := action.ParseRef(step.Uses); err == nil && ref.Kind == action.Remote && !ref.IsWorkflow() && builtinKind(step.Uses) == "" {
			j.prefetchNode(workflow.ActionRuns{}.NodeVersion())
			break
		}
	}
	c, msg := j.loadUses(in.js.job.Steps)
	if c != "" {
		in.annotate(0, "error", msg)
	}
	return c
}

// loadUses loads the actions from GitHub the steps use, and those the
// composite actions among them use in turn. It gives a conclusion and what
// to say when the job cannot run, and "" when it can.
func (j *jobRun) loadUses(steps []*workflow.Step) (conclusion, msg string) {
	in := j.in
	r := in.r
	failure := func(format string, args ...any) (string, string) {
		return event.Failure, r.mask(fmt.Sprintf(format, args...))
	}
	if j.seenUses == nil {
		j.seenUses = map[string]bool{}
	}
	pre := j.preload(steps)
	for _, step := range steps {
		if step.Uses == "" || j.seenUses[step.Uses] {
			continue
		}
		j.seenUses[step.Uses] = true
		ref, err := action.ParseRef(step.Uses)
		switch {
		case err != nil:
			return failure("Step %d: %v", step.Index+1, err)
		case ref.Kind == action.Docker:
			if msg := r.dockerProblem(); msg != "" && runnerSystem(in.runsOn) == "" {
				return event.NotSupported, "The step runs the image " + ref.Image + ": " + msg
			}
			continue
		case ref.Kind == action.Local:
			continue
		case builtinKind(step.Uses) != "":
			// ions does these itself, and needs nothing from GitHub; a
			// checkout of another repository is the one case where the
			// action is fetched, when its step comes.
			continue
		case ref.IsWorkflow():
			return failure("Step %d: %s is a reusable workflow, which a job calls, not a step.", step.Index+1, ref.Raw)
		}
		got, ok := pre[step.Uses]
		if !ok {
			got.la, got.note, got.err = r.loadRemote(in.soft, ref)
		}
		la, note, err := got.la, got.note, got.err
		if err != nil {
			return failure("%v", err)
		}
		r.emit(event.Event{Kind: event.Log, Job: in.js.job.ID, Key: in.key, Line: fmt.Sprintf("Download action repository '%s' (SHA:%s)", ref.Raw, la.sha)})
		if note != "" {
			in.annotate(0, "notice", note)
		}
		if la.action.Runs.Using == workflow.UsingDocker && runnerSystem(in.runsOn) == "" {
			if msg := r.dockerProblem(); msg != "" {
				return event.NotSupported, "The action " + ref.Raw + " runs in Docker: " + msg
			}
		}
		if la.action.Runs.Using == workflow.UsingComposite {
			if c, msg := j.loadUses(la.action.Runs.Steps); c != "" {
				return c, msg
			}
		}
	}
	return "", ""
}

// preloaded is an action loaded ahead of its turn in loadUses.
type preloaded struct {
	la   *loaded
	note string
	err  error
}

// preload loads the actions from GitHub that the steps use all at once, as
// GitHub's runner resolves the actions of a job together, and not one after
// the other. loadUses then goes through the steps in their order, so what it
// says and where it stops do not change. Once a JavaScript action is loaded,
// the Node it needs is fetched too, while the job goes on setting up.
func (j *jobRun) preload(steps []*workflow.Step) map[string]preloaded {
	in := j.in
	r := in.r
	var refs []action.Ref
	seen := map[string]bool{}
	for _, step := range steps {
		if step.Uses == "" || j.seenUses[step.Uses] || seen[step.Uses] || builtinKind(step.Uses) != "" {
			continue
		}
		ref, err := action.ParseRef(step.Uses)
		if err != nil || ref.Kind != action.Remote || ref.IsWorkflow() {
			continue
		}
		seen[step.Uses] = true
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		return nil
	}
	got := make([]preloaded, len(refs))
	var wg sync.WaitGroup
	for i, ref := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := &got[i]
			p.la, p.note, p.err = r.loadRemote(in.soft, ref)
			if p.err == nil && p.la.action.Runs.IsNode() {
				j.prefetchNode(p.la.action.Runs.NodeVersion())
			}
		}()
	}
	wg.Wait()
	out := map[string]preloaded{}
	for i, ref := range refs {
		out[ref.Raw] = got[i]
	}
	return out
}

// wantsNodeAhead reports whether the Node of the job's JavaScript actions
// may be fetched before the step that needs it.
func (j *jobRun) wantsNodeAhead() bool {
	r := j.in.r
	if r.store().Offline {
		return false
	}
	if j.contSpec == nil {
		return true
	}
	// Which build a container needs is known when it runs: GitHub's runner
	// gives one that says it is Alpine the build for musl. Most images are
	// not, and the one whose name says it is waits for its container.
	return r.dockerProblem() == "" && !strings.Contains(strings.ToLower(j.contSpec.image), "alpine")
}

// prefetchNode fetches, once in the job, the Node a JavaScript action runs
// with, so that its step finds it in the cache, or waits for the download to
// end. It stops when the job does.
func (j *jobRun) prefetchNode(major int) {
	if !j.wantsNodeAhead() {
		return
	}
	j.nodeAhead.Do(func() {
		in := j.in
		store := in.r.store()
		arch := in.r.dockerArch
		if arch == "" {
			arch = "amd64"
		}
		j.prefetching.Add(1)
		go func() {
			defer j.prefetching.Done()
			if j.contSpec == nil {
				store.PrefetchNode(in.soft, major)
			} else {
				store.PrefetchNodeForLinux(in.soft, major, arch, false)
			}
		}()
	})
}

// actKey names the use of an action: its step, and the way down to it
// through composite actions, since a composite action is used more than once
// with the same steps.
type actKey struct {
	step *workflow.Step
	use  string
}

func (j *jobRun) keyOf(f *frame, step *workflow.Step) actKey { return actKey{step, f.useKey} }

// actionFor gives the action a step uses. A local one is read from the
// workspace now.
func (j *jobRun) actionFor(f *frame, step *workflow.Step) (*actionRun, error) {
	if act := j.acts[j.keyOf(f, step)]; act != nil {
		return act, nil
	}
	r := j.in.r
	ref, err := action.ParseRef(step.Uses)
	if err != nil {
		return nil, err
	}
	var la *loaded
	switch ref.Kind {
	case action.Local:
		dir := filepath.Join(j.workspace, filepath.FromSlash(ref.Dir))
		a, err := j.loadLocalAction(dir)
		if err != nil {
			if _, statErr := j.lstatIn(dir); statErr != nil || strings.Contains(err.Error(), "neither action.yml") {
				return nil, fmt.Errorf("Can't find 'action.yml', 'action.yaml' or 'Dockerfile' under '%s'. Did you forget to run actions/checkout before running your local action?", j.seenPath(dir))
			}
			return nil, err
		}
		la = &loaded{ref: ref, dir: dir, action: a}
		if a.Runs.Using == workflow.UsingComposite {
			// The steps of a local action are known only now, so the actions
			// from GitHub that they use are fetched now.
			if c, msg := j.loadUses(a.Runs.Steps); c != "" {
				return nil, errors.New(msg)
			}
		}
	case action.Docker:
		la = &loaded{ref: ref, dir: j.workspace, action: &workflow.Action{
			Name:   ref.Image,
			Inputs: []workflow.ActionInput{{Name: "entrypoint"}, {Name: "args"}},
			Runs:   workflow.ActionRuns{Using: workflow.UsingDocker, Image: "docker://" + ref.Image},
		}}
	case action.Remote:
		if la = r.remote(step.Uses); la == nil {
			if !isCheckout(step.Uses) {
				return nil, fmt.Errorf("The action %s was not set up with the job.", step.Uses)
			}
			var err error
			if la, _, err = r.loadRemote(j.in.soft, ref); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fmt.Errorf("%s is not an action ions can run.", step.Uses)
	}
	if err := j.exposeAction(la.dir); err != nil {
		return nil, err
	}
	act := &actionRun{step: step, f: f, loaded: la, state: map[string]string{}}
	j.acts[j.keyOf(f, step)] = act
	return act, nil
}

// pre runs the pre of the actions the steps use, in the order of the steps,
// before the first step. Only actions from GitHub have one: a local action is
// not there yet.
func (j *jobRun) pre() {
	j.preSteps(j.root, nil, j.in.js.job.Steps)
}

// preSteps runs the pre of the steps of a frame, and the pulling of their
// images. For a composite action from GitHub that is those of the actions it
// uses, as GitHub does in the one "Pre Run" step of the composite action.
func (j *jobRun) preSteps(f *frame, outer *stepRun, steps []*workflow.Step) {
	for _, step := range steps {
		if step.Uses == "" {
			continue
		}
		var la *loaded
		if ref, err := action.ParseRef(step.Uses); err == nil && ref.Kind == action.Docker {
			act, err := j.actionFor(f, step)
			if err != nil {
				continue
			}
			la = act.loaded
		} else {
			la = j.in.r.remote(step.Uses)
		}
		if la == nil {
			continue
		}
		runs := la.action.Runs
		pulls := runs.Using == workflow.UsingDocker && strings.HasPrefix(runs.Image, "docker://")
		// An action from GitHub with a Dockerfile is built before the first
		// step, once for the job; one of the repository itself is built by
		// the step that uses it, since the repository is not there yet.
		builds := runs.Using == workflow.UsingDocker && !pulls && la.ref.Kind == action.Remote
		hasPre := runs.IsNode() && runs.Pre != "" || runs.Using == workflow.UsingDocker && runs.PreEntrypoint != "" || j.nestedPre(runs, 0)
		// GitHub pulls and builds nothing on a runner of macOS or Windows.
		if runnerSystem(j.in.runsOn) != "" {
			pulls, builds = false, false
		}
		if !pulls && !builds && !hasPre {
			continue
		}
		act, err := j.actionFor(f, step)
		if err != nil {
			continue
		}
		if pulls && !j.pulled[runs.Image] {
			j.pulled[runs.Image] = true
			j.runStep(f, step, outer, phasePull, act)
		}
		if builds && !j.pulled["build:"+la.dir] {
			j.pulled["build:"+la.dir] = true
			j.runStep(f, step, outer, phaseBuild, act)
		}
		if hasPre {
			j.runStep(f, step, outer, phasePre, act)
		}
	}
}

// nestedPre reports whether a composite action uses actions from GitHub that
// have a pre, or an image to pull.
func (j *jobRun) nestedPre(runs workflow.ActionRuns, depth int) bool {
	if runs.Using != workflow.UsingComposite || depth > maxCallDepth {
		return false
	}
	for _, step := range runs.Steps {
		if step.Uses == "" {
			continue
		}
		ref, err := action.ParseRef(step.Uses)
		if err != nil {
			continue
		}
		if ref.Kind == action.Docker {
			return true
		}
		la := j.in.r.remote(step.Uses)
		if la == nil {
			continue
		}
		r := la.action.Runs
		if r.IsNode() && r.Pre != "" || r.Using == workflow.UsingDocker && (r.PreEntrypoint != "" || strings.HasPrefix(r.Image, "docker://")) || j.nestedPre(r, depth+1) {
			return true
		}
	}
	return false
}

// keepPost gives the action of the step a post, once. A step of the workflow
// gets a step of its own after the steps; the post of a step of a composite
// action runs in that of the composite action, which has it in its list.
func (s *stepRun) keepPost(act *actionRun) {
	if act.registered {
		return
	}
	act.registered = true
	if s.outer == nil {
		s.j.posts = append(s.j.posts, act)
	}
}

// mayPost reports whether GitHub puts a step of a composite action in the
// list of posts: one that uses a local action, which is not there when the
// job is set up and is taken to have a post, or an action from GitHub that
// has one, a composite one through its steps.
func (j *jobRun) mayPost(step *workflow.Step, depth int) bool {
	if step.Uses == "" || depth > maxCallDepth {
		return false
	}
	ref, err := action.ParseRef(step.Uses)
	if err != nil {
		return false
	}
	switch ref.Kind {
	case action.Local:
		return true
	case action.Docker:
		return false
	}
	la := j.in.r.remote(step.Uses)
	if la == nil {
		// The actions ions does itself, which it may not have read: those
		// of them with a post.
		kind := builtinKind(step.Uses)
		return kind == "checkout" || kind == "cache"
	}
	runs := la.action.Runs
	switch {
	case runs.IsNode():
		return runs.Post != ""
	case runs.Using == workflow.UsingDocker:
		return runs.PostEntrypoint != ""
	case runs.Using == workflow.UsingComposite:
		for _, inner := range runs.Steps {
			if j.mayPost(inner, depth+1) {
				return true
			}
		}
	}
	return false
}

// post runs the post of the actions whose steps have run, the last first.
func (j *jobRun) post() {
	for i := len(j.posts) - 1; i >= 0; i-- {
		act := j.posts[i]
		j.runStep(act.f, act.step, nil, phasePost, act)
	}
}

// executeUses runs a step that uses an action.
func (s *stepRun) executeUses(env *expr.Object) (string, *int) {
	j := s.j
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(j.in.r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}
	switch s.phase {
	case phaseInit:
		return j.initContainers(s)
	case phaseStop:
		return j.stopContainers(s)
	}
	if s.phase == phaseMain {
		if kind := builtinKind(s.step.Uses); kind != "" {
			if builtinOldNode(kind, s.step.Uses) {
				j.ranOldNode(s.step.Uses)
			}
			if handled, conclusion, code := s.builtin(kind); handled {
				return conclusion, code
			}
		}
	}
	if s.act != nil && s.act.shortcut {
		if s.phase == phasePost && s.act.postFn != nil {
			return s.act.postFn(s)
		}
		return event.Success, nil
	}
	if s.phase == phasePull {
		return s.pull()
	}
	if s.phase == phaseBuild {
		if msg := j.in.r.dockerProblem(); msg != "" {
			return fail("Docker is needed for this step: %s", msg)
		}
		if _, err := s.dockerImage(s.act.loaded); err != nil {
			return fail("%v", err)
		}
		return event.Success, nil
	}
	act := s.act
	if act == nil {
		var err error
		if act, err = j.actionFor(s.f, s.step); err != nil {
			return fail("%v", err)
		}
		s.act = act
	}
	if act.contextName == "" {
		act.contextName = s.action
	}
	la := act.loaded
	runs := la.action.Runs

	inputs, err := s.inputs(la, true)
	if err != nil {
		return fail("%v", err)
	}
	// It says so when the main runs, and again when the post does.
	if (s.phase == phaseMain && !act.registered || s.phase == phasePost) && la.ref.Kind == action.Local &&
		(runs.IsNode() && runs.Pre != "" || runs.Using == workflow.UsingDocker && runs.PreEntrypoint != "") {
		// The repository is not there when the job is set up, so the pre of
		// a local action cannot run; GitHub says so.
		j.in.annotate(s.number, "warning", "`pre` execution is not supported for local action from '"+s.step.Uses+"'")
	}
	switch {
	case runs.IsNode():
		file := runs.Main
		switch s.phase {
		case phasePre:
			file = runs.Pre
		case phasePost:
			file = runs.Post
		default:
			if runs.Post != "" {
				s.keepPost(act)
			}
		}
		return s.executeNode(la, file, inputs, env)
	case runs.Using == workflow.UsingComposite:
		return s.executeComposite(la, inputs, env)
	case runs.Using == workflow.UsingDocker:
		if s.phase == phaseMain && runs.PostEntrypoint != "" {
			s.keepPost(act)
		}
		return s.executeDocker(la, inputs, env)
	}
	return fail("The action %s runs using '%s', which ions does not know.", s.step.Uses, runs.Using)
}

// inputs gives the inputs of the action for this step: what the step gives
// with, and the default of what it does not. warn says to tell the inputs
// the action does not have, which the runner does when the step runs.
func (s *stepRun) inputs(la *loaded, warn bool) (*expr.Object, error) {
	given := expr.NewObject()
	if s.step.With != nil {
		v, err := s.step.With.Eval(s.ctx)
		if err != nil {
			return nil, fmt.Errorf("The inputs of the step: %v", err)
		}
		if obj, ok := v.(*expr.Object); ok {
			for _, name := range obj.Keys() {
				value, _ := obj.Get(name)
				given.Set(name, expr.ToString(value))
			}
		}
	}

	declared := expr.NewObject()
	for _, in := range la.action.Inputs {
		declared.Set(in.Name, true)
	}
	// GitHub checks the inputs of the main of the step and again of its
	// post. A container action takes entrypoint and args besides its own.
	if warn && (s.phase == phaseMain || s.phase == phasePost) {
		docker := la.action.Runs.Using == "docker"
		var unexpected, valid []string
		for _, name := range given.Keys() {
			if docker && (name == "entrypoint" || name == "args") {
				continue
			}
			if _, ok := declared.Get(name); !ok {
				unexpected = append(unexpected, name)
			}
		}
		for _, in := range la.action.Inputs {
			valid = append(valid, in.Name)
		}
		if len(unexpected) > 0 {
			s.j.in.annotate(s.number, "warning", fmt.Sprintf("Unexpected input(s) '%s', valid inputs are ['%s']",
				strings.Join(unexpected, "', '"), strings.Join(valid, "', '")))
		}
	}

	out := expr.NewObject()
	for _, in := range la.action.Inputs {
		value, has := given.Get(in.Name)
		text := expr.ToString(value)
		if !has && in.Default != nil {
			var err error
			if text, err = in.Default.Text(s.ctx); err != nil {
				return nil, fmt.Errorf("The default of the input '%s': %v", in.Name, err)
			}
		}
		if has && in.Deprecation != "" && s.phase == phaseMain {
			s.j.in.annotate(s.number, "warning", fmt.Sprintf("Input '%s' has been deprecated with message: %s", in.Name, in.Deprecation))
		}
		out.Set(in.Name, text)
	}
	for _, name := range given.Keys() {
		if _, ok := out.Get(name); !ok {
			value, _ := given.Get(name)
			out.Set(name, value)
		}
	}
	return out, nil
}

// actionEnv gives what the runner adds to the environment of a step that
// uses an action: its inputs, what its earlier phases saved, where it
// comes from, and the services of the runner.
func (s *stepRun) actionEnv(la *loaded, inputs *expr.Object) [][2]string {
	j, r := s.j, s.j.in.r
	var extra [][2]string
	for _, name := range inputs.Keys() {
		value, _ := inputs.Get(name)
		extra = append(extra, [2]string{"INPUT_" + strings.ToUpper(strings.ReplaceAll(name, " ", "_")), expr.ToString(value)})
	}
	if s.phase == phasePost || s.phase == phaseMain {
		var names []string
		for name := range s.act.state {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			extra = append(extra, [2]string{"STATE_" + name, s.act.state[name]})
		}
	}
	if la.ref.Kind == action.Remote {
		extra = append(extra, [2]string{"GITHUB_ACTION_REPOSITORY", la.ref.Repository()}, [2]string{"GITHUB_ACTION_REF", la.ref.Version})
	}
	extra = append(extra, r.services(j)...)
	return extra
}

// executeNode runs a file of a JavaScript action with Node.
func (s *stepRun) executeNode(la *loaded, file string, inputs, env *expr.Object) (string, *int) {
	j, in := s.j, s.j.in
	r := in.r
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}
	if s.phase == phaseMain && la.action.Runs.OldNode() {
		j.ranOldNode(s.step.Uses)
	}
	script := filepath.Join(la.dir, filepath.FromSlash(file))
	if info, err := os.Stat(script); err != nil || info.IsDir() {
		return fail("File not found: '%s'", script)
	}
	if j.contSpec != nil {
		return s.executeNodeInBox(la, script, inputs, env)
	}
	node, note, err := r.store().NodeFor(in.soft, la.action.Runs.NodeVersion())
	if err != nil {
		return fail("%v", err)
	}
	if note != "" {
		in.annotate(s.number, "notice", note)
	}

	extra := s.actionEnv(la, inputs)

	return s.supervise(env, extra, func(ctx context.Context, penv []string) (int, error) {
		return host.Exec{
			Program:        node,
			Args:           []string{script},
			Dir:            j.workspace,
			Env:            penv,
			Output:         s.output,
			InterruptGrace: r.o.interruptGrace,
			TerminateGrace: r.o.terminateGrace,
		}.Run(ctx)
	}, "Node run failed with exit code %d.")
}

// executeNodeInBox runs a file of a JavaScript action in the container of the
// job, with a Linux build of Node that the container sees.
func (s *stepRun) executeNodeInBox(la *loaded, script string, inputs, env *expr.Object) (string, *int) {
	j, in := s.j, s.j.in
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(in.r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}
	c := j.inBox()
	if c == nil {
		return fail("Value cannot be null. (Parameter 'ContainerId')")
	}
	node, err := s.boxNodeProgram(la.action.Runs.NodeVersion())
	if err != nil {
		return fail("%v", err)
	}
	extra := s.actionEnv(la, inputs)
	s.boxed = true
	return s.supervise(env, extra, func(ctx context.Context, penv []string) (int, error) {
		return s.execInBox(ctx, c.toBox(j.workspace), node, []string{c.toBox(script)}, penv)
	}, "Node run failed with exit code %d.")
}

// executeComposite runs the steps of a composite action, which have contexts
// of their own: the inputs it was given, and its own steps.
func (s *stepRun) executeComposite(la *loaded, inputs, env *expr.Object) (string, *int) {
	j := s.j
	if s.phase == phasePost {
		// What the composite action does after the steps of the job: the
		// post of the actions in its list whose main ran, the last first.
		result := event.Success
		for i := len(s.act.posts) - 1; i >= 0; i-- {
			act := j.acts[s.act.posts[i]]
			if act == nil || !act.registered {
				continue
			}
			switch j.runStep(act.f, act.step, s, phasePost, act) {
			case event.Failure:
				result = event.Failure
			case event.Cancelled:
				if result == event.Success {
					result = event.Cancelled
				}
			}
		}
		return result, nil
	}
	named := copyObject(s.ctx.Named)
	named.Set("inputs", inputs)
	f := newFrame(s.f, named)
	for _, name := range env.Keys() {
		v, _ := env.Get(name)
		f.env.Set(name, v)
	}
	f.actionPath = la.dir
	f.useKey = s.f.useKey + "/" + strconv.Itoa(s.step.Index)
	if la.ref.Kind == action.Remote {
		f.actionRepo, f.actionRef = la.ref.Repository(), la.ref.Version
	}

	if s.phase == phasePre {
		// What the composite action does before its steps: the pre of the
		// actions it uses.
		j.preSteps(f, s, la.action.Runs.Steps)
		switch {
		case f.failed:
			return event.Failure, nil
		case f.cancelled:
			return event.Cancelled, nil
		}
		return event.Success, nil
	}

	// The list of posts, made as the action starts. A step of the workflow
	// and a composite action from GitHub have one of their own, and a post
	// when it has any; a local composite action adds to the list of the
	// step of the workflow it is in and has no post of its own.
	owner := s.act
	if la.ref.Kind != action.Remote {
		top := s
		for top.outer != nil {
			top = top.outer
		}
		owner = top.act
	}
	for _, inner := range la.action.Runs.Steps {
		if j.mayPost(inner, 0) {
			owner.posts = append(owner.posts, j.keyOf(f, inner))
		}
	}
	if (s.outer == nil || la.ref.Kind == action.Remote) && len(s.act.posts) > 0 {
		s.keepPost(s.act)
	}

	for _, inner := range la.action.Runs.Steps {
		j.runStep(f, inner, s, phaseMain, nil)
	}

	github := copyObject(mustObject(named.Get("github")))
	github.Set("action_path", j.exprPath(la.dir))
	named.Set("github", github)
	ctx := &expr.Context{Named: named, Status: j.statusOf(f), Workspace: j.workspace, Open: j.openForHash}
	for _, out := range la.action.Outputs {
		if out.Value == nil {
			continue
		}
		text, err := out.Value.Text(ctx)
		if err != nil {
			s.annotateError(j.in.r.mask(fmt.Sprintf("The output '%s': %v", out.Name, err)))
			return event.Failure, nil
		}
		s.outputs.Set(out.Name, text)
	}
	switch {
	case f.failed:
		return event.Failure, nil
	case f.cancelled:
		return event.Cancelled, nil
	}
	return event.Success, nil
}

func mustObject(v expr.Value, _ bool) *expr.Object {
	o, _ := v.(*expr.Object)
	return o
}

// services are the environment variables an action reads to find the cache
// and artifact services of the runner.
func (r *run) services(j *jobRun) [][2]string {
	return nil
}
