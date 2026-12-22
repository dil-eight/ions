package runner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/host"
)

// dockerProblem says why this machine cannot run a container, or gives "".
// It asks Docker once in a run.
func (r *run) dockerProblem() string {
	r.dockerOnce.Do(func() {
		path, err := exec.LookPath("docker")
		if err != nil {
			r.dockerMsg = "docker is not installed, or not on PATH."
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, path, "version", "--format", "{{.Server.Os}} {{.Server.Arch}}").Output()
		osName, arch, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		out = []byte(osName)
		r.dockerArch = arch
		switch {
		case err != nil:
			r.dockerMsg = "docker does not answer; is it running?"
		case strings.TrimSpace(string(out)) != "linux":
			r.dockerMsg = "docker runs " + strings.TrimSpace(string(out)) + " containers, and Linux ones are needed."
		}
	})
	return r.dockerMsg
}

// pull is the step that fetches the image of an action before the first step.
func (s *stepRun) pull() (string, *int) {
	j, in := s.j, s.j.in
	r := in.r
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}
	if msg := r.dockerProblem(); msg != "" {
		return fail("Docker is needed for this step: %s", msg)
	}
	image := strings.TrimPrefix(s.act.loaded.action.Runs.Image, "docker://")
	if strings.HasPrefix(image, "-") {
		return fail("%v", notAnImage(image))
	}
	if r.o.Containers.PullMissing && r.imageHere(in.soft, image) {
		s.output("Docker pull " + image + " skipped: the image is on this machine (--pull=missing)")
		return event.Success, nil
	}
	code, err := host.Exec{
		Program:        "docker",
		Args:           []string{"pull", image},
		Dir:            j.workspace,
		Env:            r.o.Env,
		Output:         s.output,
		InterruptGrace: r.o.interruptGrace,
		TerminateGrace: r.o.terminateGrace,
	}.Run(in.soft)
	switch {
	case err != nil:
		return fail("%v", err)
	case code != 0:
		return fail("Docker pull failed with exit code %d.", code)
	}
	return event.Success, nil
}

// executeDocker runs an action that runs in a container, or a step that
// uses docker://image. The folders the action reads and writes are mounted
// where GitHub mounts them, under /github.
func (s *stepRun) executeDocker(la *loaded, inputs, env *expr.Object) (string, *int) {
	j, in := s.j, s.j.in
	r := in.r
	runs := la.action.Runs
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}
	// On a runner of macOS or Windows GitHub has no container for it.
	if runnerSystem(in.runsOn) != "" {
		return fail("Value cannot be null. (Parameter 'container')")
	}
	if msg := r.dockerProblem(); msg != "" {
		return fail("Docker is needed for this step: %s", msg)
	}

	var entrypoint string
	switch s.phase {
	case phasePre:
		entrypoint = runs.PreEntrypoint
	case phasePost:
		entrypoint = runs.PostEntrypoint
	default:
		entrypoint = runs.Entrypoint
	}

	// What the action asks of the container: its args and env, which read
	// the inputs.
	named := copyObject(s.ctx.Named)
	named.Set("inputs", inputs)
	actx := &expr.Context{Named: named, Status: s.ctx.Status, Workspace: j.workspace, Open: j.openForHash}
	var args []string
	extra := s.actionEnv(la, inputs)
	if la.ref.Kind == action.Docker {
		v, _ := inputs.Get("entrypoint")
		entrypoint = expr.ToString(v)
		v, _ = inputs.Get("args")
		args = splitArgs(expr.ToString(v))
	} else {
		for _, node := range runs.Args {
			text, err := node.Text(actx)
			if err != nil {
				return fail("The args of the action: %v", err)
			}
			args = append(args, text)
		}
		// An action that has no args of its own takes those the step gives,
		// declared or not, as GitHub does; so for the entrypoint.
		if len(runs.Args) == 0 {
			if v, ok := inputs.Get("args"); ok {
				args = splitArgs(expr.ToString(v))
			}
		}
		if entrypoint == "" {
			if v, ok := inputs.Get("entrypoint"); ok {
				entrypoint = expr.ToString(v)
			}
		}
		if runs.Env != nil {
			v, err := runs.Env.Eval(actx)
			if err != nil {
				return fail("The env of the action: %v", err)
			}
			if obj, ok := v.(*expr.Object); ok {
				for _, name := range obj.Keys() {
					value, _ := obj.Get(name)
					extra = append(extra, [2]string{name, expr.ToString(value)})
				}
			}
		}
	}

	image, err := s.dockerImage(la)
	if err == nil && strings.HasPrefix(image, "-") {
		err = notAnImage(image)
	}
	if err != nil {
		return fail("%v", err)
	}

	own := map[string]bool{}
	for _, name := range env.Keys() {
		own[strings.ToUpper(name)] = true
	}
	for _, kv := range extra {
		own[strings.ToUpper(kv[0])] = true
	}

	s.ownImage = true
	return s.supervise(env, extra, func(ctx context.Context, penv []string) (int, error) {
		home := filepath.Join(j.temp, "_github_home")
		if err := os.MkdirAll(home, 0o700); err != nil {
			return -1, err
		}
		toolCache := j.toolCache

		var eventPath string
		for _, kv := range penv {
			if name, value, _ := strings.Cut(kv, "="); name == "GITHUB_EVENT_PATH" {
				eventPath = value
			}
		}
		remap := map[string]string{
			"GITHUB_WORKSPACE":     "/github/workspace",
			"GITHUB_EVENT_PATH":    "/github/workflow/event.json",
			"RUNNER_TEMP":          "/github/runner_temp",
			"RUNNER_TOOL_CACHE":    "/opt/hostedtoolcache",
			"AGENT_TOOLSDIRECTORY": "/opt/hostedtoolcache",
			"GITHUB_ENV":           "/github/file_commands/" + filepath.Base(envValue(penv, "GITHUB_ENV")),
			"GITHUB_OUTPUT":        "/github/file_commands/" + filepath.Base(envValue(penv, "GITHUB_OUTPUT")),
			"GITHUB_PATH":          "/github/file_commands/" + filepath.Base(envValue(penv, "GITHUB_PATH")),
			"GITHUB_STEP_SUMMARY":  "/github/file_commands/" + filepath.Base(envValue(penv, "GITHUB_STEP_SUMMARY")),
			"GITHUB_STATE":         "/github/file_commands/" + filepath.Base(envValue(penv, "GITHUB_STATE")),
			"HOME":                 "/github/home",
		}

		// The environment goes in a file, where a secret is not in the list
		// of processes. A value of several lines cannot be in it: Docker
		// takes that one from its own environment.
		var file strings.Builder
		var args2 []string
		dockerEnv := append([]string{}, r.o.Env...)
		sent := map[string]bool{}
		send := func(name, value string) {
			if sent[name] {
				return
			}
			sent[name] = true
			if strings.ContainsAny(value, "\r\n") {
				args2 = append(args2, "--env", name)
				dockerEnv = append(dockerEnv, name+"="+value)
				return
			}
			file.WriteString(name + "=" + value + "\n")
		}
		send("HOME", remap["HOME"])
		for _, kv := range penv {
			name, value, _ := strings.Cut(kv, "=")
			if mapped, ok := remap[name]; ok {
				value = mapped
			} else if !passesToContainer(name, own) {
				continue
			}
			send(name, value)
		}
		// Not in the folder of the runner files, which containers see.
		envFile := filepath.Join(j.private, fmt.Sprintf("docker_env_%d", s.uid))
		if err := os.WriteFile(envFile, []byte(file.String()), 0o600); err != nil {
			return -1, err
		}

		name := "ions_" + randomHex(8)
		cmdArgs := []string{"run", "--name", name, "--rm", "--label", "ions", "--workdir", "/github/workspace",
			"--env-file", envFile,
			"--volume", j.workspace + ":/github/workspace",
			"--volume", j.files + ":/github/file_commands",
			"--volume", j.temp + ":/github/runner_temp",
			"--volume", home + ":/github/home",
			"--volume", toolCache + ":/opt/hostedtoolcache",
		}
		if eventPath != "" {
			cmdArgs = append(cmdArgs, "--volume", eventPath+":/github/workflow/event.json")
		}
		if socket := r.o.Containers.dockerSocket(); socket != "" {
			cmdArgs = append(cmdArgs, "--volume", socket+":/var/run/docker.sock")
		}
		cmdArgs = append(cmdArgs, r.o.Containers.args()...)
		if j.cont != nil && j.cont.network != "" {
			// As the runner does, so that the action reaches the services by
			// their names.
			cmdArgs = append(cmdArgs, "--network", j.cont.network)
		}
		cmdArgs = append(cmdArgs, args2...)
		if entrypoint != "" {
			cmdArgs = append(cmdArgs, "--entrypoint", entrypoint)
		}
		cmdArgs = append(cmdArgs, image)
		cmdArgs = append(cmdArgs, args...)

		// A container outlives the program that started it when that is
		// killed, so make sure it is gone.
		defer exec.Command("docker", "rm", "--force", name).Run()
		return host.Exec{
			Program:        "docker",
			Args:           cmdArgs,
			Dir:            j.workspace,
			Env:            dockerEnv,
			Output:         s.output,
			InterruptGrace: r.o.interruptGrace,
			TerminateGrace: r.o.terminateGrace,
		}.Run(ctx)
	}, "")
}

// passesToContainer says whether a variable of the process of a step reaches
// the container: those the runner sets for actions, and those the workflow
// and the action set. The rest of this machine's environment does not.
func passesToContainer(name string, own map[string]bool) bool {
	upper := strings.ToUpper(name)
	for _, prefix := range []string{"GITHUB_", "RUNNER_", "INPUT_", "STATE_", "ACTIONS_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return upper == "CI" || own[upper]
}

func envValue(env []string, name string) string {
	for _, kv := range env {
		if n, v, _ := strings.Cut(kv, "="); n == name {
			return v
		}
	}
	return ""
}

// dockerImage gives the image a container action runs: the one it names, or
// one built from the Dockerfile in its folder, once for the step.
func (s *stepRun) dockerImage(la *loaded) (string, error) {
	image := la.action.Runs.Image
	if strings.HasPrefix(image, "docker://") {
		return strings.TrimPrefix(image, "docker://"), nil
	}
	act := s.act
	if act != nil && act.image != "" {
		return act.image, nil
	}
	if tag := s.j.images[la.dir]; tag != "" {
		return tag, nil
	}
	dockerfile := filepath.Join(la.dir, filepath.FromSlash(image))
	notFound := fmt.Errorf("Can't find the Dockerfile '%s' of the action.", s.j.seenPath(dockerfile))
	sum := sha256.Sum256([]byte(la.dir))
	tag := "ions-action-" + hex.EncodeToString(sum[:6]) + ":latest"
	j, in := s.j, s.j.in
	context := filepath.Dir(dockerfile)
	if j.shares() != nil {
		// Docker gets a copy of the folder, made through an os.Root of the
		// workspace for a local action, which the container changes too, or
		// of the repository of an action from GitHub, so that neither a
		// link nor a path with .. gives it a folder of this machine to build
		// from.
		root, rel, done, err := j.buildRoot(la, context)
		if err != nil {
			return "", notFound
		}
		defer done()
		copied, err := os.MkdirTemp(j.private, "build-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(copied)
		if err := copyRooted(root, rel, copied); err != nil {
			return "", err
		}
		context, dockerfile = copied, filepath.Join(copied, filepath.Base(dockerfile))
		if info, err := os.Lstat(dockerfile); err != nil || !info.Mode().IsRegular() {
			return "", notFound
		}
	} else if info, err := os.Stat(dockerfile); err != nil || info.IsDir() {
		return "", notFound
	}
	code, err := host.Exec{
		Program:        "docker",
		Args:           []string{"build", "--tag", tag, "--label", "ions", "--file", dockerfile, context},
		Dir:            j.workspace,
		Env:            in.r.o.Env,
		Output:         s.output,
		InterruptGrace: in.r.o.interruptGrace,
		TerminateGrace: in.r.o.terminateGrace,
	}.Run(in.soft)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("Docker build failed with exit code %d.", code)
	}
	if act != nil {
		act.image = tag
	}
	if s.phase == phaseBuild {
		// The image the Build step made is the one of every step of the job
		// that uses the action.
		s.j.images[la.dir] = tag
	}
	return tag, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// splitArgs cuts the args of a docker:// step into words the way GitHub's
// runner does, which is the way .NET reads a command line: a space ends a
// word, a double quote groups, a backslash before a double quote escapes
// it, and nothing else is special. A single quote is a character.
func splitArgs(s string) []string {
	var words []string
	var cur strings.Builder
	inWord, inQuote := false, false
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == '\\':
			n := 0
			for i+n < len(runes) && runes[i+n] == '\\' {
				n++
			}
			inWord = true
			if i+n < len(runes) && runes[i+n] == '"' {
				cur.WriteString(strings.Repeat("\\", n/2))
				if n%2 == 1 {
					cur.WriteRune('"')
					i += n
				} else {
					i += n - 1
				}
			} else {
				cur.WriteString(strings.Repeat("\\", n))
				i += n - 1
			}
		case c == '"':
			inQuote, inWord = !inQuote, true
		case !inQuote && (c == ' ' || c == '\t' || c == '\n' || c == '\r'):
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words
}
