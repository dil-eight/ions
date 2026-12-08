package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dil-eight/ions/internal/event"
)

const environments = `on: push
jobs:
  none:
    runs-on: ubuntu-latest
    steps:
      - run: echo "[${{ vars.WHERE }}] [${{ vars.ONLY_THERE }}] [${{ secrets.KEY }}]"
  named:
    if: vars.WHERE == 'run'
    runs-on: ubuntu-latest
    environment: Production
    env:
      WHERE: ${{ vars.WHERE }}
    steps:
      - run: echo "[$WHERE] [${{ vars.ONLY_THERE }}] [${{ vars.ONLY_RUN }}] [${{ secrets.KEY }}]"
  mapped:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        to: [production, staging]
    environment:
      name: ${{ matrix.to }}
      url: https://${{ steps.deploy.outputs.host }}
    steps:
      - id: deploy
        run: echo "[${{ vars.WHERE }}]"; echo "host=${{ vars.WHERE }}.example.com" >> "$GITHUB_OUTPUT"
`

func TestEnvironmentValuesComeFromOutside(t *testing.T) {
	h := prepare(t, environments)
	h.o.Vars = map[string]string{"WHERE": "run", "ONLY_RUN": "kept"}
	h.o.Secrets = map[string]string{"KEY": "run-secret"}
	h.o.Environments = map[string]Environment{
		"production": {Vars: map[string]string{"where": "production", "ONLY_THERE": "there"}, Secrets: map[string]string{"KEY": "production-secret"}},
	}
	r := h.run(context.Background())
	check(t, "run", r.conclusion, "success")

	// A job without an environment reads only what the run has.
	check(t, "none", strings.TrimSpace(r.lines("none")), "[run] [] [***]")
	// The condition of a job is worked out before the job has its
	// environment; the job itself reads the environment first.
	check(t, "named", strings.TrimSpace(r.lines("named")), "[production] [there] [kept] [***]")
	check(t, "production", strings.TrimSpace(r.lines("mapped[0]")), "[production]")
	// An environment nobody gave adds nothing.
	check(t, "staging", strings.TrimSpace(r.lines("mapped[1]")), "[run]")

	for _, e := range r.events {
		if e.Kind == event.Log && strings.Contains(e.Line, "production-secret") {
			t.Errorf("a secret of an environment in the log: %s", e.Line)
		}
	}
	started := map[string]string{}
	urls := map[string]string{}
	for _, e := range r.events {
		switch e.Kind {
		case event.JobStarted:
			started[e.Key] = e.Environment
		case event.JobFinished:
			urls[e.Key] = e.EnvironmentURL
		}
	}
	check(t, "environment of none", started["none"], "")
	check(t, "environment of named", started["named"], "Production")
	check(t, "environment of mapped[1]", started["mapped[1]"], "staging")
	check(t, "url of mapped[0]", urls["mapped[0]"], "https://production.example.com")
	check(t, "url of named", urls["named"], "")
}
