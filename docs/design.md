# ions design

Status: agreed, 2026-12-06. The first milestone is implemented; [differences.md](differences.md) says what of it has been compared with GitHub, and [events.md](events.md) describes the event stream.

## Why

Local runs in Runnir use [act](https://github.com/nektos/act). It is a good tool, but Runnir does not control its release pace, its internals or its log format, and it differs from GitHub in places that matter: a matrix whose `runs-on` is an expression, repositories with `extensions.worktreeConfig`, `github.*` values in pull request runs. ions is a runner whose model and events are designed for the two readers that matter here: a developer who wants the same result as on GitHub, and an agent that needs the result as data.

## Principles

1. **Closeness to GitHub is the product.** Behaviour is checked against real GitHub runs, not against another runner.
2. **Differences are written down.** A feature ions does not support is reported as not supported, with a reason. It is never run in a way that looks right and is not.
3. **The result is data.** Every decision the scheduler makes (planned, skipped and why, started, finished) is an event.
4. **Small and portable.** Pure Go, `CGO_ENABLED=0`, one static binary.

## First milestone

In scope:

- `workflow`: a typed model read from the workflow YAML: jobs, `strategy.matrix`, `needs`, `if`, `env`, `outputs`, `defaults`, `timeout-minutes`, `continue-on-error`.
- `expr`: the GitHub expression language (`${{ }}`, operators, the functions `contains`, `startsWith`, `endsWith`, `format`, `join`, `toJSON`, `fromJSON`, `hashFiles`, `success()`, `failure()`, `always()`, `cancelled()`) and the contexts `github`, `env`, `vars`, `secrets`, `matrix`, `needs`, `steps`, `job`, `runner`, `inputs`.
- `sched` and `runner`: matrix expansion, the `needs` graph, `if` conditions, concurrent jobs, `continue-on-error`, time limits.
- `host`: `run` steps on the host with `bash`, `sh`, `pwsh` and `python`; the files `GITHUB_ENV`, `GITHUB_OUTPUT`, `GITHUB_PATH` and `GITHUB_STEP_SUMMARY`; the commands `::error::`, `::warning::`, `::notice::`, `::group::`, `::endgroup::` and `::add-mask::`.

Out of scope for the first milestone, reported as not supported when a workflow needs them:

- `uses:` actions (local, composite, JavaScript, Docker), reusable workflows;
- `container:` and `services:`;
- runner labels other than the machine ions runs on;
- choosing which workflows an event would start (the caller picks the workflow and gives the event payload).

## Events

`ions run --events json` writes one JSON object per line. The stream is versioned: the first line states the schema version. Event kinds:

| Kind | Meaning |
| --- | --- |
| `run.started` | the workflow, the event name and the schema version |
| `job.planned` | a job and its matrix entry, with `skipped` and `reason` when its `if` or a failed `needs` rules it out |
| `job.started`, `job.finished` | with the conclusion and the job outputs |
| `step.started`, `step.finished` | with the conclusion, the exit code and the step outputs |
| `log` | a line of step output, with its step and a flag for masked values |
| `annotation` | `::error::`, `::warning::`, `::notice::` |
| `run.finished` | the conclusion of the run |

The last line is a summary object with the same information in one place. The exact fields are in [events.md](events.md).

## Checking fidelity

A set of scenarios: a workflow and the result recorded from a real GitHub run of the same workflow, which a test compares with what ions does. What has been compared, and the known differences, are listed in [differences.md](differences.md) and linked from the README.

## Use from Runnir

- Runnir's Settings get a **Use act** switch, on by default. Off means ions runs the workflow.
- What ions cannot run is shown in Runnir as not supported locally, with the reason, as it is today for a matrix whose `runs-on` is an expression.
- Runnir builds ions from a pinned module, as it does act (an ADR will record this next to ADR 0006), and its Core turns ions events into its existing local run model.
- The switch is added to Runnir when ions can run something useful, not before: until then Runnir does not show a setting whose off state has no engine.

## Order of work

1. This repository: README, license and this document.
2. The first milestone in this repository.
3. The switch and the choice of engine in Runnir, as its own change.

## Open

- The module path moves to `ions.run` once the domain is registered and serves the import path.
- Windows: the first milestone targets macOS and Linux; `pwsh` steps are supported where `pwsh` is installed.
