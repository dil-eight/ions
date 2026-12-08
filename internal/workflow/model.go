package workflow

import (
	"fmt"
	"strings"

	"github.com/dil-eight/ions/internal/expr"
)

// Workflow is a workflow file.
type Workflow struct {
	// Path is where the file was read from, as given.
	Path string
	// Name is the name key, or "".
	Name    string
	RunName *Node
	// Events are the names of the events under on, in file order.
	Events []string
	// Inputs are the inputs of on.workflow_dispatch.
	Inputs []Input
	// Call is what on.workflow_call says, or nil for a workflow that others
	// cannot call.
	Call     *Call
	Env      *Node
	Defaults Defaults
	// Concurrency is the concurrency key of the workflow as written: the
	// name of a group, or a mapping with group and cancel-in-progress.
	Concurrency *Node
	// Jobs are the jobs in file order.
	Jobs []*Job
}

// Job gives the job with an id, or nil.
func (w *Workflow) Job(id string) *Job {
	for _, j := range w.Jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// Call is the workflow_call trigger: what a workflow that others call takes
// and gives.
type Call struct {
	Inputs  []Input
	Outputs []Output
	Secrets []CallSecret
}

// CallSecret is a secret a called workflow asks its caller for.
type CallSecret struct {
	Name     string
	Required bool
}

// Input is an input of workflow_dispatch or workflow_call.
type Input struct {
	Name        string
	Description string
	// Type is string, boolean, number, choice or environment.
	Type     string
	Required bool
	// Default is the default as written, or nil when there is none.
	Default *Node
	Options []string
}

// Defaults are the defaults.run keys.
type Defaults struct {
	Shell            *Node
	WorkingDirectory *Node
}

// Job is one job of a workflow.
type Job struct {
	ID   string
	Line int
	Name *Node
	// Needs are the ids of the jobs this one waits for.
	Needs []string
	// If is the condition. It is never nil: no if key means success().
	If              *expr.Template
	RunsOn          *Node
	Env             *Node
	Defaults        Defaults
	Outputs         []Output
	Strategy        Strategy
	ContinueOnError *Node
	TimeoutMinutes  *Node
	// Concurrency is the concurrency key of the job, as that of a workflow.
	Concurrency *Node
	// Environment is the name of the environment of the job, and
	// EnvironmentURL the url it gives for it; nil for a job that has none.
	Environment, EnvironmentURL *Node
	Steps                       []*Step
	// Uses is the reusable workflow the job calls, or "" for a job with
	// steps. With and Secrets are what it passes; InheritSecrets is
	// secrets: inherit.
	Uses           string
	UsesLine       int
	With, Secrets  *Node
	InheritSecrets bool
	// Container is the container key as written: an image, or a mapping with
	// image, credentials, env, ports, volumes and options. nil for a job
	// that runs on the machine itself.
	Container *Node
	// Services are the containers that run beside the job.
	Services []*Service
	// Unsupported lists what the job asks for that ions does not do. A job
	// with anything in it is not run. There is nothing today that a job can
	// ask for and ions does not do.
	Unsupported []Unsupported
}

// Service is one key of the services of a job.
type Service struct {
	// ID is the name the other containers reach it by.
	ID   string
	Line int
	// Spec is a mapping like the container key of a job.
	Spec *Node
}

// Output is one key of a job's outputs.
type Output struct {
	Name  string
	Value *Node
}

// Strategy is the strategy key of a job.
type Strategy struct {
	// Matrix is nil for a job without one.
	Matrix      *Node
	FailFast    *Node
	MaxParallel *Node
}

// Step is one step of a job.
type Step struct {
	// Index counts the steps of the job from 0.
	Index int
	Line  int
	ID    string
	Name  *Node
	// If is never nil.
	If *expr.Template
	// Run is the script, or nil for a step with uses.
	Run *Node
	// Uses is the action of a step without run.
	Uses             string
	With             *Node
	Shell            *Node
	WorkingDirectory *Node
	Env              *Node
	ContinueOnError  *Node
	TimeoutMinutes   *Node
}

// Unsupported is something a job asks for that ions does not do.
type Unsupported struct {
	// Feature is a short stable name.
	Feature string
	Line    int
	// Reason is a sentence for a person.
	Reason string
}

// Problem is one thing that is wrong with a workflow file.
type Problem struct {
	Line, Column int
	Message      string
}

// Error is what Parse returns for a file that is not a valid workflow.
type Error struct {
	Path     string
	Problems []Problem
}

func (e *Error) Error() string {
	var lines []string
	for _, p := range e.Problems {
		lines = append(lines, fmt.Sprintf("%s:%d:%d: %s", e.Path, p.Line, p.Column, p.Message))
	}
	return strings.Join(lines, "\n")
}
