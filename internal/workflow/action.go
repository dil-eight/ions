package workflow

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/dil-eight/ions/internal/expr"
)

// Action is an action.yml: what an action takes, what it gives, and how it
// runs.
type Action struct {
	// Path is where the file was read from.
	Path        string
	Name        string
	Description string
	Inputs      []ActionInput
	Outputs     []ActionOutput
	Runs        ActionRuns
}

// ActionInput is one input of an action.
type ActionInput struct {
	Name     string
	Required bool
	// Default is nil for an input without one. It may hold expressions.
	Default *Node
	// Deprecation is the deprecationMessage, or "".
	Deprecation string
}

// ActionOutput is one output of an action. Value is set for the outputs of a
// composite action only: an expression over its steps.
type ActionOutput struct {
	Name  string
	Value *Node
}

// The values of using in the runs of an action, for the actions that are not
// run by Node.
const (
	UsingComposite = "composite"
	UsingDocker    = "docker"
)

// ActionRuns is the runs key of an action.
type ActionRuns struct {
	// Using is "composite", "docker", or "node12", "node16", "node20",
	// "node24" for an action run by Node.
	Using string

	// Main, Pre and Post are the scripts of an action run by Node, relative
	// to the folder of the action. Pre and Post are "" when there are none.
	Main, Pre, Post string
	// PreIf and PostIf say when pre and post run. They are never nil; the
	// default is always().
	PreIf, PostIf *expr.Template

	// Steps are the steps of a composite action.
	Steps []*Step

	// Image is a Dockerfile in the folder of the action, or docker://image.
	Image string
	// Args and Env are given to the container; Entrypoint, PreEntrypoint and
	// PostEntrypoint replace the entrypoint of the image.
	Args                                      []*Node
	Env                                       *Node
	Entrypoint, PreEntrypoint, PostEntrypoint string
}

// IsNode reports whether the action is run by Node.
func (r ActionRuns) IsNode() bool {
	return strings.HasPrefix(r.Using, "node")
}

// NodeVersion gives the major version of Node an action is run with, as
// GitHub runs it: every one with Node 24, those that ask for node12, node16
// and node20 too.
func (r ActionRuns) NodeVersion() int {
	return 24
}

// OldNode reports whether the action asks for a Node before 24, which GitHub
// warns about.
func (r ActionRuns) OldNode() bool {
	return r.IsNode() && r.Using != "node24"
}

// LoadAction reads the action.yml, or action.yaml, in a folder.
func LoadAction(dir string) (*Action, error) {
	var lastErr error
	for _, name := range []string{"action.yml", "action.yaml"} {
		path := dir + string(os.PathSeparator) + name
		data, err := os.ReadFile(path)
		if err != nil {
			if lastErr == nil || !os.IsNotExist(err) {
				lastErr = err
			}
			continue
		}
		return ParseAction(path, data)
	}
	if os.IsNotExist(lastErr) {
		// A folder with only a Dockerfile is an action that runs it, as on
		// GitHub.
		if info, err := os.Stat(dir + string(os.PathSeparator) + "Dockerfile"); err == nil && !info.IsDir() {
			return &Action{Name: "Dockerfile", Runs: ActionRuns{Using: UsingDocker, Image: "Dockerfile"}}, nil
		}
		return nil, fmt.Errorf("neither action.yml nor action.yaml is in %s", dir)
	}
	return nil, lastErr
}

// ParseAction reads an action from the text of its file.
func ParseAction(path string, data []byte) (*Action, error) {
	b := &builder{}
	a := &Action{Path: path}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		b.problems = append(b.problems, yamlProblem(err))
	} else if len(doc.Content) == 0 {
		b.problems = append(b.problems, Problem{Line: 1, Column: 1, Message: "The action file is empty"})
	} else {
		b.action(a, doc.Content[0])
	}
	if len(b.problems) > 0 {
		sort.SliceStable(b.problems, func(i, j int) bool {
			return b.problems[i].Line < b.problems[j].Line
		})
		return nil, &Error{Path: path, Problems: b.problems}
	}
	return a, nil
}

// What a composite action may read: the contexts of a step, and its own
// inputs. The expressions of the outputs read its steps.
var (
	scopeActionStep   = scope{names: scopeOutputs.with("inputs").names, hashFiles: true}
	scopeActionStepIf = scope{names: scopeOutputs.with("inputs").names, status: true, hashFiles: true}
	scopeActionInput  = scope{names: scopeOutputs.with("inputs").names}
)

func (b *builder) action(a *Action, y *yaml.Node) {
	y = resolve(y)
	if y.Kind != yaml.MappingNode {
		b.errorf(y, "A mapping was expected")
		return
	}
	var runs *yaml.Node
	for _, p := range b.pairs(y) {
		switch p.key.Value {
		case "name":
			a.Name, _ = b.plain(p.value)
		case "description", "author", "branding":
		case "inputs":
			for _, q := range b.pairs(p.value) {
				a.Inputs = append(a.Inputs, b.actionInput(q))
			}
		case "outputs":
			for _, q := range b.pairs(p.value) {
				out := ActionOutput{Name: q.key.Value}
				for _, r := range b.pairs(q.value) {
					if r.key.Value == "value" {
						out.Value = b.scalar(r.value, scopeActionStep, wantString)
					}
				}
				a.Outputs = append(a.Outputs, out)
			}
		case "runs":
			runs = p.value
		default:
			// Keys GitHub does not use are not a mistake in an action.
		}
	}
	if runs == nil {
		b.missing(y, "runs")
		return
	}
	b.actionRuns(&a.Runs, runs)
}

func (b *builder) actionInput(p pair) ActionInput {
	in := ActionInput{Name: p.key.Value}
	for _, q := range b.pairs(p.value) {
		switch q.key.Value {
		case "required":
			n := b.scalar(q.value, scopeNone, wantBool)
			in.Required = n != nil && n.Literal == true
		case "default":
			in.Default = b.node(q.value, scopeActionInput)
		case "deprecationMessage":
			in.Deprecation, _ = b.plain(q.value)
		}
	}
	return in
}

func (b *builder) actionRuns(r *ActionRuns, y *yaml.Node) {
	always, _ := expr.ParseCondition("always()")
	r.PreIf, r.PostIf = always, always
	var steps *yaml.Node
	for _, p := range b.pairs(y) {
		text := func() string {
			s, _ := b.plain(p.value)
			return s
		}
		switch p.key.Value {
		case "using":
			r.Using = strings.ToLower(text())
		case "main":
			r.Main = text()
		case "pre":
			r.Pre = text()
		case "post":
			r.Post = text()
		case "pre-if":
			r.PreIf = b.condition(p.value, scopeActionStepIf)
		case "post-if":
			r.PostIf = b.condition(p.value, scopeActionStepIf)
		case "steps":
			steps = p.value
		case "image":
			r.Image = text()
		case "args":
			for _, item := range b.items(p.value) {
				r.Args = append(r.Args, b.node(item, scopeActionStep))
			}
		case "env":
			r.Env = b.env(p.value, scopeActionStep)
		case "entrypoint":
			r.Entrypoint = text()
		case "pre-entrypoint":
			r.PreEntrypoint = text()
		case "post-entrypoint":
			r.PostEntrypoint = text()
		}
	}
	switch {
	case r.Using == "":
		b.missing(y, "using")
	case r.Using == UsingComposite:
		if steps == nil {
			b.missing(y, "steps")
			return
		}
		r.Steps = b.stepList(steps, scopeActionStep, scopeActionStepIf, true)
	case r.Using == UsingDocker:
		if r.Image == "" {
			b.missing(y, "image")
		}
	case r.IsNode():
		if r.Main == "" {
			b.missing(y, "main")
		}
	default:
		b.errorf(y, "The action runs using '%s', which is not one of node12, node16, node20, node24, composite and docker.", r.Using)
	}
}
