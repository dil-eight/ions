package workflow

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/dil-eight/ions/internal/expr"
)

// Load reads a workflow file.
func Load(path string) (*Workflow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, data)
}

// Parse reads a workflow from the text of its file. For a file that is not a
// valid workflow the error is an *Error with every problem found.
func Parse(path string, data []byte) (*Workflow, error) {
	b := &builder{}
	w := &Workflow{Path: path}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		b.problems = append(b.problems, yamlProblem(err))
	} else if len(doc.Content) == 0 {
		b.problems = append(b.problems, Problem{Line: 1, Column: 1, Message: "The workflow file is empty"})
	} else {
		b.workflow(w, doc.Content[0])
	}

	if len(b.problems) > 0 {
		sort.SliceStable(b.problems, func(i, j int) bool {
			return b.problems[i].Line < b.problems[j].Line
		})
		return nil, &Error{Path: path, Problems: b.problems}
	}
	return w, nil
}

var leadingZeros = regexp.MustCompile(`^[-+]?0[0-9]+$`)

var yamlLine = regexp.MustCompile(`^yaml: line (\d+): `)

// yamlProblem takes the line out of an error of the YAML reader.
func yamlProblem(err error) Problem {
	p := Problem{Line: 1, Column: 1, Message: err.Error()}
	if m := yamlLine.FindStringSubmatch(p.Message); m != nil {
		p.Line, _ = strconv.Atoi(m[1])
		p.Message = "yaml: " + p.Message[len(m[0]):]
	}
	return p
}

// scope is what the expressions at one place of a workflow may use.
type scope struct {
	names []string
	// status and hashFiles say whether the status functions and hashFiles
	// may be called.
	status, hashFiles bool
}

func names(list ...string) scope {
	return scope{names: list}
}

func (s scope) with(more ...string) scope {
	s.names = append(append([]string{}, s.names...), more...)
	return s
}

// The scopes follow the table "Context availability" of GitHub's
// documentation.
var (
	scopeNone    = names()
	scopeRunName = names("github", "inputs", "vars")
	// The default of an input may be an expression too.
	scopeInputDefault = names("github", "inputs", "vars")
	scopeTopEnv       = names("github", "secrets", "inputs", "vars")
	scopeStrategy     = names("github", "needs", "vars", "inputs")
	scopeJobIf        = scope{names: scopeStrategy.names, status: true}
	scopeJob          = names("github", "needs", "strategy", "matrix", "vars", "inputs")
	scopeJobEnv       = scopeJob.with("secrets")
	scopeDefaults     = scopeJob.with("env")
	// What the outputs of a called workflow read: the jobs it ran.
	scopeCallOutput = names("github", "jobs", "inputs", "vars")
	scopeOutputs    = scopeJob.with("job", "runner", "env", "secrets", "steps")
	scopeStep       = scope{names: scopeOutputs.names, hashFiles: true}
	scopeStepIf     = scope{names: scopeJob.with("job", "runner", "env", "steps").names, status: true, hashFiles: true}
)

type builder struct {
	problems []Problem
}

func (b *builder) errorf(y *yaml.Node, format string, args ...any) {
	b.problems = append(b.problems, Problem{Line: y.Line, Column: y.Column, Message: fmt.Sprintf(format, args...)})
}

// resolve follows an alias to the node it stands for.
func resolve(y *yaml.Node) *yaml.Node {
	for y != nil && y.Kind == yaml.AliasNode {
		y = y.Alias
	}
	return y
}

type pair struct {
	key, value *yaml.Node
}

// pairs gives the keys of a mapping with their values. Anything else is a
// problem, and so is a key that comes twice.
func (b *builder) pairs(y *yaml.Node) []pair {
	y = resolve(y)
	if y.Kind != yaml.MappingNode {
		b.errorf(y, "A mapping was expected")
		return nil
	}
	var out []pair
	seen := map[string]bool{}
	for i := 0; i+1 < len(y.Content); i += 2 {
		key, value := resolve(y.Content[i]), resolve(y.Content[i+1])
		if key.Kind != yaml.ScalarNode {
			b.errorf(key, "A key must be a string")
			continue
		}
		// The insert directive may be there more than once.
		if seen[key.Value] && !IsInsert(key.Value) {
			b.errorf(key, "'%s' is already defined", key.Value)
			continue
		}
		seen[key.Value] = true
		out = append(out, pair{key, value})
	}
	return out
}

// items gives the items of a sequence.
func (b *builder) items(y *yaml.Node) []*yaml.Node {
	y = resolve(y)
	if y.Kind != yaml.SequenceNode {
		b.errorf(y, "A sequence was expected")
		return nil
	}
	out := make([]*yaml.Node, len(y.Content))
	for i, item := range y.Content {
		out[i] = resolve(item)
	}
	return out
}

// plain gives the text of a scalar that may not hold an expression: an id, a
// name of a job in needs, the action of uses.
func (b *builder) plain(y *yaml.Node) (string, bool) {
	y = resolve(y)
	if y.Kind != yaml.ScalarNode {
		b.errorf(y, "A string was expected")
		return "", false
	}
	if strings.Contains(y.Value, "${{") {
		b.errorf(y, "An expression is not allowed here")
		return "", false
	}
	return y.Value, true
}

// literal gives the value of a scalar: null, a boolean, a number or a string.
// It follows the core schema of YAML 1.2, so yes, no, on and off are strings.
func literal(y *yaml.Node) expr.Value {
	switch y.ShortTag() {
	case "!!null":
		return nil
	case "!!bool":
		var v bool
		if y.Decode(&v) == nil {
			return v
		}
	case "!!int":
		// GitHub reads a number with zeros in front as decimal: 010 is ten.
		if leadingZeros.MatchString(y.Value) {
			if f, err := strconv.ParseFloat(y.Value, 64); err == nil {
				return f
			}
		}
		var i int64
		if y.Decode(&i) == nil {
			return float64(i)
		}
		var u uint64
		if y.Decode(&u) == nil {
			return float64(u)
		}
	case "!!float":
		var f float64
		if y.Decode(&f) == nil {
			return f
		}
	}
	return y.Value
}

// node turns a YAML value into a Node, checking its expressions against what
// may be used at that place.
func (b *builder) node(y *yaml.Node, s scope) *Node {
	y = resolve(y)
	n := &Node{Line: y.Line, Column: y.Column}
	switch y.Kind {
	case yaml.SequenceNode:
		n.Kind = Sequence
		for _, item := range y.Content {
			n.Items = append(n.Items, b.node(item, s))
		}
	case yaml.MappingNode:
		n.Kind = Mapping
		for _, p := range b.pairs(y) {
			e := Entry{Key: p.key.Value, Line: p.key.Line, Column: p.key.Column, Value: b.node(p.value, s)}
			switch {
			case IsInsert(p.key.Value):
				e.Insert = true
			case strings.Contains(p.key.Value, "${{"):
				t, err := expr.ParseTemplate(p.key.Value)
				if err != nil {
					b.exprError(p.key, err)
				} else {
					b.check(p.key, t, s)
					e.KeyTemplate = t
				}
			}
			n.Entries = append(n.Entries, e)
		}
	default:
		n.Raw = y.Value
		n.Literal = literal(y)
		if text, ok := n.Literal.(string); ok && strings.Contains(text, "${{") {
			t, err := expr.ParseTemplate(text)
			if err != nil {
				b.exprError(y, err)
				break
			}
			b.check(y, t, s)
			n.Template = t
		}
	}
	return n
}

// exprError reports a mistake in an expression in the runner's words, at the
// place of the string it stands in.
func (b *builder) exprError(y *yaml.Node, err error) {
	b.errorf(y, "%s", err.Error())
}

var specialFunctions = []struct {
	name, written string
	status        bool
}{
	{"success", "success", true},
	{"failure", "failure", true},
	{"cancelled", "cancelled", true},
	{"always", "always", true},
	{"hashfiles", "hashFiles", false},
}

// check reports the names and functions an expression uses that are not
// there at its place.
func (b *builder) check(y *yaml.Node, t *expr.Template, s scope) {
	for _, name := range t.NamedValues() {
		known := false
		for _, allowed := range s.names {
			if strings.EqualFold(name, allowed) {
				known = true
				break
			}
		}
		if !known {
			b.errorf(y, "Unrecognized named-value: '%s'. Located within expression: %s", name, strings.TrimSpace(t.Src))
		}
	}
	for _, f := range specialFunctions {
		allowed := s.hashFiles
		if f.status {
			allowed = s.status
		}
		if !allowed && t.UsesFunction(f.name) {
			b.errorf(y, "Unrecognized function: '%s'. Located within expression: %s", f.written, strings.TrimSpace(t.Src))
		}
	}
}

// condition reads the value of an if key.
func (b *builder) condition(y *yaml.Node, s scope) *expr.Template {
	y = resolve(y)
	if y.Kind != yaml.ScalarNode {
		b.errorf(y, "A string was expected")
		return success()
	}
	t, err := expr.ParseCondition(y.Value)
	if err != nil {
		b.exprError(y, err)
		return success()
	}
	b.check(y, t, s)
	return t
}

func success() *expr.Template {
	t, err := expr.ParseCondition("")
	if err != nil {
		panic(err)
	}
	return t
}

// The kinds of value a key may hold when it is not an expression.
const (
	wantString = iota
	wantBool
	wantNumber
)

// scalar reads a key that holds one value of a kind, or an expression.
func (b *builder) scalar(y *yaml.Node, s scope, want int) *Node {
	y = resolve(y)
	if y.Kind != yaml.ScalarNode {
		b.errorf(y, "%s", [...]string{"A string was expected", "A boolean was expected", "A number was expected"}[want])
		return nil
	}
	n := b.node(y, s)
	if n.Template != nil {
		// Text where a boolean or a number goes is found when the file is
		// read if the expression is a literal alone; other values of the
		// wrong type are found when the job is worked out.
		if v, ok := n.Template.Constant(); ok && want != wantString && expr.KindOf(v) == expr.KindString {
			b.errorf(y, "Unexpected value '%s'", expr.ToString(v))
		}
		return n
	}
	switch _, isBool := n.Literal.(bool); {
	case want == wantBool && !isBool:
		b.errorf(y, "A boolean was expected")
	case want == wantNumber && expr.KindOf(n.Literal) != expr.KindNumber:
		b.errorf(y, "A number was expected")
	}
	return n
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

func (b *builder) identifier(y *yaml.Node) (string, bool) {
	id, ok := b.plain(y)
	if !ok {
		return "", false
	}
	if !identifier.MatchString(id) {
		b.errorf(y, "The identifier '%s' is invalid. IDs may only contain alphanumeric characters, '_', and '-'. IDs must start with a letter or '_'", id)
		return "", false
	}
	return id, true
}

func (b *builder) missing(y *yaml.Node, key string) {
	b.errorf(y, "Required property is missing: %s", key)
}

func (b *builder) workflow(w *Workflow, y *yaml.Node) {
	y = resolve(y)
	if y.Kind != yaml.MappingNode {
		b.errorf(y, "A mapping was expected")
		return
	}
	var on, jobs bool
	for _, p := range b.pairs(y) {
		switch p.key.Value {
		case "name":
			w.Name, _ = b.plain(p.value)
		case "run-name":
			w.RunName = b.scalar(p.value, scopeRunName, wantString)
		case "on":
			on = true
			b.on(w, p.value)
		case "env":
			w.Env = b.env(p.value, scopeTopEnv)
		case "defaults":
			w.Defaults = b.defaults(p.value, scopeNone)
		case "jobs":
			jobs = true
			b.jobs(w, p.value)
		case "concurrency":
			w.Concurrency = b.concurrency(p.value, scopeRunName)
		case "permissions":
			w.Permissions = b.permissions(p.value)
		default:
			b.errorf(p.key, "Unexpected value '%s'", p.key.Value)
		}
	}
	if !on {
		b.missing(y, "on")
	}
	if !jobs {
		b.missing(y, "jobs")
	}
}

func (b *builder) on(w *Workflow, y *yaml.Node) {
	y = resolve(y)
	add := func(name string) *Trigger {
		t := &Trigger{Event: name}
		w.Events = append(w.Events, name)
		w.Triggers = append(w.Triggers, t)
		if name == "workflow_call" && w.Call == nil {
			w.Call = &Call{}
		}
		return t
	}
	switch y.Kind {
	case yaml.ScalarNode:
		if name, ok := b.plain(y); ok {
			add(name)
		}
	case yaml.SequenceNode:
		for _, item := range b.items(y) {
			if name, ok := b.plain(item); ok {
				add(name)
			}
		}
	default:
		for _, p := range b.pairs(y) {
			t := add(p.key.Value)
			switch {
			case p.key.Value == "workflow_dispatch" && p.value.Kind == yaml.MappingNode:
				for _, q := range b.pairs(p.value) {
					if q.key.Value == "inputs" && q.value.Kind == yaml.MappingNode {
						w.Inputs = b.inputs(q.value)
					}
				}
			case p.key.Value == "workflow_call":
				w.Call = b.call(p.value)
			}
			if v := resolve(p.value); v.Kind == yaml.MappingNode && p.key.Value != "workflow_call" {
				b.filters(t, v)
			}
		}
	}
}

// filters reads the filters of an event: its types, and the patterns for
// branches, tags and paths. A key it does not know is left alone, as GitHub
// leaves it.
func (b *builder) filters(t *Trigger, y *yaml.Node) {
	seen := map[string]bool{}
	for _, p := range b.pairs(y) {
		var into *[]string
		switch p.key.Value {
		case "types":
			into = &t.Types
		case "branches":
			into = &t.Branches
		case "branches-ignore":
			into = &t.BranchesIgnore
		case "tags":
			into = &t.Tags
		case "tags-ignore":
			into = &t.TagsIgnore
		case "paths":
			into = &t.Paths
		case "paths-ignore":
			into = &t.PathsIgnore
		case "workflows":
			into = &t.Workflows
		default:
			continue
		}
		seen[p.key.Value] = true
		if base, ok := strings.CutSuffix(p.key.Value, "-ignore"); ok && seen[base] {
			b.errorf(p.key, "you may only define one of `%s` and `%s` for a single event", base, p.key.Value)
		} else if !ok && seen[p.key.Value+"-ignore"] {
			b.errorf(p.key, "you may only define one of `%s` and `%s-ignore` for a single event", p.key.Value, p.key.Value)
		}
		switch v := resolve(p.value); v.Kind {
		case yaml.ScalarNode:
			if v.Tag != "!!null" {
				*into = []string{v.Value}
			}
		case yaml.SequenceNode:
			for _, item := range v.Content {
				if item = resolve(item); item.Kind == yaml.ScalarNode {
					*into = append(*into, item.Value)
				} else {
					b.errorf(item, "A string was expected")
				}
			}
		default:
			b.errorf(v, "A mapping was not expected")
		}
	}
}

// call reads the workflow_call trigger.
func (b *builder) call(y *yaml.Node) *Call {
	c := &Call{}
	y = resolve(y)
	if y.Kind != yaml.MappingNode {
		return c
	}
	for _, p := range b.pairs(y) {
		switch p.key.Value {
		case "inputs":
			if p.value.Kind == yaml.MappingNode {
				c.Inputs = b.inputs(p.value)
			}
		case "outputs":
			for _, q := range b.pairs(p.value) {
				out := Output{Name: q.key.Value}
				for _, r := range b.pairs(q.value) {
					if r.key.Value == "value" {
						out.Value = b.scalar(r.value, scopeCallOutput, wantString)
					}
				}
				c.Outputs = append(c.Outputs, out)
			}
		case "secrets":
			for _, q := range b.pairs(p.value) {
				secret := CallSecret{Name: q.key.Value}
				if q.value.Kind == yaml.MappingNode {
					for _, r := range b.pairs(q.value) {
						if r.key.Value == "required" {
							if n := b.scalar(r.value, scopeNone, wantBool); n != nil {
								secret.Required, _ = n.Literal.(bool)
							}
						}
					}
				}
				c.Secrets = append(c.Secrets, secret)
			}
		}
	}
	return c
}

func (b *builder) inputs(y *yaml.Node) []Input {
	var all []Input
	for _, p := range b.pairs(y) {
		in := Input{Name: p.key.Value, Type: "string"}
		if p.value.Kind == yaml.MappingNode {
			for _, q := range b.pairs(p.value) {
				switch q.key.Value {
				case "description":
					in.Description, _ = b.plain(q.value)
				case "deprecationMessage":
				case "required":
					if n := b.scalar(q.value, scopeNone, wantBool); n != nil {
						in.Required, _ = n.Literal.(bool)
					}
				case "default":
					in.Default = b.scalar(q.value, scopeInputDefault, wantString)
				case "type":
					in.Type, _ = b.plain(q.value)
					switch in.Type {
					case "string", "boolean", "number", "choice", "environment":
					default:
						b.errorf(q.value, "Unexpected value '%s'", in.Type)
					}
				case "options":
					for _, item := range b.items(q.value) {
						if option, ok := b.plain(item); ok {
							in.Options = append(in.Options, option)
						}
					}
				default:
					b.errorf(q.key, "Unexpected value '%s'", q.key.Value)
				}
			}
		} else if p.value.ShortTag() != "!!null" {
			b.errorf(p.value, "A mapping was expected")
		}
		all = append(all, in)
	}
	return all
}

// env reads an env key: a mapping of names to values, or one expression that
// gives such a mapping.
func (b *builder) env(y *yaml.Node, s scope) *Node {
	y = resolve(y)
	if y.Kind == yaml.ScalarNode && strings.Contains(y.Value, "${{") {
		return b.node(y, s)
	}
	if y.Kind != yaml.MappingNode {
		b.errorf(y, "A mapping was expected")
		return nil
	}
	for i := 1; i < len(y.Content); i += 2 {
		if v := resolve(y.Content[i]); v.Kind != yaml.ScalarNode {
			b.errorf(v, "A string was expected")
		}
	}
	return b.node(y, s)
}

func (b *builder) defaults(y *yaml.Node, s scope) Defaults {
	var d Defaults
	for _, p := range b.pairs(y) {
		if p.key.Value != "run" {
			b.errorf(p.key, "Unexpected value '%s'", p.key.Value)
			continue
		}
		for _, q := range b.pairs(p.value) {
			switch q.key.Value {
			case "shell":
				d.Shell = b.scalar(q.value, s, wantString)
			case "working-directory":
				d.WorkingDirectory = b.scalar(q.value, s, wantString)
			default:
				b.errorf(q.key, "Unexpected value '%s'", q.key.Value)
			}
		}
	}
	return d
}

func (b *builder) jobs(w *Workflow, y *yaml.Node) {
	y = resolve(y)
	jobKeys := map[string]*yaml.Node{}
	for _, p := range b.pairs(y) {
		id, ok := b.identifier(p.key)
		if !ok {
			continue
		}
		job := &Job{ID: id, Line: p.key.Line, If: success()}
		jobKeys[id] = p.key
		b.job(job, p.key, p.value)
		w.Jobs = append(w.Jobs, job)
	}
	if y.Kind == yaml.MappingNode && len(y.Content) == 0 {
		b.errorf(y, "The workflow must contain at least one job")
	}

	for _, job := range w.Jobs {
		for _, need := range job.Needs {
			if w.Job(need) == nil {
				b.errorf(jobKeys[job.ID], "Job '%s' depends on unknown job '%s'", job.ID, need)
			}
		}
	}
	if cycle := findCycle(w); cycle != nil {
		b.errorf(jobKeys[cycle.ID], "Job '%s' depends on itself through its needs: the jobs form a cycle", cycle.ID)
	}
}

// findCycle gives a job that can never start because it waits, through its
// needs, for itself.
func findCycle(w *Workflow) *Job {
	done := map[string]bool{}
	for progress := true; progress; {
		progress = false
		for _, job := range w.Jobs {
			if done[job.ID] {
				continue
			}
			ready := true
			for _, need := range job.Needs {
				if w.Job(need) != nil && !done[need] {
					ready = false
				}
			}
			if ready {
				done[job.ID] = true
				progress = true
			}
		}
	}
	for _, job := range w.Jobs {
		if !done[job.ID] {
			return job
		}
	}
	return nil
}

func (b *builder) job(job *Job, key, y *yaml.Node) {
	var runsOn, steps, uses *yaml.Node
	for _, p := range b.pairs(y) {
		switch p.key.Value {
		case "name":
			job.Name = b.scalar(p.value, scopeJob, wantString)
		case "needs":
			if p.value.Kind == yaml.ScalarNode {
				if id, ok := b.plain(p.value); ok {
					job.Needs = []string{id}
				}
				break
			}
			for _, item := range b.items(p.value) {
				if id, ok := b.plain(item); ok {
					job.Needs = append(job.Needs, id)
				}
			}
		case "if":
			job.If = b.condition(p.value, scopeJobIf)
		case "runs-on":
			runsOn = p.value
			job.RunsOn = b.node(p.value, scopeJob)
		case "env":
			job.Env = b.env(p.value, scopeJobEnv)
		case "defaults":
			job.Defaults = b.defaults(p.value, scopeDefaults)
		case "outputs":
			for _, q := range b.pairs(p.value) {
				if value := b.scalar(q.value, scopeOutputs, wantString); value != nil {
					job.Outputs = append(job.Outputs, Output{Name: q.key.Value, Value: value})
				}
			}
		case "strategy":
			b.strategy(job, p.value)
		case "continue-on-error":
			job.ContinueOnError = b.scalar(p.value, scopeJob, wantBool)
		case "timeout-minutes":
			job.TimeoutMinutes = b.scalar(p.value, scopeJob, wantNumber)
		case "steps":
			steps = p.value
			b.steps(job, p.value)
		case "uses":
			uses = p.value
			job.Uses, _ = b.plain(p.value)
			job.UsesLine = p.key.Line
		case "container":
			job.Container = b.container(p.value, "container")
		case "services":
			job.Services = b.services(p.value)
		case "with":
			job.With = b.env(p.value, scopeJob)
		case "secrets":
			if v := resolve(p.value); v.Kind == yaml.ScalarNode && v.Value == "inherit" {
				job.InheritSecrets = true
			} else {
				job.Secrets = b.env(p.value, scopeJobEnv)
			}
		case "concurrency":
			job.Concurrency = b.concurrency(p.value, scopeJob)
		case "environment":
			// A name, or a mapping with a name and a url. What else GitHub
			// allows in it is not looked at.
			if v := resolve(p.value); v.Kind == yaml.MappingNode {
				for _, q := range b.pairs(v) {
					switch q.key.Value {
					case "name":
						job.Environment = b.node(q.value, scopeJob)
					case "url":
						job.EnvironmentURL = b.node(q.value, scopeOutputs)
					}
				}
			} else {
				job.Environment = b.node(v, scopeJob)
			}
		case "permissions":
			job.Permissions = b.permissions(p.value)
		default:
			b.errorf(p.key, "Unexpected value '%s'", p.key.Value)
		}
	}
	if uses != nil {
		return
	}
	if runsOn == nil {
		b.missing(key, "runs-on")
	}
	if steps == nil {
		b.missing(key, "steps")
	}
}

// permissions reads a permissions key: read-all, write-all, or a mapping of
// scopes to read, write or none. The names of the scopes are not checked:
// GitHub adds to them.
func (b *builder) permissions(y *yaml.Node) *Permissions {
	y = resolve(y)
	p := &Permissions{Scopes: map[string]string{}}
	switch {
	case y.Kind == yaml.ScalarNode && y.Tag == "!!null":
		return nil
	}
	switch y.Kind {
	case yaml.SequenceNode:
		b.errorf(y, "A sequence was not expected")
	case yaml.ScalarNode:
		if y.Value != "read-all" && y.Value != "write-all" {
			b.errorf(y, "Unexpected value '%s'", y.Value)
		}
		p.All = y.Value
	default:
		for _, q := range b.pairs(y) {
			v := resolve(q.value)
			level := v.Value
			switch {
			case v.Kind == yaml.SequenceNode:
				b.errorf(v, "A sequence was not expected")
			case v.Kind == yaml.MappingNode:
				b.errorf(v, "A mapping was not expected")
			case level != "read" && level != "write" && level != "none",
				level == "read" && q.key.Value == "id-token":
				b.errorf(v, "Unexpected value '%s'", level)
			}
			if _, seen := p.Scopes[q.key.Value]; !seen {
				p.Names = append(p.Names, q.key.Value)
			}
			p.Scopes[q.key.Value] = level
		}
	}
	return p
}

// containerKeys are the keys of a container: of a job, or of a service.
// concurrency reads a concurrency key: the name of a group, or a mapping
// with group and cancel-in-progress.
func (b *builder) concurrency(y *yaml.Node, s scope) *Node {
	y = resolve(y)
	n := b.node(y, s)
	switch n.Kind {
	case Scalar:
		return n
	case Sequence:
		b.errorf(y, "A mapping was expected")
		return n
	}
	for _, e := range n.Entries {
		if e.Key != "group" && e.Key != "cancel-in-progress" {
			b.errorf(y, "Unexpected value '%s'", e.Key)
		}
	}
	if n.Get("group") == nil {
		b.errorf(y, "Required property is missing: group")
	}
	return n
}

var containerKeys = map[string]bool{"image": true, "credentials": true, "env": true, "ports": true, "volumes": true, "options": true}

// container reads the container key of a job, or one service: an image, or a
// mapping that holds the image and what the container is started with.
func (b *builder) container(y *yaml.Node, what string) *Node {
	y = resolve(y)
	n := b.node(y, scopeJobEnv)
	switch n.Kind {
	case Scalar:
		if what != "container" {
			b.errorf(y, "A mapping was expected")
		}
		return n
	case Sequence:
		b.errorf(y, "A mapping was expected")
		return n
	}
	for _, e := range n.Entries {
		if !containerKeys[e.Key] {
			b.errorf(y, "Unexpected value '%s'", e.Key)
		}
	}
	if n.Get("image") == nil {
		b.errorf(y, "Required property is missing: image")
	}
	return n
}

// services reads the services key of a job: containers by the name the job
// reaches them with.
func (b *builder) services(y *yaml.Node) []*Service {
	var list []*Service
	for _, p := range b.pairs(y) {
		list = append(list, &Service{ID: p.key.Value, Line: p.key.Line, Spec: b.container(p.value, "service")})
	}
	return list
}

func (b *builder) strategy(job *Job, y *yaml.Node) {
	for _, p := range b.pairs(y) {
		switch p.key.Value {
		case "fail-fast":
			job.Strategy.FailFast = b.scalar(p.value, scopeStrategy, wantBool)
		case "max-parallel":
			job.Strategy.MaxParallel = b.scalar(p.value, scopeStrategy, wantNumber)
		case "matrix":
			job.Strategy.Matrix = b.matrix(p.value)
		default:
			b.errorf(p.key, "Unexpected value '%s'", p.key.Value)
		}
	}
}

// matrix reads a matrix: an expression, or a mapping whose keys hold a list
// or an expression. What the expressions give is checked when the matrix is
// expanded.
func (b *builder) matrix(y *yaml.Node) *Node {
	y = resolve(y)
	isExpression := func(v *yaml.Node) bool {
		return v.Kind == yaml.ScalarNode && strings.Contains(v.Value, "${{")
	}
	if isExpression(y) {
		return b.node(y, scopeStrategy)
	}
	if y.Kind != yaml.MappingNode {
		b.errorf(y, "A mapping was expected")
		return nil
	}
	for i := 1; i < len(y.Content); i += 2 {
		v := resolve(y.Content[i])
		if v.Kind != yaml.SequenceNode && !isExpression(v) {
			b.errorf(v, "A sequence was expected")
		}
	}
	return b.node(y, scopeStrategy)
}

func (b *builder) steps(job *Job, y *yaml.Node) {
	job.Steps = b.stepList(y, scopeStep, scopeStepIf, false)
}

// stepList reads the steps of a job, or of a composite action when
// composite is set.
func (b *builder) stepList(y *yaml.Node, scopeStep, scopeStepIf scope, composite bool) []*Step {
	var steps []*Step
	y = resolve(y)
	items := b.items(y)
	if y.Kind == yaml.SequenceNode && len(items) == 0 {
		b.errorf(y, "A job must contain at least one step")
	}
	ids := map[string]bool{}
	for i, item := range items {
		step := &Step{Index: i, Line: item.Line, If: success()}
		var run, uses *yaml.Node
		for _, p := range b.pairs(item) {
			switch p.key.Value {
			case "id":
				id, ok := b.identifier(p.value)
				if !ok {
					break
				}
				if ids[strings.ToUpper(id)] {
					b.errorf(p.value, "The identifier '%s' may not be used more than once within the same scope", id)
				}
				ids[strings.ToUpper(id)] = true
				step.ID = id
			case "name":
				step.Name = b.scalar(p.value, scopeStep, wantString)
			case "if":
				step.If = b.condition(p.value, scopeStepIf)
			case "run":
				run = p.value
				step.Run = b.scalar(p.value, scopeStep, wantString)
			case "uses":
				uses = p.value
				step.Uses, _ = b.plain(p.value)
			case "with":
				step.With = b.env(p.value, scopeStep)
			case "shell":
				step.Shell = b.scalar(p.value, scopeStep, wantString)
			case "working-directory":
				step.WorkingDirectory = b.scalar(p.value, scopeStep, wantString)
			case "env":
				step.Env = b.env(p.value, scopeStep)
			case "continue-on-error":
				step.ContinueOnError = b.scalar(p.value, scopeStep, wantBool)
			case "timeout-minutes":
				step.TimeoutMinutes = b.scalar(p.value, scopeStep, wantNumber)
			default:
				b.errorf(p.key, "Unexpected value '%s'", p.key.Value)
			}
		}
		switch {
		case run != nil && uses != nil:
			b.errorf(item, "A step cannot have both 'run' and 'uses'")
		case run == nil && uses == nil:
			if item.Kind == yaml.MappingNode {
				b.errorf(item, "A step must have 'run' or 'uses'")
			}
		case composite && run != nil && step.Shell == nil:
			b.errorf(item, "Required property is missing: shell")
		}
		steps = append(steps, step)
	}
	return steps
}
