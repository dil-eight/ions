package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadOn(t *testing.T, on string) (*Workflow, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "w.yml")
	text := "on:\n  " + strings.ReplaceAll(on, "\n", "\n  ") + "\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: 'true'\n"
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(file)
}

// What GitHub started on 2026-12-08 for pushes to the branch
// probe/on-filters and of the tag probe-v1.2, one workflow for each line.
func TestPushFiltersAsGitHubTookThem(t *testing.T) {
	const branch, tag = "refs/heads/probe/on-filters", "refs/tags/probe-v1.2"
	all := []string{"docs/a.md", "src/x.go", "top.txt", ".github/workflows/a.yml"}
	docs := []string{"docs/a.md"}
	both := []string{"docs/a.md", "src/x.go", ".github/workflows/b.yml"}
	for _, c := range []struct {
		on      string
		ref     string
		changed []string
		starts  bool
	}{
		{`push: {branches: [probe/on-filters]}`, branch, all, true},
		{`push: {branches: probe/on-filters}`, branch, all, true},
		{`push: {branches: [main]}`, branch, all, false},
		{`push: {branches: ['*']}`, branch, all, false},
		{`push: {branches: ['**']}`, branch, all, true},
		{`push: {branches: ['probe/*']}`, branch, all, true},
		{`push: {branches: ['probe/**']}`, branch, all, true},
		{`push: {branches: ['*/on-filters']}`, branch, all, true},
		{`push: {branches: ['probe/**/on-filters']}`, branch, all, true},
		{`push: {branches: ['**/on-filters']}`, branch, all, true},
		{`push: {branches: ['probe**filters']}`, branch, all, true},
		{`push: {branches: ['probe/on-fix?lters']}`, branch, all, true},
		{`push: {branches: ['probe/on-f?lters']}`, branch, all, false},
		{`push: {branches: ['probe/on-fil+ters']}`, branch, all, true},
		{`push: {branches: ['probe/on-fi+l+ters']}`, branch, all, true},
		{`push: {branches: ['probe/on-[a-g]ilters']}`, branch, all, true},
		{`push: {branches: ['probe/on-[a-z]+']}`, branch, all, true},
		{`push: {branches: ['probe/on-[x-z]ilters']}`, branch, all, false},
		{`push: {branches: ['probe/on-[^x]ilters']}`, branch, all, true},
		{`push: {branches: ['[a-z/-]+']}`, branch, all, false},
		{`push: {branches: ['Probe/On-Filters']}`, branch, all, false},
		{`push: {branches: ['probe/on']}`, branch, all, false},
		{`push: {branches: ['probe/on*']}`, branch, all, true},
		{`push: {branches: ['probe*']}`, branch, all, false},
		{`push: {branches: ['probe/on.filters']}`, branch, all, false},
		{`push: {branches: ['probe/on\-filters']}`, branch, all, true},
		{`push: {branches: ['probe/on\\-filters']}`, branch, all, false},
		{`push: {branches: ['probe/on-filtersx?']}`, branch, all, true},
		{`push: {branches: ['probe/on-filter[sz]?']}`, branch, all, true},
		{`push: {branches: ['probe/**', '!probe/on-filters']}`, branch, all, false},
		{`push: {branches: ['!probe/on-filters', 'probe/**']}`, branch, all, true},
		{`push: {branches: ['!main']}`, branch, all, false},
		{`push: {branches: ['!probe/**']}`, branch, all, false},
		{`push: {branches: [1, true]}`, branch, all, false},
		{`push: {branches: []}`, branch, all, true},
		{`push: {branches: []}`, tag, all, true},
		{`push: {branches-ignore: [main]}`, branch, all, true},
		{`push: {branches-ignore: ['probe/**']}`, branch, all, false},
		{`push: {branches-ignore: ['probe/**', '!probe/on-filters']}`, branch, all, true},
		{`push: {branches-ignore: [main]}`, tag, all, false},
		{`push: {branches: ['**']}`, tag, all, false},

		{`push: {tags: ['probe-v*']}`, branch, all, false},
		{`push: {tags: ['probe-v*']}`, tag, all, true},
		{`push: {tags-ignore: ['probe-*']}`, branch, all, false},
		{`push: {tags-ignore: ['probe-*']}`, tag, all, false},
		{`push: {tags-ignore: ['zzz*']}`, tag, all, true},
		{`push: {tags: ['probe-v*'], branches: [main]}`, branch, all, false},
		{`push: {tags: ['probe-v*'], branches: [main]}`, tag, all, true},
		{`push: {tags: ['probe-v1.2']}`, tag, all, true},
		{`push: {tags: ['probe-v1x2']}`, tag, all, false},

		{`push`, branch, all, true},
		{`push`, tag, all, true},
		{`push: {}`, branch, all, true},
		{`push:`, tag, all, true},
		{`push: {nonsense: [a]}`, branch, all, true},
		{`push: {types: [opened]}`, branch, all, false},
		{"push:\npull_request: {tags: [a], types: [nonsense]}", branch, all, true},
		{"push:\nworkflow_dispatch: {branches: [a]}", tag, all, true},
		{`pull_request`, branch, all, false},
		{`workflow_dispatch`, branch, all, false},

		{`push: {paths: ['docs/**']}`, branch, docs, true},
		{`push: {paths: ['*.md']}`, branch, docs, false},
		{`push: {paths: ['**.md']}`, branch, docs, true},
		{`push: {paths: ['**/*.md']}`, branch, docs, true},
		{`push: {paths: ['other/**']}`, branch, docs, false},
		{`push: {paths: ['docs/a.md']}`, branch, docs, true},
		{`push: {paths: ['docs']}`, branch, docs, false},
		{`push: {paths: ['docs/']}`, branch, docs, false},
		{`push: {paths: ['DOCS/**']}`, branch, docs, false},
		{`push: {paths: ['docs/**', '!docs/a.md']}`, branch, docs, false},
		{`push: {paths: ['**', '!docs/**']}`, branch, docs, false},
		{`push: {paths: ['**', '!docs/**']}`, branch, both, true},
		{`push: {paths: ['**', '!docs/**', '!src/**']}`, branch, docs, false},
		{`push: {paths: ['**', '!docs/**', '!src/**']}`, branch, all, true},
		{`push: {paths: ['!docs/**']}`, branch, all, false},
		{`push: {paths: ['.github/**']}`, branch, docs, false},
		{`push: {paths: ['.github/**']}`, branch, both, true},
		{`push: {paths: ['*']}`, branch, docs, false},
		{`push: {paths: ['*']}`, branch, all, true},
		{`push: {paths: ['/docs/**']}`, branch, both, false},
		{`push: {paths: ['./docs/**']}`, branch, both, false},
		{`push: {paths: ['docs/a.mdx?']}`, branch, both, true},
		{`push: {paths: ['docs/[a-c].md']}`, branch, both, true},
		{`push: {paths: ['docs/**/a.md']}`, branch, both, true},
		{`push: {paths: ['**/a.md']}`, branch, both, true},
		{`push: {paths: ['**/x.go']}`, branch, both, true},
		{`push: {paths: ['docs/*']}`, branch, both, true},
		{`push: {paths: ['src/*.go']}`, branch, both, true},
		{`push: {paths: ['**.go']}`, branch, both, true},
		{`push: {paths: ['!docs/a.md', 'docs/**']}`, branch, both, true},
		{`push: {paths: ['docs/**', 'src/**', '!docs/**']}`, branch, both, true},
		{`push: {paths-ignore: ['docs/**']}`, branch, docs, false},
		{`push: {paths-ignore: ['docs/**']}`, branch, both, true},
		{`push: {paths-ignore: ['docs/**', 'src/**']}`, branch, docs, false},
		{`push: {paths-ignore: ['docs/**', 'src/**']}`, branch, all, true},
		{`push: {paths-ignore: ['**']}`, branch, all, false},
		{`push: {paths-ignore: ['**', '!src/**']}`, branch, both, true},
		{`push: {paths-ignore: ['docs/**', '.github/**']}`, branch, both, true},
		{`push: {paths-ignore: ['docs/**', '.github/**', 'src/**']}`, branch, both, false},
		{`push: {paths: ['docs/**'], branches: [main]}`, branch, all, false},
		{`push: {paths: ['other/**'], branches: ['probe/**']}`, branch, all, false},
		{`push: {paths: ['other/**'], tags: ['probe-v*']}`, branch, all, false},
		// The files are not looked at for a tag.
		{`push: {paths: ['other/**'], tags: ['probe-v*']}`, tag, both, true},
		{`push: {paths: ['other/**']}`, tag, both, true},
		{`push: {paths: ['!docs/**']}`, tag, both, true},
		{`push: {paths-ignore: ['**']}`, tag, both, true},
	} {
		w, err := loadOn(t, c.on)
		if err != nil {
			t.Errorf("%s: %v", c.on, err)
			continue
		}
		starts, why, err := w.Starts(Occurrence{Event: "push", Ref: c.ref, Changed: c.changed, ChangedKnown: true})
		if err != nil {
			t.Errorf("%s: %v", c.on, err)
		} else if starts != c.starts {
			t.Errorf("%s for %s with %v: starts %v (%s), and on GitHub %v", c.on, c.ref, c.changed, starts, why, c.starts)
		} else if !starts && why == "" {
			t.Errorf("%s: no reason is given", c.on)
		}
	}
}

func TestFiltersGitHubRefuses(t *testing.T) {
	for on, want := range map[string]string{
		`push: {branches: [main], branches-ignore: [dev]}`: ":2:28: you may only define one of `branches` and `branches-ignore` for a single event",
		`push: {tags: [a], tags-ignore: [b]}`:              ":2:21: you may only define one of `tags` and `tags-ignore` for a single event",
		`push: {paths: [a], paths-ignore: [b]}`:            ":2:22: you may only define one of `paths` and `paths-ignore` for a single event",
		`push: {branches: {a: b}}`:                         ":2:20: A mapping was not expected",
	} {
		_, err := loadOn(t, on)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, and GitHub says %s", on, err, want)
		}
	}
	// A set that starts with ! is found when the event comes, and GitHub
	// then has a run that failed.
	w, err := loadOn(t, `push: {branches: ['probe/on-[!x]ilters']}`)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = w.Starts(Occurrence{Event: "push", Ref: "refs/heads/probe/on-filters"})
	if want := "push event contained invalid branches patterns: probe/on-[!x]ilters"; err == nil || err.Error() != want {
		t.Errorf("%v, and GitHub says %s", err, want)
	}
}

// Not recorded on GitHub: the repository takes no pull request for a test.
func TestPullRequestFilters(t *testing.T) {
	for _, c := range []struct {
		on     string
		o      Occurrence
		starts bool
	}{
		{`pull_request`, Occurrence{}, true},
		{`pull_request`, Occurrence{Action: "opened"}, true},
		{`pull_request`, Occurrence{Action: "closed"}, false},
		{`pull_request: {types: [closed]}`, Occurrence{Action: "closed"}, true},
		{`pull_request: {types: [closed]}`, Occurrence{Action: "opened"}, false},
		{`pull_request: {types: [closed]}`, Occurrence{}, true},
		{`pull_request: {branches: [main]}`, Occurrence{BaseRef: "main"}, true},
		{`pull_request: {branches: [main]}`, Occurrence{BaseRef: "dev"}, false},
		{`pull_request: {branches: [main]}`, Occurrence{}, true},
		{`pull_request: {branches-ignore: [main]}`, Occurrence{BaseRef: "main"}, false},
		{`pull_request: {paths: ['docs/**']}`, Occurrence{Changed: []string{"a.go"}, ChangedKnown: true}, false},
		{`pull_request: {paths: ['docs/**']}`, Occurrence{Changed: []string{"docs/a"}, ChangedKnown: true}, true},
		{`pull_request: {paths: ['docs/**']}`, Occurrence{}, true},
		{`pull_request_target: {paths-ignore: ['docs/**']}`, Occurrence{Event: "pull_request_target", Changed: []string{"docs/a"}, ChangedKnown: true}, false},
	} {
		w, err := loadOn(t, c.on)
		if err != nil {
			t.Fatal(err)
		}
		if c.o.Event == "" {
			c.o.Event = "pull_request"
		}
		if starts, why, err := w.Starts(c.o); err != nil || starts != c.starts {
			t.Errorf("%s with %+v: starts %v (%s), %v", c.on, c.o, starts, why, err)
		}
	}
}
