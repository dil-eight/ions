package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
          touch /__w/_actions/planted 2>/dev/null && echo "actions=writable" || echo "actions=read-only"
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
		"actions=read-only",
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

// Every job in a container gets a tool cache of its own, as a job on a
// GitHub-hosted runner does: parallel jobs that install the same tool do not
// write into one folder.
func TestToolCacheOfAContainerJob(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container: alpine:3
    steps:
      - run: |
          echo "cache=$RUNNER_TOOL_CACHE before=$(ls "$RUNNER_TOOL_CACHE" | wc -l)"
          touch "$RUNNER_TOOL_CACHE/from-a"
  b:
    needs: a
    runs-on: ubuntu-latest
    container: alpine:3
    steps:
      - run: test -e "$RUNNER_TOOL_CACHE/from-a" && echo "b=shared" || echo "b=own"
`)
	withActions(t, h, nil)
	h.o.InPlace = false
	r := h.run(context.Background())
	if got := r.jobs(); got != "a=success b=success" {
		t.Fatalf("%s\n%s\n%s", got, r.lines("a"), r.lines("b"))
	}
	if out := r.lines("a"); !strings.Contains(out, "cache=/__t before=0") {
		t.Errorf("a:\n%s", out)
	}
	if out := r.lines("b"); !strings.Contains(out, "b=own") {
		t.Errorf("b:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(h.o.Actions.Dir, "tool-cache", "from-a")); err == nil {
		t.Error("the job wrote into the shared tool cache")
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

func TestPlatformImage(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: [self-hosted, linux, big]
    steps:
      - run: |
          echo "os=$(. /etc/os-release; echo $ID) runner=$RUNNER_OS ctx=${{ runner.os }}"
          echo "socket=$(test -e /var/run/docker.sock && echo yes || echo no)"
          echo "id=${{ job.container.id != '' }}"
          echo "cpu=$(cat /sys/fs/cgroup/cpu.max) memory=$(cat /sys/fs/cgroup/memory.max)"
  b:
    runs-on: other-machine
    steps:
      - run: echo never
`)
	h.o.Platforms = map[string]string{"linux": "alpine:3", "big": "busybox"}
	h.o.Containers = ContainerSettings{Labels: []string{"ions.test=platform"}, CPUs: "1", Memory: "256m", NoDockerSocket: true}
	withActions(t, h, nil)
	h.o.InPlace = false
	r := h.run(context.Background())
	if got := r.jobs(); got != "b=not_supported a=success" {
		t.Fatalf("%s\n%s", got, r.lines("a"))
	}
	for _, e := range r.find("job.planned", "a") {
		if e.Image != "alpine:3" {
			t.Errorf("planned image = %q", e.Image)
		}
	}
	out := r.lines("a")
	for _, want := range []string{"os=alpine runner=Linux ctx=Linux", "socket=no", "id=true", "cpu=100000 100000 memory=268435456"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
}

func TestPullMissing(t *testing.T) {
	needDocker(t)
	// A name no registry has: the job can only start if no pull is tried.
	const image = "ions-test/pull-missing:local"
	if err := exec.Command("docker", "tag", "alpine:3", image).Run(); err != nil {
		t.Fatalf("docker tag: %v", err)
	}
	t.Cleanup(func() { exec.Command("docker", "rmi", image).Run() })
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container: `+image+`
    steps:
      - run: echo "os=$(. /etc/os-release; echo $ID)"
      - uses: docker://`+image+`
        with:
          entrypoint: echo
          args: from-step
`)
	h.o.Containers = ContainerSettings{PullMissing: true}
	withActions(t, h, nil)
	h.o.InPlace = false
	r := h.run(context.Background())
	if got := r.jobs() + "\n" + r.annotations("a"); got != "a=success\n" {
		t.Fatalf("%s\n%s", got, r.lines("a"))
	}
	out := r.lines("a")
	for _, want := range []string{"os=alpine", "from-step", "Docker pull " + image + " skipped: the image is on this machine (--pull=missing)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "Docker pull "+image {
			t.Errorf("the image was pulled:\n%s", out)
		}
	}
}

func TestContainerSettingsArgs(t *testing.T) {
	c := ContainerSettings{Labels: []string{"a=1", "b"}, CPUs: "2", Memory: "1g"}
	if got := strings.Join(c.args(), " "); got != "--label a=1 --label b --cpus 2 --memory 1g" {
		t.Errorf("args = %s", got)
	}
	if got := strings.Join(c.labelArgs(), " "); got != "--label a=1 --label b" {
		t.Errorf("labelArgs = %s", got)
	}
	if (ContainerSettings{NoDockerSocket: true}).dockerSocket() != "" {
		t.Error("the socket is mounted although NoDockerSocket is set")
	}
}

func TestStrictContainers(t *testing.T) {
	strict := ContainerSettings{Strict: true}
	for options, want := range map[string]string{
		"":                                       "",
		"--cpus 1 --health-cmd 'true'":           "",
		"--privileged":                           "--privileged",
		"--privileged=false":                     "",
		"--cap-add SYS_ADMIN":                    "--cap-add",
		"--cap-add=NET_ADMIN":                    "--cap-add",
		"--device /dev/kvm":                      "--device",
		"--security-opt seccomp=unconfined":      "--security-opt",
		"--pid host":                             "--pid host",
		"--network=host":                         "--network host",
		"--net bridge":                           "",
		"--network none":                         "",
		"--network my-project_default":           "--network my-project_default, a network of this machine",
		"--link db:db":                           "--link",
		"--ipc container:other":                  "--ipc container:other",
		"-v /etc:/host-etc":                      "the volume /etc:/host-etc, a folder of this machine",
		"-v/etc:/x":                              "the volume /etc:/x, a folder of this machine",
		"--volume named:/data":                   "",
		"--mount type=bind,source=/,target=/h":   "--mount type=bind,source=/,target=/h",
		"--mount type=volume,source=v,target=/v": "",
		"--mount source=v,target=/v":             "",
		"--mount type=tmpfs,target=/t":           "",
		// A volume of the local driver that binds a folder of this machine.
		"--mount type=volume,dst=/m,volume-driver=local,volume-opt=type=none,volume-opt=o=bind,volume-opt=device=/Users": "--mount type=volume,dst=/m,volume-driver=local,volume-opt=type=none,volume-opt=o=bind,volume-opt=device=/Users",
		"--mount src=volume-opt,dst=/v": "",
		"--volume-driver local":         "--volume-driver",
		"--env-file /Users/me/.env":     "--env-file",
		"--env-file=/Users/me/.env":     "--env-file",
		"--label-file /etc/passwd":      "--label-file",
		"--cidfile /Users/me/.zprofile": "--cidfile",
	} {
		if got := strict.refused(&containerSpec{options: options}); got != want {
			t.Errorf("%q: refused %q, want %q", options, got, want)
		}
	}
	if got := strict.refused(&containerSpec{volumes: []string{"/var/run/docker.sock:/var/run/docker.sock"}}); got == "" {
		t.Error("a folder of this machine in volumes is not refused")
	}
	if got := strict.refused(&containerSpec{volumes: []string{"cache:/cache"}}); got != "" {
		t.Errorf("a volume of Docker is refused: %s", got)
	}
	if got := (ContainerSettings{}).refused(&containerSpec{options: "--privileged"}); got != "" {
		t.Errorf("refused without Strict: %s", got)
	}
}

func TestStrictContainersFailTheJob(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container:
      image: alpine:3
      options: --privileged
    steps:
      - run: echo never
`)
	h.o.Containers.Strict = true
	withActions(t, h, nil)
	r := h.run(context.Background())
	if got := r.jobs(); got != "a=failure" {
		t.Fatalf("%s\n%s", got, r.lines("a"))
	}
	if got := r.annotations("a"); !strings.Contains(got, "The container of the job asks for --privileged, which is refused here") {
		t.Errorf("annotations: %s", got)
	}
}
