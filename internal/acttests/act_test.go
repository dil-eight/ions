// Package acttests runs the workflows of the integration tests of act
// (github.com/nektos/act, MIT) with ions and checks that each ends as act's
// own test says it should: with success, or, where act's test expects an
// error, with a failure.
//
// The workflows are not kept in this repository. ACT_TESTDATA names the
// folder pkg/runner/testdata of a checkout of act; the tests skip without it.
// The CI workflow fetches act at the commit it pins.
package acttests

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

type scenario struct {
	dir   string
	event string
	// fails is true where act's test expects an error.
	fails bool
	// secrets are the secrets act's test gives.
	secrets map[string]string
	// model is set for the workflows in pkg/model/testdata.
	model bool
	// linux and windows mark scenarios that only make sense there: they use
	// paths or tools of that system.
	linux, windows bool
	// root marks scenarios that need to be root: they use /root, or install
	// packages.
	root bool
	// skip is why ions does not do what act's test expects: where ions
	// follows GitHub and act does not. It is written in
	// docs/differences.md.
	skip string
	// inputs are the inputs act's test gives with its command line.
	inputs map[string]string
	// dotEnv and dotSecrets say that the scenario has a .env and a .secrets
	// file, which act's test reads.
	dotEnv, dotSecrets bool
	// hidden are texts that must not be in what the run prints.
	hidden []string
}

// scenarios are the entries of TestRunEvent in act's runner_test.go.
var scenarios = []scenario{
	// Shells
	{dir: "shells/defaults", event: "push"},
	{dir: "shells/pwsh", event: "push"},
	{dir: "shells/bash", event: "push"},
	{dir: "shells/python", event: "push"},
	{dir: "shells/sh", event: "push"},

	// Local actions
	{dir: "local-action-docker-url", event: "push", skip: "the entrypoint of the action is \"/bin/sh -c\", one program name for GitHub, which splits no entrypoint; act splits it"},
	{dir: "local-action-dockerfile", event: "push"},
	{dir: "local-action-via-composite-dockerfile", event: "push"},
	{dir: "local-action-js", event: "push"},

	// Uses
	{dir: "uses-composite", event: "push"},
	{dir: "uses-composite-with-error", event: "push", fails: true},
	{dir: "uses-composite-check-for-input-collision", event: "push"},
	{dir: "uses-composite-check-for-input-shadowing", event: "push"},
	{dir: "uses-nested-composite", event: "push"},
	{dir: "remote-action-composite-js-pre-with-defaults", event: "push"},
	{dir: "remote-action-composite-action-ref", event: "push"},
	{dir: "uses-workflow", event: "push", secrets: map[string]string{"secret": "keep_it_private"}, skip: "the caller passes a secret that the called workflow does not declare, which GitHub refuses to start (fidelity-call-undeclared-secret.yml)"},
	{dir: "uses-workflow", event: "pull_request", secrets: map[string]string{"secret": "keep_it_private"}, skip: "the caller passes a secret that the called workflow does not declare, which GitHub refuses to start (fidelity-call-undeclared-secret.yml)"},
	{dir: "uses-docker-url", event: "push", skip: "the args are split by spaces and double quotes only, as on GitHub (fidelity-docker-args.yml); act also takes single quotes and an entrypoint with a flag"},
	{dir: "act-composite-env-test", event: "push"},

	// Eval
	{dir: "evalmatrix", event: "push"},
	{dir: "evalmatrixneeds", event: "push"},
	{dir: "evalmatrixneeds2", event: "push"},
	{dir: "evalmatrix-merge-map", event: "push"},
	{dir: "evalmatrix-merge-array", event: "push"},
	{dir: "issue-1195", event: "push"},

	{dir: "basic", event: "push"},
	{dir: "fail", event: "push", fails: true},
	{dir: "runs-on", event: "push"},
	{dir: "checkout", event: "push"},
	{dir: "job-container", event: "push"},
	{dir: "job-container-non-root", event: "push"},
	{dir: "job-container-invalid-credentials", event: "push", fails: true},
	{dir: "container-hostname", event: "push"},
	{dir: "remote-action-docker", event: "push"},
	{dir: "remote-action-docker-new-cache", event: "push"},
	{dir: "remote-action-js", event: "push"},
	{dir: "remote-action-js-node-user", event: "push"},
	{dir: "matrix", event: "push"},
	{dir: "matrix-include-exclude", event: "push"},
	{dir: "matrix-exitcode", event: "push", fails: true},
	{dir: "commands", event: "push", skip: "the set-env command is disabled on GitHub; act still has it"},
	{dir: "workdir", event: "push", root: true},
	{dir: "defaults-run", event: "push"},
	{dir: "composite-fail-with-output", event: "push"},
	{dir: "issue-597", event: "push"},
	{dir: "issue-598", event: "push"},
	{dir: "if-env-act", event: "push", skip: "the env context holds what the workflow sets, not the environment of the runner; act puts ACT there"},
	{dir: "env-and-path", event: "push"},
	{dir: "environment-files", event: "push"},
	{dir: "GITHUB_STATE", event: "push"},
	{dir: "environment-files-parser-bug", event: "push"},
	{dir: "non-existent-action", event: "push", fails: true},
	{dir: "outputs", event: "push"},
	{dir: "networking", event: "push", root: true},
	{dir: "steps-context/conclusion", event: "push"},
	{dir: "steps-context/outcome", event: "push"},
	{dir: "job-status-check", event: "push", fails: true},
	{dir: "if-expressions", event: "push", fails: true},
	{dir: "actions-environment-and-context-tests", event: "push"},
	{dir: "uses-action-with-pre-and-post-step", event: "push"},
	{dir: "evalenv", event: "push"},
	{dir: "docker-action-custom-path", event: "push"},
	{dir: "GITHUB_ENV-use-in-env-ctx", event: "push"},
	{dir: "ensure-post-steps", event: "push", fails: true},
	{dir: "workflow_call_inputs", event: "workflow_call"},
	{dir: "workflow_dispatch", event: "workflow_dispatch"},
	{dir: "workflow_dispatch_no_inputs_mapping", event: "workflow_dispatch"},
	{dir: "workflow_dispatch-scalar", event: "workflow_dispatch"},
	{dir: "workflow_dispatch-scalar-composite-action", event: "workflow_dispatch"},
	{dir: "uses-workflow-defaults", event: "workflow_dispatch"},
	{dir: "job-needs-context-contains-result", event: "push"},
	{dir: "strategy", event: "push", model: true},
	{dir: "container-volumes", event: "push", model: true},
	{dir: "path-handling", event: "push"},
	{dir: "do-not-leak-step-env-in-composite", event: "push"},
	{dir: "set-env-step-env-override", event: "push"},
	{dir: "set-env-new-env-file-per-step", event: "push"},
	{dir: "no-panic-on-invalid-composite-action", event: "push", fails: true},

	{dir: "stepsummary", event: "push"},

	// Services
	{dir: "services", event: "push"},
	{dir: "services-empty-image", event: "push"},
	{dir: "services-host-network", event: "push"},
	{dir: "services-with-container", event: "push", skip: "it needs the image act-ci/bookworm-curl that act builds for its own tests"},
	{dir: "mysql-service-container-with-health-check", event: "push"},

	{dir: "local-remote-action-overrides", event: "push", skip: "it replaces a repository by a folder with act's config file"},
	{dir: "docker-action-host-env", event: "push"},

	// The ones the act runs for the host only (self-hosted).
	{dir: "nix-prepend-path", event: "push"},
	{dir: "inputs-via-env-context", event: "push"},

	// The other tests of runner_test.go.
	{dir: "secrets", event: "push", dotEnv: true, dotSecrets: true, skip: "act reads .env into the env context, which GitHub has not"},
	{dir: "pull-request", event: "pull_request"},
	{dir: "mask-values", event: "push", hidden: []string{"composite secret", "YWJjCg=="}},
	{dir: "input-from-cli", event: "workflow_dispatch", inputs: map[string]string{"SOME_INPUT": "input"}, skip: "GitHub asks for the required inputs of workflow_dispatch and for no others"},
	{dir: "post-step-failure-is-job-failure", event: "push", fails: true},
	{dir: "action-cache-v2-fetch-failure-is-job-error", event: "push", fails: true},

	// The tests for Windows hosts.
	{dir: "windows-prepend-path", event: "push", windows: true},
	{dir: "windows-add-env", event: "push", windows: true},
	{dir: "windows-prepend-path-powershell-5", event: "push", windows: true},
	{dir: "windows-add-env-powershell-5", event: "push", windows: true},
	{dir: "windows-shell-cmd", event: "push", windows: true},
}

func TestActScenarios(t *testing.T) {
	root := os.Getenv("ACT_TESTDATA")
	if root == "" {
		t.Skip("ACT_TESTDATA names the testdata folder of act: pkg/runner/testdata")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
	only := os.Getenv("ACT_ONLY")
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		token = os.Getenv("GH_TOKEN")
	}
	cache := t.TempDir()
	dockerOK := linuxContainers()

	for _, sc := range scenarios {
		name := sc.dir + "@" + sc.event
		if only != "" && !strings.Contains(name, only) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			if sc.skip != "" {
				t.Skip(sc.skip)
			}
			if sc.linux && runtime.GOOS != "linux" {
				t.Skip("it needs a Linux machine")
			}
			if sc.root && os.Geteuid() != 0 {
				t.Skip("it needs to be root: it uses /root or installs packages")
			}
			if sc.windows && runtime.GOOS != "windows" {
				t.Skip("it needs a Windows machine")
			}
			if !dockerOK && needsDocker(root, sc) {
				t.Skip("this machine cannot run Linux containers")
			}
			runScenario(t, root, sc, token, cache)
		})
	}
}

// needsDocker reads the workflow files of the scenario for what only a
// container does.
func needsDocker(root string, sc scenario) bool {
	dir := filepath.Join(root, sc.dir)
	if sc.model {
		dir = filepath.Join(root, "..", "..", "model", "testdata", sc.dir)
	}
	found := false
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(p)
		s := string(data)
		if strings.Contains(s, "container:") || strings.Contains(s, "services:") || strings.Contains(s, "docker://") || strings.Contains(s, "Dockerfile") || strings.Contains(s, "using: docker") || strings.Contains(s, "using: 'docker'") {
			found = true
		}
		return nil
	})
	return found
}

// hostLabels are the labels act's workflows ask for that this machine answers
// to: act has an image for each of them.
var hostLabels = []string{"ubuntu-latest", "ubuntu-24.04", "ubuntu-22.04", "ubuntu-20.04", "ubuntu-18.04", "ubuntu-16.04", "linux", "macos-latest", "windows-latest", "self-hosted"}

func runScenario(t *testing.T, root string, sc scenario, token, cache string) {
	// The steps write into the folder they run in, so every scenario has a
	// copy of the whole folder: the actions the workflows use are in it.
	work := t.TempDir()
	src := root
	if sc.model {
		src = filepath.Join(root, "..", "..", "model", "testdata")
	}
	if out, err := exec.Command("cp", "-R", src+"/.", work).CombinedOutput(); err != nil {
		t.Fatalf("copy: %v: %s", err, out)
	}
	dir := filepath.Join(work, sc.dir)

	files, _ := filepath.Glob(filepath.Join(dir, "*.yml"))
	more, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
	files = append(files, more...)
	var payload *expr.Object
	inputs := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(dir, "event.json")); err == nil {
		v, err := expr.ParseJSON(string(data))
		if err != nil {
			t.Fatal(err)
		}
		payload, _ = v.(*expr.Object)
		// act takes the inputs of workflow_dispatch from the payload.
		if given, ok := payload.Get("inputs"); ok {
			if obj, ok := given.(*expr.Object); ok {
				for _, key := range obj.Keys() {
					item, _ := obj.Get(key)
					inputs[key] = expr.ToString(item)
				}
			}
		}
	}

	env := cleanEnv()
	secrets := sc.secrets
	if sc.dotEnv {
		env = append(env, readDotenv(t, filepath.Join(dir, ".env"))...)
	}
	if sc.dotSecrets {
		secrets = map[string]string{}
		for _, kv := range readDotenv(t, filepath.Join(dir, ".secrets")) {
			name, value, _ := strings.Cut(kv, "=")
			secrets[name] = value
		}
	}
	for name, value := range sc.inputs {
		inputs[name] = value
	}
	var printed strings.Builder

	ran := 0
	for _, file := range files {
		w, err := workflow.Load(file)
		if err != nil {
			if sc.fails {
				ran++
				continue
			}
			t.Fatalf("%s: %v", filepath.Base(file), err)
		}
		if !hasEvent(w, sc.event) {
			continue
		}
		ran++
		var failedJobs, unsupported []string
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		conclusion, err := runner.Run(ctx, runner.Options{
			Workflow:   w,
			Dir:        work,
			InPlace:    true,
			Event:      sc.event,
			Payload:    payload,
			Secrets:    secrets,
			Inputs:     inputs,
			HostLabels: hostLabels,
			Parallel:   4,
			Env:        env,
			Actions:    &action.Store{Dir: cache, Token: token},
			// What act's tests expect of the github context.
			GitHub: map[string]string{"repository": "nektos/act", "ref": "refs/heads/main", "sha": "5b8e7ea3c9b7bb8c4a6a5d6b2c3f1c5d0a9e8f77", "actor": "nektos/act"},
			Emit: func(e event.Event) {
				switch e.Kind {
				case event.JobFinished:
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
					}
				}
			},
		})
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(file), err)
		}
		switch {
		case len(unsupported) > 0:
			t.Errorf("%s: not supported: %v (the run: %s)", filepath.Base(file), unsupported, conclusion)
		case sc.fails && conclusion != event.Failure:
			t.Errorf("%s: act expects an error, ions ended with %s", filepath.Base(file), conclusion)
		case !sc.fails && conclusion != event.Success:
			t.Errorf("%s: ended with %s, jobs that failed: %v", filepath.Base(file), conclusion, failedJobs)
		}
	}
	for _, text := range sc.hidden {
		if strings.Contains(printed.String(), text) {
			t.Errorf("the output has %q, which must be masked", text)
		}
	}
	if ran == 0 {
		t.Errorf("no workflow of %s runs on %s", sc.dir, sc.event)
	}
}

func hasEvent(w *workflow.Workflow, name string) bool {
	for _, e := range w.Events {
		if e == name {
			return true
		}
	}
	return false
}

func linuxContainers() bool {
	out, err := exec.Command("docker", "version", "--format", "{{.Server.Os}}").Output()
	return err == nil && strings.TrimSpace(string(out)) == "linux"
}

// cleanEnv is the environment of a runner that has only what a machine has
// without a developer's shell: the steps of act's workflows print theirs.
func cleanEnv() []string {
	// act's tests ask whether they run in act.
	env := []string{"ACT=true"}
	for _, name := range []string{"PATH", "HOME", "USER", "LANG", "TMPDIR", "DOCKER_HOST", "DOCKER_CONFIG", "SystemRoot", "TEMP", "TMP", "USERPROFILE", "ComSpec", "PATHEXT"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// readDotenv reads a file of NAME=value lines as act's tests do: a value in
// double quotes has \n for a line break.
func readDotenv(t *testing.T, file string) []string {
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if len(value) >= 2 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
			value = strings.ReplaceAll(value[1:len(value)-1], `\n`, "\n")
		}
		out = append(out, name+"="+value)
	}
	return out
}
