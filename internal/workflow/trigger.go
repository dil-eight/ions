package workflow

import (
	"fmt"
	"regexp"
	"strings"
)

// Trigger is one event under on, with the filters it is given. A filter
// that is not there, or is an empty list, is nil.
type Trigger struct {
	Event string
	// Types are the activity types the event is asked for.
	Types []string
	// Branches and Tags are patterns for the ref of a push, and Branches
	// for the base branch of a pull request; the Ignore lists leave out
	// what they match.
	Branches, BranchesIgnore []string
	Tags, TagsIgnore         []string
	// Paths are patterns for the files that changed.
	Paths, PathsIgnore []string
	// Workflows are the names, or patterns of them, of the workflows whose
	// runs a workflow_run is for.
	Workflows []string
}

// Occurrence is one event that may start a workflow, as far as it is known.
type Occurrence struct {
	// Event is the name of the event.
	Event string
	// Ref is the full ref a push is for: refs/heads/main, refs/tags/v1.
	// Empty means it is not known.
	Ref string
	// BaseRef is the name of the base branch of a pull request, or "" when
	// it is not known.
	BaseRef string
	// Action is the activity type, the action of the payload, or "".
	Action string
	// Workflow and Branch are, for workflow_run, the name of the workflow
	// and the branch of the run it follows; Branch is, for merge_group, the
	// base branch of the queue.
	Workflow, Branch string
	// Changed are the files that changed, with paths from the root of the
	// repository, when ChangedKnown says they are known.
	Changed      []string
	ChangedKnown bool
}

// pullRequestTypes are the activity types a pull request event is for when
// the workflow names none, as GitHub's documentation gives them.
var pullRequestTypes = []string{"opened", "synchronize", "reopened"}

// Trigger gives what the workflow says of an event, or nil when it does not
// name it.
func (w *Workflow) Trigger(event string) *Trigger {
	for _, t := range w.Triggers {
		if t.Event == event {
			return t
		}
	}
	return nil
}

// Starts tells whether the event starts the workflow on GitHub, and when it
// does not, why. What is not known of the event is not held against it: a
// filter on it lets the workflow start. The error is for a pattern GitHub
// refuses.
func (w *Workflow) Starts(o Occurrence) (bool, string, error) {
	t := w.Trigger(o.Event)
	if t == nil {
		return false, fmt.Sprintf("the workflow does not start on %s, but on %s", o.Event, strings.Join(w.Events, ", ")), nil
	}
	switch {
	case len(t.Types) > 0 && o.Event == "push":
		// A push has no activity type, so none that is asked for is it.
		return false, "a push has none of the types of on.push.types", nil
	case len(t.Types) > 0 && o.Action != "" && !contains(t.Types, o.Action):
		return false, fmt.Sprintf("the type '%s' is not among on.%s.types", o.Action, o.Event), nil
	case len(t.Types) == 0 && o.Action != "" && pullRequest(o.Event) && !contains(pullRequestTypes, o.Action):
		return false, fmt.Sprintf("without on.%s.types the event starts the workflow for %s, and the type is '%s'",
			o.Event, strings.Join(pullRequestTypes, ", "), o.Action), nil
	}

	paths := false
	switch {
	case o.Event == "workflow_run":
		return workflowRunStarts(t, o)
	case o.Event == "merge_group":
		// A merge group is held to the filters of branches with its base
		// branch, and not to paths (recorded in dil-eight/ions-merge-queue).
		if t.Branches == nil && t.BranchesIgnore == nil && (t.Tags != nil || t.TagsIgnore != nil) {
			return false, "on.merge_group has filters, and none for a branch", nil
		}
		if o.Branch == "" {
			break
		}
		if t.Branches != nil {
			if ok, err := matchAny(o.Event, "branches", t.Branches, o.Branch); err != nil || !ok {
				return false, fmt.Sprintf("the base branch '%s' is not among on.merge_group.branches", o.Branch), err
			}
		} else if t.BranchesIgnore != nil {
			if ok, err := matchAny(o.Event, "branches-ignore", t.BranchesIgnore, o.Branch); err != nil || ok {
				return false, fmt.Sprintf("the base branch '%s' is among on.merge_group.branches-ignore", o.Branch), err
			}
		}
	case o.Event == "push":
		name, tag := strings.CutPrefix(o.Ref, "refs/tags/")
		if !tag {
			var branch bool
			if name, branch = strings.CutPrefix(o.Ref, "refs/heads/"); !branch {
				// The ref is not known, or is neither a branch nor a tag.
				return true, "", nil
			}
		}
		// A push of a tag is held to the filters of tags and one of a
		// branch to those of branches. When only the others are there,
		// the workflow does not start for this kind of ref.
		kind, list, ignore, other := "branch", t.Branches, t.BranchesIgnore, t.Tags != nil || t.TagsIgnore != nil
		if tag {
			kind, list, ignore, other = "tag", t.Tags, t.TagsIgnore, t.Branches != nil || t.BranchesIgnore != nil
		}
		key := map[string]string{"branch": "branches", "tag": "tags"}[kind]
		switch {
		case list == nil && ignore == nil && other:
			return false, fmt.Sprintf("on.push has filters, and none for a %s", kind), nil
		case list != nil:
			if ok, err := matchAny(o.Event, key, list, name); err != nil || !ok {
				return false, fmt.Sprintf("the %s '%s' is not among on.push.%s", kind, name, key), err
			}
		case ignore != nil:
			if ok, err := matchAny(o.Event, key+"-ignore", ignore, name); err != nil || ok {
				return false, fmt.Sprintf("the %s '%s' is among on.push.%s-ignore", kind, name, key), err
			}
		}
		// The files that changed are not looked at for a tag.
		paths = !tag
	case pullRequest(o.Event):
		paths = true
		// A pull request is held to the filters of branches, as a push of a
		// branch is: with only tags or tags-ignore it does not start.
		if t.Branches == nil && t.BranchesIgnore == nil && (t.Tags != nil || t.TagsIgnore != nil) {
			return false, fmt.Sprintf("on.%s has filters, and none for a branch", o.Event), nil
		}
		if o.BaseRef == "" {
			break
		}
		if t.Branches != nil {
			if ok, err := matchAny(o.Event, "branches", t.Branches, o.BaseRef); err != nil || !ok {
				return false, fmt.Sprintf("the base branch '%s' is not among on.%s.branches", o.BaseRef, o.Event), err
			}
		} else if t.BranchesIgnore != nil {
			if ok, err := matchAny(o.Event, "branches-ignore", t.BranchesIgnore, o.BaseRef); err != nil || ok {
				return false, fmt.Sprintf("the base branch '%s' is among on.%s.branches-ignore", o.BaseRef, o.Event), err
			}
		}
	}
	if !paths || !o.ChangedKnown {
		return true, "", nil
	}
	if t.Paths != nil {
		for _, file := range o.Changed {
			ok, err := matchAny(o.Event, "paths", t.Paths, file)
			if err != nil {
				return false, "", err
			}
			if ok {
				return true, "", nil
			}
		}
		return false, fmt.Sprintf("no file that changed is among on.%s.paths", o.Event), nil
	}
	if t.PathsIgnore != nil {
		for _, file := range o.Changed {
			ok, err := matchAny(o.Event, "paths-ignore", t.PathsIgnore, file)
			if err != nil {
				return false, "", err
			}
			if !ok {
				return true, "", nil
			}
		}
		return false, fmt.Sprintf("every file that changed is among on.%s.paths-ignore", o.Event), nil
	}
	return true, "", nil
}

func pullRequest(event string) bool {
	return event == "pull_request" || event == "pull_request_target"
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// matchAny tells whether the patterns of a filter take the name. A pattern
// that starts with ! takes back what the patterns before it took, so the
// last pattern that fits decides, and a list of such patterns alone takes
// nothing.
func matchAny(event, key string, patterns []string, name string) (bool, error) {
	matched := false
	for _, pattern := range patterns {
		glob, negative := strings.CutPrefix(pattern, "!")
		re, err := compileGlob(glob)
		if err != nil {
			return false, fmt.Errorf("%s event contained invalid %s patterns: %s", event, key, pattern)
		}
		if re.MatchString(name) {
			matched = !negative
		}
	}
	return matched, nil
}

// MatchFilter tells whether a pattern of a filter fits a name, the whole of
// it: a branch, a tag or a path.
//
//   - any characters but /        **    any characters
//     ?     the character before it, or not
//   - the character before it, once or more
//     [a-c] one of the characters, [^a-c] any other; never /
//     \     the next character as it is
func MatchFilter(pattern, name string) (bool, error) {
	re, err := compileGlob(pattern)
	if err != nil {
		return false, err
	}
	return re.MatchString(name), nil
}

func compileGlob(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString(`^(?s:`)
	runes := []rune(pattern)
	atom := false // whether something stands before, for ? and + to repeat
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == '\\' && i+1 < len(runes):
			i++
			b.WriteString(regexp.QuoteMeta(string(runes[i])))
			atom = true
		case c == '*' && i+1 < len(runes) && runes[i+1] == '*':
			i++
			// Between two slashes, or before the first, ** is also no
			// folder at all: a/**/b is a/b too.
			if (i == 1 || runes[i-2] == '/') && i+1 < len(runes) && runes[i+1] == '/' {
				i++
				b.WriteString(`(?:.*/)?`)
				atom = false
			} else {
				b.WriteString(`(?:.*)`)
				atom = true
			}
		case c == '*':
			b.WriteString(`(?:[^/]*)`)
			atom = true
		case (c == '?' || c == '+') && atom:
			b.WriteRune(c)
			atom = false
		case c == '[':
			end := -1
			for j := i + 1; j < len(runes); j++ {
				if runes[j] == '\\' {
					j++
				} else if runes[j] == ']' && j > i+1 {
					end = j
					break
				}
			}
			if end < 0 {
				b.WriteString(`\[`)
				atom = true
				break
			}
			set := runes[i+1 : end]
			if set[0] == '!' {
				return nil, fmt.Errorf("invalid pattern %s", pattern)
			}
			negative := set[0] == '^'
			if negative {
				set = set[1:]
			}
			var class strings.Builder
			for j := 0; j < len(set); j++ {
				switch {
				case set[j] == '\\' && j+1 < len(set):
					j++
					class.WriteString(regexp.QuoteMeta(string(set[j])))
				case set[j] == '/':
					// A set never takes a slash.
				case set[j] == '-' && j > 0 && j+1 < len(set):
					class.WriteRune('-')
				default:
					class.WriteString(regexp.QuoteMeta(string(set[j])))
				}
			}
			switch {
			case negative:
				b.WriteString(`[^/` + class.String() + `]`)
			case class.Len() == 0:
				b.WriteString(`[^\x{0}-\x{10FFFF}]`)
			default:
				b.WriteString(`[` + class.String() + `]`)
			}
			i = end
			atom = true
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
			atom = true
		}
	}
	b.WriteString(`)$`)
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("invalid pattern %s", pattern)
	}
	return re, nil
}

// workflowRunStarts holds a workflow_run to its filters, as GitHub took them:
// workflows to the name of the workflow whose run it is, as a pattern and
// without case; branches to the branch of that run, while tags alone start
// nothing; paths are not looked at, and without types every activity counts.
func workflowRunStarts(t *Trigger, o Occurrence) (bool, string, error) {
	if len(t.Workflows) == 0 {
		return false, "on.workflow_run names no workflows", nil
	}
	if o.Workflow != "" {
		found := false
		for _, pattern := range t.Workflows {
			ok, err := MatchFilter(strings.ToLower(pattern), strings.ToLower(o.Workflow))
			if err != nil {
				return false, "", fmt.Errorf("workflow_run event contained invalid workflows patterns: %s", pattern)
			}
			found = found || ok
		}
		if !found {
			return false, fmt.Sprintf("the workflow '%s' is not among on.workflow_run.workflows", o.Workflow), nil
		}
	}
	if t.Branches == nil && t.BranchesIgnore == nil && (t.Tags != nil || t.TagsIgnore != nil) {
		return false, "on.workflow_run has filters, and none for a branch", nil
	}
	if o.Branch == "" {
		return true, "", nil
	}
	if t.Branches != nil {
		if ok, err := matchAny(o.Event, "branches", t.Branches, o.Branch); err != nil || !ok {
			return false, fmt.Sprintf("the branch '%s' is not among on.workflow_run.branches", o.Branch), err
		}
	} else if t.BranchesIgnore != nil {
		if ok, err := matchAny(o.Event, "branches-ignore", t.BranchesIgnore, o.Branch); err != nil || ok {
			return false, fmt.Sprintf("the branch '%s' is among on.workflow_run.branches-ignore", o.Branch), err
		}
	}
	return true, "", nil
}
