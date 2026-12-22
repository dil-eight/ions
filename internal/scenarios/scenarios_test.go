// Package scenarios runs workflows that check themselves.
//
// Every folder of testdata is a small repository: main.yml is the workflow to
// run, and what it uses (actions, called workflows) is under .github. The
// steps of a workflow test what they get: a step that finds something
// different exits with an error, so a scenario that passes ends with
// success, and one that is expected to fail (fails) ends with failure.
//
// What each scenario says is written to be true on GitHub. The comparison
// with real runs is in internal/fidelity; these scenarios cover what is
// broader than the recordings, offline where they can be.
package scenarios

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/runner"
	"github.com/dil-eight/ions/internal/workflow"
)

// What a scenario needs from the machine; the test skips without it.
const (
	needDocker  = "docker"  // Linux containers
	needNetwork = "network" // downloads actions: needs GITHUB_TOKEN or GH_TOKEN
	needUnix    = "unix"    // paths and tools of Linux and macOS
	needWindows = "windows"
	needPython  = "python" // a program named python
	needPwsh    = "pwsh"
)

type scenario struct {
	dir   string
	event string // push when empty
	// fails is true where the run must end with failure.
	fails bool
	needs []string
	// secrets and inputs are what the run is started with.
	secrets map[string]string
	inputs  map[string]string
	// hidden are texts that must not be in what the run prints.
	hidden []string
	// files are what the steps must have left in the workspace when the run
	// is over: the content of each file, by its path.
	files map[string]string
	// absent are files that must not be there.
	absent []string
	// windowsFails is the name, or the start of it, of the step that fails
	// on GitHub's Windows runner, where the scenario runs with bash as the
	// shell of run (OnSystem). Empty where it ends there as on Ubuntu.
	windowsFails string
}

// SCENARIO_RUNS_ON, such as macos-latest, runs the jobs written for Ubuntu
// on that label, as the check command does on GitHub (OnSystem), on a
// machine of that system. With windows-latest the scenarios that need the
// tools of Linux and macOS run too, with bash, as on GitHub's Windows runner.
func TestScenarios(t *testing.T) {
	only := os.Getenv("SCENARIO")
	runsOn := os.Getenv("SCENARIO_RUNS_ON")
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		token = os.Getenv("GH_TOKEN")
	}
	cache := t.TempDir()
	onWindows := strings.HasPrefix(runsOn, "windows")
	if !ofThisMachine(runsOn) {
		t.Skip("SCENARIO_RUNS_ON=" + runsOn + " runs on a machine of that system")
	}

	for _, sc := range scenarios {
		if only != "" && !strings.Contains(sc.dir, only) {
			continue
		}
		t.Run(sc.dir, func(t *testing.T) {
			for _, need := range sc.needs {
				if need == needUnix && onWindows {
					continue // bash, as on GitHub's Windows runner
				}
				if reason := missing(need, token); reason != "" {
					t.Skip(reason)
				}
				if need == needDocker && runsOn != "" && !strings.HasPrefix(runsOn, "ubuntu-") {
					t.Skip("GitHub's runner of " + runsOn + " has no Linux containers")
				}
			}
			run(t, sc, token, cache, runsOn)
		})
	}
}

// ofThisMachine reports whether a runner label is one of the system of this
// machine, as SCENARIO_RUNS_ON must be.
func ofThisMachine(label string) bool {
	switch {
	case strings.HasPrefix(label, "windows"):
		return runtime.GOOS == "windows"
	case strings.HasPrefix(label, "macos"):
		return runtime.GOOS == "darwin"
	}
	return true
}

// missing says why this machine does not have what a scenario needs, or is
// empty.
func missing(need, token string) string {
	switch need {
	case needDocker:
		out, err := exec.Command("docker", "version", "--format", "{{.Server.Os}}").Output()
		if err != nil || strings.TrimSpace(string(out)) != "linux" {
			return "this machine cannot run Linux containers"
		}
	case needNetwork:
		if token == "" {
			return "it downloads actions: GITHUB_TOKEN or GH_TOKEN is needed"
		}
	case needUnix:
		if runtime.GOOS == "windows" {
			return "it needs a Linux or macOS machine"
		}
	case needWindows:
		if runtime.GOOS != "windows" {
			return "it needs a Windows machine"
		}
	case needPython:
		if _, err := exec.LookPath("python"); err != nil {
			return "there is no program named python"
		}
	case needPwsh:
		if _, err := exec.LookPath("pwsh"); err != nil {
			return "pwsh is not installed"
		}
	}
	return ""
}

func run(t *testing.T, sc scenario, token, cache, runsOn string) {
	// The steps write into the folder they run in: every run has its own
	// copy.
	work := t.TempDir()
	src := filepath.Join("testdata", sc.dir)
	if out, err := exec.Command("cp", "-R", src+"/.", work).CombinedOutput(); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatalf("copy: %v: %s", err, out)
		}
		copyTree(t, src, work)
	}
	if runsOn != "" {
		onSystem(t, work, runsOn)
	}
	eventName := sc.event
	if eventName == "" {
		eventName = "push"
	}
	w, err := workflow.Load(filepath.Join(work, "main.yml"))
	if err != nil {
		t.Fatalf("main.yml: %v", err)
	}

	var payload *expr.Object
	inputs := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(work, "event.json")); err == nil {
		v, err := expr.ParseJSON(string(data))
		if err != nil {
			t.Fatal(err)
		}
		payload, _ = v.(*expr.Object)
		if obj, ok := payload.Get("inputs"); ok {
			if given, ok := obj.(*expr.Object); ok {
				for _, key := range given.Keys() {
					item, _ := given.Get(key)
					inputs[key] = expr.ToString(item)
				}
			}
		}
	}
	for name, value := range sc.inputs {
		inputs[name] = value
	}

	var printed strings.Builder
	var failedJobs, failedSteps, unsupported []string
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	conclusion, err := runner.Run(ctx, runner.Options{
		Workflow:   w,
		Dir:        work,
		InPlace:    true,
		Event:      eventName,
		Payload:    payload,
		Secrets:    sc.secrets,
		Inputs:     inputs,
		HostLabels: []string{"ubuntu-latest", "ubuntu-24.04", "ubuntu-22.04", "linux", "macos-latest", "windows-latest", "self-hosted"},
		Parallel:   4,
		Env:        cleanEnv(),
		Actions:    &action.Store{Dir: cache, Token: token},
		GitHub:     githubValues(eventName),
		Emit: func(e event.Event) {
			switch e.Kind {
			case event.JobFinished:
				t.Logf("job %s: %s", e.Name, e.Conclusion)
				switch e.Conclusion {
				case event.Failure, event.Cancelled:
					failedJobs = append(failedJobs, e.Name)
				case event.NotSupported:
					unsupported = append(unsupported, e.Name)
				}
			case event.Log:
				printed.WriteString(e.Line + "\n")
				if testing.Verbose() {
					t.Logf("[%s] %s", e.Key, e.Line)
				}
			case event.Annotation:
				t.Logf("[%s] %s: %s", e.Key, e.Level, e.Message)
			case event.StepFinished:
				if e.Conclusion == event.Failure {
					t.Logf("[%s] step failed: %s", e.Key, e.Name)
					failedSteps = append(failedSteps, e.Name)
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fails := sc.fails
	if strings.HasPrefix(runsOn, "windows") && sc.windowsFails != "" {
		fails = true
		if len(failedSteps) != 1 || !strings.HasPrefix(failedSteps[0], sc.windowsFails) {
			t.Errorf("the steps that failed: %q; on GitHub's Windows runner only %q", failedSteps, sc.windowsFails)
		}
	}
	switch {
	case len(unsupported) > 0:
		t.Errorf("not supported: %v (the run: %s)", unsupported, conclusion)
	case fails && conclusion != event.Failure:
		t.Errorf("the run must fail, and ended with %s", conclusion)
	case !fails && conclusion != event.Success:
		t.Errorf("ended with %s, jobs that failed: %v", conclusion, failedJobs)
	}
	for name, want := range sc.files {
		got, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range sc.absent {
		if _, err := os.Stat(filepath.Join(work, filepath.FromSlash(name))); err == nil {
			t.Errorf("%s is there, and must not be", name)
		}
	}
	for _, text := range sc.hidden {
		if strings.Contains(printed.String(), text) {
			t.Errorf("the output has %q, which must be masked", text)
		}
	}
}

// onSystem rewrites the workflows of a scenario's copy so that its jobs for
// Ubuntu ask for label.
func onSystem(t *testing.T, work, label string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(work, ".github", "workflows", "*.yml"))
	for _, file := range append(files, filepath.Join(work, "main.yml")) {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(OnSystem(string(data), label)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// copyTree copies a folder where there is no cp.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		target := filepath.Join(to, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	})
	if err != nil {
		t.Fatal(err)
	}
}

// cleanEnv is the environment of a machine without a developer's shell:
// what a scenario prints of its own comes from the workflow.
func cleanEnv() []string {
	var env []string
	for _, name := range []string{"PATH", "HOME", "USER", "LANG", "TMPDIR", "DOCKER_HOST", "DOCKER_CONFIG", "SystemRoot", "TEMP", "TMP", "USERPROFILE", "ComSpec", "PATHEXT"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// githubValues are the values of the github context that a scenario can rely
// on. A pull request gets its ref from the payload.
func githubValues(eventName string) map[string]string {
	v := map[string]string{"repository": "dil-eight/ions", "sha": "5b8e7ea3c9b7bb8c4a6a5d6b2c3f1c5d0a9e8f77", "actor": "ions-scenarios"}
	if eventName != "pull_request" {
		v["ref"] = "refs/heads/main"
	}
	return v
}
