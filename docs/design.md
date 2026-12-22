# ions design

Status: agreed, 2026-12-06. The first three milestones are implemented; [differences.md](differences.md) says what of it has been compared with GitHub, and [events.md](events.md) describes the event stream.

## Why

Local runs in Runnir used [act](https://github.com/nektos/act). It is a good tool, but Runnir does not control its release pace, its internals or its log format, and it differs from GitHub in places that matter: a matrix whose `runs-on` is an expression, repositories with `extensions.worktreeConfig`, `github.*` values in pull request runs. ions is a runner whose model and events are designed for the two readers that matter here: a developer who wants the same result as on GitHub, and an agent that needs the result as data.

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

- `uses:` actions (local, composite, JavaScript, Docker), reusable workflows: the second milestone, below;
- `container:` and `services:`: the third milestone, below;
- runner labels other than the machine ions runs on;
- choosing which workflows an event would start (the caller picks the workflow and gives the event payload).

## Second milestone: actions

Agreed 2026-12-06, implemented the same day. The second milestone runs `uses`, on macOS, Linux and Windows from the start: every piece is tested on the three in CI.

**A folder of its own for every job.** As on GitHub, a job starts in an empty workspace that ions makes for it, and nothing but outputs and artifacts passes between jobs. The folder the run was started from is read, never written. `--in-place` keeps the way of the first milestone: steps run in that folder itself.

**Checkout.** `actions/checkout` of the repository the run is for does not go to GitHub. ions fills the workspace from the local repository the way the action fills it from GitHub: it makes a repository in the folder, fetches the commit from the local one, as deep as `fetch-depth` says, and checks it out on the branch of the run, with `ref`, `path`, `sparse-checkout` and `submodules` as they are given. The commit that is checked out locally gets what is changed and not committed over it, without ignored files. With `--in-place` a checkout into the folder itself does nothing, because the folder is already there. A checkout of another repository, or of a `ref` the local repository does not have, runs the real action.

**Where actions come from.** `owner/repo[/path]@ref` is downloaded from GitHub as an archive and kept in a cache; a full commit SHA is kept for good, a branch or tag is asked for again on every run and taken from the cache when it has not changed or GitHub cannot be reached. The actions of a job are asked for and downloaded at once, and a run downloads an action once for all its jobs. `./path` is read from the workspace.

**Kinds**, in the order they are built:

1. Composite actions: their steps run as part of the step that uses them, with their own `inputs` and `steps` contexts.
2. JavaScript actions, with `pre` and `post`: all `pre` before the first step of the job, `post` after the last, in reverse order. Node is the `node` on `PATH` when it is new enough for the action; otherwise ions downloads the official build from nodejs.org into its cache and checks it against the published checksum. `--node` names a binary to use instead.
3. Reusable workflows: a job with `uses` runs the jobs of the called workflow under its name.
4. Docker actions and `docker://` steps, through the `docker` command. Without it the job is reported as not supported, with that reason.
5. `actions/cache`, `actions/upload-artifact` and `actions/download-artifact`. They talk to services of GitHub's runners over protocols (Twirp and Azure blob storage) that ions does not stand in for. ions does what these actions do itself, as it does for `actions/checkout`, and keeps artifacts in the run and caches in its cache folder. A step with another action runs the real one.


**What stays between runs** is in the cache folder of ions (`--cache`, by default the user's cache folder): downloaded actions, Node, the tool cache (`RUNNER_TOOL_CACHE`) and the entries of the cache service. The workspaces of a run are removed when it ends, unless `--temp` names a folder to keep them in.

## Third milestone: containers

Agreed and implemented 2026-12-07, with scenarios recorded on GitHub (`fidelity-containers*.yml`). It needs Docker with Linux containers; without it a job with `container:` or `services:` is reported as not supported.

**Services.** Every service of a job is started on a network of its own, in the order of the file, under the name it has in `services`. A service with a health check (`options: --health-cmd ...`) is waited for, up to five minutes, and one that turns unhealthy fails the job. `job.services.<id>.id`, `.network` and `.ports` are filled in; `ports` hold the port on this machine for every port the service asked to publish. A job that runs on this machine reaches a service through those ports on `localhost`, not by its name, as on GitHub.

**A container for the job.** With `container:` the steps run in a container that is started from the image and kept running, and every script, JavaScript action and composite step is a `docker exec` into it. The folders of the job are mounted where GitHub's runner mounts them (`/__w/<repo>/<repo>`, `/__w/_temp`, `/__t`, `/github/home`), and `GITHUB_WORKSPACE`, `RUNNER_TEMP`, `HOME` and the files behind `GITHUB_ENV` and the like are the paths inside. The `github.workspace` expression stays the path on this machine, which is what GitHub gives too. The environment of this machine is not given to the container. With no `shell` the step runs `sh`, as on GitHub. Because the steps run in Linux, such a job does not need a Linux machine: it fits a Mac or a Windows machine with Docker.

**JavaScript actions in a container** run with a Linux build of Node that ions downloads from nodejs.org and mounts at `/__e`. It is the glibc build; an Alpine image gets a build for musl instead, the one GitHub's runner has on x64. A job in a container that uses actions from GitHub starts the download of Node with those of the actions, unless the name of its image says Alpine, and the archive is unpacked as it arrives. Docker actions run beside the container, on the same network, as on GitHub.

**Two steps are added**, as on GitHub: "Initialize containers" before the first step, which pulls the images, creates the network and starts the containers, and "Stop containers" after the last, which removes them whatever happened. A job whose containers did not start still runs the steps with `always()`: on the machine itself for a job with services only, and failing for a job whose container is missing.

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

Runnir's local runs use ions since 2026-12-17, as its [ADR 0010](https://github.com/dil-eight/runnir/blob/main/docs/decisions/0010-ions-for-local-runs.md) records. ions replaces act outright: there is no switch between the two, and no installed version to choose.

- Runnir builds ions from the module pinned in its `third_party/ions` and bundles it with the app and in its command-line archives. Moving the pin is a change in Runnir of its own, with Runnir's local-run tests run against a real engine.
- Every run has a fixed command line: `run --always --events=json` with the lane's copy of the workflow, secrets and variables through `--secrets-file` and `--vars-file` from pipes ions inherits, `--container-label`, `--container-cpus` and `--container-memory`, `--no-docker-socket`, `--strict-containers`, `--pull=missing`, `--no-host` with `--host-labels` for the jobs ticked to run on the Mac, and `--platform` for each runner label Runnir stands in for. No token reaches ions.
- Runnir's Core reads the [events](events.md) into its local run model and the exit code into how the run ended. What ions cannot run is shown as not supported locally, with the reason.
- With `--no-host` and `--platform`, a job that runs on the runner itself on GitHub runs in Runnir in a container of the image, as a job with a `container:` does on GitHub. [differences.md](differences.md) says what that changes.
- With `--pull=missing` an image the engine has is used without asking its registry, as act's `--pull=false` did in Runnir; GitHub asks it before every job.
- These flags, the event schema and the exit codes are what Runnir depends on: a change to one of them is a change for Runnir too.

## Order of work

1. This repository: README, license and this document.
2. The first milestone in this repository.
3. Runnir's local runs on ions, as its own change: done in Runnir's ADR 0010, without the switch first planned here.

## Open

- The module path moves to `ions.run` once the domain is registered and serves the import path.
- `pwsh` steps are supported where `pwsh` is installed; `powershell` otherwise on Windows.
