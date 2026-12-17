# ions

A local runner for GitHub Actions workflows, written in Go.

> **Status: third milestone.** ions runs workflows on your own machine: `run` steps, composite, JavaScript and Docker actions, `docker://` steps, reusable workflows, what `actions/checkout`, `upload-artifact`, `download-artifact` and `cache` do, and the `container:` and `services:` of a job. A job it cannot run is reported as not supported, with the reason, and never run in a way that only looks right. There is no release yet.

ions runs a workflow file on your own machine and tells you, as structured events, what it started, what it skipped and why, and how each step ended. It is built to repeat what GitHub does rather than approximate it, and to be read by people and by AI agents alike.

It is meant to become the engine behind the local runs of [Runnir](https://github.com/dil-eight/runnir), a macOS app for GitHub Actions, and to be useful without it: a single static binary. Docker is needed only for what runs in a container: Docker actions, `docker://` steps, and the `container:` and `services:` of a job.

## Try it

It needs Go 1.27 and, for the steps, `bash`. JavaScript actions need Node, which ions downloads when `PATH` has none that is new enough.

```sh
go install github.com/dil-eight/ions/cmd/ions@main
ions plan .github/workflows/ci.yml     # which jobs would run, and why not the others
ions run  .github/workflows/ci.yml     # run them here
```

Every job gets an empty folder of its own, as on GitHub, and `actions/checkout` fills it from your repository: the commit that is checked out, with the changes you have not committed, and one commit deep unless `fetch-depth` says otherwise, as on GitHub. Steps run as you, with no sandbox. Run only workflows you trust, and the actions they use.

```
$ ions run ci.yml --host-labels ubuntu-latest
Run Demo on push
[windows] not run: it asks for another machine: runs-on asks for windows-latest, and this machine is macOS (arm64)
[build[0]] started: build (1.26)
[build[0]] step 1: Run echo ok
[build[0]]   | ok
[build[0]] step 1: success in 3ms
[build[0]] success in 3ms
Run finished: incomplete in 3ms
```

A job runs when its `runs-on` fits this machine: its operating system and architecture, `self-hosted`, and the `ubuntu-*`, `macos-*` or `windows-*` labels of the same family. `--host-labels ubuntu-latest` makes a Mac answer to `ubuntu-latest` too. `--platform ubuntu-latest=IMAGE` runs such jobs in a Linux container of that image instead, wherever Docker is, and `--no-host` runs no job on this machine itself but those of `--host-labels`. A job with a `container:` runs its steps in a Linux container, so it fits a Mac, a Linux or a Windows machine that has Docker, whatever else it needs. `ions help` lists the other flags: inputs, secrets, variables, the event and its payload, `github` values, and `--job` to run one job with the jobs it needs.

## For programs and agents

`ions run --events json` writes one JSON object per line: what was planned, what ran, what was skipped and why, every line of output with its job and step, and a summary at the end. The stream is versioned. [docs/events.md](docs/events.md) lists every field.

| Exit code | |
| --- | --- |
| 0 | success |
| 1 | failure |
| 2 | wrong usage, or a workflow file that is not valid |
| 3 | incomplete: nothing failed, but some jobs are not supported |
| 4 | not started: the event does not start the workflow, as its `on` has it; `--always` runs it all the same |
| 130 | cancelled |

## How close to GitHub

Scenario workflows in this repository run on GitHub, their results are recorded, and a test runs the same files with ions and compares job names, job and step conclusions and output. [docs/differences.md](docs/differences.md) lists what has been compared this way, what is known to differ and what has not been checked.

## Goals

- **Repeat GitHub closely.** Expressions, contexts, matrices, `needs`, `if` and file commands behave as on GitHub. Where they cannot, the difference is written down, not hidden.
- **A contract for agents.** Versioned JSON events instead of log scraping.
- **Own the engine.** A small, tested Go codebase with no `cgo` and no dependency on another runner's internals.

## Not a goal

- Replacing GitHub as the place where workflows really run.
- Running every job of every workflow: a job for another machine than this one, or one that needs Docker where there is none, is not run.

## Development

```sh
go test ./...
go vet ./...
```

`internal/scenarios` holds workflows that check themselves. `go run ./internal/scenarios/check` runs them on GitHub as well, to see that what they say is true there. [docs/differences.md](docs/differences.md) says what each kind of scenario covers.

## License

Apache-2.0, see [LICENSE](LICENSE).
