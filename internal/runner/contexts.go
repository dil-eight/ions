package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dil-eight/ions/internal/expr"
)

// buildGitHub makes the github context of the run. What the options do not
// say is read from the git repository in the workspace, where there is one.
func (r *run) buildGitHub(eventPath string) {
	o := r.o
	get := func(key, fallback string) string {
		if v, ok := o.GitHub[key]; ok {
			return v
		}
		return fallback
	}

	repository := get("repository", "")
	if repository == "" {
		repository = repositoryOf(git(o.Dir, "remote", "get-url", "origin"))
	}
	if repository == "" {
		repository = "local/" + filepath.Base(o.Dir)
	}
	owner, _, _ := strings.Cut(repository, "/")

	// A pull request has a ref and branches of its own, which the payload
	// of the event tells, as GitHub's does. pull_request runs on the merge
	// ref of the pull request; pull_request_target on the base branch, at
	// its commit.
	var headRef, baseRef, pullRef, baseSHA string
	if o.Payload != nil && (o.Event == "pull_request" || o.Event == "pull_request_target") {
		if pr, ok := o.Payload.Get("pull_request"); ok {
			if pro, ok := pr.(*expr.Object); ok {
				nested := func(a, b string) string {
					if x, ok := pro.Get(a); ok {
						if xo, ok := x.(*expr.Object); ok {
							if v, ok := xo.Get(b); ok {
								return expr.ToString(v)
							}
						}
					}
					return ""
				}
				headRef, baseRef = nested("head", "ref"), nested("base", "ref")
				if n, ok := pro.Get("number"); ok && o.Event == "pull_request" {
					pullRef = "refs/pull/" + expr.ToString(n) + "/merge"
				}
				if o.Event == "pull_request_target" && baseRef != "" {
					pullRef, baseSHA = "refs/heads/"+baseRef, nested("base", "sha")
				}
			}
		}
	}
	if ref := eventRef(o.Event, o.Payload); ref != "" {
		pullRef = ref
	}
	if o.Event == "merge_group" {
		// A merge group runs on the branch of the queue, at its commit.
		baseSHA = payloadText(o.Payload, "merge_group", "head_sha")
	}
	sha := get("sha", baseSHA)
	if sha == "" {
		sha = git(o.Dir, "rev-parse", "HEAD")
	}
	ref := get("ref", "")
	if ref == "" {
		ref = pullRef
	}
	if ref == "" {
		ref = git(o.Dir, "symbolic-ref", "-q", "HEAD")
	}
	refName, refType := ref, "branch"
	switch {
	case strings.HasPrefix(ref, "refs/heads/"):
		refName = strings.TrimPrefix(ref, "refs/heads/")
	case strings.HasPrefix(ref, "refs/tags/"):
		refName, refType = strings.TrimPrefix(ref, "refs/tags/"), "tag"
	case strings.HasPrefix(ref, "refs/pull/"):
		refName = strings.TrimPrefix(ref, "refs/pull/")
	}
	if ref == "" {
		refType = ""
	}

	payload := o.Payload
	if payload == nil {
		payload = expr.NewObject()
	}
	if _, ok := payload.Get("inputs"); !ok && o.Event == "workflow_dispatch" {
		// The payload carries the inputs as text.
		inputs := expr.NewObject()
		for _, name := range r.inputs.Keys() {
			v, _ := r.inputs.Get(name)
			inputs.Set(name, expr.ToString(v))
		}
		payload.Set("inputs", inputs)
	}

	workflowName := r.w.Name
	if workflowName == "" {
		workflowName = r.w.Path
	}
	server := get("server_url", "https://github.com")
	actor := get("actor", "ions")
	token, _ := r.secrets.Get("GITHUB_TOKEN")

	g := expr.NewObject()
	for _, kv := range [][2]string{
		{"workflow", workflowName},
		{"workflow_ref", repository + "/" + r.workflowFile() + "@" + ref},
		{"workflow_sha", sha},
		{"event_name", o.Event},
		{"event_path", eventPath},
		{"repository", repository},
		{"repository_owner", owner},
		{"repositoryUrl", "git://github.com/" + repository + ".git"},
		{"sha", sha},
		{"ref", ref},
		{"ref_name", refName},
		{"ref_type", refType},
		{"head_ref", get("head_ref", headRef)},
		{"base_ref", get("base_ref", baseRef)},
		{"actor", actor},
		{"triggering_actor", get("triggering_actor", actor)},
		{"run_id", get("run_id", "1")},
		{"run_number", get("run_number", "1")},
		{"run_attempt", get("run_attempt", "1")},
		{"server_url", server},
		{"api_url", get("api_url", "https://api.github.com")},
		{"graphql_url", get("graphql_url", "https://api.github.com/graphql")},
		{"workspace", ""},
		{"token", expr.ToString(token)},
	} {
		g.Set(kv[0], kv[1])
	}
	g.Set("ref_protected", false)
	g.Set("event", payload)
	// Any other key given is taken as it is.
	for key, value := range o.GitHub {
		if _, ok := g.Get(key); !ok {
			g.Set(key, value)
		}
	}
	r.github = g
}

// repositoryName is the name of the repository without its owner.
func (r *run) repositoryName() string {
	repository, _ := r.github.Get("repository")
	name := expr.ToString(repository)
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(c rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, c) || c < ' ' {
			return '_'
		}
		return c
	}, name)
	if strings.Trim(name, ". ") == "" {
		return "workspace"
	}
	return name
}

// workflowFile is the path of the workflow file in its repository, with
// slashes: its path from the folder of the repository, or from the .github
// folder it lies in when that is elsewhere.
func (r *run) workflowFile() string {
	abs, err := filepath.Abs(r.w.Path)
	if err != nil {
		return filepath.ToSlash(r.w.Path)
	}
	if rel, err := filepath.Rel(r.o.Dir, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	slashed := filepath.ToSlash(abs)
	if i := strings.LastIndex(slashed, "/.github/"); i >= 0 {
		return slashed[i+1:]
	}
	return filepath.ToSlash(r.w.Path)
}

// writePayload writes the payload of the event where GITHUB_EVENT_PATH
// points.
func (r *run) writePayload() (string, error) {
	payload := r.o.Payload
	if payload == nil {
		payload = expr.NewObject()
	}
	file := filepath.Join(r.temp, "event.json")
	return file, os.WriteFile(file, []byte(expr.ToJSON(payload)+"\n"), 0o644)
}

// git runs git in a folder and gives what it prints, or "" when it fails.
func git(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// repositoryOf takes owner/name out of the URL of a GitHub remote.
func repositoryOf(remote string) string {
	remote = strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/", "http://github.com/", "git://github.com/"} {
		if strings.HasPrefix(remote, prefix) {
			return strings.Trim(strings.TrimPrefix(remote, prefix), "/")
		}
	}
	if i := strings.Index(remote, "@github.com/"); i >= 0 && strings.HasPrefix(remote, "https://") {
		return strings.Trim(remote[i+len("@github.com/"):], "/")
	}
	return ""
}

// copyObject gives an object with the same keys and values.
func copyObject(o *expr.Object) *expr.Object {
	c := expr.NewObject()
	if o == nil {
		return c
	}
	for _, key := range o.Keys() {
		v, _ := o.Get(key)
		c.Set(key, v)
	}
	return c
}

// plain turns a value of the expression language into what encoding/json
// writes: maps do not keep their order there, so objects become a type that
// does.
func plain(v expr.Value) any {
	if v == nil {
		return nil
	}
	return json.RawMessage(compactJSON(v))
}

func compactJSON(v expr.Value) string {
	switch v := v.(type) {
	case *expr.Array:
		parts := make([]string, len(v.Items))
		for i, item := range v.Items {
			parts[i] = compactJSON(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case *expr.Object:
		var parts []string
		for _, key := range v.Keys() {
			item, _ := v.Get(key)
			parts = append(parts, expr.ToJSON(key)+":"+compactJSON(item))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	return expr.ToJSON(v)
}

// stringMap turns an object of strings into a map.
func stringMap(o *expr.Object) map[string]string {
	if o == nil || o.Len() == 0 {
		return nil
	}
	m := map[string]string{}
	for _, key := range o.Keys() {
		v, _ := o.Get(key)
		m[key] = expr.ToString(v)
	}
	return m
}

// defaultBranchEvents run on the default branch of the repository, as GitHub
// ran them in dil-eight/ions-fidelity: a delete is not of the ref it deleted,
// a workflow_run not of the branch of the run it follows, and a schedule runs
// the workflow of the default branch.
var defaultBranchEvents = map[string]bool{
	"issues": true, "issue_comment": true, "repository_dispatch": true, "delete": true, "workflow_run": true,
	"schedule": true,
}

// eventRef gives the ref GitHub gives a run of an event from its payload, or
// "" when the payload does not tell or the event is not one of those.
func eventRef(event string, payload *expr.Object) string {
	if payload == nil {
		return ""
	}
	text := func(keys ...string) string { return payloadText(payload, keys...) }
	switch {
	case defaultBranchEvents[event]:
		if b := text("repository", "default_branch"); b != "" {
			return "refs/heads/" + b
		}
	case event == "create":
		switch name := text("ref"); text("ref_type") {
		case "tag":
			return "refs/tags/" + name
		case "branch":
			return "refs/heads/" + name
		}
	case event == "merge_group":
		return text("merge_group", "head_ref")
	case event == "release":
		if tag := text("release", "tag_name"); tag != "" {
			return "refs/tags/" + tag
		}
	}
	return ""
}

// payloadText is the text at keys in the payload of an event, or "".
func payloadText(payload *expr.Object, keys ...string) string {
	if payload == nil {
		return ""
	}
	var v any = payload
	for _, k := range keys {
		o, ok := v.(*expr.Object)
		if !ok {
			return ""
		}
		if v, ok = o.Get(k); !ok {
			return ""
		}
	}
	return expr.ToString(v)
}
