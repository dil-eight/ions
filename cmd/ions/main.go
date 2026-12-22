// Command ions runs GitHub Actions workflows on this machine.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/runner"
	"github.com/dil-eight/ions/internal/workflow"
)

// Exit codes.
const (
	exitSuccess    = 0
	exitFailure    = 1
	exitUsage      = 2 // wrong arguments, or a workflow file that is not valid
	exitIncomplete = 3 // nothing failed, but some jobs are not supported
	exitNotStarted = 4 // the event does not start the workflow
	exitCancelled  = 130
)

const usage = `ions runs GitHub Actions workflows on this machine.

Usage:
  ions run  <workflow file> [flags]   run the workflow
  ions plan <workflow file> [flags]   say which jobs would run, and why not the others
  ions version

Flags:
  --dir DIR              the folder of the repository (default: the current folder)
  --in-place             run the steps in that folder itself. Without it every job
                         gets an empty folder of its own, as on GitHub, which a
                         checkout step fills from the repository
  --event NAME           the event that starts the run (default: the only event of the
                         workflow, or push)
  --event-file FILE      the payload of the event, as JSON: github.event
  --changed PATH         a file the event changed, for the paths filters of on; may be
                         repeated. Without it git is asked, with the commits the
                         payload names
  --always               run the workflow also when the event would not start it on
                         GitHub: another event than those of on, or a branch, a tag,
                         a type or files that its filters leave out
  --job ID               run this job and the jobs it needs; may be repeated
  --input NAME=VALUE     an input of workflow_dispatch; may be repeated
  --secret NAME[=VALUE]  a secret; without a value it is read from the environment
                         variable of that name; may be repeated
  --secrets-file FILE    secrets as a JSON object
  --var NAME=VALUE       a configuration variable (vars); may be repeated
  --vars-file FILE       variables as a JSON object
  --environments-file FILE
                         what the environments of the repository hold, as a JSON
                         object by name: {"production": {"secrets": {...}, "vars": {...}}}.
                         A job that names an environment reads these over the
                         secrets and variables of the run
  --github KEY=VALUE     a value of the github context, such as repository, ref, sha,
                         actor, head_ref, base_ref; may be repeated
  --host-labels A,B      runner labels this machine answers to besides its own
  --no-host              run no job on this machine itself: it answers to no label of
                         its own, only to those of --host-labels, and the other jobs
                         run only in a container, their own or one of --platform
  --platform LABEL=IMAGE run the jobs whose runs-on has this label in a Linux
                         container of this image, as if the job had it as its
                         container; may be repeated
  --container-label KEY=VALUE
                         put this label on every container and network ions
                         starts; may be repeated
  --container-cpus N     at most this many CPUs for each container
  --container-memory SIZE
                         at most this much memory for each container, as
                         docker's --memory takes it
  --no-docker-socket     do not mount the socket of Docker into containers
  --strict-containers    refuse a container: or service that asks for --privileged,
                         added capabilities, devices, security options, the
                         namespaces of this machine or its folders as volumes
  --pull always|missing  when to pull the image of a container: always, as GitHub's
                         runner does (default), or only when this machine does not
                         have it, which asks no registry for an image it has
  --parallel N           how many jobs may run at the same time (default 1)
  --events text|json     how the run is reported (default text); json writes one event
                         per line, described in docs/events.md
  --temp DIR             keep the files of the run in this folder
  --artifacts DIR        keep the artifacts of the run in this folder, in a folder
                         named by the id of the run with one folder for every
                         artifact. The run gets the next number that is free there
                         (or --github run_id=ID), and download-artifact with
                         run-id finds the artifacts of the earlier runs in it
  --cache DIR            where downloaded actions and Node are kept between runs
                         (default: the user cache folder, in ions)
  --offline              use only what the cache has: download no action and no Node
  --api-url URL          the API of GitHub that actions are downloaded from, for
                         GitHub Enterprise Server: https://HOST/api/v3
  --node PATH            run JavaScript actions with this Node, whatever version they ask for

Actions from GitHub are downloaded with the token in GITHUB_TOKEN or GH_TOKEN, if
there is one; it is sent to api.github.com, or the address of --api-url, and
nowhere else: the steps of the jobs do not get it.

Exit codes:
  0  success       1  failure       2  wrong usage or an invalid workflow file
  3  incomplete: nothing failed, but some jobs are not supported by ions
  4  not started: the event does not start the workflow, see --always
  130  cancelled
`

func main() {
	os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr))
}

// list is a flag that may be given several times.
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func cli(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "run", "plan":
		return runOrPlan(args[0], args[1:], stdout, stderr)
	case "version", "--version":
		fmt.Fprintln(stdout, "ions "+version())
		return exitSuccess
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return exitSuccess
	}
	fmt.Fprintf(stderr, "ions: unknown command '%s'\n\n%s", args[0], usage)
	return exitUsage
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// tokenFromEnv gives the token for downloading actions, or "".
func tokenFromEnv() string {
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	return ""
}

// withoutToken gives an environment without the variables tokenFromEnv
// reads.
func withoutToken(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, "GITHUB_TOKEN") || strings.EqualFold(name, "GH_TOKEN") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// defaultCache is the folder that keeps actions and Node between runs.
func defaultCache() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "ions")
}

func runOrPlan(command string, args []string, stdout, stderr io.Writer) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "ions: "+format+"\n", a...)
		return exitUsage
	}

	fs := flag.NewFlagSet("ions "+command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		dir              = fs.String("dir", ".", "")
		inPlace          = fs.Bool("in-place", false, "")
		eventName        = fs.String("event", "", "")
		eventFile        = fs.String("event-file", "", "")
		secretsFile      = fs.String("secrets-file", "", "")
		varsFile         = fs.String("vars-file", "", "")
		environmentsFile = fs.String("environments-file", "", "")
		hostLabels       = fs.String("host-labels", "", "")
		parallel         = fs.Int("parallel", 1, "")
		events           = fs.String("events", "text", "")
		temp             = fs.String("temp", "", "")
		cache            = fs.String("cache", "", "")
		offline          = fs.Bool("offline", false, "")
		always           = fs.Bool("always", false, "")
		artifacts        = fs.String("artifacts", "", "")
		node             = fs.String("node", "", "")
		apiURL           = fs.String("api-url", "", "")
		cpus             = fs.String("container-cpus", "", "")
		memory           = fs.String("container-memory", "", "")
		noDockerSocket   = fs.Bool("no-docker-socket", false, "")
		noHost           = fs.Bool("no-host", false, "")
		strict           = fs.Bool("strict-containers", false, "")
		pull             = fs.String("pull", "always", "")

		jobs, inputs, secrets, vars, github, changed, platforms, labels list
	)
	fs.Var(&platforms, "platform", "")
	fs.Var(&labels, "container-label", "")
	fs.Var(&jobs, "job", "")
	fs.Var(&inputs, "input", "")
	fs.Var(&changed, "changed", "")
	fs.Var(&secrets, "secret", "")
	fs.Var(&vars, "var", "")
	fs.Var(&github, "github", "")

	// The file may stand before, between or after the flags.
	var files []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stdout, usage)
				return exitSuccess
			}
			return fail("%v", err)
		}
		args = fs.Args()
		if len(args) > 0 {
			files = append(files, args[0])
			args = args[1:]
		}
	}
	if len(files) != 1 {
		return fail("give one workflow file, for example: ions %s .github/workflows/ci.yml", command)
	}

	o := runner.Options{
		// The token in the environment is for downloading actions: a step
		// gets none, as on GitHub, where a token reaches a step only
		// through secrets or github.token.
		Env:       withoutToken(os.Environ()),
		Dir:       *dir,
		InPlace:   *inPlace,
		Event:     *eventName,
		Always:    *always,
		Artifacts: *artifacts,
		Jobs:      jobs,
		Parallel:  *parallel,
		TempDir:   *temp,
		Inputs:    map[string]string{},
		Secrets:   map[string]string{},
		Vars:      map[string]string{},
		GitHub:    map[string]string{},
	}
	if *cache != "" || *offline || *node != "" || *apiURL != "" || tokenFromEnv() != "" {
		store := &action.Store{Dir: *cache, Offline: *offline, NodeBinary: *node, APIURL: *apiURL, Token: tokenFromEnv()}
		if store.Dir == "" {
			store.Dir = defaultCache()
		}
		o.Actions = store
	}
	for _, label := range strings.Split(*hostLabels, ",") {
		if label = strings.TrimSpace(label); label != "" {
			o.HostLabels = append(o.HostLabels, label)
		}
	}
	for _, pair := range platforms {
		label, image, ok := strings.Cut(pair, "=")
		label, image = strings.ToLower(strings.TrimSpace(label)), strings.TrimSpace(image)
		if !ok || label == "" || image == "" {
			return fail("--platform must be LABEL=IMAGE, and it is '%s'", pair)
		}
		if o.Platforms == nil {
			o.Platforms = map[string]string{}
		}
		o.Platforms[label] = image
	}
	for _, label := range labels {
		if strings.TrimSpace(label) == "" || strings.HasPrefix(label, "=") {
			return fail("--container-label must be KEY=VALUE or KEY, and it is '%s'", label)
		}
	}
	o.NoHost = *noHost
	o.Containers = runner.ContainerSettings{Labels: labels, CPUs: *cpus, Memory: *memory, NoDockerSocket: *noDockerSocket, Strict: *strict}
	switch *pull {
	case "always":
	case "missing":
		o.Containers.PullMissing = true
	default:
		return fail("--pull must be always or missing, and it is '%s'", *pull)
	}
	switch *events {
	case "text":
		o.Emit = event.Text(stdout)
		if command == "plan" {
			o.Emit = event.PlanText(stdout)
		}
	case "json":
		o.Emit = event.JSONLines(stdout)
	default:
		return fail("--events must be text or json, and it is '%s'", *events)
	}

	// Files first, so that a single flag can replace a value of a file.
	for _, source := range []struct {
		file string
		into map[string]string
	}{{*secretsFile, o.Secrets}, {*varsFile, o.Vars}} {
		if source.file == "" {
			continue
		}
		object, err := readObject(source.file)
		if err != nil {
			return fail("%v", err)
		}
		for _, name := range object.Keys() {
			v, _ := object.Get(name)
			source.into[name] = expr.ToString(v)
		}
	}
	for _, pairs := range []struct {
		flag    string
		values  list
		into    map[string]string
		fromEnv bool
	}{
		{"--input", inputs, o.Inputs, false},
		{"--secret", secrets, o.Secrets, true},
		{"--var", vars, o.Vars, false},
		{"--github", github, o.GitHub, false},
	} {
		for _, pair := range pairs.values {
			name, value, ok := strings.Cut(pair, "=")
			if !ok && pairs.fromEnv {
				value, ok = os.LookupEnv(name)
				if !ok {
					return fail("%s %s: there is no environment variable of that name", pairs.flag, name)
				}
			}
			if !ok || name == "" {
				return fail("%s must be NAME=VALUE, and it is '%s'", pairs.flag, pair)
			}
			pairs.into[name] = value
		}
	}
	if *environmentsFile != "" {
		object, err := readObject(*environmentsFile)
		if err != nil {
			return fail("%v", err)
		}
		o.Environments = map[string]runner.Environment{}
		for _, name := range object.Keys() {
			v, _ := object.Get(name)
			held, ok := v.(*expr.Object)
			if !ok {
				return fail("%s: the environment '%s' must be an object with secrets and vars", *environmentsFile, name)
			}
			env := runner.Environment{Secrets: map[string]string{}, Vars: map[string]string{}}
			for _, key := range held.Keys() {
				into := map[string]map[string]string{"secrets": env.Secrets, "vars": env.Vars}[key]
				values, _ := held.Get(key)
				object, ok := values.(*expr.Object)
				if into == nil || !ok {
					return fail("%s: the environment '%s' may hold secrets and vars, each an object, and it holds '%s'", *environmentsFile, name, key)
				}
				for _, k := range object.Keys() {
					value, _ := object.Get(k)
					into[k] = expr.ToString(value)
				}
			}
			o.Environments[name] = env
		}
	}
	if len(changed) > 0 {
		o.Changed = changed
	}
	if *eventFile != "" {
		payload, err := readObject(*eventFile)
		if err != nil {
			return fail("%v", err)
		}
		o.Payload = payload
	}

	w, err := workflow.Load(files[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	o.Workflow = w

	if command == "plan" {
		if err := runner.Plan(o); err != nil {
			return fail("%v", err)
		}
		return exitSuccess
	}

	// The first interrupt cancels the run the way GitHub cancels one; the
	// second stops what still runs.
	soft, cancelSoft := context.WithCancel(context.Background())
	hard, cancelHard := context.WithCancel(context.Background())
	defer cancelSoft()
	defer cancelHard()
	o.Hard = hard
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	go func() {
		<-signals
		fmt.Fprintln(stderr, "ions: cancelling the run; interrupt again to stop at once")
		cancelSoft()
		<-signals
		cancelHard()
	}()

	conclusion, err := runner.Run(soft, o)
	if err != nil {
		return fail("%v", err)
	}
	switch conclusion {
	case event.Success:
		return exitSuccess
	case event.Incomplete:
		return exitIncomplete
	case event.NotStarted:
		return exitNotStarted
	case event.Cancelled:
		return exitCancelled
	}
	return exitFailure
}

// readObject reads a file that holds one JSON object.
func readObject(file string) (*expr.Object, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	value, err := expr.ParseJSON(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	object, ok := value.(*expr.Object)
	if !ok {
		return nil, fmt.Errorf("%s: a JSON object was expected", file)
	}
	return object, nil
}
