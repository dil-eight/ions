package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/host"
	"github.com/dil-eight/ions/internal/workflow"
)

// Where the folders of a job are inside the container it runs in. They are the
// places GitHub's runner uses, so that a script sees the same paths.
const (
	boxTemp      = "/__w/_temp"
	boxFiles     = "/__w/_files"
	boxActions   = "/__w/_actions"
	boxNode      = "/__e"
	boxToolCache = "/__t"
	boxHome      = "/github/home"
	boxEvent     = "/github/workflow/event.json"
)

// healthTimeout is how long a service has to become healthy.
const healthTimeout = 5 * time.Minute

// mount is a folder of this machine that a container sees at another path.
type mount struct {
	host, box string
	readOnly  bool
}

// containers are the containers of a job: the one its steps run in, if it
// has one, and the services beside it, on a network of their own.
type containers struct {
	network string
	// job is the name of the container the steps run in, "" for a job that
	// runs on this machine or whose container did not start.
	job string
	// path is the PATH of that container.
	path   string
	mounts []mount
	// aliases are folders of this machine that toBox gives the path of in
	// the container, though they are not mounted: the actions a job uses
	// are put in the folder that is mounted where they are (see
	// exposeAction).
	aliases []mount
	// shares are the folders of the mounts, which ions reads and writes
	// for the job only through them (see shared.go).
	shares  []*share
	started []string
	// volumes are the named volumes the job made, which go with its
	// containers.
	volumes []string
	// pulled are the images already pulled.
	pulled map[string]bool
	// musl says whether the container of the job is Alpine, whose C library
	// needs a Node of its own; nil until it has been looked at.
	musl *bool
}

// toBox gives the path inside the container of a path on this machine. A path
// outside the folders the container sees is given back as it is.
func (c *containers) toBox(path string) string {
	if c == nil || path == "" {
		return path
	}
	clean := filepath.Clean(path)
	all := append(append([]mount{}, c.mounts...), c.aliases...)
	best := -1
	for i, m := range all {
		h := filepath.Clean(m.host)
		if clean == h || strings.HasPrefix(clean, h+string(filepath.Separator)) {
			if best < 0 || len(h) > len(filepath.Clean(all[best].host)) {
				best = i
			}
		}
	}
	if best < 0 {
		return path
	}
	m := all[best]
	rest := strings.TrimPrefix(clean, filepath.Clean(m.host))
	return m.box + filepath.ToSlash(rest)
}

// inBox gives the container the steps run in, or nil.
func (j *jobRun) inBox() *containers {
	if j.cont != nil && j.cont.job != "" {
		return j.cont
	}
	return nil
}

// wantsContainers says whether the job has a container or services.
func (j *jobRun) wantsContainers() bool {
	return j.contSpec != nil || len(j.svcSpecs) > 0
}

// evalSpecs works out the container and the services of the job. As on
// GitHub, one whose image comes out empty is left out: a job whose container
// has no image runs on this machine, and a service with none is not started.
// Credentials that come out empty make the template not valid.
func (j *jobRun) evalSpecs() error {
	job := j.in.js.job
	ctx := &expr.Context{Named: j.named, Workspace: j.workspace, Open: j.openForHash}
	at := func(err error) string {
		if empty, ok := err.(emptyValue); ok {
			return fmt.Sprintf("%s (Line: %d, Col: %d): %v", j.in.r.workflowFile(), empty.at.Line, empty.at.Column, err)
		}
		return err.Error()
	}
	if job.Container != nil {
		spec, err := evalSpec(job.Container, ctx, "")
		if _, ok := err.(emptyValue); ok {
			return fmt.Errorf("%s", at(err))
		}
		if err != nil {
			return fmt.Errorf("container: %v", err)
		}
		j.contSpec = spec
	}
	for _, svc := range job.Services {
		spec, err := evalSpec(svc.Spec, ctx, svc.ID)
		if _, ok := err.(emptyValue); ok {
			return fmt.Errorf("%s", at(err))
		}
		if err != nil {
			return fmt.Errorf("services.%s: %v", svc.ID, err)
		}
		if spec != nil {
			j.svcSpecs = append(j.svcSpecs, spec)
		}
	}
	return nil
}

// emptyValue is the error of credentials that come out empty, with where
// they are written.
type emptyValue struct{ at *workflow.Node }

func (e emptyValue) Error() string { return "Unexpected value ''" }

// containerSpec is a container: key once its expressions are worked out.
type containerSpec struct {
	id             string
	image          string
	user, password string
	env            [][2]string
	ports, volumes []string
	options        string
	// args are the options split as docker gets them, once the named
	// volumes in them are given the names of the job's own; nil before.
	args []string
}

// evalSpec works out the expressions of a container: key or of a service.
func evalSpec(node *workflow.Node, ctx *expr.Context, id string) (*containerSpec, error) {
	v, err := node.Eval(ctx)
	if err != nil {
		return nil, err
	}
	spec := &containerSpec{id: id}
	list := func(v expr.Value) []string {
		var out []string
		if arr, ok := v.(*expr.Array); ok {
			for _, item := range arr.Items {
				out = append(out, expr.ToString(item))
			}
		}
		return out
	}
	switch v := v.(type) {
	case *expr.Object:
		for _, key := range v.Keys() {
			value, _ := v.Get(key)
			switch key {
			case "image":
				spec.image = expr.ToString(value)
			case "options":
				spec.options = expr.ToString(value)
			case "ports":
				spec.ports = list(value)
			case "volumes":
				spec.volumes = list(value)
			case "env":
				if obj, ok := value.(*expr.Object); ok {
					for _, name := range obj.Keys() {
						item, _ := obj.Get(name)
						spec.env = append(spec.env, [2]string{name, expr.ToString(item)})
					}
				}
			case "credentials":
				if obj, ok := value.(*expr.Object); ok {
					u, _ := obj.Get("username")
					p, _ := obj.Get("password")
					spec.user, spec.password = expr.ToString(u), expr.ToString(p)
					if spec.user == "" || spec.password == "" {
						// GitHub tells where the empty value is written.
						at := node.Get("credentials")
						if spec.user == "" && at.Get("username") != nil {
							at = at.Get("username")
						} else if spec.user != "" && at.Get("password") != nil {
							at = at.Get("password")
						}
						if at == nil {
							at = node
						}
						return nil, emptyValue{at}
					}
				}
			}
		}
	default:
		spec.image = expr.ToString(v)
	}
	if strings.TrimSpace(spec.image) == "" {
		return nil, nil
	}
	spec.image = strings.TrimSpace(spec.image)
	if strings.HasPrefix(spec.image, "-") {
		return nil, notAnImage(spec.image)
	}
	return spec, nil
}

// notAnImage is the error for an image whose name starts with '-', which
// Docker would take for an option of its own, such as one that mounts a
// folder of this machine.
func notAnImage(image string) error {
	return fmt.Errorf("'%s' is not the name of an image: it starts with '-'.", image)
}

// dockerCmd runs a short docker command and gives what it printed.
func (r *run) dockerCmd(ctx context.Context, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(append([]string{}, r.o.Env...), env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = err.Error()
		}
		code := -1
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
		return strings.TrimSpace(out.String()), &dockerError{program: cmd.Path, args: args, code: code, msg: msg}
	}
	return strings.TrimSpace(out.String()), nil
}

// dockerError is a docker command that failed, with what it wrote.
type dockerError struct {
	program string
	args    []string
	code    int
	msg     string
}

func (e *dockerError) Error() string { return fmt.Sprintf("docker %s: %s", e.args[0], e.msg) }

// asGitHub is the error in the words of the runner, whose output goes to the
// log and not to the error.
func (e *dockerError) asGitHub() string {
	return fmt.Sprintf("Exit code %d returned from process: file name '%s', arguments '%s'.", e.code, e.program, strings.Join(e.args, " "))
}

// envArgs gives the arguments that hand a container its environment. The
// values go in a file, where a secret is not in the list of processes; one
// of several lines cannot be in it, and goes through the environment of the
// docker command, which is the second result.
func (j *jobRun) envArgs(name string, env [][2]string) (args, dockerEnv []string, err error) {
	var file strings.Builder
	for _, kv := range env {
		if strings.ContainsAny(kv[1], "\r\n") {
			args = append(args, "--env", kv[0])
			dockerEnv = append(dockerEnv, kv[0]+"="+kv[1])
			continue
		}
		file.WriteString(kv[0] + "=" + kv[1] + "\n")
	}
	if file.Len() > 0 {
		// Not in the folder of the runner files, which the container sees:
		// the environment of a step is for that step.
		path := filepath.Join(j.private, name+".env")
		if err := os.WriteFile(path, []byte(file.String()), 0o600); err != nil {
			return nil, nil, err
		}
		args = append([]string{"--env-file", path}, args...)
	}
	return args, dockerEnv, nil
}

// registry gives the registry an image comes from, "" for Docker Hub.
func registry(image string) string {
	first, _, ok := strings.Cut(image, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return ""
}

// imageHere reports whether this machine has the image.
func (r *run) imageHere(ctx context.Context, image string) bool {
	_, err := r.dockerCmd(ctx, nil, "image", "inspect", "--format", "{{.Id}}", image)
	return err == nil
}

// dockerHost gives the address of the Docker that the user's configuration
// leads to, or "" when DOCKER_HOST says it already or there is none.
func (r *run) dockerHost(ctx context.Context) string {
	for _, kv := range r.o.Env {
		if strings.HasPrefix(kv, "DOCKER_HOST=") {
			return ""
		}
	}
	host, err := r.dockerCmd(ctx, nil, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(host)
}

// pullImage pulls an image the way the runner does before it starts a
// container. An image that is not on a registry but is here already is used.
func (j *jobRun) pullImage(s *stepRun, spec *containerSpec) error {
	in, r := j.in, j.in.r
	c := j.cont
	if c.pulled[spec.image] {
		return nil
	}
	if r.o.Containers.PullMissing && r.imageHere(in.soft, spec.image) {
		s.output("Docker pull " + spec.image + " skipped: the image is on this machine (--pull=missing)")
		c.pulled[spec.image] = true
		return nil
	}
	env := r.o.Env
	if spec.user != "" || spec.password != "" {
		// As the runner does, the login is kept in a configuration of the
		// job's own, not in that of the user of this machine, where it would
		// take the place of the user's own login to the registry, and the
		// logout after it would take that away.
		config, err := os.MkdirTemp(j.private, "docker-config-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(config)
		env = append(append([]string{}, r.o.Env...), "DOCKER_CONFIG="+config)
		if host := r.dockerHost(in.soft); host != "" {
			// The context Docker is used through is in the user's
			// configuration, which this one does not have.
			env = append(env, "DOCKER_HOST="+host)
		}
		// As the runner does: three tries, with a wait of one to ten seconds
		// between them, a minute being the minute of the run.
		server := registry(spec.image)
		for try := 1; ; try++ {
			login := exec.CommandContext(in.soft, "docker", "login", "--username", spec.user, "--password-stdin", server)
			login.Env = env
			login.Stdin = strings.NewReader(spec.password)
			out, err := login.CombinedOutput()
			if err == nil {
				break
			}
			if in.soft.Err() != nil {
				return in.soft.Err()
			}
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				s.output(r.mask(line))
			}
			code := -1
			if exit, ok := err.(*exec.ExitError); ok {
				code = exit.ExitCode()
			}
			if try == 3 {
				return fmt.Errorf("Docker login for '%s' failed with exit code %d", server, code)
			}
			if err := j.backOff(s, fmt.Sprintf("Docker login for '%s' failed with exit code %d", server, code)); err != nil {
				return err
			}
		}
	}
	// A pull that fails is tried three times too, unless the image is here.
	for try := 1; ; try++ {
		s.output("Docker pull " + spec.image)
		code, err := host.Exec{
			Program:        "docker",
			Args:           []string{"pull", spec.image},
			Dir:            j.workspace,
			Env:            env,
			Output:         s.output,
			InterruptGrace: r.o.interruptGrace,
			TerminateGrace: r.o.terminateGrace,
		}.Run(in.soft)
		if err != nil {
			return err
		}
		if code == 0 {
			break
		}
		if r.imageHere(in.soft, spec.image) {
			break
		}
		if try == 3 {
			return fmt.Errorf("Docker pull failed with exit code %d", code)
		}
		if err := j.backOff(s, fmt.Sprintf("Docker pull failed with exit code %d", code)); err != nil {
			return err
		}
	}
	c.pulled[spec.image] = true
	return nil
}

// backOff waits before the runner tries again what failed, one to ten
// seconds by chance, a minute being the minute of the run, and says so in a
// warning as GitHub does.
func (j *jobRun) backOff(s *stepRun, failed string) error {
	in, r := j.in, j.in.r
	seconds := 1 + 9*rand.Float64()
	in.annotate(s.number, "warning", fmt.Sprintf("%s, back off %s seconds before retry.", failed, strconv.FormatFloat(math.Round(seconds*1000)/1000, 'f', -1, 64)))
	select {
	case <-time.After(time.Duration(seconds / 60 * float64(r.o.minutes(1)))):
		return nil
	case <-in.soft.Done():
		return in.soft.Err()
	}
}

// create makes a container, starts it, and gives its id. extra are the
// arguments between the options of the runner and the image.
func (j *jobRun) create(s *stepRun, spec *containerSpec, name string, args []string, command []string) (string, error) {
	in, r := j.in, j.in.r
	envArgs, dockerEnv, err := j.envArgs(name, spec.env)
	if err != nil {
		return "", err
	}
	full := []string{"create", "--name", name, "--label", "ions", "--network", j.cont.network}
	full = append(full, r.o.Containers.args()...)
	full = append(full, args...)
	full = append(full, envArgs...)
	for _, p := range spec.ports {
		full = append(full, "--publish", p)
	}
	for _, v := range spec.volumes {
		full = append(full, "--volume", v)
	}
	if spec.args != nil {
		full = append(full, spec.args...)
	} else {
		full = append(full, splitArgs(spec.options)...)
	}
	full = append(full, spec.image)
	full = append(full, command...)
	id, err := r.dockerCmd(in.soft, dockerEnv, full...)
	if failed, ok := err.(*dockerError); ok {
		for _, line := range strings.Split(failed.msg, "\n") {
			s.output(r.mask(line))
		}
		return "", errors.New(failed.asGitHub())
	}
	if err != nil {
		return "", err
	}
	j.cont.started = append(j.cont.started, name)
	if _, err := r.dockerCmd(in.soft, nil, "start", name); err != nil {
		return "", err
	}
	return id, nil
}

// errUnhealthy is a container whose health check failed.
var errUnhealthy = errors.New("unhealthy")

// waitHealthy waits until a container that has a health check passes it.
func (j *jobRun) waitHealthy(spec *containerSpec, name string) error {
	in, r := j.in, j.in.r
	deadline := time.Now().Add(healthTimeout)
	for {
		status, err := r.dockerCmd(in.soft, nil, "inspect", "--format", "{{if .Config.Healthcheck}}{{.State.Health.Status}}{{end}}", name)
		if err != nil {
			return err
		}
		switch status {
		case "", "healthy":
			return nil
		case "unhealthy":
			return errUnhealthy
		}
		if time.Now().After(deadline) {
			return errUnhealthy
		}
		select {
		case <-in.soft.Done():
			return in.soft.Err()
		case <-time.After(time.Second):
		}
	}
}

// portsOf gives the ports of a container that was asked to publish some, by
// the port inside it: what the job reaches it on from this machine.
func (j *jobRun) portsOf(spec *containerSpec, name string) *expr.Object {
	out := expr.NewObject()
	if len(spec.ports) == 0 {
		return out
	}
	raw, err := j.in.r.dockerCmd(j.in.soft, nil, "inspect", "--format", "{{json .NetworkSettings.Ports}}", name)
	if err != nil {
		return out
	}
	var bound map[string][]struct{ HostIp, HostPort string }
	_ = json.Unmarshal([]byte(raw), &bound)
	for _, p := range spec.ports {
		spec := p
		if i := strings.LastIndex(spec, ":"); i >= 0 {
			spec = spec[i+1:]
		}
		port, proto, _ := strings.Cut(spec, "/")
		if proto == "" {
			proto = "tcp"
		}
		hostPort := ""
		if b := bound[port+"/"+proto]; len(b) > 0 {
			hostPort = b[0].HostPort
		}
		out.Set(port, hostPort)
	}
	return out
}

// initContainers is the step "Initialize containers": the network, the
// services, and the container of the job.
func (j *jobRun) initContainers(s *stepRun) (string, *int) {
	in, r := j.in, j.in.r
	fail := func(format string, args ...any) (string, *int) {
		s.annotateError(r.mask(fmt.Sprintf(format, args...)))
		return event.Failure, nil
	}
	// GitHub's runners of Windows refuse the containers, and then have no
	// step that stops them.
	if runnerSystem(in.runsOn) == "windows" {
		j.noStop = true
		return fail("Container operations are only supported on Linux runners")
	}
	if msg := r.dockerProblem(); msg != "" {
		return fail("Docker is needed for the containers of this job: %s", msg)
	}
	for _, spec := range append(append([]*containerSpec{}, j.svcSpecs...), j.contSpec) {
		if spec == nil {
			continue
		}
		if what := r.o.Containers.refused(spec); what != "" {
			which := "The container of the job"
			if spec.id != "" {
				which = "The service " + spec.id
			}
			return fail("%s asks for %s, which is refused here: it would weaken the isolation of the container from this machine.", which, what)
		}
	}

	j.cont = &containers{pulled: map[string]bool{}}
	jobSpec, services := j.contSpec, j.svcSpecs

	if r.o.Containers.Strict {
		if err := j.ownVolumes(); err != nil {
			return fail("%v", err)
		}
	}

	network := "ions_network_" + randomHex(8)
	s.output("Create local container network")
	if _, err := r.dockerCmd(in.soft, nil, append(append([]string{"network", "create", "--label", "ions"}, r.o.Containers.labelArgs()...), network)...); err != nil {
		return fail("%v", err)
	}
	j.cont.network = network

	// All the services are started first, and then waited for: as on GitHub,
	// one whose health check reaches another service by its name is healthy
	// once that one is up, whatever the order in the file.
	type started struct {
		spec     *containerSpec
		name, id string
	}
	var up []started
	for _, spec := range services {
		if err := j.pullImage(s, spec); err != nil {
			return fail("%v", err)
		}
		name := "ions_" + randomHex(8)
		s.output("Starting service container " + spec.id)
		id, err := j.create(s, spec, name, []string{"--network-alias", spec.id}, nil)
		if err != nil {
			return fail("%v", err)
		}
		up = append(up, started{spec, name, id})
	}
	svcs := expr.NewObject()
	// As on GitHub, every service is waited for, each that is not healthy
	// is told, and then the step fails.
	unhealthy := false
	for _, u := range up {
		if err := j.waitHealthy(u.spec, u.name); err == errUnhealthy {
			in.annotate(s.number, "error", "Failed to initialize container "+u.spec.image)
			unhealthy = true
			continue
		} else if err != nil {
			return fail("%v", err)
		}
		svcs.Set(u.spec.id, expr.NewObject().Set("id", u.id).Set("network", network).Set("ports", j.portsOf(u.spec, u.name)))
	}
	if unhealthy {
		return fail("One or more containers failed to start.")
	}
	j.job.Set("services", svcs)

	if jobSpec != nil {
		if err := j.pullImage(s, jobSpec); err != nil {
			return fail("%v", err)
		}
		if err := j.startJobContainer(s, jobSpec); err != nil {
			return fail("%v", err)
		}
	}
	return event.Success, nil
}

// startJobContainer starts the container the steps run in, with the folders
// of the job mounted where GitHub's runner mounts them.
func (j *jobRun) startJobContainer(s *stepRun, spec *containerSpec) error {
	in, r := j.in, j.in.r
	c := j.cont
	boxWorkspace := boxWorkspace(r.repositoryName())
	home := filepath.Join(j.temp, "_github_home")
	toolCache := j.toolCache
	nodes := r.store().NodeFolder()
	for _, dir := range []string{home, toolCache, j.actionsView, nodes} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	// Whoever the container runs as keeps its home there.
	os.Chmod(home, 0o777)
	c.mounts = []mount{
		{host: j.workspace, box: boxWorkspace},
		{host: j.temp, box: boxTemp},
		{host: j.files, box: boxFiles},
		{host: toolCache, box: boxToolCache},
		// The actions the job uses, which it may read, but not change for
		// a later job.
		{host: j.actionsView, box: boxActions, readOnly: true},
		{host: nodes, box: boxNode, readOnly: true},
		{host: home, box: boxHome},
	}
	c.aliases = []mount{{host: filepath.Join(r.cacheDir(), "actions"), box: boxActions}}
	shares, err := openShares(c.mounts)
	if err != nil {
		return err
	}
	c.shares = shares
	args := []string{"--workdir", boxWorkspace, "--network-alias", "job", "--entrypoint", "tail"}
	for _, m := range c.mounts {
		v := m.host + ":" + m.box
		if m.readOnly {
			v += ":ro"
		}
		args = append(args, "--volume", v)
	}
	if event := j.eventFile(); event != "" {
		args = append(args, "--volume", event+":"+boxEvent+":ro")
	}
	if socket := r.o.Containers.dockerSocket(); socket != "" {
		args = append(args, "--volume", socket+":/var/run/docker.sock")
	}
	s.output("Starting job container")
	name := "ions_" + randomHex(8)
	id, err := j.create(s, spec, name, args, []string{"-f", "/dev/null"})
	if err != nil {
		return err
	}
	c.job = name
	j.job.Set("container", expr.NewObject().Set("id", id).Set("network", c.network))

	// What the image puts in PATH, which what steps add is put before.
	if out, err := r.dockerCmd(in.soft, nil, "exec", name, "printenv", "PATH"); err == nil {
		c.path = out
	}
	if c.path == "" {
		c.path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	return nil
}

// eventFile is the file that holds the event of the run, as the steps read
// it from GITHUB_EVENT_PATH.
func (j *jobRun) eventFile() string {
	return j.eventHost
}

// boxWorkspace is the workspace of a job in a container, inside it.
func boxWorkspace(repo string) string {
	return "/__w/" + repo + "/" + repo
}

// exprPath gives the path that an expression names a folder of this machine
// by: for a job whose container stands in for the runner, the path inside
// it, else the path itself.
func (j *jobRun) exprPath(p string) string {
	if c := j.inBox(); c != nil && j.standIn {
		return c.toBox(p)
	}
	return p
}

// ownVolumes gives the containers of the job named volumes of their own, as
// a GitHub-hosted runner starts with none: a volume the job names is made
// under a name of the job's, which the containers of the job share, and is
// removed with them. So the job reaches no volume this machine has already,
// which a project here may keep its data in.
func (j *jobRun) ownVolumes() error {
	in, r := j.in, j.in.r
	prefix := "ions_" + randomHex(6) + "_"
	renamed := map[string]string{}
	rename := func(name string) (string, error) {
		if own, ok := renamed[name]; ok {
			return own, nil
		}
		own := prefix + name
		args := append([]string{"volume", "create", "--label", "ions"}, r.o.Containers.labelArgs()...)
		if _, err := r.dockerCmd(in.soft, nil, append(args, own)...); err != nil {
			return "", err
		}
		j.cont.volumes = append(j.cont.volumes, own)
		renamed[name] = own
		return own, nil
	}
	volume := func(v string) (string, error) {
		source, rest, ok := strings.Cut(v, ":")
		if !ok || source == "" || hostVolume(v) {
			return v, nil
		}
		own, err := rename(source)
		return own + ":" + rest, err
	}
	for _, spec := range append(append([]*containerSpec{}, j.svcSpecs...), j.contSpec) {
		if spec == nil {
			continue
		}
		for i, v := range spec.volumes {
			own, err := volume(v)
			if err != nil {
				return err
			}
			spec.volumes[i] = own
		}
		args := splitArgs(spec.options)
		for i := 0; i < len(args); i++ {
			name, value, hasValue := strings.Cut(args[i], "=")
			at := i
			if !hasValue && i+1 < len(args) && (name == "-v" || name == "--volume" || name == "--mount") {
				i++
				at, value = i, args[i]
			}
			var err error
			switch {
			case name == "-v" || name == "--volume":
				value, err = volume(value)
			case name == "--mount" && mountKind(value) == "volume":
				fields := strings.Split(value, ",")
				for k, field := range fields {
					if key, source, _ := strings.Cut(field, "="); (key == "source" || key == "src") && source != "" {
						var own string
						own, err = rename(source)
						fields[k] = key + "=" + own
					}
				}
				value = strings.Join(fields, ",")
			case strings.HasPrefix(args[i], "-v") && len(args[i]) > 2 && !strings.HasPrefix(args[i], "--"):
				value, err = volume(args[i][2:])
				value = "-v" + value
			default:
				continue
			}
			if err != nil {
				return err
			}
			if at == i && hasValue {
				value = name + "=" + value
			}
			args[at] = value
		}
		spec.args = args
	}
	return nil
}

// stopContainers is the step "Stop containers": it removes what the job
// started, which it does whatever happened to the job.
func (j *jobRun) stopContainers(s *stepRun) (string, *int) {
	r := j.in.r
	c := j.cont
	if c == nil {
		return event.Success, nil
	}
	ctx := context.Background()
	var failed []string
	for i := len(c.started) - 1; i >= 0; i-- {
		s.output("Stop and remove container: " + c.started[i])
		if _, err := r.dockerCmd(ctx, nil, "rm", "--force", "--volumes", c.started[i]); err != nil {
			failed = append(failed, err.Error())
		}
	}
	for _, v := range c.volumes {
		s.output("Remove volume: " + v)
		if _, err := r.dockerCmd(ctx, nil, "volume", "rm", "--force", v); err != nil {
			failed = append(failed, err.Error())
		}
	}
	c.volumes = nil
	if c.network != "" {
		s.output("Remove container network: " + c.network)
		if _, err := r.dockerCmd(ctx, nil, "network", "rm", c.network); err != nil {
			failed = append(failed, err.Error())
		}
	}
	c.job, c.started = "", nil
	if len(failed) > 0 {
		s.annotateError(r.mask(strings.Join(failed, "\n")))
		return event.Failure, nil
	}
	return event.Success, nil
}

// execInBox runs a program inside the container of the job. dir, the
// program and its arguments are paths inside it. penv is the environment the
// step has.
func (s *stepRun) execInBox(ctx context.Context, dir, program string, args, penv []string) (int, error) {
	j, in := s.j, s.j.in
	r := in.r
	c := j.cont
	var env [][2]string
	for _, kv := range penv {
		name, value, _ := strings.Cut(kv, "=")
		env = append(env, [2]string{name, value})
	}
	envArgs, dockerEnv, err := j.envArgs(fmt.Sprintf("exec_%d", s.uid), env)
	if err != nil {
		return -1, err
	}
	full := []string{"exec", "--workdir", dir}
	full = append(full, envArgs...)
	full = append(full, c.job, program)
	full = append(full, args...)
	return host.Exec{
		Program:        "docker",
		Args:           full,
		Dir:            j.workspace,
		Env:            append(append([]string{}, r.o.Env...), dockerEnv...),
		Output:         s.output,
		InterruptGrace: r.o.interruptGrace,
		TerminateGrace: r.o.terminateGrace,
	}.Run(ctx)
}

// boxNodeProgram gives the path inside the container of the Node that runs
// an action there. It is a Linux build, whatever this machine is.
func (s *stepRun) boxNodeProgram(major int) (string, error) {
	j, in := s.j, s.j.in
	arch := in.r.dockerArch
	if arch == "" {
		arch = "amd64"
	}
	if j.cont.musl == nil {
		// As GitHub's runner does it: an image that says it is Alpine gets
		// the build of Node for musl.
		release, _ := in.r.dockerCmd(in.soft, nil, "exec", j.cont.job, "sh", "-c", "cat /etc/*release")
		musl := false
		for _, line := range strings.Split(release, "\n") {
			if id, ok := strings.CutPrefix(strings.TrimSpace(line), "ID="); ok && strings.Trim(id, `"'`) == "alpine" {
				musl = true
			}
		}
		j.cont.musl = &musl
	}
	if *j.cont.musl && arch != "amd64" {
		// GitHub runs JavaScript actions in Alpine on x64 only. For other
		// architectures there is the musl build of the Node.js project,
		// which needs the C++ library of the image.
		if _, err := in.r.dockerCmd(in.soft, nil, "exec", j.cont.job, "sh", "-c", "test -e /usr/lib/libstdc++.so.6"); err != nil {
			return "", fmt.Errorf("JavaScript actions in an Alpine container on %s need libstdc++ in the image (apk add libstdc++). GitHub runs them on x64 only.", arch)
		}
	}
	program, note, err := in.r.store().NodeForLinux(in.soft, major, arch, *j.cont.musl)
	if err != nil {
		return "", err
	}
	boxed := j.cont.toBox(program)
	if note != "" {
		in.annotate(s.number, "notice", note)
		// The program was written a moment ago into a folder the container
		// has had mounted since it started. Where the folders of this
		// machine reach a container through a virtual machine, as on macOS,
		// the container can see the file before all of it is there, and a
		// program started then crashes. So it is asked for its version until
		// it answers.
		for try := 0; try < 20; try++ {
			if _, err := in.r.dockerCmd(in.soft, nil, "exec", j.cont.job, boxed, "--version"); err == nil || in.soft.Err() != nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	return boxed, nil
}
