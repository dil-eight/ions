package runner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
// needs the real action: another repository, or a ref that the repository
// here does not have.
//
// Without --in-place the workspace of the job is empty, and is filled from
// the local repository as the action fills it from GitHub: the commit that
// is asked for, as deep as fetch-depth says, with the uncommitted changes
// and the files git does not ignore put over it when the commit is the one
// that is checked out here. With --in-place the steps run in the folder
// itself, and only a checkout into another path has something to do.
func (s *stepRun) ownCheckout() (handled bool, conclusion string, exitCode *int) {
	j := s.j
	r := j.in.r
	given, _ := s.withInputs()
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
	target := j.workspace
	elsewhere := false
	if p := given["path"]; p != "" {
		p = strings.ReplaceAll(p, `\`, "/")
		target = filepath.Join(j.workspace, filepath.FromSlash(p))
		if host, ok := j.hostOfBoxPath(p); j.inBox() != nil && strings.HasPrefix(p, "/") && ok {
			// A path of the container, as github.workspace is in a job
			// whose container stands in for the runner.
			target = host
		}
		elsewhere = target != filepath.Clean(j.workspace)
	}
	want := checkoutSpec{
		ref: given["ref"], depth: 1, cone: true,
		tags:    strings.EqualFold(given["fetch-tags"], "true"),
		lfs:     strings.EqualFold(given["lfs"], "true"),
		nested:  strings.EqualFold(given["submodules"], "recursive"),
		sparse:  lines(given["sparse-checkout"]),
		context: github("ref"),
	}
	want.submodules = want.nested || strings.EqualFold(given["submodules"], "true")
	if v, ok := given["fetch-depth"]; ok && strings.TrimSpace(v) != "" {
		// As the action reads it: what is not a number, or is below zero,
		// is all of the history.
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			want.depth = n
		} else {
			want.depth = 0
		}
	}
	if strings.EqualFold(given["sparse-checkout-cone-mode"], "false") {
		want.cone = false
	}
	if want.ref == github("sha") || want.ref == github("ref") {
		// The commit of the run, which here is the one that is checked out.
		if want.ref == github("sha") {
			want.context = ""
		}
		want.ref = ""
	}
	if !want.resolve(j.in.soft, r.o.Dir) {
		return false, "", nil
	}
	s.registerCheckoutPost()

	if elsewhere {
		rel, err := filepath.Rel(j.workspace, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			s.annotateError(fmt.Sprintf("Repository path '%s' is not under '%s'", target, j.workspace))
			return true, event.Failure, nil
		}
	} else if r.o.InPlace {
		if want.sha != "" && !want.head {
			s.warning("The steps run in %s itself, so '%s' is not checked out there.", j.workspace, given["ref"])
		}
		s.output("The steps run in " + j.workspace + ", so there is nothing to check out.")
		s.outputs.Set("ref", want.out)
		s.outputs.Set("commit", want.sha)
		return true, event.Success, nil
	}
	s.output("Syncing repository: " + repository)
	s.output("Copying " + r.o.Dir + " to " + target)
	if err := j.checkoutInto(r.o.Dir, target, want); err != nil {
		s.annotateError(r.mask(err.Error()))
		return true, event.Failure, nil
	}
	s.outputs.Set("ref", want.out)
	s.outputs.Set("commit", want.sha)
	return true, event.Success, nil
}

// checkoutInto fills target with what want asks for from the repository in
// src. In a job in a container the workspace is the container's as well:
// the commit is checked out in a folder of the job that no container sees,
// and copied over through the os.Root of the workspace, so that a link the
// container put in its way leads nowhere else on this machine.
func (j *jobRun) checkoutInto(src, target string, want checkoutSpec) error {
	if j.shares() == nil {
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
		return fillWorkspace(j.in.soft, src, target, want)
	}
	tmp, err := os.MkdirTemp(j.private, "checkout-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := fillWorkspace(j.in.soft, src, tmp, want); err != nil {
		return err
	}
	if err := j.emptyIn(target); err != nil {
		return err
	}
	return j.copyTreeIn(tmp, target)
}

// checkoutSpec is what a checkout step asks for, and what that is in the
// repository on this machine.
type checkoutSpec struct {
	ref        string   // the input: a branch, a tag, a commit, or nothing
	context    string   // github.ref, which a step without ref checks out
	depth      int      // 0 is all of the history, with the branches and tags
	tags       bool     // fetch-tags
	sparse     []string // sparse-checkout
	cone       bool
	submodules bool
	nested     bool // submodules of submodules too
	lfs        bool

	sha    string // the commit, or "" where there is no repository
	branch string // the branch to be on, or ""
	tag    string // the tag that is checked out, or ""
	head   bool   // the commit is the one checked out in the repository
	out    string // the output ref of the action
}

// resolve finds the commit in the repository in src, as the action finds it
// on GitHub: a branch before a tag of the same name. A branch that is only
// known as one of origin counts. It reports false when the repository does
// not have what is asked for.
func (c *checkoutSpec) resolve(ctx context.Context, src string) bool {
	commit := func(name string) string {
		out, err := gitIn(ctx, src, nil, "rev-parse", "--verify", "--quiet", name+"^{commit}")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	head := commit("HEAD")
	if head == "" {
		// Not a repository, or one without a commit: the files are copied.
		return c.ref == ""
	}
	branch := func(name string) bool {
		for _, at := range []string{"refs/heads/", "refs/remotes/origin/"} {
			if sha := commit(at + name); sha != "" {
				c.sha, c.branch = sha, name
				return true
			}
		}
		return false
	}
	tag := func(name string) bool {
		if sha := commit("refs/tags/" + name); sha != "" {
			c.sha, c.tag = sha, name
			return true
		}
		return false
	}
	c.out = c.ref
	found := false
	switch {
	case c.ref == "":
		// The commit that is checked out here stands for the one of the run.
		c.sha, c.out, found = head, c.context, true
		if name, ok := strings.CutPrefix(c.context, "refs/heads/"); ok {
			c.branch = name
		}
	case fullSHA.MatchString(c.ref):
		c.sha, c.out = commit(c.ref), ""
		found = c.sha != ""
	case strings.HasPrefix(c.ref, "refs/heads/"):
		found = branch(strings.TrimPrefix(c.ref, "refs/heads/"))
	case strings.HasPrefix(c.ref, "refs/tags/"):
		found = tag(strings.TrimPrefix(c.ref, "refs/tags/"))
	case strings.HasPrefix(c.ref, "refs/"):
		c.sha = commit(c.ref)
		found = c.sha != ""
	default:
		found = branch(c.ref) || tag(c.ref)
	}
	c.head = found && c.sha == head
	return found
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

// gitIn runs git in a folder without the hooks of this machine, and gives
// what it wrote. A failure carries what git said.
func gitIn(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok && len(e.Stderr) > 0 {
			return out, fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(e.Stderr)))
		}
		return out, fmt.Errorf("git %s: %v", args[0], err)
	}
	return out, nil
}

// fillWorkspace puts the repository in src into the folder dst: the commit
// that is asked for, fetched from src as the action fetches it from GitHub,
// so that git works there, and over it the changes that are not committed,
// when that commit is the one checked out in src. A folder that is not a
// repository is copied, but for .git.
func fillWorkspace(ctx context.Context, src, dst string, want checkoutSpec) error {
	if err := emptyFolder(dst); err != nil {
		return err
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

	if want.sha == "" {
		// Not a repository, or one without a commit.
		var names []string
		if out, err := gitIn(ctx, src, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard"); err == nil {
			names = split(out)
		} else {
			names, err = walkFiles(src)
			if err != nil {
				return err
			}
		}
		return copyFiles(src, dst, names)
	}

	origin, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	git := func(args ...string) error {
		_, err := gitIn(ctx, dst, nil, args...)
		return err
	}
	if err := git("-c", "init.defaultBranch=main", "init", "--quiet"); err != nil {
		return err
	}
	if err := git("remote", "add", "origin", origin); err != nil {
		return err
	}
	// The commit goes where the action puts it: under the branch of origin,
	// under the tag, or nowhere for a commit that is asked for by itself.
	at, spec := want.sha, want.sha
	switch {
	case want.branch != "":
		at = "refs/remotes/origin/" + want.branch
		spec = "+" + want.sha + ":" + at
	case want.tag != "":
		at = "refs/tags/" + want.tag
		spec = "+" + at + ":" + at
	}
	fetch := []string{"-c", "uploadpack.allowAnySHA1InWant=true", "-c", "protocol.file.allow=always", "fetch", "--quiet"}
	if want.depth == 0 {
		// All that the repository here knows of the branches and the tags.
		all := append(append([]string{}, fetch...), "--no-tags", "origin",
			"+refs/remotes/origin/*:refs/remotes/origin/*", "+refs/tags/*:refs/tags/*")
		if err := git(all...); err != nil {
			return err
		}
		git("update-ref", "-d", "refs/remotes/origin/HEAD")
		if err := git(append(append([]string{}, fetch...), "--no-tags", "origin", "+refs/heads/*:refs/remotes/origin/*")...); err != nil {
			return err
		}
	} else {
		fetch = append(fetch, "--depth="+strconv.Itoa(want.depth))
	}
	if !want.tags || want.depth == 0 {
		fetch = append(fetch, "--no-tags")
	}
	if err := git(append(fetch, "origin", spec)...); err != nil {
		return err
	}

	if len(want.sparse) > 0 {
		if want.cone {
			if err := git(append([]string{"sparse-checkout", "set", "--cone"}, want.sparse...)...); err != nil {
				return err
			}
		} else {
			if err := git("config", "core.sparseCheckout", "true"); err != nil {
				return err
			}
			info := filepath.Join(dst, ".git", "info")
			if err := os.MkdirAll(info, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(info, "sparse-checkout"), []byte(strings.Join(want.sparse, "\n")+"\n"), 0o644); err != nil {
				return err
			}
		}
	}
	// Without lfs the files of Git LFS stay the pointers they are in git.
	restore := func() {}
	if want.lfs {
		if _, err := exec.LookPath("git-lfs"); err != nil {
			return fmt.Errorf("Unable to locate executable file: git-lfs. Please verify either the file path exists or the file can be found within a directory specified by the PATH environment variable. Also check the file mode to verify the file is executable.")
		}
		if err := git("lfs", "install", "--local"); err != nil {
			return err
		}
		if err := git("lfs", "fetch", "origin", want.sha); err != nil {
			return err
		}
	} else {
		git("config", "filter.lfs.smudge", "git-lfs smudge --skip -- %f")
		git("config", "filter.lfs.process", "git-lfs filter-process --skip")
		restore = func() {
			git("config", "--unset", "filter.lfs.smudge")
			git("config", "--unset", "filter.lfs.process")
		}
	}
	if want.branch != "" {
		err = git("checkout", "--quiet", "--force", "-B", want.branch, "--track", at)
	} else {
		err = git("-c", "advice.detachedHead=false", "checkout", "--quiet", "--force", at)
	}
	restore()
	if err != nil {
		return err
	}

	if want.head {
		changed, err := gitIn(ctx, src, nil, "diff", "-z", "--name-only", "HEAD")
		if err != nil {
			return err
		}
		untracked, err := gitIn(ctx, src, nil, "ls-files", "-z", "--others", "--exclude-standard")
		if err != nil {
			return err
		}
		names := append(split(changed), split(untracked)...)
		if len(want.sparse) > 0 && len(names) > 0 {
			// Only what the sparse checkout would have there.
			out, err := gitIn(ctx, dst, []byte(strings.Join(names, "\x00")+"\x00"), "sparse-checkout", "check-rules", "-z")
			if err != nil {
				return err
			}
			names = split(out)
		}
		if err := copyFiles(src, dst, names); err != nil {
			return err
		}
	}
	if want.submodules {
		return fillSubmodules(ctx, src, dst, want)
	}
	return nil
}

// fillSubmodules checks out the submodules of the repository in dst. One
// that is there in src, with the commit that is wanted, comes from there;
// another is fetched from where .gitmodules says it is.
func fillSubmodules(ctx context.Context, src, dst string, want checkoutSpec) error {
	out, err := gitIn(ctx, dst, nil, "config", "-z", "-f", ".gitmodules", "--get-regexp", `^submodule\..*\.path$`)
	if err != nil {
		// No .gitmodules, or nothing in it.
		return nil
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		_, sub, ok := strings.Cut(entry, "\n")
		if !ok || sub == "" {
			continue
		}
		wanted, err := gitIn(ctx, dst, nil, "rev-parse", "--verify", "--quiet", "HEAD:"+sub)
		if err != nil {
			// The path is not a submodule in this commit, or is left out
			// by a sparse checkout.
			continue
		}
		from := filepath.Join(src, filepath.FromSlash(sub))
		to := filepath.Join(dst, filepath.FromSlash(sub))
		inner := checkoutSpec{ref: strings.TrimSpace(string(wanted)), depth: want.depth, cone: true,
			submodules: want.nested, nested: want.nested, lfs: want.lfs}
		top, _ := gitIn(ctx, from, nil, "rev-parse", "--show-toplevel")
		if sameFolder(strings.TrimSpace(string(top)), from) && inner.resolve(ctx, from) && inner.sha != "" {
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
			if err := fillWorkspace(ctx, from, to, inner); err != nil {
				return err
			}
			continue
		}
		args := []string{"submodule", "update", "--init", "--force"}
		if want.depth > 0 {
			args = append(args, "--depth="+strconv.Itoa(want.depth))
		}
		if want.nested {
			args = append(args, "--recursive")
		}
		if _, err := gitIn(ctx, dst, nil, append(args, "--", sub)...); err != nil {
			return err
		}
	}
	return nil
}

// sameFolder reports whether two paths are one folder.
func sameFolder(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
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
