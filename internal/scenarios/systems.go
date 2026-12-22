package scenarios

import (
	"regexp"
	"strings"
)

var (
	// ubuntuLabel is a runner label of Ubuntu that a scenario asks for.
	ubuntuLabel = regexp.MustCompile(`\bubuntu-(latest|\d\d\.\d\d)\b`)
	// topDefaults and topJobs are keys of a whole workflow.
	topDefaults = regexp.MustCompile(`(?m)^defaults:`)
	topJobs     = regexp.MustCompile(`(?m)^jobs:`)
)

// OnSystem gives a workflow file of a scenario with every label of Ubuntu it
// names replaced by label, such as macos-latest, so that a scenario written
// for ubuntu-latest runs its jobs on the runner of another system: on GitHub
// with the check command, and with ions in the test.
//
// The scenarios are written for bash, which GitHub's Windows runner has, but
// not as the shell of a run step: for a label of Windows the workflow gets
// bash as its default shell, unless it has defaults of its own.
func OnSystem(workflow, label string) string {
	out := ubuntuLabel.ReplaceAllString(workflow, label)
	if out == workflow || !strings.HasPrefix(label, "windows") || topDefaults.MatchString(out) {
		return out
	}
	return topJobs.ReplaceAllLiteralString(out, "defaults:\n  run:\n    shell: bash\njobs:")
}
