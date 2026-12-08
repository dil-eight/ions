package main

import (
	"bytes"
	"encoding/json"
	"os"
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
