package runner

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestJobContainer(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
env:
  FROM_WORKFLOW: wf
jobs:
  a:
    runs-on: ubuntu-latest
    container:
      image: alpine:3
      env:
        FROM_CONTAINER: box
        OVERRIDDEN: container
    env:
      OVERRIDDEN: job
    steps:
      - id: one
        run: |
          echo "os=$(. /etc/os-release; echo $ID) user=$(id -un) home=$HOME"
          echo "workspace=$GITHUB_WORKSPACE temp=$RUNNER_TEMP"
          echo "env=$FROM_CONTAINER $FROM_WORKFLOW $OVERRIDDEN runner=$RUNNER_OS"
          echo "host-only=${HOST_ONLY_VAR:-unset}"
          echo "made=yes" >> "$GITHUB_OUTPUT"
          echo "FROM_FILE=file" >> "$GITHUB_ENV"
          echo "/opt/extra" >> "$GITHUB_PATH"
          echo "written" > written.txt
          mkdir sub
      - run: |
          echo "output=${{ steps.one.outputs.made }} env=$FROM_FILE path=$(echo "$PATH" | cut -d: -f1)"
          echo "file=$(cat written.txt) pwd=$(pwd)"
          echo "ctx=${{ job.container.id != '' }} ${{ job.container.network != '' }} ${{ runner.os }}"
      - run: echo "dir=$(basename "$(pwd)")"
        working-directory: sub
        shell: sh -e {0}
`)
	h.o.Env = append(os.Environ(), "HOST_ONLY_VAR=leak")
	withActions(t, h, nil)
	h.o.InPlace = false
	r := h.run(context.Background())
	if got := r.jobs() + "\n" + r.annotations("a"); got != "a=success\n" {
		t.Fatalf("%s\n%s", got, r.lines("a"))
	}
	out := r.lines("a")
	for _, want := range []string{
		"os=alpine user=root home=/github/home",
		"workspace=/__w/demo/demo temp=/__w/_temp",
		"env=box wf job runner=Linux",
		"host-only=unset",
		"output=yes env=file path=/opt/extra",
		"file=written pwd=/__w/demo/demo",
		"ctx=true true Linux",
		"dir=sub",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
	// Steps are those of the job, with the two the containers add.
	var names []string
	for _, e := range r.find("step.finished", "a") {
		names = append(names, e.Name)
	}
	if got := strings.Join(names, "|"); !strings.HasPrefix(got, "Initialize containers|") || !strings.HasSuffix(got, "|Stop containers") {
		t.Errorf("steps = %s", got)
	}
}

func TestServiceContainers(t *testing.T) {
	needDocker(t)
	if err := exec.Command("docker", "pull", "--quiet", "nginx:alpine").Run(); err != nil {
		t.Skip("nginx:alpine cannot be pulled")
	}
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container: alpine:3
    services:
      web:
        image: nginx:alpine
        ports:
          - 80
        env:
          FROM_SERVICE: yes
        options: >-
          --health-cmd "wget -q -O /dev/null http://localhost/"
          --health-interval 1s
          --health-retries 30
    steps:
      - run: |
          wget -q -O - http://web | grep -c "Welcome to nginx"
          echo "id=${{ job.services.web.id != '' }} network=${{ job.services.web.network == job.container.network }}"
          echo "port=${{ job.services.web.ports['80'] != '' }}"
`)
	withActions(t, h, nil)
	r := h.run(context.Background())
	if got := r.jobs() + "\n" + r.annotations("a"); got != "a=success\n" {
		t.Fatalf("%s\n%s", got, r.lines("a"))
	}
	out := r.lines("a")
	for _, want := range []string{"id=true network=true", "port=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
}

func TestContainersThatFail(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
jobs:
  image:
    runs-on: ubuntu-latest
    container: ions.invalid/nothing:1
    steps:
      - run: echo never
      - if: always()
        run: echo always
  unhealthy:
    runs-on: ubuntu-latest
    services:
      web:
        image: alpine:3
        options: >-
          --entrypoint sleep
          --health-cmd "exit 1"
          --health-interval 1s
          --health-retries 1
        env:
          X: y
    steps:
      - run: echo never
      - if: always()
        run: echo always
`)
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "image=failure unhealthy=failure")
	if strings.Contains(r.lines("image"), "never") || strings.Contains(r.lines("unhealthy"), "never") {
		t.Error("a step ran after the containers failed to start")
	}
	if !strings.Contains(r.lines("unhealthy"), "always") {
		t.Errorf("the step with always() did not run on the machine:\n%s", r.lines("unhealthy"))
	}
	if strings.Contains(r.lines("image"), "always") {
		t.Error("a step ran in a container that does not exist")
	}
	if !strings.Contains(r.annotations("unhealthy"), "Failed to initialize container alpine:3") {
		t.Errorf("annotations: %s", r.annotations("unhealthy"))
	}
	for _, key := range []string{"image", "unhealthy"} {
		var names []string
		for _, e := range r.find("step.finished", key) {
			names = append(names, e.Name+":"+e.Conclusion)
		}
		if got := names[len(names)-1]; got != "Stop containers:success" {
			t.Errorf("%s: the last step is %s", key, got)
		}
	}
}

func TestContainersWithoutDocker(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container: alpine:3
    steps:
      - run: echo never
  b:
    runs-on: ubuntu-latest
    services:
      web:
        image: nginx
    steps:
      - run: echo never
`)
	withActions(t, h, nil)
	t.Setenv("PATH", t.TempDir())
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=not_supported b=not_supported")
	if !strings.Contains(r.annotations("a"), "containers") {
		t.Errorf("annotations: %s", r.annotations("a"))
	}
}
