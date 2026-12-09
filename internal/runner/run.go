package runner

import (
	"context"
	"os"
	"path/filepath"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
)

// Run runs the workflow and gives the conclusion of the run: success,
// failure, cancelled, or incomplete when nothing failed but some jobs are
// not supported. When the event does not start the workflow on GitHub,
// nothing runs and it gives not_started. When ctx ends the run is cancelled the way GitHub cancels
// one: jobs and steps whose condition holds while cancelled still run.
//
// The error is not nil only when the run could not start.
func Run(ctx context.Context, o Options) (string, error) {
	r, err := newRun(o)
	if err != nil {
		return "", err
	}
	if err := r.prepare(); err != nil {
		return "", err
	}
	defer r.cleanUp()
	if started, err := r.started(); err != nil || !started {
		return event.NotStarted, err
	}

	start := r.o.now()
	r.emit(event.Event{Kind: event.RunStarted, Schema: event.Schema, Workflow: r.w.Name, Path: r.w.Path, Event: r.o.Event, RunID: r.runID(), Artifacts: r.artifactsDir()})

	conclusion := r.execute(ctx)
	ms := r.o.now().Sub(start).Milliseconds()
	r.emit(event.Event{Kind: event.RunFinished, Conclusion: conclusion, DurationMS: &ms})
	r.emit(event.Event{Kind: event.Summary, Conclusion: conclusion, DurationMS: &ms, Jobs: r.summary()})
	return conclusion, nil
}

// execute runs the jobs until all have finished, and gives the conclusion of
// the run.
func (r *run) execute(ctx context.Context) string {
	finished := make(chan *instance)
	cancel := ctx.Done()
	running := 0
	for {
		r.planReady()
		for running < r.o.Parallel {
			in := r.next()
			if in == nil {
				break
			}
			in.started = true
			running++
			go func() {
				in.run()
				finished <- in
			}()
		}
		if running == 0 {
			break
		}
		select {
		case in := <-finished:
			running--
			r.instanceDone(in)
		case <-cancel:
			cancel = nil
			r.cancelRun()
		}
	}

	return r.conclusion()
}

// Plan works the jobs out without running them and reports each with
// job.planned, or reports run.not_started when the event does not start the
// workflow. A job that reads the results of the jobs it needs cannot be
// worked out ahead of a run, and is reported as deferred.
func Plan(o Options) error {
	r, err := newRun(o)
	if err != nil {
		return err
	}
	r.planOnly = true
	if err := r.prepare(); err != nil {
		return err
	}
	defer r.cleanUp()
	if started, err := r.started(); err != nil || !started {
		return err
	}
	r.emit(event.Event{Kind: event.RunStarted, Schema: event.Schema, Workflow: r.w.Name, Path: r.w.Path, Event: r.o.Event, RunID: r.runID(), Artifacts: r.artifactsDir()})
	r.planReady()
	return nil
}

// prepare makes the folder of the run and the contexts that do not change.
func (r *run) prepare() error {
	if r.o.TempDir != "" {
		r.temp = r.o.TempDir
		if err := os.MkdirAll(r.temp, 0o700); err != nil {
			return err
		}
	} else {
		temp, err := os.MkdirTemp("", "ions-")
		if err != nil {
			return err
		}
		r.temp = temp
	}
	if r.artifacts == nil && r.o.Artifacts != "" {
		if err := r.keepArtifacts(); err != nil {
			return err
		}
	}
	if r.artifacts == nil {
		r.artifacts = newArtifactStore(filepath.Join(r.temp, "artifacts"))
	}
	eventPath, err := r.writePayload()
	if err != nil {
		return err
	}
	r.buildGitHub(eventPath)
	if r.w.Concurrency != nil {
		// A group that cannot be worked out is no group here.
		named := expr.NewObject().Set("github", r.github).Set("inputs", r.inputs).Set("vars", r.vars)
		r.topGroup, _, _ = concurrencyOf(r.w.Concurrency, &expr.Context{Named: named})
	}
	return nil
}

func (r *run) cleanUp() {
	if r.artifacts != nil && r.artifacts.kept != "" && r.o.artifacts == nil {
		// A run that uploaded nothing leaves no folder behind.
		_ = os.Remove(r.artifacts.dir)
	}
	if r.o.TempDir == "" {
		_ = os.RemoveAll(r.temp)
	}
}

// planReady plans every job whose needs have finished, and again while that
// finishes more jobs: a job that is left out finishes at once.
func (r *run) planReady() {
	for progress := true; progress; {
		progress = false
		for _, js := range r.order {
			if !js.planned && r.needsDone(js) {
				r.plan(js)
				progress = true
			}
		}
	}
}

// next gives a job that may start now, in file order, or nil.
func (r *run) next() *instance {
	for _, js := range r.order {
		running := 0
		for _, in := range js.instances {
			if in.started && !in.finished {
				running++
			}
		}
		for _, in := range js.instances {
			if in.started || in.finished {
				continue
			}
			if r.cancelled && !js.survives {
				r.finishUnstarted(in, event.Cancelled, event.ReasonCancelled, "the run was cancelled")
				r.aggregate(js)
				continue
			}
			if running < js.maxParallel && !r.waits(in) {
				return in
			}
		}
	}
	return nil
}

// instanceDone takes note of a job that has finished.
func (r *run) instanceDone(in *instance) {
	js := in.js
	in.finished = true
	r.leave(in)
	if in.conclusion == event.Failure && !in.allowedFailure && js.failFast {
		for _, other := range js.instances {
			switch {
			case other == in || other.finished:
			case other.started:
				other.cancel()
			default:
				r.finishUnstarted(other, event.Cancelled, event.ReasonCancelled, "another job of its matrix failed")
			}
		}
	}
	r.aggregate(js)
}

// cancelRun stops the jobs that are running, but for those whose condition
// holds while cancelled.
func (r *run) cancelRun() {
	r.cancelled = true
	for _, js := range r.order {
		if js.survives {
			continue
		}
		for _, in := range js.instances {
			if in.started && !in.finished {
				in.cancel()
			}
		}
	}
}

// conclusion is the conclusion of the run.
func (r *run) conclusion() string {
	counts := map[string]int{}
	for _, js := range r.order {
		counts[js.result]++
	}
	switch {
	case counts[event.Failure] > 0:
		return event.Failure
	case r.cancelled || counts[event.Cancelled] > 0:
		return event.Cancelled
	case counts[event.NotSupported] > 0:
		return event.Incomplete
	}
	return event.Success
}

func (r *run) summary() []event.JobSummary {
	var jobs []event.JobSummary
	for _, js := range r.order {
		for _, in := range js.instances {
			s := event.JobSummary{
				Job:            js.job.ID,
				Key:            in.key,
				Name:           in.name,
				Conclusion:     in.conclusion,
				AllowedFailure: in.allowedFailure,
				Reason:         in.reason,
				Detail:         in.detail,
				Outputs:        stringMap(in.outputs),
				DurationMS:     in.durationMS,
				Steps:          in.steps,
			}
			if in.matrix != nil {
				s.Matrix = plain(in.matrix)
			}
			jobs = append(jobs, s)
			jobs = append(jobs, in.nested...)
		}
	}
	return jobs
}
