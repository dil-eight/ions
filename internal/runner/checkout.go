package runner

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/dil-eight/ions/internal/action"
	"github.com/dil-eight/ions/internal/event"
	"github.com/dil-eight/ions/internal/expr"
	"github.com/dil-eight/ions/internal/workflow"
)

// isCheckout reports whether a uses value names actions/checkout, whatever
// its version.
func isCheckout(uses string) bool {
	return builtinKind(uses) == "checkout"
}

// ownCheckout runs a step of actions/checkout that asks for the repository of
// the run itself, as it is on this machine. It reports false for a step that
// needs the real action: another repository, another folder, another ref.
//
// Without --in-place the workspace of the job is empty, and is filled from
// the local repository: a clone of its HEAD, with the uncommitted changes and
// the files git does not ignore put over it. With --in-place the steps run in
// the folder itself, and there is nothing to check out.
func (s *stepRun) ownCheckout() (handled bool, conclusion string, exitCode *int) {
	j := s.j
	r := j.in.r
	given := map[string]string{}
	if s.step.With != nil {
		if v, err := s.step.With.Eval(s.ctx); err == nil {
			if obj, ok := v.(*expr.Object); ok {
				for _, name := range obj.Keys() {
					value, _ := obj.Get(name)
					given[name] = expr.ToString(value)
				}
			}
		}
	}
	github := func(key string) string {
		g, _ := j.named.Get("github")
		if obj, ok := g.(*expr.Object); ok {
			v, _ := obj.Get(key)
			return expr.ToString(v)
		}
		return ""
	}

	repository := github("repository")
	if given["repository"] != "" && !strings.EqualFold(given["repository"], repository) {
		return false, "", nil
	}
	if p := given["path"]; p != "" && path.Clean(strings.ReplaceAll(p, `\`, "/")) != "." {
		return false, "", nil
	}
	if ref := given["ref"]; ref != "" && ref != github("ref") && ref != github("sha") && ref != github("ref_name") {
		return false, "", nil
	}

	if r.o.InPlace {
		s.output("The steps run in " + j.workspace + ", so there is nothing to check out.")
		s.registerCheckoutPost()
		return true, event.Success, nil
	}
	s.output("Syncing repository: " + repository)
	s.output("Copying " + r.o.Dir + " to " + j.workspace)
	if err := fillWorkspace(j.in.soft, r.o.Dir, j.workspace); err != nil {
		s.annotateError(r.mask(err.Error()))
		return true, event.Failure, nil
	}
	s.registerCheckoutPost()
	return true, event.Success, nil
}

// registerCheckoutPost gives the step the post that the real checkout has,
// which does nothing here: the steps of a job are the same as on GitHub.
func (s *stepRun) registerCheckoutPost() {
	s.registerPost("always()", nil)
}

// registerPost makes the step one that has a post, which runs when the job
// ends, if cond holds then. A nil fn is a post that does nothing. It gives
// the actionRun of the step.
func (s *stepRun) registerPost(cond string, fn func(s *stepRun) (string, *int)) *actionRun {
	if act := s.j.acts[s.j.keyOf(s.f, s.step)]; act != nil && act.shortcut {
		return act
	}
	always, _ := expr.ParseCondition("always()")
	when, _ := expr.ParseCondition(cond)
	ref, _ := action.ParseRef(s.step.Uses)
	act := &actionRun{
		step: s.step, f: s.f, state: map[string]string{}, contextName: s.action, registered: true, shortcut: true, postFn: fn,
		loaded: &loaded{ref: ref, action: &workflow.Action{Runs: workflow.ActionRuns{Using: "node20", Post: "post", PreIf: always, PostIf: when}}},
	}
	s.j.acts[s.j.keyOf(s.f, s.step)] = act
	s.j.posts = append(s.j.posts, act)
	return act
}

// fillWorkspace puts the repository in src into the folder dst: a clone of
// its HEAD, so that git works there, and over it the changes that are not
// committed. A folder that is not a repository is copied, but for .git.
func fillWorkspace(ctx context.Context, src, dst string) error {
	if err := emptyFolder(dst); err != nil {
		return err
	}
	git := func(dir string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			if e, ok := err.(*exec.ExitError); ok && len(e.Stderr) > 0 {
				return out, fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(e.Stderr)))
			}
			return out, fmt.Errorf("git %s: %v", args[0], err)
		}
		return out, nil
	}
	split := func(out []byte) []string {
		var names []string
		for _, n := range strings.Split(string(out), "\x00") {
			if n != "" {
				names = append(names, n)
			}
		}
		return names
	}

	if _, err := git(src, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		// Not a repository, or one without a commit.
		var names []string
		if out, err := git(src, "ls-files", "-z", "--cached", "--others", "--exclude-standard"); err == nil {
			names = split(out)
		} else {
			names, err = walkFiles(src)
			if err != nil {
				return err
			}
		}
		return copyFiles(src, dst, names)
	}

	if _, err := git(src, "clone", "--quiet", "--local", "--no-hardlinks", ".", dst); err != nil {
		return err
	}
	changed, err := git(src, "diff", "-z", "--name-only", "HEAD")
	if err != nil {
		return err
	}
	untracked, err := git(src, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	return copyFiles(src, dst, append(split(changed), split(untracked)...))
}

// emptyFolder removes what is in a folder and keeps the folder.
func emptyFolder(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// walkFiles lists the files of a folder, but for .git, with slashes.
func walkFiles(root string) ([]string, error) {
	var names []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	return names, err
}

// copyFiles copies the named files of src into dst, with their modes, and
// removes from dst the ones that are not in src any more.
func copyFiles(src, dst string, names []string) error {
	for _, name := range names {
		from := filepath.Join(src, filepath.FromSlash(name))
		to := filepath.Join(dst, filepath.FromSlash(name))
		info, err := os.Lstat(from)
		if os.IsNotExist(err) {
			if err := os.RemoveAll(to); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		switch {
		case info.IsDir():
			// A folder git lists is a submodule or a nested repository.
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(from)
			if err != nil {
				return err
			}
			os.RemoveAll(to)
			if err := os.Symlink(target, to); err != nil {
				return err
			}
		default:
			if err := copyFile(from, to, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(from, to string, mode os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	os.Remove(to)
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
