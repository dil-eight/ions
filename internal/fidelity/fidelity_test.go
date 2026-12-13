package fidelity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/runner"
	"github.com/dil-eight/ions/internal/workflow"
)

// TestAgainstGitHub runs every recorded scenario with ions and compares the
// result with what GitHub did.
// downloadedNode is the notice of ions that it downloaded a build of Node.
var downloadedNode = regexp.MustCompile(`^Node v[0-9.]+ (for [^ ]+ )?was downloaded from `)

func TestAgainstGitHub(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no recordings: %v", err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var rec Recording
		if err := json.Unmarshal(data, &rec); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		t.Run(rec.Workflow, func(t *testing.T) {
			t.Parallel()
			compare(t, rec)
		})
	}
}

// systemCopy is the name of a copy of a scenario that onsystems made for
// macOS or Windows.
var systemCopy = regexp.MustCompile(`^fidelity-on-(macos|windows)(-.+)?\.yml$`)

// workFolder is a path in a message, of which only the last name is the
// same on every machine; on Windows its names are parted with backslashes.
var workFolder = regexp.MustCompile(`'[^']*[/\\]([^'/\\]+)'`)

func compare(t *testing.T, rec Recording) {
	// A copy of a scenario for macOS or Windows is compared on that system
	// only, and is otherwise the scenario it was made from.
	name, system := rec.Workflow, ""
	if m := systemCopy.FindStringSubmatch(rec.Workflow); m != nil {
		name, system = "fidelity"+m[2]+".yml", m[1]
		if goos := map[string]string{"macos": "darwin", "windows": "windows"}[system]; runtime.GOOS != goos {
			t.Skipf("a scenario for %s-latest, compared on %s only", system, goos)
		}
	}
	// A scenario that has a copy for this system is compared there with
	// GitHub's runner of this system, not with Linux.
	if mine := map[string]string{"darwin": "macos", "windows": "windows"}[runtime.GOOS]; system == "" && mine != "" {
		copyName := "fidelity-on-" + mine + strings.TrimPrefix(strings.TrimSuffix(name, ".yml"), "fidelity") + ".yml"
		if _, err := os.Stat(filepath.Join("testdata", strings.TrimSuffix(copyName, ".yml")+".json")); err == nil {
			t.Skipf("compared with GitHub's runner of this system in %s", copyName)
		}
	}
	// The containers on macOS and Windows are refused before docker is asked.
	elsewhere := name == "fidelity-containers-elsewhere.yml"
	if elsewhere && runtime.GOOS == "linux" {
		t.Skip("a scenario for GitHub's runners of macOS and Windows")
	}
	if (strings.Contains(rec.Workflow, "docker") || strings.Contains(rec.Workflow, "container") || strings.Contains(rec.Workflow, "services")) && !elsewhere && !linuxContainers() {
		t.Skip("this machine cannot run Linux containers")
	}
	w, err := workflow.Load(filepath.Join(filepath.FromSlash(rec.Dir()), ".github", "workflows", rec.Workflow))
	if err != nil {
		t.Fatal(err)
	}
	// The scenario of the operating systems runs on all three on GitHub, and
	// here only the job of the system this test runs on is compared.
	byOS := name == "fidelity-os.yml" || name == "fidelity-hashfiles-case.yml" || name == "fidelity-containers-elsewhere.yml"
	// Real actions are downloaded from GitHub, which allows few requests
	// without a token.
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		token = os.Getenv("GH_TOKEN")
	}
	if (name == "fidelity-real-actions.yml" || name == "fidelity-more-actions.yml") && token == "" {
		t.Skip("GITHUB_TOKEN or GH_TOKEN is needed to download the actions")
	}
	// The credentials of a container: the token of a run on GitHub is given
	// to ghcr.io, as GitHub gave it, but a token of this machine's user is
	// not sent to a registry. Elsewhere the job that logs in is given a
	// registry of its own, with a password of the test.
	var secrets, registryVars map[string]string
	var only []string
	actor := "ions"
	if name == "fidelity-container-credentials.yml" {
		if os.Getenv("GITHUB_ACTIONS") == "true" && token != "" {
			secrets = map[string]string{"GITHUB_TOKEN": token}
			actor = os.Getenv("GITHUB_ACTOR")
		} else if linuxContainers() {
			images, user, password := ownRegistry(t, "node:20-slim", "nginx:alpine")
			registryVars = map[string]string{"FIDELITY_REGISTRY_IMAGE": images[0], "FIDELITY_REGISTRY_SERVICE_IMAGE": images[1], "FIDELITY_REGISTRY_USER": user}
			secrets = map[string]string{"FIDELITY_REGISTRY_PASSWORD": password}
		}
	}
	// The setup script of Python for macOS installs a system package, which a
	// machine of yours does not allow.
	if name == "fidelity-real-actions.yml" && runtime.GOOS == "darwin" {
		var rest []Job
		for _, job := range rec.Jobs {
			if job.Name != "setup-python" {
				rest = append(rest, job)
				only = append(only, job.Name)
			}
		}
		rec.Jobs = rest
	}
	// A job that is only a Docker action needs Linux containers.
	if name == "fidelity-action-context.yml" && !linuxContainers() {
		var rest []Job
		for _, job := range rec.Jobs {
			if job.Name != "dockerfile-only" && job.Name != "docker-args-input" {
				rest = append(rest, job)
				only = append(only, job.Name)
			}
		}
		rec.Jobs = rest
	}
	if name == "fidelity-cancel-signals.yml" && runtime.GOOS == "windows" {
		t.Skip("Windows has no SIGINT and SIGTERM: ions stops a script with CTRL_BREAK there, which bash does not trap")
	}
	if name == "fidelity-hashfiles-links.yml" && runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows, and the scenario makes them with ln")
	}
	hostLabels := []string{"ubuntu-latest"}
	// The jobs of a copy ask for the runner of this system, which ions
	// answers with this machine; a workflow it calls from GitHub, which is
	// not copied, still asks for ubuntu-latest.
	var hostSuffix string
	if byOS {
		if _, err := exec.LookPath("pwsh"); err != nil && name == "fidelity-os.yml" {
			t.Skip("pwsh is not installed")
		}
		hostLabels = nil
		hostSuffix = "(" + map[string]string{"linux": "ubuntu-latest", "darwin": "macos-latest", "windows": "windows-latest"}[runtime.GOOS] + ")"
		var mine []Job
		for _, job := range rec.Jobs {
			if strings.HasSuffix(job.Name, hostSuffix) {
				mine = append(mine, job)
			}
		}
		rec.Jobs = mine
	}

	var mu sync.Mutex
	jobs := map[string]*Job{} // by key
	var order []string
	invalid := map[string]bool{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// The jobs that hold a concurrency group sleep for a time that covers the
	// wait for a runner on GitHub, which there is none of here; and the jobs
	// of a group meet only when several run at a time.
	var inputs map[string]string
	parallel := 0
	// The run of fidelity-cancel-signals.yml was cancelled once its four
	// jobs and the first of the matrix were running; here they run at once.
	waitingFor := 0
	if name == "fidelity-cancel-signals.yml" {
		parallel, waitingFor = 8, 5
	}
	if name == "fidelity-concurrency.yml" {
		inputs, parallel = map[string]string{"long": "15"}, 32
	}
	// What the repository and its environment hold on GitHub for the scenario
	// of the environments.
	var vars map[string]string
	var environments map[string]runner.Environment
	if registryVars != nil {
		vars = registryVars
	}
	if name == "fidelity-environment.yml" {
		vars = map[string]string{"FIDELITY_WHERE": "repository", "FIDELITY_ONLY_REPOSITORY": "kept"}
		secrets = map[string]string{"FIDELITY_KEY": "repository-key"}
		environments = map[string]runner.Environment{"fidelity": {
			Vars:    map[string]string{"FIDELITY_WHERE": "environment", "FIDELITY_ONLY_ENVIRONMENT": "there"},
			Secrets: map[string]string{"FIDELITY_KEY": "environment-key"},
		}}
	}
	// A pull request: the refs and branches come from the payload, as the
	// pull request on GitHub (number 2, from the branch fidelity-pull-request
	// to main) gave them.
	eventName, ghValues := "workflow_dispatch", map[string]string{"repository": rec.Repo(), "ref": "refs/heads/main", "sha": "0000000000000000000000000000000000000000", "actor": actor}
	// The run has the id of the run on GitHub, which some messages hold.
	if i := strings.LastIndex(rec.Run, "/"); i >= 0 {
		ghValues["run_id"] = rec.Run[i+1:]
	}
	var payload *expr.Object
	if name == "fidelity-pull-request.yml" {
		eventName = "pull_request"
		ghValues = map[string]string{"repository": "dil-eight/ions", "sha": "0000000000000000000000000000000000000000", "actor": actor}
		v, err := expr.ParseJSON(`{"action":"opened","number":2,"pull_request":{"number":2,"head":{"ref":"fidelity-pull-request"},"base":{"ref":"main"}}}`)
		if err != nil {
			t.Fatal(err)
		}
		payload = v.(*expr.Object)
	}
	// The pull request of ions-fidelity (number 1, from the branch
	// fidelity-pull-request-target to main) as GitHub gave it when it was
	// opened. sha is not given: ions takes the commit of the base.
	if name == "fidelity-pull-request-target.yml" {
		eventName = "pull_request_target"
		ghValues = map[string]string{"repository": rec.Repo(), "actor": actor}
		v, err := expr.ParseJSON(`{"action":"opened","number":1,"pull_request":{"number":1,` +
			`"head":{"ref":"fidelity-pull-request-target","sha":"cddfe626c14dd3fdc036f6e7e718b531bdddf818"},` +
			`"base":{"ref":"main","sha":"fa39f69d28eab358f2895c2131b5ca2d86cae3d6"}}}`)
		if err != nil {
			t.Fatal(err)
		}
		payload = v.(*expr.Object)
	}
	store := &action.Store{Dir: t.TempDir(), Token: token}
	if name == "fidelity-artifact-runs.yml" {
		// The artifacts of the run before are real: GitHub is asked for
		// them, with the token the run has on GitHub. The run here has an
		// id of its own, since the scenario asks for the run 1 as one that
		// is not there.
		if token == "" {
			t.Skip("GITHUB_TOKEN or GH_TOKEN is needed to download the artifacts of another run")
		}
		secrets = map[string]string{"GITHUB_TOKEN": token}
		ghValues["run_id"] = "2"
	}
	// The credentials of Docker Hub are an account of yours: the job that
	// logs in with them runs where DOCKERHUB_USERNAME and DOCKERHUB_TOKEN are
	// set, and is left out elsewhere.
	if name == "fidelity-dockerhub-credentials.yml" {
		if user, password := os.Getenv("DOCKERHUB_USERNAME"), os.Getenv("DOCKERHUB_TOKEN"); user != "" && password != "" {
			vars = map[string]string{"DOCKERHUB_USERNAME": user}
			secrets = map[string]string{"DOCKERHUB_TOKEN": password}
		} else {
			var rest []Job
			for _, job := range rec.Jobs {
				if job.Name != "good" {
					rest = append(rest, job)
					only = append(only, job.Name)
				}
			}
			rec.Jobs = rest
		}
	}
	// GitHub gives every run a token, which actions/github-script asks for
	// even when its script does not call the API.
	if name == "fidelity-more-actions.yml" {
		secrets = map[string]string{"GITHUB_TOKEN": "a-token-of-the-test"}
	}
	// GitHub gives every run a token; a scenario of another repository says
	// whether it has one.
	if rec.Repository != "" {
		if secrets == nil {
			secrets = map[string]string{}
		}
		if secrets["GITHUB_TOKEN"] == "" {
			secrets["GITHUB_TOKEN"] = "a-token-of-the-test"
		}
		// PROBE_SECRET is a secret of dil-eight/ions-fidelity, of which the
		// scenarios tell only whether it is there.
		secrets["PROBE_SECRET"] = "a-value-of-the-test"
	}
	conclusion, err := runner.Run(ctx, runner.Options{
		Workflow:     w,
		Payload:      payload,
		Jobs:         only,
		Inputs:       inputs,
		Vars:         vars,
		Environments: environments,
		Parallel:     parallel,
		// The repository itself: the scenarios use its actions and its
		// reusable workflow, after a checkout.
		Dir:        repoDir(t, rec),
		Event:      eventName,
		HostLabels: hostLabels,
		// Caches of earlier runs would answer the keys of these.
		Actions: store,
		// The scenarios hold timeouts of a minute, which is as short as
		// GitHub takes them.
		Minute:  time.Second,
		Secrets: secrets,
		GitHub:  ghValues,
		Emit: func(e event.Event) {
			mu.Lock()
			defer mu.Unlock()
			switch e.Kind {
			case event.JobPlanned:
				if e.Reason == event.ReasonInvalid {
					// GitHub does not make a job it cannot work out: the
					// run fails, and the job is not in it.
					invalid[e.Key] = true
					return
				}
				jobs[e.Key] = &Job{Name: e.Name}
				order = append(order, e.Key)
			case event.JobFinished:
				if invalid[e.Key] {
					return
				}
				jobs[e.Key].Conclusion = e.Conclusion
			case event.StepFinished:
				jobs[e.Key].Steps = append(jobs[e.Key].Steps, Step{Name: e.Name, Conclusion: e.Conclusion})
			case event.Annotation:
				if j := jobs[e.Key]; j != nil {
					a := Annotation{Level: e.Level, Title: e.Title, Message: e.Message, File: e.File,
						StartLine: e.StartLine, EndLine: e.EndLine, StartColumn: e.StartCol, EndColumn: e.EndCol}
					j.Annotations = append(j.Annotations, a)
				}
			case event.Log:
				if name == "fidelity-cancel.yml" && e.Line == Marker+"cancel me" {
					// The run on GitHub was cancelled while this step ran.
					cancel()
				}
				if waitingFor > 0 && (strings.HasSuffix(e.Line, ": cancel me") || e.Line == Marker+"queued 1 ran") {
					if waitingFor--; waitingFor == 0 {
						cancel()
					}
				}
				if strings.HasPrefix(e.Line, Marker) && !e.Debug && e.Group == "" {
					jobs[e.Key].Lines = append(jobs[e.Key].Lines, strings.TrimPrefix(e.Line, Marker))
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Conclusion == "startup_failure" {
		// GitHub rejected the run before it started a job: it has nothing to
		// compare but that ions does not call it a success either.
		if conclusion == event.Success {
			t.Errorf("the run: %s, and on GitHub startup_failure", conclusion)
		}
		return
	}
	if conclusion != rec.Conclusion && !byOS {
		t.Errorf("the run: %s, and on GitHub %s", conclusion, rec.Conclusion)
	}

	// GitHub does not list a job that calls a reusable workflow, only the
	// jobs of that workflow.
	var ours []Job
	for _, key := range order {
		calls := false
		for _, other := range order {
			calls = calls || strings.HasPrefix(other, key+"/")
		}
		if !calls && (!byOS || strings.HasSuffix(jobs[key].Name, hostSuffix)) {
			ours = append(ours, *jobs[key])
		}
	}
	sort.SliceStable(ours, func(a, b int) bool { return ours[a].Name < ours[b].Name })

	names := func(list []Job) string {
		var out []string
		for _, j := range list {
			out = append(out, j.Name)
		}
		return strings.Join(out, " | ")
	}
	if names(ours) != names(rec.Jobs) {
		t.Fatalf("the jobs:\n  %s\non GitHub:\n  %s", names(ours), names(rec.Jobs))
	}
	for i, theirs := range rec.Jobs {
		mine := ours[i]
		if mine.Conclusion != theirs.Conclusion {
			t.Errorf("%s: %s, and on GitHub %s", mine.Name, mine.Conclusion, theirs.Conclusion)
		}
		steps := func(list []Step) string {
			var out []string
			for _, s := range list {
				out = append(out, fmt.Sprintf("%s: %s", s.Conclusion, s.Name))
			}
			return strings.Join(out, "\n    ")
		}
		if steps(mine.Steps) != steps(theirs.Steps) {
			t.Errorf("%s: the steps:\n    %s\n  on GitHub:\n    %s", mine.Name, steps(mine.Steps), steps(theirs.Steps))
		}
		// A hashFiles that fails says why in the words of the machine: GitHub
		// "Fail to hash files under directory", ions what the file system said.
		if rec.Annotations && !(name == "fidelity-hashfiles-links.yml" && strings.HasPrefix(mine.Name, "dangling-")) {
			texts := func(list []Annotation) string {
				var out []string
				for _, a := range list {
					// What GitHub says about its own runners is not ions' to say,
					// and that ions downloaded a Node depends on the machine.
					if downloadedNode.MatchString(a.Message) || strings.HasPrefix(a.Message, "Due to capacity constraints") || strings.HasPrefix(a.Message, "The run was canceled by ") {
						continue
					}
					// The runner waits a time of chance before it tries to
					// log in again.
					a.Message = backOff.ReplaceAllString(a.Message, "back off N seconds")
					// The command of the runner holds names of chance and the
					// folders of its machine.
					a.Message = processArgs.ReplaceAllString(a.Message, "file name 'docker', arguments '...'.")
					// So does the folder of the workspace.
					if slashed := strings.ReplaceAll(a.Message, `\`, "/"); workspaceOf.MatchString(slashed) {
						a.Message = workspaceOf.ReplaceAllString(slashed, "under '<workspace>/$1")
					}
					if strings.HasPrefix(a.Message, "Repository path '") {
						// The folder of a job is elsewhere on every machine.
						a.Message = workFolder.ReplaceAllString(strings.ReplaceAll(a.Message, `\`, "/"), "'$1'")
					}
					out = append(out, fmt.Sprintf("%s [%s] %q %s:%d-%d:%d-%d", a.Level, a.Title, a.Message, a.File, a.StartLine, a.EndLine, a.StartColumn, a.EndColumn))
				}
				sort.Strings(out)
				return strings.Join(out, "\n    ")
			}
			if texts(mine.Annotations) != texts(theirs.Annotations) {
				t.Errorf("%s: the annotations:\n    %s\n  on GitHub:\n    %s", mine.Name, texts(mine.Annotations), texts(theirs.Annotations))
			}
		}
		for n := 0; n < len(mine.Lines) || n < len(theirs.Lines); n++ {
			a, b := "(no line)", "(no line)"
			if n < len(mine.Lines) {
				a = mine.Lines[n]
			}
			if n < len(theirs.Lines) {
				b = theirs.Lines[n]
			}
			if a != b {
				t.Errorf("%s: line %d:\n    %s\n  on GitHub:\n    %s", mine.Name, n+1, a, b)
			}
		}
	}
}

// linuxContainers reports whether Docker is there and runs Linux containers.
// ownRegistry starts a registry of Docker on this machine that takes one
// user, with a password of the test, and puts images there: for the scenario
// of the credentials, one for a container and one that runs as a service. The
// registry and the images are removed when the test ends.
func ownRegistry(t *testing.T, sources ...string) (images []string, user, password string) {
	t.Helper()
	user, password = "ions", "a-value-of-the-test"
	// bcrypt of the password, as htpasswd -B makes it.
	auth := t.TempDir()
	if err := os.WriteFile(filepath.Join(auth, "htpasswd"), []byte(user+":$2a$10$O7wVlQmogr/99wwr1.NQue6WGxzTsyEFfLWv6ChQhCWZn1uWQQ7ha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	docker := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", args...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	id := docker("", "run", "--detach", "--rm", "--publish", "127.0.0.1::5000", "--volume", auth+":/auth:ro",
		"--env", "REGISTRY_AUTH=htpasswd", "--env", "REGISTRY_AUTH_HTPASSWD_REALM=ions", "--env", "REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd",
		"registry:2")
	t.Cleanup(func() { exec.Command("docker", "rm", "--force", id).Run() })
	port := docker("", "port", id, "5000")
	host := strings.Replace(port[strings.LastIndex(port, "\n")+1:], "0.0.0.0", "127.0.0.1", 1)
	for i, source := range sources {
		image := fmt.Sprintf("%s/ions-fidelity-%d:latest", host, i)
		docker("", "pull", source)
		docker("", "tag", source, image)
		t.Cleanup(func() { exec.Command("docker", "rmi", "--force", image).Run() })
		images = append(images, image)
	}
	// The registry takes requests a moment after it starts.
	var err error
	for range 50 {
		login := exec.Command("docker", "login", "--username", user, "--password-stdin", host)
		login.Stdin = strings.NewReader(password)
		if err = login.Run(); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("docker login %s: %v", host, err)
	}
	for _, image := range images {
		docker("", "push", "--quiet", image)
	}
	docker("", "logout", host)
	// ions pulls them from the registry, not from here.
	for _, image := range images {
		docker("", "rmi", image)
	}
	return images, user, password
}

var (
	backOff     = regexp.MustCompile(`back off [0-9.]+ seconds`)
	processArgs = regexp.MustCompile(`file name '[^']*', arguments '.*'\.$`)
	workspaceOf = regexp.MustCompile(`under '[^']*?/(\.github/)`)
)

func linuxContainers() bool {
	out, err := exec.Command("docker", "version", "--format", "{{.Server.Os}}").Output()
	return err == nil && strings.TrimSpace(string(out)) == "linux"
}

// repoDir is the folder of the repository of a recording. The folder of
// another repository is a part of this one, so a checkout would find no
// repository of its own there: it is copied into one, with one commit.
func repoDir(t *testing.T, rec Recording) string {
	t.Helper()
	dir := filepath.FromSlash(rec.Dir())
	if rec.Repository == "" {
		return dir
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	copied := t.TempDir()
	if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "the files of " + rec.Repository}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
		cmd.Dir = copied
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return copied
}
