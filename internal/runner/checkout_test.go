package runner

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitAt runs git in a folder for a test, as a user that can commit.
func gitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// history makes a repository with three commits on main, a tag on the
// first, and a branch other on the second. It gives the first commit.
func history(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	gitAt(t, dir, "init", "-q")
	writeFile(t, dir, "file.txt", "one\n")
	writeFile(t, dir, "docs/a.md", "a\n")
	writeFile(t, dir, "src/b.txt", "b\n")
	gitAt(t, dir, "add", "-A")
	gitAt(t, dir, "commit", "-q", "-m", "one")
	first := gitAt(t, dir, "rev-parse", "HEAD")
	gitAt(t, dir, "tag", "v1")
	writeFile(t, dir, "file.txt", "two\n")
	gitAt(t, dir, "commit", "-q", "-am", "two")
	gitAt(t, dir, "branch", "other")
	writeFile(t, dir, "file.txt", "three\n")
	gitAt(t, dir, "commit", "-q", "-am", "three")
	return first
}

func TestCheckoutDepthRefAndPath(t *testing.T) {
	dir := t.TempDir()
	first := history(t, dir)
	h := prepare(t, strings.ReplaceAll(`on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - id: c
        uses: actions/checkout@v4
      - run: |
          echo "default $(git rev-list --count HEAD) [$(git branch --show-current)] $(cat file.txt) $(cat new.txt) tags [$(git tag)]"
          echo "outputs [${{ steps.c.outputs.ref }}] ${{ steps.c.outputs.commit }}"
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
          path: all
      - run: echo "all $(git -C all rev-list --count HEAD) tags [$(git -C all tag)] other $(git -C all rev-parse -q --verify origin/other >/dev/null && echo yes)"
      - id: tag
        uses: actions/checkout@v4
        with:
          ref: v1
          path: tag
      - run: echo "tag $(cat tag/file.txt) [$(git -C tag branch --show-current)] new $(test -e tag/new.txt && echo yes || echo no) [${{ steps.tag.outputs.ref }}]"
      - uses: actions/checkout@v4
        with:
          ref: other
          path: branch
          fetch-depth: 2
      - run: echo "branch $(cat branch/file.txt) [$(git -C branch branch --show-current)] $(git -C branch rev-list --count HEAD)"
      - id: sha
        uses: actions/checkout@v4
        with:
          ref: FIRST
          path: sha
      - run: echo "sha $(cat sha/file.txt) [$(git -C sha branch --show-current)] [${{ steps.sha.outputs.ref }}] ${{ steps.sha.outputs.commit }}"
      - uses: actions/checkout@v4
        with:
          path: sparse
          sparse-checkout: docs
      - run: echo "sparse $(ls sparse | tr '\n' ' ')"
`, "FIRST", first))
	h.o.InPlace = false
	h.o.Dir = dir
	head := gitAt(t, h.o.Dir, "rev-parse", "HEAD")
	writeFile(t, h.o.Dir, "new.txt", "new\n")
	writeFile(t, h.o.Dir, "src/new.txt", "new\n")
	g := withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	out := r.lines("a")
	for _, want := range []string{
		"default 1 [main] three new tags []",
		"outputs [refs/heads/main] " + head,
		"all 3 tags [v1] other yes",
		"tag one [] new no [v1]",
		"branch two [other] 2",
		"sha one [] [] " + first,
		"sparse docs file.txt new.txt \n",
	} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
	if g.downloads.Load() != 0 {
		t.Errorf("checkout of this repository downloaded the action")
	}
}

func TestCheckoutPathOutsideTheWorkspace(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          path: ../outside
`)
	h.o.InPlace = false
	history(t, h.o.Dir)
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=failure")
	if !strings.Contains(r.annotations("a"), "is not under") {
		t.Errorf("errors: %s", r.annotations("a"))
	}
}

func TestCheckoutInPlaceIntoAPath(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          ref: v1
          path: old
      - run: echo "old $(cat old/file.txt) here $(cat file.txt)"
`)
	history(t, h.o.Dir)
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	if !strings.Contains(r.lines("a"), "old one here three") {
		t.Errorf("log:\n%s", r.lines("a"))
	}
}

func TestCheckoutSubmodules(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: echo "without [$(ls lib | tr '\n' ' ')]"
      - uses: actions/checkout@v4
        with:
          submodules: true
      - run: echo "with [$(cat lib/lib.txt)] [$(git status --short)] $(git submodule status | cut -c1)ok"
`)
	h.o.InPlace = false
	lib := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	gitAt(t, lib, "init", "-q")
	writeFile(t, lib, "lib.txt", "library\n")
	gitAt(t, lib, "add", "-A")
	gitAt(t, lib, "commit", "-q", "-m", "lib")
	history(t, h.o.Dir)
	gitAt(t, h.o.Dir, "submodule", "add", "-q", filepath.ToSlash(lib), "lib")
	gitAt(t, h.o.Dir, "commit", "-q", "-m", "with a submodule")
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	out := r.lines("a")
	for _, want := range []string{"without []", "with [library] []"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
}
