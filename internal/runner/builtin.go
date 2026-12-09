package runner

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
)

// builtinKind says which action of GitHub ions does itself, or "". These
// actions talk to services that exist only on GitHub's runners, or to the
// repository of the run, which ions has on this machine.
func builtinKind(uses string) string {
	ref, err := action.ParseRef(uses)
	if err != nil || ref.Kind != action.Remote {
		return ""
	}
	switch strings.ToLower(ref.Owner + "/" + ref.Repo) {
	case "actions/checkout":
		if ref.Path == "" {
			return "checkout"
		}
	case "actions/upload-artifact":
		if ref.Path == "" {
			return "upload-artifact"
		}
	case "actions/download-artifact":
		if ref.Path == "" {
			return "download-artifact"
		}
	case "actions/cache":
		switch ref.Path {
		case "":
			return "cache"
		case "restore":
			return "cache-restore"
		case "save":
			return "cache-save"
		}
	}
	return ""
}

// builtin runs a step of an action that ions does itself. It reports false
// for a step it leaves to the action.
func (s *stepRun) builtin(kind string) (handled bool, conclusion string, exitCode *int) {
	switch kind {
	case "checkout":
		return s.ownCheckout()
	case "upload-artifact":
		c := s.uploadArtifact()
		return true, c, nil
	case "download-artifact":
		c := s.downloadArtifact()
		return true, c, nil
	case "cache", "cache-restore", "cache-save":
		c := s.cacheStep(kind)
		return true, c, nil
	}
	return false, "", nil
}

// inputs gives the with of a step as text, by lower-case name.
func (s *stepRun) withInputs() (map[string]string, error) {
	given := map[string]string{}
	if s.step.With == nil {
		return given, nil
	}
	v, err := s.step.With.Eval(s.ctx)
	if err != nil {
		return nil, fmt.Errorf("The inputs of the step: %v", err)
	}
	if obj, ok := v.(*expr.Object); ok {
		for _, name := range obj.Keys() {
			value, _ := obj.Get(name)
			given[strings.ToLower(name)] = expr.ToString(value)
		}
	}
	return given, nil
}

// lines gives the non-empty lines of an input that holds a list, trimmed.
func lines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func (s *stepRun) info(format string, args ...any) {
	s.output(fmt.Sprintf(format, args...))
}

func (s *stepRun) warning(format string, args ...any) {
	s.j.in.annotate(s.number, "warning", s.j.in.r.mask(fmt.Sprintf(format, args...)))
}

// failure reports an error of the step and gives its outcome.
func (s *stepRun) failure(format string, args ...any) string {
	s.annotateError(s.j.in.r.mask(fmt.Sprintf(format, args...)))
	return event.Failure
}

// nodeFrom is the first major version of each action ions does itself that
// asks for node24, as their action.yml say: the ones before ask for node12,
// node16 or node20.
var nodeFrom = map[string]int{
	"checkout":          5,
	"upload-artifact":   6,
	"download-artifact": 7,
	"cache":             5,
	"cache-restore":     5,
	"cache-save":        5,
}

// builtinOldNode reports whether a step that uses an action ions does itself
// names a version of it that asks for a Node before 24. A version that is not
// vN or vN.x.y, such as a commit, is not known, and is taken as a new one.
func builtinOldNode(kind, uses string) bool {
	ref, err := action.ParseRef(uses)
	if err != nil {
		return false
	}
	v, ok := strings.CutPrefix(ref.Version, "v")
	if !ok {
		return false
	}
	major, _, _ := strings.Cut(v, ".")
	n, err := strconv.Atoi(major)
	return err == nil && n < nodeFrom[kind]
}
