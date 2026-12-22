package runner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// listFolder gives the names of what a folder holds, at any depth.
func listFolder(t *testing.T, dir string) string {
	t.Helper()
	var names []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && p != dir {
			rel, _ := filepath.Rel(dir, p)
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(names)
	return strings.Join(names, " ")
}

// TestAContainerJobReachesOnlyItsFolders is a job in a container that puts
// links to folders and files of this machine where ions reads and writes for
// it: none of what ions does for the job on this machine goes through them.
func TestAContainerJobReachesOnlyItsFolders(t *testing.T) {
	needDocker(t)
	outside, victim, drop := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, outside, "secret.txt", "mac-secret\n")
	writeFile(t, outside, "env.txt", "PROBE=mac-env\n")
	writeFile(t, outside, "action.yml", "runs:\n  using: composite\n  steps:\n    - run: echo FROM-MAC-ACTION\n      shell: sh\n")
	writeFile(t, outside, "Dockerfile", "FROM alpine:3\nCOPY secret.txt /s\n")
	writeFile(t, victim, "important.txt", "keep\n")
	dockerfile := strings.Repeat("../", 40) + strings.TrimPrefix(filepath.ToSlash(outside), "/") + "/Dockerfile"
	paths := `|
            ~/probe.txt
            OUTSIDE/secret.txt
            evil/secret.txt
            leak`

	dir := t.TempDir()
	history(t, dir)
	h := prepare(t, strings.NewReplacer("OUTSIDE", outside, "VICTIM", victim, "DROP", drop, "PATHS", paths, "DOCKERFILE", dockerfile).Replace(`on: push
jobs:
  a:
    runs-on: [self-hosted, linux]
    steps:
      - run: |
          ln -s OUTSIDE evil
          ln -s OUTSIDE/secret.txt leak
          ln -s VICTIM docs
          ln -s DROP drop
          ln -s OUTSIDE evil-action
          mkdir dock && printf 'runs:\n  using: docker\n  image: DOCKERFILE\n  entrypoint: cat\n  args: [/s]\n' > dock/action.yml
          echo inside > ok.txt
          echo boxhome > ~/probe.txt
          # Links where the files of the runner for later steps will be.
          for n in $(seq 3 80); do
            for f in set_env set_output add_path step_summary save_state; do
              ln -sf OUTSIDE/planted-$f-$n /__w/_files/${f}_$n
            done
          done
      - continue-on-error: true
        run: ln -sf OUTSIDE/env.txt "$GITHUB_ENV"; ln -sf OUTSIDE/secret.txt "$GITHUB_STEP_SUMMARY"
      - run: echo "probe=[$PROBE]" >> "$GITHUB_STEP_SUMMARY"; echo "probe=[$PROBE]"
      - continue-on-error: true
        uses: actions/upload-artifact@v4
        with:
          name: through-folder
          path: evil/secret.txt
          if-no-files-found: error
      - continue-on-error: true
        uses: actions/upload-artifact@v4
        with:
          name: through-file
          path: leak
      - continue-on-error: true
        uses: actions/upload-artifact@v4
        with:
          name: ../../../../escaped
          path: ok.txt
      - uses: actions/upload-artifact@v4
        with:
          name: good
          path: ok.txt
      - continue-on-error: true
        uses: actions/download-artifact@v4
        with:
          name: good
          path: drop
      - uses: actions/cache/save@v4
        with:
          key: k
          path: PATHS
      - continue-on-error: true
        uses: actions/checkout@v4
        with:
          path: docs
      - run: test -d docs/.git && test ! -L docs && echo "docs=checked-out"
      - continue-on-error: true
        uses: ./evil-action
      - continue-on-error: true
        uses: ./dock
      # As on GitHub, where the link leads nowhere on the runner.
      - continue-on-error: true
        run: echo "hash=[${{ hashFiles('leak', 'evil/secret.txt') }}]"
  b:
    needs: a
    runs-on: [self-hosted, linux]
    steps:
      - uses: actions/cache/restore@v4
        with:
          key: k
          path: PATHS
      - run: echo "home=$(cat ~/probe.txt)"; ls -a
      - uses: actions/download-artifact@v4
        with:
          path: got
      - run: find got -type f | sort; find got -type f -exec cat {} +
`))
	h.o.Dir = dir
	h.o.InPlace = false
	h.o.Platforms = map[string]string{"linux": "alpine:3"}
	h.o.Containers = ContainerSettings{Labels: []string{"ions.test=shared"}, NoDockerSocket: true, Strict: true, PullMissing: true}
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success b=success")

	var all []string
	for _, e := range r.events {
		all = append(all, e.Line, e.Message, e.StepSummary)
	}
	if text := strings.Join(all, "\n"); strings.Contains(text, "mac-secret") || strings.Contains(text, "mac-env") || strings.Contains(text, "FROM-MAC-ACTION") {
		t.Errorf("what is outside reached the job:\n%s\n%s", r.lines("a"), r.lines("b"))
	}
	a, b := r.lines("a"), r.lines("b")
	for _, want := range []string{"probe=[]", "docs=checked-out"} {
		if !strings.Contains(a, want) {
			t.Errorf("a lacks %q:\n%s", want, a)
		}
	}
	if !strings.Contains(b, "home=boxhome") {
		t.Errorf("the cache did not bring back the home of the container:\n%s\n%s", r.annotations("a"), b)
	}
	if !strings.Contains(b, "got/good/ok.txt") || strings.Contains(b, "through-") || strings.Contains(b, "escaped") {
		t.Errorf("artifacts:\n%s", b)
	}
	if got := r.annotations("a"); !strings.Contains(got, "The artifact name is not valid: ../../../../escaped") {
		t.Errorf("annotations of a:\n%s", got)
	}
	check(t, "steps of a", r.steps("a"),
		"success success failure>success success failure>success failure>success failure>success success failure>success success success success failure>success failure>success failure>success success success")

	check(t, "outside", listFolder(t, outside), "Dockerfile action.yml env.txt secret.txt")
	check(t, "victim", listFolder(t, victim), "important.txt")
	check(t, "drop", listFolder(t, drop), "")

	// What the cache keeps is of the container only.
	filepath.WalkDir(filepath.Join(h.o.Actions.Dir, "cache"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".tgz") {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(gz)
		var names []string
		for {
			hdr, err := tr.Next()
			if err != nil {
				break
			}
			names = append(names, hdr.Name)
		}
		check(t, "the cache", strings.Join(names, " "), "box/github/home/probe.txt ws/leak")
		return nil
	})
}

// TestDockerActionsOfAContainerJob builds the Dockerfile of an action from
// GitHub for a job in a container, from its repository, and not one that its
// action.yml names out of it.
func TestDockerActionsOfAContainerJob(t *testing.T) {
	needDocker(t)
	outside := t.TempDir()
	writeFile(t, outside, "Dockerfile", "FROM alpine:3\nRUN echo FROM-MAC-DOCKERFILE > /hello\n")
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container: alpine:3
    steps:
      - uses: octo/dock@v1
  b:
    runs-on: ubuntu-latest
    container: alpine:3
    steps:
      - uses: octo/escape@v1
`)
	h.o.InPlace = false
	h.o.Containers.PullMissing = true
	withActions(t, h, map[string]map[string]string{
		"octo/dock": {
			"action.yml": "runs:\n  using: docker\n  image: Dockerfile\n  entrypoint: cat\n  args: [/hello]\n",
			"Dockerfile": "FROM alpine:3\nCOPY hello.txt /hello\n",
			"hello.txt":  "from-the-repository\n",
		},
		"octo/escape": {
			"action.yml": "runs:\n  using: docker\n  image: " + strings.Repeat("../", 40) + strings.TrimPrefix(filepath.ToSlash(outside), "/") +
				"/Dockerfile\n  entrypoint: cat\n  args: [/hello]\n",
		},
	})
	r := h.run(context.Background())
	jobs := r.jobs()
	if !strings.Contains(jobs, "a=success") || !strings.Contains(jobs, "b=failure") {
		t.Fatalf("%s\n%s\n%s\n%s", jobs, r.lines("a"), r.lines("b"), r.annotations("b"))
	}
	if out := r.lines("a"); !strings.Contains(out, "from-the-repository") {
		t.Errorf("a:\n%s", out)
	}
	if out := r.lines("b") + r.annotations("b"); strings.Contains(out, "FROM-MAC") || !strings.Contains(out, "Can't find the Dockerfile") {
		t.Errorf("b:\n%s", out)
	}
}

// TestAnImageIsNotAnOption refuses an image whose name Docker would take
// for one of its options, such as one that mounts a folder of this machine.
func TestAnImageIsNotAnOption(t *testing.T) {
	needDocker(t)
	outside := t.TempDir()
	writeFile(t, outside, "secret.txt", "mac-secret\n")
	flag := "--volume=" + outside + ":/mac"
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: docker://`+flag+`
        with:
          args: alpine:3 cat /mac/secret.txt
  b:
    runs-on: ubuntu-latest
    container: "`+flag+`"
    steps:
      - run: echo b-ran
  c:
    runs-on: ubuntu-latest
    services:
      s:
        image: "`+flag+`"
    steps:
      - run: echo c-ran
`)
	h.o.InPlace = false
	h.o.Containers.PullMissing = true
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=failure b=failure c=failure")
	for _, job := range []string{"a", "b", "c"} {
		out := r.lines(job) + r.annotations(job)
		if strings.Contains(out, "mac-secret") || strings.Contains(out, "-ran") || !strings.Contains(out, "is not the name of an image") {
			t.Errorf("%s:\n%s", job, out)
		}
	}
}

// TestADockerActionGetsTheFilesOfItsJob gives a Docker action of a job in a
// container the home of the job and its copy of the event, whatever a step
// put in their place in the temp folder, and keeps what one job writes to the
// event from another.
func TestADockerActionGetsTheFilesOfItsJob(t *testing.T) {
	needDocker(t)
	outside := t.TempDir()
	writeFile(t, outside, "secret.txt", "mac-secret\n")
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: linux
    steps:
      - run: |
          echo kept > /github/home/kept.txt
          rm -rf /__w/_temp/_github_home /__w/_temp/_github_workflow
          ln -s `+outside+` /__w/_temp/_github_home
          ln -s `+outside+` /__w/_temp/_github_workflow
      - uses: docker://alpine:3
        with:
          entrypoint: sh
          args: -c "echo home=$(cat /github/home/kept.txt) secret=$(cat /github/home/secret.txt 2>/dev/null); echo written > /github/home/from-action.txt; echo tampered > /github/workflow/event.json"
      - run: echo "a-event=$(cat "$GITHUB_EVENT_PATH")"
  b:
    needs: a
    runs-on: linux
    steps:
      - run: echo "b-event=$(head -c 1 "$GITHUB_EVENT_PATH")"
`)
	h.o.InPlace = false
	h.o.Platforms = map[string]string{"linux": "alpine:3"}
	h.o.Containers = ContainerSettings{Labels: []string{"ions.test=home"}, NoDockerSocket: true, Strict: true, PullMissing: true}
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success b=success")
	out := r.lines("a") + "\n" + r.lines("b")
	for _, want := range []string{"home=kept secret=", "a-event=tampered", "b-event={"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
	check(t, "outside", listFolder(t, outside), "secret.txt")
}

// TestTheVolumesOfAJobAreItsOwn is a job that names a volume of Docker that
// this machine has: with Strict it gets a new one, which goes with it.
func TestTheVolumesOfAJobAreItsOwn(t *testing.T) {
	needDocker(t)
	const volume = "ions-test-volume-of-the-user"
	exec.Command("docker", "volume", "rm", "--force", volume).Run()
	if out, err := exec.Command("docker", "run", "--rm", "--volume", volume+":/d", "alpine:3", "sh", "-c", "echo user-data > /d/f").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "volume", "rm", "--force", volume).Run() })
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container:
      image: alpine:3
      volumes:
        - `+volume+`:/d
      options: --mount type=volume,src=`+volume+`,dst=/m -v `+volume+`:/v
    steps:
      - run: |
          echo "d=[$(cat /d/f 2>/dev/null)] m=[$(cat /m/f 2>/dev/null)] v=[$(cat /v/f 2>/dev/null)]"
          echo job > /d/g
          echo "shared=$(cat /m/g)"
`)
	h.o.InPlace = false
	h.o.Containers = ContainerSettings{Labels: []string{"ions.test=volumes"}, NoDockerSocket: true, Strict: true, PullMissing: true}
	withActions(t, h, nil)
	r := h.run(context.Background())
	if got := r.jobs(); got != "a=success" {
		t.Fatalf("%s\n%s\n%s", got, r.lines("a"), r.annotations("a"))
	}
	if out := r.lines("a"); !strings.Contains(out, "d=[] m=[] v=[]") || !strings.Contains(out, "shared=job") {
		t.Errorf("the log:\n%s", out)
	}
	out, err := exec.Command("docker", "run", "--rm", "--volume", volume+":/d", "alpine:3", "ls", "/d").Output()
	if err != nil || strings.TrimSpace(string(out)) != "f" {
		t.Errorf("the volume of the user holds %q (%v)", out, err)
	}
	left, _ := exec.Command("docker", "volume", "ls", "--quiet", "--filter", "label=ions.test=volumes").Output()
	if strings.TrimSpace(string(left)) != "" {
		t.Errorf("volumes left: %s", left)
	}
}

// TestAContainerJobSeesOnlyItsActions is a job in a container next to an
// action of another repository that this machine keeps.
func TestAContainerJobSeesOnlyItsActions(t *testing.T) {
	needDocker(t)
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    container: alpine:3
    steps:
      - uses: octo/used@v1
      - run: |
          ls /__w/_actions /__w/_actions/octo
          test -e /__w/_actions/octo/private && echo "private=seen" || echo "private=hidden"
          touch /__w/_actions/octo/used/x 2>/dev/null && echo "write=yes" || echo "write=no"
`)
	h.o.InPlace = false
	withActions(t, h, map[string]map[string]string{
		"octo/used": {
			"action.yml": "runs:\n  using: composite\n  steps:\n    - run: cat \"$GITHUB_ACTION_PATH/f.txt\"\n      shell: sh\n",
			"f.txt":      "from-the-action\n",
		},
	})
	writeFile(t, filepath.Join(h.o.Actions.Dir, "actions", "octo", "private", commit), "secret.txt", "private-code\n")
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	out := r.lines("a")
	for _, want := range []string{"from-the-action", "private=hidden", "write=no"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
}

// fakeBox gives a job the shares of a container that mounts the folders, as
// startJobContainer does, without Docker.
func fakeBox(t *testing.T, mounts ...mount) *jobRun {
	t.Helper()
	shares, err := openShares(mounts)
	if err != nil {
		t.Fatal(err)
	}
	j := &jobRun{cont: &containers{job: "fake", mounts: mounts, shares: shares}}
	t.Cleanup(j.closeShares)
	return j
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("links cannot be made here: %v", err)
	}
}

// TestSharedFolders holds the file operations of a job in a container to its
// folders, on every system, without Docker.
func TestSharedFolders(t *testing.T) {
	ws, temp, outside := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, outside, "secret.txt", "secret\n")
	writeFile(t, outside, "keep/important.txt", "keep\n")
	writeFile(t, ws, "in.txt", "in\n")
	home, ro := filepath.Join(temp, "_github_home"), outside+"-ro"
	for _, d := range []string{home, ro} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	j := fakeBox(t, mount{host: ws, box: "/__w/r/r"}, mount{host: temp, box: "/__w/_temp"}, mount{host: home, box: boxHome},
		mount{host: ro, box: "/ro", readOnly: true})
	symlinkOrSkip(t, outside, filepath.Join(ws, "dir-link"))
	symlinkOrSkip(t, filepath.Join(outside, "secret.txt"), filepath.Join(ws, "file-link"))
	symlinkOrSkip(t, "in.txt", filepath.Join(ws, "inner-link"))
	symlinkOrSkip(t, "/__w/r/r/in.txt", filepath.Join(ws, "box-link"))
	symlinkOrSkip(t, filepath.Join(outside, "keep"), filepath.Join(ws, "victim"))

	read := func(p string) (string, error) {
		f, _, err := j.openFileIn(p)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		return string(b), err
	}
	for name, want := range map[string]string{"in.txt": "in\n", "inner-link": "in\n", "box-link": "in\n"} {
		if got, err := read(filepath.Join(ws, name)); got != want || err != nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"file-link", "dir-link/secret.txt"} {
		if got, err := read(filepath.Join(ws, name)); err == nil {
			t.Errorf("%s was read: %q", name, got)
		}
	}
	if _, _, err := j.openFileIn(filepath.Join(outside, "secret.txt")); !errors.Is(err, errOutside) {
		t.Errorf("a file outside: %v", err)
	}

	if err := j.mkdirAllIn(filepath.Join(ws, "dir-link", "made"), 0o755); err == nil {
		t.Error("a folder was made through a link")
	}
	if err := j.writeFileIn(filepath.Join(ws, "dir-link", "planted.txt"), 0o644, strings.NewReader("x")); err == nil {
		t.Error("a file was written through a link to a folder")
	}
	if err := j.writeFileIn(filepath.Join(ws, "file-link"), 0o644, strings.NewReader("replaced")); err != nil {
		t.Errorf("writing in place of a link: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(b) != "secret\n" {
		t.Errorf("the file outside became %q", b)
	}
	if err := j.emptyIn(filepath.Join(ws, "victim")); err != nil {
		t.Errorf("emptyIn: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(ws, "victim")); err != nil || !info.IsDir() {
		t.Errorf("victim is not a folder of the workspace now: %v", err)
	}
	check(t, "outside", listFolder(t, outside), "keep keep/important.txt secret.txt")
	if err := j.mkdirAllIn(filepath.Join(outside, "x"), 0o755); !errors.Is(err, errOutside) {
		t.Errorf("a folder outside: %v", err)
	}
	if err := j.mkdirAllIn(filepath.Join(outside+"-ro", "x"), 0o755); !errors.Is(err, errReadOnly) {
		t.Errorf("a read-only folder: %v", err)
	}

	for in, want := range map[string]string{
		"~/x":              filepath.Join(temp, "_github_home", "x"),
		"/__w/r/r/a/../b":  filepath.Join(ws, "b"),
		"/__w/_temp":       temp,
		"relative/path":    "relative/path",
		"/etc/passwd":      "",
		"/__w/r/rest/side": "",
	} {
		got, ok := j.hostOfBoxPath(in)
		if want == "" {
			if ok {
				t.Errorf("%s: %s", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Errorf("%s: %s, %v; want %s", in, got, ok, want)
		}
	}
	files := j.reachable([]string{filepath.Join(ws, "in.txt"), filepath.Join(ws, "dir-link", "secret.txt"), filepath.Join(outside, "secret.txt")})
	check(t, "reachable", strings.Join(files, " "), filepath.Join(ws, "in.txt"))
}

// TestPathsOfAStandIn is a job whose container stands in for the runner: its
// expressions name the folders as its steps see them, as on GitHub, where
// its steps run on the runner. In a job with a container of its own they
// are those of the runner, as on GitHub.
func TestPathsOfAStandIn(t *testing.T) {
	needDocker(t)
	steps := `
    steps:
      - run: |
          test "${{ github.workspace }}" = "$GITHUB_WORKSPACE" && echo "workspace=same"
          test "${{ runner.temp }}" = "$RUNNER_TEMP" && echo "temp=same"
          test "${{ runner.tool_cache }}" = "$RUNNER_TOOL_CACHE" && echo "tool_cache=same"
          test "${{ github.event_path }}" = "$GITHUB_EVENT_PATH" && echo "event_path=same"
          echo made > "${{ runner.temp }}/f.txt"
      - uses: actions/upload-artifact@v4
        with:
          name: ART
          path: ${{ runner.temp }}/f.txt
      - uses: actions/checkout@v4
        with:
          path: ${{ github.workspace }}/sub
      - run: ls sub/file.txt
`
	dir := t.TempDir()
	history(t, dir)
	h := prepare(t, `on: push
jobs:
  stand-in:
    runs-on: [self-hosted, linux]`+strings.ReplaceAll(steps, "ART", "a")+`
  own:
    runs-on: ubuntu-latest
    container: alpine:3`+strings.ReplaceAll(steps, "ART", "b"))
	h.o.Dir = dir
	h.o.InPlace = false
	h.o.Platforms = map[string]string{"linux": "alpine:3"}
	h.o.Containers.PullMissing = true
	withActions(t, h, nil)
	r := h.run(context.Background())
	if got := r.jobs(); !strings.Contains(got, "stand-in=success") {
		t.Fatalf("%s\n%s\n%s", got, r.lines("stand-in"), r.annotations("stand-in"))
	}
	if out := r.lines("stand-in"); !strings.Contains(out, "workspace=same\ntemp=same\ntool_cache=same") {
		t.Errorf("stand-in:\n%s", out)
	}
	if out := r.lines("own"); strings.Contains(out, "workspace=same") || strings.Contains(out, "temp=same") {
		t.Errorf("own:\n%s", out)
	}
}
