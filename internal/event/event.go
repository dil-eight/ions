// Package event defines what a run of ions reports: one event for every
// decision and every line of output, written as JSON lines or as text.
package event

import (
	"encoding/json"
	"io"
	"sync"
	"time"
)

// Schema is the version of the event stream. It is the first thing a reader
// sees, in run.started, and it changes when an existing field changes its
// meaning or goes away.
const Schema = 1

// Kind says what an event reports.
type Kind string

const (
	RunStarted Kind = "run.started"
	// RunNotStarted stands for the whole run when the event does not start
	// the workflow: nothing comes after it.
	RunNotStarted Kind = "run.not_started"
	JobPlanned    Kind = "job.planned"
	JobStarted    Kind = "job.started"
	JobFinished   Kind = "job.finished"
	StepStarted   Kind = "step.started"
	StepFinished  Kind = "step.finished"
	Log           Kind = "log"
	Annotation    Kind = "annotation"
	RunFinished   Kind = "run.finished"
	Summary       Kind = "summary"
)

// Conclusions of steps, jobs and runs.
const (
	Success   = "success"
	Failure   = "failure"
	Cancelled = "cancelled"
	Skipped   = "skipped"
	// NotSupported is the conclusion of a job ions did not run because it
	// needs something ions does not do.
	NotSupported = "not_supported"
	// Incomplete is the conclusion of a run in which nothing failed, but
	// some jobs were not supported.
	Incomplete = "incomplete"
	// NotStarted is what a run gives when the event does not start the
	// workflow: on GitHub there is no run then.
	NotStarted = "not_started"
)

// Reasons a job is not run, in job.planned.
const (
	// ReasonCondition: the if of the job is false.
	ReasonCondition = "condition"
	// ReasonNeeds: a job it needs did not succeed, or was not run.
	ReasonNeeds = "needs"
	// ReasonNotSupported: the job asks for something ions does not do.
	ReasonNotSupported = "not_supported"
	// ReasonRunner: runs-on asks for another machine than this one.
	ReasonRunner = "runner"
	// ReasonCancelled: the run, or the matrix of the job, was stopped first.
	ReasonCancelled = "cancelled"
	// ReasonConcurrency: another job took the place of the job in its
	// concurrency group, or the group is that of the workflow itself.
	ReasonConcurrency = "concurrency"
	// ReasonInvalid: the job could not be worked out, for example because
	// its matrix is wrong.
	ReasonInvalid = "invalid"
	// ReasonDeferred is used by a plan only: the job depends on results of
	// jobs that a plan does not have.
	ReasonDeferred = "deferred"
)

// Event is one line of the stream. Which fields are set depends on Kind;
// docs/events.md lists them.
type Event struct {
	Kind Kind      `json:"kind"`
	Time time.Time `json:"time"`

	// run.started
	Schema   int    `json:"schema,omitempty"`
	Workflow string `json:"workflow,omitempty"`
	Path     string `json:"path,omitempty"`
	Event    string `json:"event,omitempty"`
	// RunID is github.run_id, and Artifacts the folder that keeps the
	// artifacts of the run when they are kept between runs.
	RunID     string `json:"run_id,omitempty"`
	Artifacts string `json:"artifacts,omitempty"`

	// Job is the id of a job in the file; Key tells the jobs of a matrix
	// apart: "build" for a job without a matrix, "build[0]" with one.
	Job string `json:"job,omitempty"`
	Key string `json:"key,omitempty"`
	// Name is the name of a job or a step as GitHub shows it.
	Name string `json:"name,omitempty"`

	// job.planned
	Matrix any      `json:"matrix,omitempty"`
	RunsOn []string `json:"runs_on,omitempty"`
	// Image is the image a job without a container of its own runs in,
	// from --platform.
	Image       string        `json:"image,omitempty"`
	Needs       []string      `json:"needs,omitempty"`
	Skipped     bool          `json:"skipped,omitempty"`
	Reason      string        `json:"reason,omitempty"`
	Detail      string        `json:"detail,omitempty"`
	Unsupported []Unsupported `json:"unsupported,omitempty"`

	// Environment is the environment of a job that names one, in
	// job.started, and EnvironmentURL the url the job gives for it, in
	// job.finished.
	Environment    string `json:"environment,omitempty"`
	EnvironmentURL string `json:"environment_url,omitempty"`

	// Step counts the steps of a job from 1.
	Step   int    `json:"step,omitempty"`
	StepID string `json:"step_id,omitempty"`

	// job.finished, step.finished, run.finished
	Conclusion string `json:"conclusion,omitempty"`
	// AllowedFailure marks a job that failed with continue-on-error: its
	// conclusion is failure, as GitHub shows it, but the run and the jobs
	// that need it go on as after a success.
	AllowedFailure bool              `json:"allowed_failure,omitempty"`
	Outcome        string            `json:"outcome,omitempty"`
	ExitCode       *int              `json:"exit_code,omitempty"`
	Outputs        map[string]string `json:"outputs,omitempty"`
	StepSummary    string            `json:"step_summary,omitempty"`
	DurationMS     *int64            `json:"duration_ms,omitempty"`

	// log
	Line   string `json:"line,omitempty"`
	Masked bool   `json:"masked,omitempty"`
	Debug  bool   `json:"debug,omitempty"`
	// Group is "start" for the line that opens a group of lines, whose
	// title is Line, and "end" for the one that closes it.
	Group string `json:"group,omitempty"`

	// annotation
	Level     string `json:"level,omitempty"`
	Message   string `json:"message,omitempty"`
	Title     string `json:"title,omitempty"`
	File      string `json:"file,omitempty"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	StartCol  int    `json:"start_column,omitempty"`
	EndCol    int    `json:"end_column,omitempty"`

	// summary
	Jobs []JobSummary `json:"jobs,omitempty"`
}

// Unsupported is something a job asks for that ions does not do.
type Unsupported struct {
	Feature string `json:"feature"`
	Line    int    `json:"line,omitempty"`
	Reason  string `json:"reason"`
}

// JobSummary is a job in the summary at the end of the stream.
type JobSummary struct {
	Job            string            `json:"job"`
	Key            string            `json:"key"`
	Name           string            `json:"name"`
	Matrix         any               `json:"matrix,omitempty"`
	Conclusion     string            `json:"conclusion"`
	AllowedFailure bool              `json:"allowed_failure,omitempty"`
	Reason         string            `json:"reason,omitempty"`
	Detail         string            `json:"detail,omitempty"`
	Outputs        map[string]string `json:"outputs,omitempty"`
	DurationMS     int64             `json:"duration_ms"`
	Steps          []StepSummary     `json:"steps,omitempty"`
}

// StepSummary is a step in the summary at the end of the stream.
type StepSummary struct {
	Step       int    `json:"step"`
	StepID     string `json:"step_id,omitempty"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	Outcome    string `json:"outcome"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// Sink takes the events of a run. It may be called from several goroutines.
type Sink func(Event)

// JSONLines gives a sink that writes every event as one line of JSON.
func JSONLines(w io.Writer) Sink {
	var mu sync.Mutex
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(e)
	}
}
