package runner

import (
	"strconv"

	"github.com/dil-eight/ions/internal/expr"
)

// frame is a list of steps with the contexts they read: those of the job for
// the steps of the workflow, and one for the steps of each composite action,
// which has its own steps and inputs.
type frame struct {
	// named are the contexts; env and steps in it are the ones below.
	named *expr.Object
	// env is the env context between steps, and steps the steps context.
	steps, env *expr.Object
	parent     *frame
	// failed is set once a step of the list has failed and was not allowed
	// to.
	failed bool
	// cancelled is set once a step of the list was cancelled.
	cancelled bool
	// actionPath is github.action_path: the folder of the composite action
	// whose steps these are. It is "" for the steps of the workflow.
	actionPath string
	// actionRepo and actionRef are github.action_repository and
	// github.action_ref: the repository and the version of the composite
	// action from GitHub whose steps these are, and "" for the others.
	actionRepo, actionRef string
	// useKey tells apart the uses of one composite action: the indexes of the
	// steps that lead to its steps, from the workflow down.
	useKey string
	// counts numbers the steps without an id, per name, for github.action.
	counts map[string]int
}

func newFrame(parent *frame, named *expr.Object) *frame {
	f := &frame{parent: parent, named: named, steps: expr.NewObject(), env: expr.NewObject(), counts: map[string]int{}}
	named.Set("steps", f.steps)
	named.Set("env", f.env)
	return f
}

// setEnv puts a name into the env of the frame and of all the frames around
// it, which is what a step does by writing to GITHUB_ENV.
func (f *frame) setEnv(name, value string) {
	for g := f; g != nil; g = g.parent {
		g.env.Set(name, value)
	}
}

// contextName gives the name github.action takes for a step without an id:
// base for the first, then base_2, base_3 and so on.
func (f *frame) contextName(base string) string {
	f.counts[base]++
	if n := f.counts[base]; n > 1 {
		return base + "_" + strconv.Itoa(n)
	}
	return base
}
