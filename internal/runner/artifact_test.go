package runner

import (
	"context"
	"strings"
	"testing"
)

func TestArtifactsBetweenJobs(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - run: |
          mkdir -p out/sub
          echo one > out/a.txt
          echo two > out/sub/b.txt
          echo hid > out/.hidden
      - id: up
        uses: actions/upload-artifact@v4
        with:
          name: bundle
          path: out/
      - run: echo "id=${{ steps.up.outputs.artifact-id }} digest=${{ steps.up.outputs.artifact-digest != '' }}"
      - uses: actions/upload-artifact@v4
        with:
          name: single
          path: out/a.txt
  use:
    needs: build
    runs-on: ubuntu-latest
    steps:
      - id: down
        uses: actions/download-artifact@v4
        with:
          name: bundle
          path: got
      - run: |
          cat got/a.txt got/sub/b.txt
          test ! -e got/.hidden && echo no-hidden
          echo "path-ends-with-got=${{ endsWith(steps.down.outputs.download-path, 'got') }}"
      - uses: actions/download-artifact@v4
        with:
          path: all
      - run: cat all/bundle/a.txt all/single/a.txt
      - uses: actions/download-artifact@v4
        with:
          pattern: s*
          merge-multiple: true
          path: merged
      - run: cat merged/a.txt
`)
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs()+"\n"+r.annotations("use")+"\n"+r.annotations("build"),
		"build=success use=success\n"+oldNodeWarning("actions/download-artifact@v4")+"\n"+oldNodeWarning("actions/upload-artifact@v4"))
	if got := r.lines("build"); !strings.Contains(got, "id=1 digest=true") {
		t.Errorf("build:\n%s", got)
	}
	out := r.lines("use")
	for _, want := range []string{"one\ntwo", "no-hidden", "path-ends-with-got=true", "one\none", "Total of 2 artifact(s) downloaded"} {
		if !strings.Contains(out, want) {
			t.Errorf("use lacks %q:\n%s", want, out)
		}
	}
}

func TestArtifactProblems(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  a:
    runs-on: ubuntu-latest
    steps:
      - run: echo x > f.txt
      - uses: actions/upload-artifact@v4
        with:
          name: n
          path: f.txt
      - uses: actions/upload-artifact@v4
        with:
          name: n
          path: f.txt
      - if: always()
        uses: actions/upload-artifact@v4
        with:
          name: none
          path: nothing.txt
      - if: always()
        uses: actions/upload-artifact@v4
        with:
          name: none-error
          path: nothing.txt
          if-no-files-found: error
      - if: always()
        uses: actions/download-artifact@v4
        with:
          name: absent
`)
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "steps", r.steps("a"), "success success failure success failure failure")
	ann := r.annotations("a")
	for _, want := range []string{"409", "warning: No files were found with the provided path: nothing.txt", "Artifact not found for name: absent"} {
		if !strings.Contains(ann, want) {
			t.Errorf("annotations lack %q:\n%s", want, ann)
		}
	}
}

func TestCacheBetweenJobs(t *testing.T) {
	h := prepare(t, `on: push
jobs:
  save:
    runs-on: ubuntu-latest
    steps:
      - id: c
        uses: actions/cache@v4
        with:
          path: deps
          key: deps-${{ hashFiles('lock.txt') }}
      - run: |
          echo "hit=[${{ steps.c.outputs.cache-hit }}]"
          mkdir -p deps && echo built > deps/lib.txt
  restore:
    needs: save
    runs-on: ubuntu-latest
    steps:
      - run: rm -rf deps
      - id: c
        uses: actions/cache@v4
        with:
          path: deps
          key: deps-${{ hashFiles('lock.txt') }}
      - run: echo "hit=[${{ steps.c.outputs.cache-hit }}] $(cat deps/lib.txt)"
  prefix:
    needs: restore
    runs-on: ubuntu-latest
    steps:
      - run: rm -rf deps
      - id: c
        uses: actions/cache/restore@v4
        with:
          path: deps
          key: deps-other
          restore-keys: |
            nothing-
            deps-
      - run: echo "hit=[${{ steps.c.outputs.cache-hit }}] $(cat deps/lib.txt)"
  miss:
    needs: prefix
    runs-on: ubuntu-latest
    steps:
      - id: c
        uses: actions/cache/restore@v4
        with:
          path: elsewhere
          key: deps-other
      - run: echo "hit=[${{ steps.c.outputs.cache-hit }}]"
`)
	writeFile(t, h.o.Dir, "lock.txt", "v1\n")
	withActions(t, h, nil)
	r := h.run(context.Background())
	check(t, "jobs", r.jobs()+"\n"+r.annotations("save")+"\n"+r.annotations("restore"),
		"save=success restore=success prefix=success miss=success\n"+oldNodeWarning("actions/cache@v4")+"\n"+oldNodeWarning("actions/cache@v4"))
	for key, want := range map[string]string{
		"save":    "hit=[]",
		"restore": "hit=[true] built",
		"prefix":  "hit=[false] built",
		"miss":    "hit=[]",
	} {
		if got := r.lines(key); !strings.Contains(got, want) {
			t.Errorf("%s lacks %q:\n%s", key, want, got)
		}
	}
	if got := r.lines("save"); !strings.Contains(got, "Cache saved with key: deps-") {
		t.Errorf("save:\n%s", got)
	}
	if got := r.lines("restore"); !strings.Contains(got, "not saving cache") {
		t.Errorf("restore:\n%s", got)
	}
}

// oldNodeWarning is what GitHub says at the end of a job that ran actions
// asking for a Node before 24.
func oldNodeWarning(actions string) string {
	return "warning: Node.js 20 is deprecated. The following actions target Node.js 20 but are being forced to run on Node.js 24: " +
		actions + ". For more information see: https://github.blog/changelog/2025-09-19-deprecation-of-node-20-on-github-actions-runners/"
}

func deprecatedCommand(name string) string {
	return "warning: The `" + name + "` command is deprecated and will be disabled soon. Please upgrade to using Environment Files. " +
		"For more information see: https://github.blog/changelog/2022-10-11-github-actions-deprecating-save-state-and-set-output-commands/"
}
