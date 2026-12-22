package scenarios

import "regexp"

// ubuntuLabel is a runner label of Ubuntu that a scenario asks for.
var ubuntuLabel = regexp.MustCompile(`\bubuntu-(latest|\d\d\.\d\d)\b`)

// OnSystem gives a workflow file of a scenario with every label of Ubuntu it
// names replaced by label, such as macos-latest, so that a scenario written
// for ubuntu-latest runs its jobs on the runner of another system: on GitHub
// with the check command, and with ions in the test.
func OnSystem(workflow, label string) string {
	return ubuntuLabel.ReplaceAllString(workflow, label)
}
