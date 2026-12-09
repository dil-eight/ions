package runner

import (
	"bytes"
	"os/exec"
	"strings"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/workflow"
)

// started tells whether the event starts the workflow, as its on key has
// it, and reports run.not_started when it does not. A workflow that a job
// calls is started by that job, and Always starts any.
func (r *run) started() (bool, error) {
	if r.o.Always || r.o.callInputs != nil || r.o.called != nil {
		return true, nil
	}
	ok, why, err := r.w.Starts(r.occurrence())
	if err != nil || ok {
		return ok, err
	}
	r.emit(event.Event{Kind: event.RunNotStarted, Schema: event.Schema, Workflow: r.w.Name, Path: r.w.Path, Event: r.o.Event, Detail: why})
	return false, nil
}

// occurrence gives what is known of the event of the run for the filters
// of on.
func (r *run) occurrence() workflow.Occurrence {
	text := func(o *expr.Object, keys ...string) string {
		for i, key := range keys {
			v, ok := o.Get(key)
			if !ok {
				return ""
			}
			if i == len(keys)-1 {
				if s, ok := v.(string); ok {
					return s
				}
				return ""
			}
			if o, ok = v.(*expr.Object); !ok {
				return ""
			}
		}
		return ""
	}
	payload := r.o.Payload
	if payload == nil {
		payload = expr.NewObject()
	}
	o := workflow.Occurrence{
		Event:   r.o.Event,
		Ref:     text(r.github, "ref"),
		BaseRef: text(r.github, "base_ref"),
		Action:  text(payload, "action"),
	}
	if o.Event == "merge_group" {
		o.Branch = strings.TrimPrefix(text(payload, "merge_group", "base_ref"), "refs/heads/")
	}
	if o.Event == "workflow_run" {
		o.Workflow, o.Branch = text(payload, "workflow_run", "name"), text(payload, "workflow_run", "head_branch")
	}
	trigger := r.w.Trigger(o.Event)
	if trigger == nil || trigger.Paths == nil && trigger.PathsIgnore == nil {
		return o
	}
	switch {
	case r.o.Changed != nil:
		o.Changed, o.ChangedKnown = r.o.Changed, true
	case o.Event == "push":
		// GitHub compares the commit before the push with the one after.
		before, after := text(payload, "before"), text(payload, "after")
		if after == "" {
			after = text(r.github, "sha")
		}
		if before != "" && strings.Trim(before, "0") != "" && after != "" {
			o.Changed, o.ChangedKnown = changedFiles(r.o.Dir, before, after)
		}
	case o.Event == "pull_request" || o.Event == "pull_request_target":
		// And for a pull request what its branch changed since it left
		// the base.
		base, head := text(payload, "pull_request", "base", "sha"), text(payload, "pull_request", "head", "sha")
		if base != "" && head != "" {
			o.Changed, o.ChangedKnown = changedFiles(r.o.Dir, base+"..."+head)
		}
	}
	return o
}

// changedFiles asks git which files differ; it is false when git cannot
// tell, for example because a commit is not in the repository here.
func changedFiles(dir string, commits ...string) ([]string, bool) {
	for _, c := range commits {
		if strings.HasPrefix(c, "-") {
			return nil, false
		}
	}
	args := append([]string{"-C", dir, "diff", "--name-only", "-z", "--no-renames"}, commits...)
	out, err := exec.Command("git", append(args, "--")...).Output()
	if err != nil {
		return nil, false
	}
	files := []string{}
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			files = append(files, string(f))
		}
	}
	return files, true
}
