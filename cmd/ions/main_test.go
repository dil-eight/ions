package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const demo = `name: Demo
on:
  push:
  workflow_dispatch:
    inputs:
      who:
        default: world
jobs:
  hello:
    runs-on: self-hosted
    steps:
      - run: echo "hello ${{ inputs.who }} from ${{ github.repository }} on ${{ github.event_name }}"
      - run: echo "${{ secrets.TOKEN }} ${{ secrets.FROM_ENV }} ${{ vars.COLOR }} ${{ vars.SIZE }} ${{ github.event.number }}"
  action:
    runs-on: [self-hosted, gpu]
    steps:
      - run: echo never
`

// write puts files into a new folder and gives the folder.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func ions(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRunText(t *testing.T) {
	dir := write(t, map[string]string{
		"ci.yml":       demo,
		"event.json":   `{"number": 7}`,
		"secrets.json": `{"TOKEN": "from-file"}`,
		"vars.json":    `{"COLOR": "red", "SIZE": 3}`,
	})
	t.Setenv("FROM_ENV", "from-env")
	code, out, errOut := ions(t, "run", filepath.Join(dir, "ci.yml"),
		"--dir", dir, "--job", "hello", "--event", "workflow_dispatch",
		"--event-file", filepath.Join(dir, "event.json"),
		"--input", "who=ions", "--github", "repository=octo/demo",
		"--secrets-file", filepath.Join(dir, "secrets.json"), "--secret", "TOKEN=from-flag", "--secret", "FROM_ENV",
		"--vars-file", filepath.Join(dir, "vars.json"), "--var", "COLOR=blue")
	if code != exitSuccess {
		t.Fatalf("exit code %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{
		"Run Demo on workflow_dispatch",
		"[hello]   | hello ions from octo/demo on workflow_dispatch",
		"[hello]   | *** *** blue 3 7",
		"[hello] success in ",
		"Run finished: success in ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not hold %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "from-flag") || strings.Contains(out, "from-env") {
		t.Errorf("the output holds a secret:\n%s", out)
	}
}

func TestRunJSONAndExitCodes(t *testing.T) {
	dir := write(t, map[string]string{
		"ci.yml":   demo,
		"fail.yml": "on: push\njobs:\n  a:\n    runs-on: self-hosted\n    steps:\n      - run: exit 1\n",
	})
	// The flags may come before the file.
	code, out, _ := ions(t, "run", "--events", "json", "--dir", dir, filepath.Join(dir, "ci.yml"))
	if code != exitIncomplete {
		t.Errorf("exit code %d, want %d", code, exitIncomplete)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var kinds []string
	for _, line := range lines {
		var e struct {
			Kind       string `json:"kind"`
			Schema     int    `json:"schema"`
			Conclusion string `json:"conclusion"`
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("not JSON: %s", line)
		}
		kinds = append(kinds, e.Kind)
		if e.Kind == "run.started" && e.Schema != 1 {
			t.Errorf("schema = %d", e.Schema)
		}
		if e.Kind == "summary" && e.Conclusion != "incomplete" {
			t.Errorf("summary conclusion = %s", e.Conclusion)
		}
	}
	if kinds[0] != "run.started" || kinds[len(kinds)-1] != "summary" || kinds[len(kinds)-2] != "run.finished" {
		t.Errorf("kinds = %v", kinds)
	}

	if code, _, _ := ions(t, "run", filepath.Join(dir, "fail.yml"), "--dir", dir); code != exitFailure {
		t.Errorf("a failed run: exit code %d", code)
	}
}

func TestPlanCommand(t *testing.T) {
	dir := write(t, map[string]string{"ci.yml": demo})
	code, out, errOut := ions(t, "plan", filepath.Join(dir, "ci.yml"), "--dir", dir)
	if code != exitSuccess {
		t.Fatalf("exit code %d: %s", code, errOut)
	}
	// The last line names the machine, which depends on where this runs.
	want := "Run Demo on push\n[hello] would run on self-hosted\n[action] not run: it asks for another machine: runs-on asks for gpu, and this machine is "
	if !strings.HasPrefix(out, want) {
		t.Errorf("plan:\n%s\nwant it to start:\n%s", out, want)
	}
}

func TestPlanWithPlatform(t *testing.T) {
	dir := write(t, map[string]string{"ci.yml": demo})
	code, out, errOut := ions(t, "plan", filepath.Join(dir, "ci.yml"), "--dir", dir, "--platform", "GPU=ubuntu:24.04")
	if code != exitSuccess {
		t.Fatalf("exit code %d: %s", code, errOut)
	}
	want := "Run Demo on push\n[hello] would run on self-hosted\n[action] would run on self-hosted, gpu in ubuntu:24.04\n"
	if out != want {
		t.Errorf("plan:\n%s\nwant:\n%s", out, want)
	}
}

func TestUsageErrors(t *testing.T) {
	dir := write(t, map[string]string{
		"ci.yml":    demo,
		"bad.yml":   "on: push\njobs:\n  a:\n    steps: []\n",
		"list.json": "[1]",
	})
	ci := filepath.Join(dir, "ci.yml")
	cases := []struct {
		args []string
		want string
	}{
		{nil, "Usage:"},
		{[]string{"fly"}, "unknown command 'fly'"},
		{[]string{"run"}, "give one workflow file"},
		{[]string{"run", ci, ci}, "give one workflow file"},
		{[]string{"run", ci, "--nope"}, "flag provided but not defined"},
		{[]string{"run", ci, "--events", "xml"}, "--events must be text or json"},
		{[]string{"run", ci, "--input", "novalue"}, "--input must be NAME=VALUE"},
		{[]string{"run", ci, "--platform", "ubuntu-latest"}, "--platform must be LABEL=IMAGE"},
		{[]string{"run", ci, "--platform", "=img"}, "--platform must be LABEL=IMAGE"},
		{[]string{"run", ci, "--container-label", "=v"}, "--container-label must be KEY=VALUE or KEY"},
		{[]string{"run", ci, "--pull", "never"}, "--pull must be always or missing"},
		{[]string{"run", ci, "--secret", "IONS_TEST_NOT_SET"}, "no environment variable"},
		{[]string{"run", ci, "--event-file", filepath.Join(dir, "list.json")}, "a JSON object was expected"},
		{[]string{"run", ci, "--secrets-file", filepath.Join(dir, "missing.json")}, "missing.json"},
		{[]string{"run", filepath.Join(dir, "missing.yml")}, "missing.yml"},
		{[]string{"run", filepath.Join(dir, "bad.yml")}, "bad.yml:3:3: Required property is missing: runs-on"},
		{[]string{"run", ci, "--dir", dir, "--job", "nope"}, "the workflow has no job 'nope'"},
		{[]string{"run", ci, "--dir", dir, "--input", "nope=1"}, "the workflow has no input 'nope'"},
	}
	for _, c := range cases {
		code, _, errOut := ions(t, c.args...)
		if code != exitUsage {
			t.Errorf("%v: exit code %d", c.args, code)
		}
		if !strings.Contains(errOut, c.want) {
			t.Errorf("%v: the error does not mention %q:\n%s", c.args, c.want, errOut)
		}
	}
}

func TestVersionAndHelp(t *testing.T) {
	if code, out, _ := ions(t, "version"); code != exitSuccess || !strings.HasPrefix(out, "ions ") {
		t.Errorf("version: %d %q", code, out)
	}
	if code, out, _ := ions(t, "help"); code != exitSuccess || !strings.Contains(out, "ions plan") {
		t.Errorf("help: %d", code)
	}
	if code, out, _ := ions(t, "run", "--help"); code != exitSuccess || !strings.Contains(out, "Exit codes") {
		t.Errorf("run --help: %d", code)
	}
}

func TestEnvironmentsFile(t *testing.T) {
	dir := write(t, map[string]string{
		"ci.yml": `on: push
jobs:
  deploy:
    runs-on: self-hosted
    environment: production
    steps:
      - run: echo "${{ vars.HOST }} ${{ vars.COLOR }} ${{ secrets.KEY }}"
`,
		"environments.json": `{"production": {"vars": {"HOST": "example.com"}, "secrets": {"KEY": "of-production"}}}`,
		"wrong.json":        `{"production": {"variables": {}}}`,
	})
	code, out, errOut := ions(t, "run", filepath.Join(dir, "ci.yml"), "--dir", dir,
		"--var", "HOST=localhost", "--var", "COLOR=blue",
		"--environments-file", filepath.Join(dir, "environments.json"))
	if code != exitSuccess {
		t.Fatalf("exit code %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "| example.com blue ***") {
		t.Errorf("the output:\n%s", out)
	}
	code, _, errOut = ions(t, "run", filepath.Join(dir, "ci.yml"), "--dir", dir, "--environments-file", filepath.Join(dir, "wrong.json"))
	if code != exitUsage || !strings.Contains(errOut, "may hold secrets and vars") {
		t.Errorf("exit code %d: %s", code, errOut)
	}
}

func TestAnEventThatDoesNotStartTheWorkflow(t *testing.T) {
	dir := write(t, map[string]string{
		"ci.yml": `name: CI
on:
  push:
    branches: [main, 'release/**']
    paths-ignore: ['docs/**']
  pull_request:
    types: [opened]
jobs:
  build:
    runs-on: self-hosted
    steps:
      - run: echo built
`,
		"closed.json": `{"action": "closed"}`,
	})
	file := filepath.Join(dir, "ci.yml")
	for _, c := range []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"--github", "ref=refs/heads/main"}, exitSuccess, "| built"},
		{[]string{"--github", "ref=refs/heads/release/1/2"}, exitSuccess, "| built"},
		{[]string{"--github", "ref=refs/heads/topic"}, exitNotStarted, "CI is not started: the branch 'topic' is not among on.push.branches"},
		{[]string{"--github", "ref=refs/tags/v1"}, exitNotStarted, "CI is not started: on.push has filters, and none for a tag"},
		{[]string{"--github", "ref=refs/heads/main", "--changed", "docs/a.md"}, exitNotStarted, "CI is not started: every file that changed is among on.push.paths-ignore"},
		{[]string{"--github", "ref=refs/heads/main", "--changed", "docs/a.md", "--changed", "main.go"}, exitSuccess, "| built"},
		{[]string{"--github", "ref=refs/heads/topic", "--always"}, exitSuccess, "| built"},
		{[]string{"--event", "workflow_dispatch"}, exitNotStarted, "CI is not started: the workflow does not start on workflow_dispatch, but on push, pull_request"},
		{[]string{"--event", "pull_request"}, exitSuccess, "| built"},
		{[]string{"--event", "pull_request", "--event-file", filepath.Join(dir, "closed.json")}, exitNotStarted, "the type 'closed' is not among on.pull_request.types"},
	} {
		code, out, errOut := ions(t, append([]string{"run", file, "--dir", dir}, c.args...)...)
		if code != c.code || !strings.Contains(out, c.out) {
			t.Errorf("%v: exit code %d, want %d with %q\n%s\n%s", c.args, code, c.code, c.out, out, errOut)
		}
	}
	code, out, _ := ions(t, "plan", file, "--dir", dir, "--github", "ref=refs/heads/topic", "--events", "json")
	if code != exitSuccess || !strings.Contains(out, `"kind":"run.not_started"`) || !strings.Contains(out, `"schema":1`) || strings.Contains(out, "job.planned") {
		t.Errorf("plan: exit code %d\n%s", code, out)
	}
}

// Without --changed the files are those git names between the commits of
// the payload.
func TestPathsFiltersAskGit(t *testing.T) {
	dir := write(t, map[string]string{
		"ci.yml": "on:\n  push:\n    paths: ['src/**']\njobs:\n  build:\n    runs-on: self-hosted\n    steps:\n      - run: echo built\n",
		"src/a":  "1\n",
		"docs/a": "1\n",
	})
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	first := git("rev-parse", "HEAD")
	commit := func(file string) string {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git("commit", "-q", "-am", file)
		return git("rev-parse", "HEAD")
	}
	docs := commit("docs/a")
	src := commit("src/a")
	for _, c := range []struct {
		before, after string
		code          int
	}{
		{first, docs, exitNotStarted},
		{docs, src, exitSuccess},
		{first, src, exitSuccess},
		// A new branch has no commit before, and one that is not here cannot be asked about.
		{"0000000000000000000000000000000000000000", docs, exitSuccess},
		{"1111111111111111111111111111111111111111", docs, exitSuccess},
	} {
		payload := filepath.Join(t.TempDir(), "event.json")
		if err := os.WriteFile(payload, []byte(`{"before": "`+c.before+`", "after": "`+c.after+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ions(t, "run", filepath.Join(dir, "ci.yml"), "--dir", dir, "--in-place", "--event-file", payload)
		if code != c.code {
			t.Errorf("%s..%s: exit code %d, want %d\n%s\n%s", c.before[:7], c.after[:7], code, c.code, out, errOut)
		}
	}
}

// Artifacts that are kept: a run finds those of the runs before it by
// their id, and the folders are plain ones.
func TestArtifactsOfEarlierRuns(t *testing.T) {
	dir := write(t, map[string]string{
		"build.yml": `on: push
jobs:
  build:
    runs-on: self-hosted
    steps:
      - run: mkdir out && echo "built by run ${{ github.run_id }}" > out/app.txt
      - uses: actions/upload-artifact@v4
        with:
          name: app
          path: out/
`,
		"use.yml": `on:
  workflow_dispatch:
    inputs:
      run:
        required: true
jobs:
  use:
    runs-on: self-hosted
    steps:
      - uses: actions/download-artifact@v4
        with:
          name: app
          path: got
          run-id: ${{ inputs.run }}
      - run: cat got/app.txt
`,
		"plain.yml": "on: push\njobs:\n  a:\n    runs-on: self-hosted\n    steps:\n      - run: echo none\n",
	})
	kept := filepath.Join(t.TempDir(), "kept")
	run := func(want int, args ...string) string {
		t.Helper()
		code, out, errOut := ions(t, append([]string{"run", "--dir", dir, "--artifacts", kept}, args...)...)
		if code != want {
			t.Fatalf("%v: exit code %d, want %d\n%s\n%s", args, code, want, out, errOut)
		}
		return out + errOut
	}
	if out := run(exitSuccess, filepath.Join(dir, "build.yml")); !strings.Contains(out, "Run 1: its artifacts are kept in "+filepath.Join(kept, "1")) {
		t.Errorf("the first run:\n%s", out)
	}
	run(exitSuccess, filepath.Join(dir, "build.yml"))
	// The shell of Windows ends a line in its own way.
	for id, want := range map[string]string{"1": "built by run 1", "2": "built by run 2"} {
		if text, _ := os.ReadFile(filepath.Join(kept, id, "app", "app.txt")); strings.TrimSpace(string(text)) != want {
			t.Errorf("the artifact of run %s holds %q", id, text)
		}
	}
	if out := run(exitSuccess, filepath.Join(dir, "use.yml"), "--input", "run=1"); !strings.Contains(out, "| built by run 1") {
		t.Errorf("a run that uses the first:\n%s", out)
	}
	if out := run(exitSuccess, filepath.Join(dir, "use.yml"), "--input", "run=2"); !strings.Contains(out, "| built by run 2") {
		t.Errorf("a run that uses the second:\n%s", out)
	}
	// A folder made by hand is an artifact of a run as well.
	if err := os.MkdirAll(filepath.Join(kept, "by-hand", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kept, "by-hand", "app", "app.txt"), []byte("put here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := run(exitSuccess, filepath.Join(dir, "use.yml"), "--input", "run=by-hand"); !strings.Contains(out, "| put here") {
		t.Errorf("a run that uses a folder made by hand:\n%s", out)
	}
	if out := run(exitFailure, filepath.Join(dir, "use.yml"), "--input", "run=77"); !strings.Contains(out, "Artifact not found for name: app") {
		t.Errorf("a run that is not there:\n%s", out)
	}
	// Runs that upload nothing leave no folder, and a run id that is given
	// and taken is refused.
	entries, _ := os.ReadDir(kept)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != "1 2 by-hand" {
		t.Errorf("the folder of the kept artifacts holds %s", got)
	}
	if out := run(exitUsage, filepath.Join(dir, "build.yml"), "--github", "run_id=2"); !strings.Contains(out, "the run 2 already has artifacts") {
		t.Errorf("a run id that is taken:\n%s", out)
	}
	run(exitSuccess, filepath.Join(dir, "build.yml"), "--github", "run_id=nightly")
	if _, err := os.Stat(filepath.Join(kept, "nightly", "app", "app.txt")); err != nil {
		t.Error(err)
	}
}

func TestTheStepsGetNoToken(t *testing.T) {
	got := withoutToken([]string{"PATH=/bin", "GITHUB_TOKEN=a", "GH_TOKEN=b", "GITHUB_TOKEN_X=c", "gh_token=d"})
	if strings.Join(got, " ") != "PATH=/bin GITHUB_TOKEN_X=c" {
		t.Errorf("withoutToken = %q", got)
	}
}
