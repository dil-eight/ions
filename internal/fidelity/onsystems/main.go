// Command onsystems writes the copies of scenarios that run on macOS and
// Windows: each scenario written for ubuntu-latest gets a file that runs the
// same jobs on macos-latest and one on windows-latest, so that ions on those
// systems is compared with GitHub's runners of them, and not with Linux.
//
//	go run ./internal/fidelity/onsystems
//
// The copies are recorded as every scenario is, with the recorder. Run it
// again after changing one of the scenarios below, and record the copies
// again.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Scenarios are the scenarios that are copied: those that need no Docker on
// ubuntu-latest. The workflows they call are copied with them. Those of job
// expressions are left out, since they reckon runs-on with expressions.
var Scenarios = []string{
	"fidelity.yml",
	"fidelity-failing.yml",
	"fidelity-annotations.yml",
	"fidelity-step-summary.yml",
	"fidelity-node-versions.yml",
	"fidelity-artifact-runs.yml",
	"fidelity-cancel.yml",
	"fidelity-checkout.yml",
	"fidelity-composite-pre.yml",
	"fidelity-environment.yml",
	"fidelity-matrix-insert.yml",
	"fidelity-matrix-key.yml",
	"fidelity-max-parallel.yml",
	"fidelity-timeout-fractions.yml",
	"fidelity-concurrency.yml",
	"fidelity-concurrency-deadlock.yml",
	"fidelity-job-expression-types.yml",
	"fidelity-real-actions.yml",
	"fidelity-hashfiles-links.yml",
	"fidelity-actions.yml",
	"fidelity-actions-failing.yml",
	"fidelity-call-refs.yml",
	"fidelity-call-secrets.yml",
	"fidelity-call-undeclared-secret.yml",
	"fidelity-input-defaults.yml",
}

// MacOSOnly are the scenarios copied for macOS alone: the symbolic links of
// the links of hashFiles need a privilege on Windows.
var MacOSOnly = map[string]bool{"fidelity-hashfiles-links.yml": true}

func main() {
	dir := filepath.Join(".github", "workflows")
	names := append([]string{}, Scenarios...)
	seen := map[string]bool{}
	for _, name := range names {
		seen[name] = true
	}
	for i := 0; i < len(names); i++ {
		data, err := os.ReadFile(filepath.Join(dir, names[i]))
		if err != nil {
			fmt.Fprintln(os.Stderr, "onsystems:", err)
			os.Exit(1)
		}
		for _, m := range called.FindAllStringSubmatch(string(data), -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				names = append(names, m[1])
			}
		}
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			fmt.Fprintln(os.Stderr, "onsystems:", err)
			os.Exit(1)
		}
		for _, system := range []string{"macos", "windows"} {
			if system == "windows" && MacOSOnly[name] {
				continue
			}
			out := filepath.Join(dir, Copy(name, system))
			if err := os.WriteFile(out, []byte(copyFor(name, system, string(data))), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, "onsystems:", err)
				os.Exit(1)
			}
			fmt.Println("wrote", out)
		}
	}
}

// Copy is the file name of the copy of a scenario for a system:
// fidelity.yml gives fidelity-on-macos.yml, fidelity-failing.yml gives
// fidelity-on-macos-failing.yml.
func Copy(name, system string) string {
	rest := strings.TrimPrefix(strings.TrimSuffix(name, ".yml"), "fidelity")
	return "fidelity-on-" + system + rest + ".yml"
}

// called is a workflow of this repository that a scenario calls.
var called = regexp.MustCompile(`uses: \./\.github/workflows/(fidelity-[a-z0-9-]+\.yml)`)

// group is the start of the name of a concurrency group of the scenarios.
var group = regexp.MustCompile(`\b([Ff]idelity)-`)

func copyFor(name, system, src string) string {
	lines := strings.Split(src, "\n")
	var out []string
	out = append(out, fmt.Sprintf("# Made by go run ./internal/fidelity/onsystems from %s: the same jobs on\n# %s-latest. Do not change it here.", name, system))
	named := false
	for _, line := range lines {
		line = strings.ReplaceAll(line, "runs-on: ubuntu-latest", "runs-on: "+system+"-latest")
		// A runs-on of labels reckoned with an expression.
		line = strings.ReplaceAll(line, `'["ubuntu-latest"]'`, `'["`+system+`-latest"]'`)
		// A copy calls the copy of the workflow the scenario calls.
		line = called.ReplaceAllStringFunc(line, func(m string) string {
			return "uses: ./.github/workflows/" + Copy(called.FindStringSubmatch(m)[1], system)
		})
		// A concurrency group is one of the repository: the copies get groups
		// of their own, so that runs of the copies and of the scenario do not
		// wait for each other. The case of a name is kept.
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "concurrency:") || strings.HasPrefix(t, "group:") {
			line = group.ReplaceAllString(line, "${1}-"+system+"-")
		}
		if !named && strings.HasPrefix(line, "name: ") {
			line += " on " + system
			named = true
		}
		// The scenarios are written for bash, which Windows has, but not as
		// the shell of a run step.
		if system == "windows" && strings.HasPrefix(line, "jobs:") {
			out = append(out, "defaults:", "  run:", "    shell: bash")
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
