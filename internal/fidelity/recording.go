// Package fidelity compares ions with GitHub: scenario workflows run on
// GitHub, what they did there is recorded in testdata, and a test runs the
// same workflows with ions and compares the two.
//
// Only what does not depend on the machine is compared: the conclusion of
// every job and step, and the lines of output that start with Marker.
package fidelity

// Marker starts the lines of output a scenario wants compared.
const Marker = "=> "

// Recording is what a scenario workflow did on GitHub.
type Recording struct {
	// Workflow is the name of the file in .github/workflows.
	Workflow string `json:"workflow"`
	// Run is the address of the run on GitHub, and Recorded the day it was
	// read.
	Run        string `json:"run"`
	Recorded   string `json:"recorded"`
	Conclusion string `json:"conclusion"`
	Jobs       []Job  `json:"jobs"`
}

// Job is one job of a recorded run, by the name GitHub shows for it.
type Job struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	Steps      []Step `json:"steps,omitempty"`
	// Lines are the lines of output that start with Marker, without it.
	Lines []string `json:"lines,omitempty"`
}

// Step is one step of a recorded job. The steps GitHub adds around the ones
// of the workflow, "Set up job" and "Complete job", are left out.
type Step struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
}
