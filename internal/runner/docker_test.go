package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// needDocker skips a test when this machine cannot run Linux containers, or
// cannot get the small image the tests use.
func needDocker(t *testing.T) {
	t.Helper()
	path, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("docker is not installed")
	}
	out, err := exec.Command(path, "version", "--format", "{{.Server.Os}}").Output()
	if err != nil || strings.TrimSpace(string(out)) != "linux" {
		t.Skip("docker does not run Linux containers")
	}
	if err := exec.Command(path, "pull", "--quiet", "alpine:3").Run(); err != nil {
		t.Skip("alpine:3 cannot be pulled")
	}
}

func TestSplitArgs(t *testing.T) {
	cases := map[string][]string{
		``:                       nil,
		`a b  c`:                 {"a", "b", "c"},
		`-c "echo hi there"`:     {"-c", "echo hi there"},
		`'one two' three`:        {"'one", "two'", "three"},
		`say "a \"quoted\" one"`: {"say", `a "quoted" one`},
		`empty "" end`:           {"empty", "", "end"},
		`path C:\dir\ file`:      {"path", `C:\dir\`, "file"},
		`"a\\" b`:                {`a\`, "b"},
	}
	for in, want := range cases {
		if got := splitArgs(in); !reflect.DeepEqual(got, want) {
			t.Errorf("splitArgs(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDockerImageStep(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
env:
  FROM_WORKFLOW: wf
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - id: d
        uses: docker://alpine:3
        env:
          FROM_STEP: st
        with:
          entrypoint: sh
          args: -c "echo \"hello $FROM_STEP $FROM_WORKFLOW $GITHUB_REPOSITORY\"; echo made=yes >> $GITHUB_OUTPUT; echo from-container > /github/workspace/written.txt; test -z \"$SECRET_HOST_VAR$GITHUB_HOST_VAR\" && echo no-host-env"
      - run: echo "output ${{ steps.d.outputs.made }}"; cat written.txt
`)
	h.o.InPlace = false
	// A name of GitHub's in the environment of this machine is not the
	// step's either, as the token ions downloads actions with.
	h.o.Env = append(os.Environ(), "SECRET_HOST_VAR=leak", "GITHUB_HOST_VAR=leak")
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs()+"\n"+r.annotations("a"), "a=success\n")
	out := r.lines("a")
	for _, want := range []string{"hello st wf octo/demo", "no-host-env", "output yes", "from-container"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
}

func TestDockerFileAction(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - id: g
        uses: ./greet
        with:
          who: Dockerfile
      - run: echo "message ${{ steps.g.outputs.message }}"
`)
	withActions(t, h, nil)
	writeFile(t, h.o.Dir, "greet/action.yml", `name: Greet
inputs:
  who:
    default: world
outputs:
  message:
    description: what was said
runs:
  using: docker
  image: Dockerfile
  args:
    - ${{ inputs.who }}
  env:
    EXTRA: from-action
  post-entrypoint: /post.sh
`)
	writeFile(t, h.o.Dir, "greet/Dockerfile", `FROM alpine:3
COPY entrypoint.sh post.sh /
RUN chmod +x /entrypoint.sh /post.sh
ENTRYPOINT ["/entrypoint.sh"]
`)
	writeFile(t, h.o.Dir, "greet/entrypoint.sh", "#!/bin/sh\necho \"hello $1 $INPUT_WHO $EXTRA\"\necho \"message=said-$1\" >> \"$GITHUB_OUTPUT\"\necho \"::save-state name=x::kept\"\n")
	writeFile(t, h.o.Dir, "greet/post.sh", "#!/bin/sh\necho \"post $STATE_x\"\n")
	for _, name := range []string{"entrypoint.sh", "post.sh"} {
		if err := os.Chmod(filepath.Join(h.o.Dir, "greet", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := h.run(context.Background())
	check(t, "jobs", r.jobs()+"\n"+r.annotations("a"), "a=success\n"+deprecatedCommand("save-state"))
	out := r.lines("a")
	for _, want := range []string{"hello Dockerfile Dockerfile from-action", "message said-Dockerfile", "post kept"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
}

func TestDockerIsNotSupportedWithoutDocker(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo never
      - uses: docker://alpine:3
`)
	withActions(t, h, nil)
	t.Setenv("PATH", t.TempDir())
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=not_supported")
	if strings.Contains(r.lines("a"), "never") {
		t.Errorf("a step ran in a job that cannot be set up")
	}
	if !strings.Contains(r.annotations("a"), "docker") {
		t.Errorf("annotations: %s", r.annotations("a"))
	}
}
