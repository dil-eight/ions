package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dil-eight/ions/internal/action"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// fakeGitHub serves the actions of the repositories it is given, as the API
// of GitHub does: the commit of a ref, and the archive of a commit.
type fakeGitHub struct {
	repos     map[string]map[string]string // "owner/repo" -> files
	downloads atomic.Int32
	// resolves counts the questions for the commit of a ref; each takes
	// delay, and most is how many were asked at once.
	resolves, asking, most atomic.Int32
	delay                  time.Duration
}

func (g *fakeGitHub) serve(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/")
		parts := strings.Split(path, "/")
		if len(parts) < 4 {
			http.NotFound(w, r)
			return
		}
		files, ok := g.repos[parts[0]+"/"+parts[1]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch parts[2] {
		case "commits":
			g.resolves.Add(1)
			now := g.asking.Add(1)
			for {
				most := g.most.Load()
				if now <= most || g.most.CompareAndSwap(most, now) {
					break
				}
			}
			time.Sleep(g.delay)
			g.asking.Add(-1)
			w.Write([]byte(commit))
		case "tarball":
			g.downloads.Add(1)
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			tw.WriteHeader(&tar.Header{Name: "o-r-abc/", Typeflag: tar.TypeDir, Mode: 0o755})
			for name, body := range files {
				tw.WriteHeader(&tar.Header{Name: "o-r-abc/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
				tw.Write([]byte(body))
			}
			tw.Close()
			gz.Close()
			w.Write(buf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// withActions gives the harness a store that reads from a fake GitHub.
func withActions(t *testing.T, h *harness, repos map[string]map[string]string) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{repos: repos}
	server := g.serve(t)
	h.o.Actions = &action.Store{Dir: t.TempDir(), APIURL: server.URL}
	return g
}

func needNode(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	return path
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const greetAction = `name: Greet
inputs:
  who:
    default: world
  loud:
    required: false
outputs:
  message:
    value: ${{ steps.say.outputs.message }}
runs:
  using: composite
  steps:
    - id: say
      shell: bash
      run: |
        echo "hello ${{ inputs.who }} from ${{ github.action_path != '' }}"
        echo "message=hi ${{ inputs.who }}" >> "$GITHUB_OUTPUT"
        echo "FROM_ACTION=yes" >> "$GITHUB_ENV"
    - shell: bash
      run: echo "env is $FROM_ACTION"
`

func TestCompositeAction(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - id: g
        uses: o/greet@v1
        with:
          who: there
      - run: echo "got ${{ steps.g.outputs.message }} and $FROM_ACTION"
      - uses: o/greet@v1
`)
	g := withActions(t, h, map[string]map[string]string{"o/greet": {"action.yml": greetAction}})
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	check(t, "steps", r.steps("a"), "success success success")
	out := r.lines("a")
	for _, want := range []string{"hello there from true", "env is yes", "got hi there and yes", "hello world from true"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
	if g.downloads.Load() != 1 {
		t.Errorf("the action was downloaded %d times, want once", g.downloads.Load())
	}
}

func TestLocalAction(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: ./.github/actions/say
        with:
          text: from local
  missing:
    needs: a
    runs-on: ubuntu-latest
    steps:
      - uses: ./nowhere
`)
	withActions(t, h, nil)
	writeFile(t, h.o.Dir, ".github/actions/say/action.yml", `name: Say
inputs:
  text:
    required: true
runs:
  using: composite
  steps:
    - shell: bash
      run: echo "said ${{ inputs.text }}"
`)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success missing=failure")
	if !strings.Contains(r.lines("a"), "said from local") {
		t.Errorf("log:\n%s", r.lines("a"))
	}
	if !strings.Contains(r.annotations("missing"), "nowhere") {
		t.Errorf("annotations:\n%s", r.annotations("missing"))
	}
}

func TestUnknownActionFailsTheJob(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo never
      - uses: o/nothing@v1
`)
	withActions(t, h, map[string]map[string]string{})
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=failure")
	if strings.Contains(r.lines("a"), "never") {
		t.Errorf("a step ran although the job could not be set up:\n%s", r.lines("a"))
	}
}

func TestUnexpectedInput(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: o/greet@v1
        with:
          nope: 1
`)
	withActions(t, h, map[string]map[string]string{"o/greet": {"action.yml": greetAction}})
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	if !strings.Contains(r.annotations("a"), "Unexpected input(s) 'nope'") {
		t.Errorf("annotations:\n%s", r.annotations("a"))
	}
}

const nodeAction = `name: Node
inputs:
  word:
    default: main
runs:
  using: node20
  main: main.js
  pre: pre.js
  post: post.js
  post-if: always()
`

func TestNodeActionPreMainPost(t *testing.T) {
	node := needNode(t)
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo first
      - uses: o/js@v1
        with:
          word: custom
      - run: |
          echo second
          exit 1
`)
	withActions(t, h, map[string]map[string]string{"o/js": {
		"action.yml": nodeAction,
		"pre.js":     "console.log('pre')",
		"main.js": `console.log('main ' + process.env.INPUT_WORD);
console.log('::save-state name=seen::yes');`,
		"post.js": "console.log('post ' + process.env.STATE_seen + ' ' + process.env.GITHUB_ACTION_REPOSITORY);",
	}})
	h.o.Actions.NodeBinary = node
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=failure")
	lines := strings.Split(r.lines("a"), "\n")
	var got []string
	for _, l := range lines {
		if strings.HasPrefix(l, "pre") || strings.HasPrefix(l, "main") || strings.HasPrefix(l, "post") ||
			l == "first" || l == "second" {
			got = append(got, l)
		}
	}
	check(t, "order", strings.Join(got, "|"), "pre|first|main custom|second|post yes o/js")
}

func TestPostDoesNotRunWhenTheStepDidNot(t *testing.T) {
	node := needNode(t)
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: exit 1
      - uses: o/js@v1
        if: success()
`)
	withActions(t, h, map[string]map[string]string{"o/js": {
		"action.yml": nodeAction,
		"pre.js":     "console.log('pre')",
		"main.js":    "console.log('main')",
		"post.js":    "console.log('post')",
	}})
	h.o.Actions.NodeBinary = node
	r := h.run(context.Background())
	out := r.lines("a")
	if strings.Contains(out, "main") || strings.Contains(out, "post") {
		t.Errorf("main or post ran for a skipped step:\n%s", out)
	}
}

// gitRepo makes a repository in a new folder with a commit, and some
// changes that are not committed.
func gitRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	writeFile(t, dir, ".gitignore", "ignored.txt\n")
	writeFile(t, dir, "committed.txt", "committed\n")
	writeFile(t, dir, "changed.txt", "old\n")
	writeFile(t, dir, "removed.txt", "gone soon\n")
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	writeFile(t, dir, "changed.txt", "new\n")
	writeFile(t, dir, "untracked.txt", "untracked\n")
	writeFile(t, dir, "ignored.txt", "ignored\n")
	if err := os.Remove(filepath.Join(dir, "removed.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestCheckoutFillsTheWorkspace(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: test ! -e committed.txt && echo empty
      - uses: actions/checkout@v7
      - run: |
          cat committed.txt changed.txt untracked.txt
          test ! -e ignored.txt && echo no-ignored
          test ! -e removed.txt && echo no-removed
          git status --short
`)
	h.o.InPlace = false
	gitRepo(t, h.o.Dir)
	g := withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	out := r.lines("a")
	for _, want := range []string{"empty", "committed\nnew\nuntracked", "no-ignored", "no-removed", "M changed.txt", "D removed.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
	if g.downloads.Load() != 0 {
		t.Errorf("checkout of this repository downloaded the action")
	}
	// The folder of the repository itself is not touched by the steps.
	if _, err := os.Stat(filepath.Join(h.o.Dir, ".git")); err != nil {
		t.Error(err)
	}
}

func TestCheckoutInPlaceDoesNothing(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - run: cat committed.txt
`)
	gitRepo(t, h.o.Dir)
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	if !strings.Contains(r.lines("a"), "committed") {
		t.Errorf("log:\n%s", r.lines("a"))
	}
}

func TestCheckoutOfAnotherRepositoryRunsTheAction(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          repository: other/thing
          path: elsewhere
`)
	h.o.InPlace = false
	withActions(t, h, map[string]map[string]string{"actions/checkout": {"action.yml": `name: fake checkout
inputs:
  repository:
    default: ''
  path:
    default: ''
runs:
  using: composite
  steps:
    - shell: bash
      run: echo "real checkout of ${{ inputs.repository }} into ${{ inputs.path }}"
`}})
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "a=success")
	if !strings.Contains(r.lines("a"), "real checkout of other/thing into elsewhere") {
		t.Errorf("log:\n%s", r.lines("a"))
	}
}

// TestActionsOfAJobLoadTogether: the actions of a job are asked for at once,
// not one after the other, and the log still names them in the order of the
// steps.
func TestActionsOfAJobLoadTogether(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: o/one@v1
      - uses: o/two@v1
      - uses: o/three@v1
`)
	act := "runs:\n  using: composite\n  steps:\n    - shell: bash\n      run: echo ran\n"
	g := withActions(t, h, map[string]map[string]string{
		"o/one": {"action.yml": act}, "o/two": {"action.yml": act}, "o/three": {"action.yml": act},
	})
	g.delay = 300 * time.Millisecond
	r := h.run(context.Background())
	check(t, "jobs", r.jobs(), "build=success")
	if most := g.most.Load(); most != 3 {
		t.Errorf("at most %d actions were asked for at once, want 3", most)
	}
	var order []string
	for _, line := range strings.Split(r.lines("build"), "\n") {
		if strings.HasPrefix(line, "Download action repository") {
			order = append(order, strings.Fields(line)[3])
		}
	}
	if got := strings.Join(order, " "); got != "'o/one@v1' 'o/two@v1' 'o/three@v1'" {
		t.Errorf("downloads logged as %s", got)
	}
}

// TestAnActionIsLoadedOnceForParallelJobs: jobs that run at once and use
// the same action wait for one download and one question to GitHub.
func TestAnActionIsLoadedOnceForParallelJobs(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  build:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        n: [1, 2, 3, 4]
    steps:
      - uses: o/one@v1
`)
	g := withActions(t, h, map[string]map[string]string{
		"o/one": {"action.yml": "runs:\n  using: composite\n  steps:\n    - shell: bash\n      run: echo ran\n"},
	})
	g.delay = 200 * time.Millisecond
	h.o.Parallel = 4
	r := h.run(context.Background())
	hasAll(t, "jobs", r.jobs(), "build[0]=success", "build[1]=success", "build[2]=success", "build[3]=success")
	if n, d := g.resolves.Load(), g.downloads.Load(); n != 1 || d != 1 {
		t.Errorf("GitHub was asked %d times and the action downloaded %d times, want once each", n, d)
	}
}
