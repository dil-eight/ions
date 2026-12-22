// Package action finds the code behind a uses key: it reads what a step or a
// job asks for, downloads the action from GitHub into a cache, and provides
// the Node that runs JavaScript actions.
package action

import (
	"fmt"
	"strings"
)

// Kind says where the code behind a uses key comes from.
type Kind int

const (
	// Remote is owner/repo[/path]@version, on GitHub.
	Remote Kind = iota
	// Local is a path in the repository of the run, starting with ./
	Local
	// Docker is docker://image.
	Docker
)

// Ref is what a uses key asks for.
type Ref struct {
	// Raw is the key as written.
	Raw  string
	Kind Kind

	// Owner, Repo, Path and Version are those of a Remote ref: the action
	// is in the folder Path of the repository, at the tag, branch or commit
	// Version.
	Owner, Repo, Path, Version string
	// Dir is the folder of a Local ref, relative to the workspace, with
	// slashes.
	Dir string
	// Image is the image of a Docker ref.
	Image string
}

// ParseRef reads the value of a uses key.
func ParseRef(uses string) (Ref, error) {
	r := Ref{Raw: uses}
	switch {
	case uses == "":
		return r, fmt.Errorf("uses is empty")
	case strings.HasPrefix(uses, "docker://"):
		r.Kind, r.Image = Docker, strings.TrimPrefix(uses, "docker://")
		if r.Image == "" {
			return r, fmt.Errorf("Expected format docker://{image}. Actual '%s'", uses)
		}
		return r, nil
	case strings.HasPrefix(uses, "./"), strings.HasPrefix(uses, ".\\"), uses == ".":
		r.Kind, r.Dir = Local, strings.ReplaceAll(uses, "\\", "/")
		return r, nil
	}

	at := strings.LastIndex(uses, "@")
	bad := fmt.Errorf("Expected format {owner}/{repo}[/path]@{ref}. Actual '%s'", uses)
	if at <= 0 || at == len(uses)-1 {
		return r, bad
	}
	path, version := uses[:at], uses[at+1:]
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 || !gitHubName(parts[0]) || !gitHubName(parts[1]) {
		return r, bad
	}
	r.Kind, r.Owner, r.Repo, r.Version = Remote, parts[0], parts[1], version
	if len(parts) == 3 {
		r.Path = strings.Trim(parts[2], "/")
	}
	return r, nil
}

// gitHubName reports whether s can be the name of an owner or a repository
// on GitHub: letters, digits, '-', '_' and '.', and not . or .., which would
// lead the folder of the action in the cache, or the address it is
// downloaded from, out of where they belong.
func gitHubName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// IsWorkflow reports whether a Remote or Local ref names a reusable workflow
// rather than an action.
func (r Ref) IsWorkflow() bool {
	p := r.Path
	if r.Kind == Local {
		p = r.Dir
	}
	lower := strings.ToLower(p)
	return strings.Contains(lower, ".github/workflows/") && (strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml"))
}

// Repository is owner/repo of a Remote ref.
func (r Ref) Repository() string {
	return r.Owner + "/" + r.Repo
}

// ContextName is the name github.action takes for a step that uses the
// action and has no id: two underscores, and owner and repo joined with one.
func (r Ref) ContextName() string {
	switch r.Kind {
	case Remote:
		return "__" + r.Owner + "_" + r.Repo
	case Docker:
		return "__docker_" + sanitize(r.Image)
	case Local:
		return "__self"
	}
	return "__run"
}

func sanitize(s string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
			return c
		}
		return '_'
	}, s)
}
