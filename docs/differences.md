# ions and GitHub

ions is built to do what GitHub does with a workflow file. This page says how that is checked, what has been checked, and where ions is known to differ. What is not on the "checked" list is implemented from GitHub's documentation and the source of its runner, and has not been compared with a real run.

## How it is checked

Workflows in this repository hold scenarios, and each runs on GitHub:

- [`fidelity.yml`](../.github/workflows/fidelity.yml): `run` steps, expressions, contexts, matrices, `needs`; it succeeds;
- [`fidelity-failing.yml`](../.github/workflows/fidelity-failing.yml): jobs that fail and time out, so its runs are red on purpose;
- [`fidelity-actions.yml`](../.github/workflows/fidelity-actions.yml) and [`fidelity-actions-failing.yml`](../.github/workflows/fidelity-actions-failing.yml): local composite and JavaScript actions, `actions/checkout`, a reusable workflow, and what happens when they fail;
- [`fidelity-docker.yml`](../.github/workflows/fidelity-docker.yml): a Docker action and `docker://` steps; the test skips it on a machine that cannot run Linux containers;
- [`fidelity-containers.yml`](../.github/workflows/fidelity-containers.yml) and [`fidelity-containers-failing.yml`](../.github/workflows/fidelity-containers-failing.yml): a container for the job, service containers, and containers that fail; the test skips them on a machine that cannot run Linux containers;
- [`fidelity-os.yml`](../.github/workflows/fidelity-os.yml): shells, `defaults.run` and the files of the runner on `ubuntu-latest`, `macos-latest` and `windows-latest`. It runs on all three on GitHub, and the test compares the job of the system it runs on, so each of the three systems in CI is compared with GitHub's runner of its own; the test skips it where `pwsh` is not installed;
- `fidelity-on-macos*.yml` and `fidelity-on-windows*.yml`: copies of the scenarios listed in [`onsystems`](../internal/fidelity/onsystems/main.go) (twenty-five: those that need no Docker and do not reckon `runs-on` with expressions; the workflows of this repository they call are copied with them, and a copy calls the copy, while a workflow called from GitHub by a ref is not copied and runs on `ubuntu-latest`; `fidelity-hashfiles-links.yml` only for macOS, since its symbolic links need a privilege on Windows; the copies of the `concurrency` scenarios get groups of their own, `fidelity-macos-queue` for `fidelity-queue`, since a group is one of the repository) whose jobs run on `macos-latest` and `windows-latest`, with `bash` as the shell of `run` on Windows. `go run ./internal/fidelity/onsystems` makes them from the scenarios; each is recorded on GitHub, and the test compares it on its own system only, and there leaves out the scenario it was made from, so CI on macOS and Windows compares ions with GitHub's runner of that system;
- [`fidelity-real-actions.yml`](../.github/workflows/fidelity-real-actions.yml): `actions/setup-go` and `actions/setup-node`, real actions from another repository, downloaded and run; the test needs `GITHUB_TOKEN` or `GH_TOKEN` and skips them without one;
- [`fidelity-containers-elsewhere.yml`](../.github/workflows/fidelity-containers-elsewhere.yml): a container, a service and a `docker://` step on GitHub's macOS and Windows runners; the test compares the jobs of the system it runs on;
- [`fidelity-dockerhub-credentials.yml`](../.github/workflows/fidelity-dockerhub-credentials.yml): wrong credentials with Docker Hub, recorded on 2026-12-13. The runner logs in to the registry of the image as it is written: `Docker login for '' failed` for `alpine:3`, and for `docker.io` for `docker.io/library/alpine:3`; a service with wrong ones fails "Initialize containers" as a container does;
- [`fidelity-more-actions.yml`](../.github/workflows/fidelity-more-actions.yml): `actions/github-script` (a script with `core` and `context`, its result, an output and an exported variable), `actions/setup-java`, `pnpm/action-setup`, `astral-sh/setup-uv` and `oven-sh/setup-bun`, recorded on 2026-12-13; the test needs a token to download them, and gives the run a token of its own, since `github-script` asks for `github.token` even when it does not call the API;
- `fidelity-container-options.yml`, `fidelity-container-credentials.yml`, `fidelity-services-network.yml`: the `options`, `volumes` and `credentials` of a container, and services that reach one another; the test skips them where there are no Linux containers, and the job of the credentials that logs in logs in to ghcr.io with the token of the run on GitHub's runners, and elsewhere to a registry of Docker (`registry:2`) that the test starts on the machine, with a password of its own;
- [`fidelity-composite-pre.yml`](../.github/workflows/fidelity-composite-pre.yml): the `pre` of an action that a composite action from another repository uses;
- `fidelity-matrix-insert.yml`, `fidelity-matrix-key.yml`, `fidelity-input-defaults.yml` (with `fidelity-called-defaults.yml`), `fidelity-call-secrets.yml` and `fidelity-call-undeclared-secret.yml` (with `fidelity-called-secrets.yml`), `fidelity-docker-args.yml` and `fidelity-action-context.yml`: the matrix directives, the defaults of inputs, the secrets a called workflow gets, the arguments of a Docker action, and what an action knows about itself;
- `fidelity-job-expressions.yml` and `fidelity-job-expression-types.yml`: expressions in `runs-on`, `strategy`, `timeout-minutes` and `continue-on-error`, and what happens when one gives a value of another type than the key takes;
- `fidelity-call-refs.yml` (with `fidelity-called-refs.yml`): what a called workflow knows about itself and its caller, a matrix on the job that calls, and a workflow named with its repository;
- [`fidelity-remote-docker.yml`](../.github/workflows/fidelity-remote-docker.yml): a Docker action of another repository that is built from its Dockerfile;
- [`fidelity-annotations.yml`](../.github/workflows/fidelity-annotations.yml): the annotations GitHub keeps for a job;
- `fidelity-pull-request.yml`: what a `pull_request` run gets. It cannot be dispatched, so it was recorded from a pull request of a branch that was closed after the run (`-run` of the recorder), and the test gives ions the payload of that pull request;
- [`fidelity-pull-request-target.yml`](../internal/fidelity/repos/ions-fidelity/.github/workflows/fidelity-pull-request-target.yml): what a `pull_request_target` run gets. It runs in the private repository `dil-eight/ions-fidelity`, see below, and was recorded as the one of `pull_request`;
- [`fidelity-call-cross.yml`](../internal/fidelity/repos/ions-fidelity/.github/workflows/fidelity-call-cross.yml): a workflow of `dil-eight/ions-fidelity` that calls [`fidelity-called-cross.yml`](../.github/workflows/fidelity-called-cross.yml) of this repository; it runs in `dil-eight/ions-fidelity`, and the test gives ions a token as GitHub gives every run one;
- `fidelity-max-parallel.yml`, `fidelity-timeout-fractions.yml`, `fidelity-hashfiles-links.yml` and `fidelity-hashfiles-case.yml` (which runs on the three systems, as `fidelity-os.yml` does): `max-parallel` above 1, a part of a minute in `timeout-minutes`, `hashFiles` with symbolic links, and `hashFiles` and the case of a name;
- [`fidelity-checkout.yml`](../.github/workflows/fidelity-checkout.yml): `ref`, `path`, `fetch-depth`, `fetch-tags` and `sparse-checkout` of `actions/checkout` for the repository of the run, and its outputs;
- [`fidelity-concurrency.yml`](../.github/workflows/fidelity-concurrency.yml) and [`fidelity-concurrency-deadlock.yml`](../.github/workflows/fidelity-concurrency-deadlock.yml): the concurrency groups of jobs within one run;
- [`fidelity-environment.yml`](../.github/workflows/fidelity-environment.yml): whose variables and secrets a job with an environment reads, and from when. The repository holds the environment `fidelity` and the values the file names;
- [`fidelity-artifact-runs.yml`](../.github/workflows/fidelity-artifact-runs.yml): `download-artifact` with `run-id`, `repository` and `github-token`;
- [`fidelity-step-summary.yml`](../.github/workflows/fidelity-step-summary.yml): `GITHUB_STEP_SUMMARY`: the file every step gets, the steps of a composite action, and the error for a summary that is too large;
- [`fidelity-node-versions.yml`](../.github/workflows/fidelity-node-versions.yml): JavaScript actions that ask for `node12` to `node24`, the warning about them, and the old commands `set-output` and `save-state`;
- [`fidelity-cancel.yml`](../.github/workflows/fidelity-cancel.yml): a run that is cancelled from outside while a step runs. Its run was cancelled by hand and recorded with `-run`; the test cancels ions at the same line of output;
- [`fidelity-cancel-signals.yml`](../.github/workflows/fidelity-cancel-signals.yml): a run cancelled while four jobs and the first job of a matrix run, with scripts that catch the signals. Recorded the same way; the test runs the jobs at once and cancels ions when all five have started their long step;
- [`fidelity-services.yml`](../.github/workflows/fidelity-services.yml) and [`fidelity-services-failing.yml`](../.github/workflows/fidelity-services-failing.yml): artifacts and caches.

`go run ./internal/fidelity/record <file name>` starts one of them on GitHub with `workflow_dispatch`, waits for it, and writes to `internal/fidelity/testdata` what GitHub reported: the name and conclusion of every job, the name and conclusion of every step, the lines of output that start with `=> `, and the annotations of every job (the recordings made before 2026-12-08 do not have those). The test `TestAgainstGitHub` then runs the same file with ions and compares all of it. The test runs in CI on Linux, macOS and Windows.

Some scenarios cannot run in this public repository: GitHub blocks `pull_request_target` in a public repository unless an Actions policy allows it. They run in the private repository `dil-eight/ions-fidelity`, whose whole content is the folder [`internal/fidelity/repos/ions-fidelity`](../internal/fidelity/repos/ions-fidelity): it is copied there and pushed to its `main`. `record -repo dil-eight/ions-fidelity` writes the repository into the recording, and the test then takes the workflow and the files of the run from that folder.

Every recording says which run it is of. A recording is a fact about GitHub on the day it was made. Record again to see whether GitHub has changed.

## Checked against GitHub

Expressions:

- numbers as text (`1.0` is `1`, `1.5e-7` is `1.5E-07`, `1e21` is `1E+21`, fifteen significant digits), `NaN`, `Infinity`, `null`, booleans;
- comparison and coercion between strings, numbers, booleans and null; string comparison without case; `&&` and `||` giving one of their operands;
- `contains`, `startsWith`, `endsWith`, `format` with its escapes, `join`, `toJSON`, `fromJSON`, and the `.*` filter;
- an array or an object as text: `Array`, `Object`, also inside `join`;
- `hashFiles`: one and several patterns, their order, `*` and `**`, a folder, an exclusion with `!`, patterns on separate lines, hidden files, and no match giving an empty string;
- a condition with `${{ }}` and text after it is always true.

The workflow file:

- YAML scalars in `env`: `1.0` is `1`, `3.10` is `3.1`, `0x10` is `16`, `0o10` is `8`, `010` is `10`, `1e3` is `1000`, `.5` is `0.5`, `yes` and a date stay text, `True` is `true`, null and `~` are empty;
- `workflow_dispatch` inputs: a string, number or choice is text, a boolean is a boolean; an input with no value and no default is absent, but a boolean is `false`; `github.event.inputs` holds the same keys as text.

Contexts:

- `strategy` and `matrix` of a job without a matrix; `strategy.job-index`, `job-total`, `fail-fast` and `max-parallel` in a matrix; `steps`, `needs`, `env`, `inputs` as JSON;
- `job.status`, `job.workflow_ref`, `job.workflow_repository`, `job.workflow_file_path`, `github.workflow_ref`;
- `github.action` and `GITHUB_ACTION`: the id of the step, or `__run`, `__run_2`, ... counted over the steps without one.

Steps:

- `outcome` and `conclusion` with and without `continue-on-error`, and of a skipped step;
- `success()`, `failure()`, `always()`, `cancelled()` after a failed step;
- the order of env: step over job over workflow, and `GITHUB_ENV` over the env of the job;
- `GITHUB_OUTPUT` with one-line and multi-line values, `GITHUB_PATH` (the last added is first), `::set-output`, `::add-mask::`, `::stop-commands::`;
- the default shell (`bash -e`) against `shell: bash` (`-eo pipefail`);
- the name of a step without a `name`: `Run ` and the first line of its script, with its expressions worked out before the step has its `github.action`;
- a step that runs past its `timeout-minutes` fails; steps with `failure()` and `always()` run after it.

Jobs:

- names of matrix jobs: the values of the matrix keys, without what `include` adds to a combination, and the values of a combination that `include` makes on its own; a `name` with expressions; values that are objects;
- `include` and `exclude`;
- a job behind a skipped job is skipped, also behind a job that ran with `always()` after it; a job with `!cancelled()` runs;
- a job behind a failed job is skipped, two jobs away too; `failure()` is true two jobs away; `needs.<id>.result` of a failed and of a skipped job;
- `continue-on-error` on a job: its conclusion is `failure`, `needs.<id>.result` is `success`, the jobs behind it run, the run succeeds;
- `fail-fast`: the jobs of the matrix that have not started are cancelled; with `fail-fast: false` they run;
- a job that runs past its `timeout-minutes` is cancelled: the running step is cancelled, steps with `always()` and `cancelled()` run, `needs.<id>.result` is `cancelled`;
- job outputs, and an output without a value being absent from `needs.<id>.outputs`.

Expressions in the keys of a job and of a step (`fidelity-job-expressions.yml`, `fidelity-job-expression-types.yml`):

- `runs-on` from an input, from `fromJSON`, in a list, from the matrix and from `format`, and as a mapping with `labels`;
- `strategy` from the outputs of another job: `matrix`, `fail-fast` and `max-parallel`;
- `fail-fast` and a job's `continue-on-error` take a boolean, `max-parallel` and a job's `timeout-minutes` a number. With another type, also `null`, GitHub does not make the job: the run fails and the job is not in it. A number input of `workflow_dispatch` is text, so `timeout-minutes: ${{ inputs.minutes }}` is such a job. Text that is a literal alone, as `${{ 'true' }}`, makes the whole file invalid;
- `max-parallel`: a part of a job is dropped (`1.5` is 1), `0` is as if it were not set, and a number above the number of jobs stays what it is in `strategy.max-parallel`;
- `timeout-minutes: 0` on a job does not stop it;
- a step's `continue-on-error` lets it fail only when it is the boolean `true`: with `1`, `'true'` or `null` the step fails as without it, and GitHub adds two errors, `The step failed and an error occurred when attempting to determine whether to continue on error.` and `The template is not valid. <file> (Line: L, Col: C): Unexpected value '1'`, where the value is written. A step's `timeout-minutes` that is not a number (`'1'`, `null`, `true`) is no limit, with the errors `An error occurred when attempting to determine the step timeout.` and the same `The template is not valid. ...`, and the step runs and succeeds (recorded again on 2026-12-12);
- a step's `timeout-minutes` as a number from `fromJSON`, and as text, a boolean, `null` or `0`, which do not fail the step;
- `timeout-minutes` and `continue-on-error` of a job from its matrix.

Actions:

- a composite action: inputs with their defaults, outputs read from its steps, `GITHUB_ENV` and `GITHUB_OUTPUT` between its steps, `github.action_path`, an `if` on its steps, a failing step and the steps after it with `always()` and `failure()`; with `continue-on-error` on the step that uses it;
- `github.action` and `GITHUB_ACTION`: `__self` for a local action without an id, the id of the step that uses a composite action for all its steps, and `__run` counting only the `run` steps;
- a JavaScript action: `INPUT_*` with defaults, `GITHUB_ACTION_PATH` not set, state saved with `::save-state` and read by the post, the post running after a failed step and after the steps that follow it, in the reverse order of the main steps, and not running for a step that was skipped;
- the `pre` of a local action does not run, and GitHub says so with a warning;
- an input the action does not declare is a warning that lists the valid ones in the order of the file;
- a local action that is not there fails its step, and the steps with `always()` still run;
- the steps `actions/checkout` has: `Run actions/checkout@v4` and `Post Run actions/checkout@v4`;
- a Docker action built from a Dockerfile: `args` and `env` of the action with expressions, the step's `env`, `post-entrypoint`, state, outputs, the workspace under `/github/workspace`, and `HOME`;
- a `docker://` step: the step `Pull <image>` once for each image and the step `Run <image>`, `entrypoint`, `args` split as GitHub's runner splits a command line (double quotes group, a single quote is a character), and `INPUT_ARGS`;
- the name of a step: a name that reads only what the job knows from the start is worked out then, when `github.action` and `github.job` are empty and `job.status` has no value; a name that reads `env`, `steps` or `runner` is worked out as the step starts, and has them.

`actions/checkout` of the repository of the run (`fidelity-checkout.yml`):

- without parameters the folder has one commit, is shallow, is on the branch of the run with `origin/<branch>` as its upstream, and has no tags;
- `fetch-depth: 2` gives two commits, and `0` all of them, with the tags and the branches of `origin`;
- `fetch-tags: true` with one commit does not bring a tag of an older commit;
- `ref` with a tag, short or as `refs/tags/...`, leaves HEAD detached at it with that one tag in the folder; a full commit id leaves HEAD detached with no tag; a branch name puts the folder on that branch;
- the outputs: `ref` is what `ref` was given, `github.ref` when it was not, and empty for a commit id; `commit` is the commit;
- `path` puts the repository in that folder and leaves the workspace itself alone; a path outside the workspace fails the step with `Repository path '...' is not under '...'`, and the post step still runs;
- two checkouts in a job, one into a `path`, give two repositories, and the outer one sees the inner folder as untracked;
- `sparse-checkout` with folders has the files of the root and those folders; with `sparse-checkout-cone-mode: false` it has what the patterns say, and not the files of the root.

Concurrency groups of jobs within one run (`fidelity-concurrency.yml`, `fidelity-concurrency-deadlock.yml`):

- a job gets its group when it is queued, which is when the jobs it needs have finished. While another job has the group it waits, and runs when that one has finished;
- only one job waits for a group: a job that asks later takes the place of the one that waited, which is cancelled without a step, with the annotation `Canceling since a higher priority waiting request for <group> exists`;
- with `cancel-in-progress: true` the job that has the group is stopped as a cancelled run stops a job: the step that runs is cancelled, steps with `always()` or `cancelled()` run, and the job has that annotation and `The operation was canceled.`;
- a job that needs a job cancelled this way is skipped, `needs.<job>.result` is `cancelled`, and the run ends as `cancelled`, though nobody cancelled it;
- groups whose names differ only in upper and lower case were two groups: a job in `fidelity-case` with `cancel-in-progress` ran beside a job in `Fidelity-Case` and did not stop it. GitHub's documentation says otherwise;
- a group with `${{ matrix.v }}` in its name is a group for each job of the matrix; two jobs of a matrix in one group run one after the other;
- a job in the group of its own workflow never runs: it fails without a step, the other jobs run, the run fails, and the run has the error `Canceling since a deadlock was detected for concurrency group: '<group>' between a top level workflow and '<job>'`.

A run that is cancelled (`fidelity-cancel.yml`):

- the step that runs is `cancelled`, with the annotation `The operation was canceled.`; the steps after it are skipped, but for those with `cancelled()` and `always()`, which run with `job.status` being `cancelled`; a step with `!cancelled()` is skipped;
- the job is `cancelled`, and so is `needs.<id>.result`; the outputs it set before are there for the jobs behind it;
- a job behind it with `always()` or `cancelled()` runs, and inside such a job a step with `cancelled()` is skipped, since that job is not being cancelled; a job behind it with no condition, with `failure()` or with `!cancelled()` is `cancelled`, not skipped;
- the run concludes `cancelled`.

A run cancelled while several jobs run, with scripts that catch the signals (`fidelity-cancel-signals.yml`):

- every running job is cancelled at once, each with its annotations; a job of a matrix with `max-parallel: 1` that had not started is `cancelled` without a step;
- the script of the running step gets `SIGINT` first, `SIGTERM` 7.5 seconds later if it is still there, and is killed 2.5 seconds after that; ions does the same, to the whole process group of the script. On Windows, which has no such signals, ions sends `CTRL_BREAK` and then ends the process; a bash `trap` does not see it, so the test skips this scenario there;
- a script that catches the signal and exits, with 0 or not, leaves its step `cancelled` all the same, `steps.<id>.outcome` and `conclusion` both; under `bash -e` a `wait` that a caught signal ends fails, and so ends the script;
- the steps with `always()` after it run.

Annotations (`fidelity-annotations.yml`):

- `::error::`, `::warning::` and `::notice::`, also written in capitals: the level, the message with its escapes (`%0A`, `%25`), the `title` with its escapes (`%2C`), `file`, `line` and `endLine`; a `line` that is not a number leaves the file without a line; a command without a message is no annotation;
- what the runner says itself: `Process completed with exit code N.` for a script that fails, also with `continue-on-error`, and `Unexpected input(s) ...` for an input an action does not declare, when the main of the step runs and again when its post does; a container action takes `entrypoint` and `args` without it. A container action that fails gets no error of its own, only its output (recorded on 2026-12-12);
- the place: without a `file` there is none (`line` and `col` are dropped); `line` alone is also the end line, and `endLine` alone is also the line; an `endLine` before the `line` leaves the file without a line; over several lines there are no columns; within one line `col` alone is also the end column and `endColumn` alone also the start; without a line there are no columns.

A pull request (`fidelity-pull-request.yml`):

- `github.ref` is `refs/pull/<number>/merge` and `github.ref_name` is `<number>/merge`, `github.ref_type` is `branch`, `github.head_ref` is the branch of the pull request and `github.base_ref` its base, and `github.workflow_ref` ends with `@refs/pull/<number>/merge`; `GITHUB_REF`, `GITHUB_REF_NAME`, `GITHUB_HEAD_REF`, `GITHUB_BASE_REF` and `GITHUB_EVENT_NAME` say the same;
- `github.sha` is the merge commit of the pull request, not the head of the branch; ions has no merge commit, so its `github.sha` is that of the checked-out commit unless `--github sha=...` gives one;
- the payload has `action`, `number`, `organization`, `pull_request`, `repository` and `sender`; ions does not make one up, and takes the refs from the one it is given.

`pull_request_target` did not start in this repository (`startup_failure`, also for a workflow of one step). The page of the run, seen signed in, says why: "GitHub restricts `pull_request_target` on public repositories by default. To allow the event trigger, configure an Actions policy." Since December 2026 GitHub blocks the event in a public repository that has no Actions event policy allowing it. ions knows nothing of the policies of a repository and runs a `pull_request_target` workflow when it is asked to.

So it was recorded in the private repository `dil-eight/ions-fidelity` (`fidelity-pull-request-target.yml`, from the pull request dil-eight/ions-fidelity#1):

- the workflow is that of the base branch, not of the pull request: `github.ref` is `refs/heads/<base>`, `github.ref_name` the base, `github.ref_type` `branch`, and `github.workflow_ref` ends with `@refs/heads/<base>`; `github.sha` is the commit of the base, `pull_request.base.sha`, not the head of the pull request; `github.head_ref` and `github.base_ref` are as for `pull_request`, and so are the `GITHUB_` variables; ions takes all of it from the payload, `github.sha` from `pull_request.base.sha` unless `--github sha=...` gives one;
- its filters are those of `pull_request` (`TestPullRequestTargetFiltersAsGitHubTookThem`): the same types without `types`, `branches` held to the base, `paths` to every file of the pull request, and `tags` alone starts nothing.

The copies for macOS and Windows: the jobs, steps, lines and annotations were those of `ubuntu-latest`, but for the note GitHub adds to jobs on macOS, "Due to capacity constraints, jobs targeting macOS arm64 runners may experience longer queue times.", which is not compared. Paths in messages are written with backslashes on Windows (`Repository path 'D:\a\ions\outside' is not under ...` of `actions/checkout`); the test compares their last name, as on the other systems. The copies of `fidelity-cancel.yml` are recorded by hand, as the scenario is. Once the run of `fidelity-on-macos-failing.yml` ended as `cancelled` with every job as in the other runs, which ended as `failure`: when a run has jobs that failed and a job that was cancelled, GitHub does not always give it the same conclusion. ions gives `failure`, as most runs did.

`max-parallel` above 1 (`fidelity-max-parallel.yml`): a matrix of four jobs with `max-parallel: 2` ran two at a time, the third and the fourth starting when one of the first two had finished. `strategy.max-parallel` is 2 in the context. The runner test `TestMaxParallelTwo` holds ions to that.

`timeout-minutes` (`fidelity-timeout-fractions.yml`) is taken in whole minutes, for a job and for a step: `1.5` was one minute (the job and the step were stopped), `0.5` and `0.05` were none (no limit). The messages are `The job has exceeded the maximum execution time of 1m0s` (no full stop) and `The action '<name>' has timed out after 1 minutes.`.

`hashFiles` with symbolic links (`fidelity-hashfiles-links.yml`):

- without `--follow-symbolic-links` a link to a folder is not walked into and a link to a file is hashed; with the option a folder behind a link is walked into (the option is not case-sensitive);
- a link that points to nothing makes `hashFiles` fail (`Fail to hash files under directory`) when a pattern reaches it, also when it names it, and with the option the link is left out. A pattern that does not reach it is not affected. ions fails the same jobs, in its own words. A file that is not a regular one, such as a named pipe or a device, fails `hashFiles` here, where GitHub's runner reads it;
- and the case of a name (`fidelity-hashfiles-case.yml`): `hashFiles` asks the file system of the runner. On Linux no other case matches. On macOS the folder and the file may be written in another case, but the `*` of a pattern is case-sensitive (`*.TXT` does not match `Top.txt`); on Windows all of it ignores case. ions does the same on each system, which the test compares with the runner of that system.
- and the order of the files on Windows (`fidelity-on-windows.yml`): GitHub's runner there sorts the names in a folder without case, so `hf/a.txt` comes before `hf/Z.txt` and the hash is not the one of Linux and macOS; ions sorts them so on Windows too.

Reusable workflows:

- the jobs of the called workflow are named `caller / job`, and the job that calls is not a job of its own on GitHub;
- `inputs` with their types and defaults, `workflow_call` outputs read from `jobs.<id>.outputs`, `needs.<caller>.result` and `.outputs` in the jobs behind it, a failed job of the called workflow failing the caller and skipping the jobs behind it, `if: always()` jobs after it;
- `github.event_name`, `github.workflow`, `github.workflow_ref` and `GITHUB_WORKFLOW_REF` are those of the caller;
- `job.workflow_ref`, `job.workflow_repository`, `job.workflow_file_path` and `job.workflow_sha` are those of the called workflow, and a job knows them before its first step, so the name of a step can hold them;
- a matrix on the job that calls: the jobs are named `caller (value) / job`;
- a workflow named with its repository (`owner/repo/.github/workflows/file.yml@ref`).

Artifacts and caches (ions does these itself, see below):

- `upload-artifact`: a folder, a file, several paths, a glob with `!`, the folder the files are named from, hidden files left out unless `include-hidden-files`, the outputs, a name that is taken, `overwrite` (which says `Artifact '<name>' (ID: N) deleted` in the log, no warning), and `if-no-files-found` as `warn`, `ignore` and `error`;
- `download-artifact`: by name, all artifacts in a folder each, `pattern`, `merge-multiple`, and a name that is not there;
- `download-artifact` with `run-id` and `repository` (`fidelity-artifact-runs.yml`): without `github-token`, or with an empty one, they are not looked at, and the artifact of the run itself is downloaded; with the token, the run itself by its id, all its artifacts and a `pattern`; a run or a repository that is not there fails with `Unable to download artifact(s): Not Found`, and a name that is not there with other words than without the token. The artifacts of another run are real ones: the scenario asks GitHub for the last run of itself that succeeded and downloads from it by name, all of them, and by `pattern`, and the test has ions download the same from GitHub, with the token of CI; without a token the test is skipped. GitHub keeps artifacts for ninety days, so the scenario is to be recorded again before the last run of it is that old;
- `cache` and `cache/restore` and `cache/save`: a miss, an exact hit, a hit on `restore-keys`, `lookup-only`, `fail-on-cache-miss`, the post that saves and does not save after an exact hit, and which outputs each action has.

Shells, on each system (the scenario is compared on the system it runs on):

- the default shell (PowerShell on Windows, `bash -e` elsewhere), `bash` with `pipefail`, `sh` without it, `pwsh`, and `cmd` on Windows, each with `RUNNER_OS` and the way each says a script failed: a pipe that fails, `throw`, `exit 7`, `exit /b 5`;
- `GITHUB_OUTPUT`, `GITHUB_ENV` and `GITHUB_PATH` written from `pwsh`, `cmd` and `bash`, and a program from a folder added to `PATH`;
- `defaults.run.shell` and `defaults.run.working-directory`, a step's `working-directory` over it, and `continue-on-error` with `outcome` and `conclusion`.

Real actions, on all three systems in CI:

- `actions/setup-go` with `go-version-file`, and `actions/setup-node`: the download, the tool cache, the `PATH` they add, and their outputs. `actions/setup-python` is compared on Linux and Windows. On macOS its installer writes to `/Users/runner/hostedtoolcache` and runs `sudo installer` for a system package, which GitHub's runners allow and a machine of yours does not, so the test leaves that job out there.

Containers:

- the steps `Initialize containers`, first, and `Stop containers`, last, after the `Post` steps;
- in a container: the paths `GITHUB_WORKSPACE=/__w/<repo>/<repo>`, `RUNNER_TEMP=/__w/_temp` and `HOME=/github/home`, the user of the image, the environment of the container and of the job (the job's wins), `sh` as the default shell and `bash` when asked, `working-directory`, `GITHUB_OUTPUT`, `GITHUB_ENV` and `GITHUB_PATH` across steps, `job.container`, the checkout, a JavaScript action, a composite action and a Docker action in the job;
- `github.workspace` is the path on the runner's machine, and not the one in the container;
- services: a published port, a dynamic port, `job.services.<id>.ports`, a health check, reaching a service by its name from a container and not from a job on the machine, and the ids and the network in `job`;
- a service that turns unhealthy fails "Initialize containers" with `Failed to initialize container <image>` for each such service and then `One or more containers failed to start.`; the next step is skipped and an `always()` step runs on the machine. An image that does not exist is pulled three times, with the warnings `Docker pull failed with exit code 1, back off N seconds before retry.`, and then fails it with `Docker pull failed with exit code 1`; an `always()` step then fails with `Value cannot be null. (Parameter 'ContainerId')`, since there is no container to run in. "Stop containers" succeeds in both. An option that `docker create` refuses fails it with the words of the runner, `Exit code 125 returned from process: file name '<docker>', arguments '<arguments>'.`, and what docker said goes to the log. Recorded again on 2026-12-12; the test leaves out the arguments, which hold names of chance.

Containers, the options, volumes and credentials (`fidelity-container-options.yml`, `fidelity-container-credentials.yml`):

- `options` of a container: `--user`, `--hostname`, `--env`, `--label`, `--tmpfs`, `--ulimit` and `--cpus` work, and `--network host` makes "Initialize containers" fail, because ions and GitHub both create the job's network;
- `volumes`: a named volume shared between steps, an anonymous one, and a bind of a folder of the machine;
- `credentials`: right ones log in to the registry and the image is pulled from it, ghcr.io on GitHub and a registry of the test elsewhere; wrong ones fail "Initialize containers" after three tries, as recorded on 2026-12-10: two warnings `Docker login for 'ghcr.io' failed with exit code 1, back off 1.61 seconds before retry.`, with a wait of one to ten seconds by chance (a minute being the minute of the run), then the error `Docker login for 'ghcr.io' failed with exit code 1`, and an `always()` step after it fails with `Value cannot be null. (Parameter 'ContainerId')`, since there is no container. Ones that evaluate to an empty string make the template invalid, `The template is not valid. <file> (Line: 40, Col: 19): Unexpected value ''`, where the empty one is written, so the job fails without a step. The `credentials` of a service do the same, recorded on 2026-12-10: right ones pull its image, wrong ones fail "Initialize containers" after three tries, and an `always()` step then runs on the machine and succeeds, and an empty one makes the template invalid with where it is written. A container or a service whose `image` is empty is left out; when it was the only one the job runs on the machine without "Initialize containers";
- services that talk to each other (`fidelity-services-network.yml`): all services are started first and waited for afterwards, so a health check may reach a service that comes later in the file, by its name; the job container reaches every service by name.

Matrices, inputs and called workflows:

- `${{ insert }}` in a matrix and in a mapping, an expression as a key of a mapping, and an array that is spliced into a list of a matrix;
- the default of an input as an expression (`default: ${{ 1 }}`), in `workflow_dispatch` and `workflow_call`;
- the secrets of a called workflow: only those it declares reach it, `secrets: inherit` gives it every secret the caller has, also those it does not declare (`fidelity-inherit.yml` in `dil-eight/ions-fidelity`, with a secret of that repository; without `inherit` that secret does not reach it), and a caller that names a secret the called workflow does not declare is not run: GitHub ends the run with `startup_failure` and no job, ions fails the job that calls;
- the token of the run, `secrets.GITHUB_TOKEN`, reaches a called workflow that does not declare it, with `secrets: inherit` (`fidelity-call-cross.yml`) and without it (`fidelity-inherit.yml`); ions passes it to every called workflow;
- a workflow of another repository (`fidelity-call-cross.yml`, `dil-eight/ions-fidelity` calling a workflow of `dil-eight/ions`): `github.repository`, `github.workflow_ref` and `GITHUB_REPOSITORY` are those of the caller, `job.workflow_ref`, `job.workflow_repository` and `job.workflow_file_path` those of the called file; `actions/checkout` without a `repository` checks out the caller's repository, and `./` actions are those of that checkout; the outputs reach the caller's jobs.
- `on: workflow_call` written as a string or in a list makes a workflow that can be called.

Which event starts a workflow. On 2026-12-08 a branch with some hundred workflows, each with one filter under `on.push`, was pushed three times, and a tag once; which of them GitHub started is the table of `TestPushFiltersAsGitHubTookThem`:

- a workflow starts on the events `on` names, and on no other;
- `branches` and `tags`: `*` is any characters but `/`, `**` any characters, and `**` between slashes is also no folder at all (`a/**/b` takes `a/b`); `?` is the character before it or not, `+` the character before it once or more; `[a-c]` is a set and `[^a-c]` what is not in it; `\` takes the next character as it is; a `.` is a dot; the whole name has to fit, with its case;
- a pattern with `!` takes back what the patterns before it took, so the order counts, and a list of such patterns alone starts nothing; in `branches-ignore` it puts a branch back;
- a push of a tag is held to `tags` and `tags-ignore`, a push of a branch to `branches` and `branches-ignore`; with filters for one kind only, a push of the other kind starts nothing; an empty list is no filter;
- `paths` starts the workflow when one file that changed fits, `paths-ignore` when one does not; the path is that from the root of the repository, without `/` or `./` before it, and a folder is not named by `docs` or `docs/`; for a tag the files are not looked at; the first push of a branch that shared no commit with another counted every file of it;
- `types` under `push` starts nothing, a key that is not a filter is left alone, and so is `branches` under `workflow_dispatch`; `tags` under `pull_request` does not change what a push starts, but a pull request is held to it as a push of a branch is (see below);
- `branches` with `branches-ignore`, `tags` with `tags-ignore` and `paths` with `paths-ignore` make the file invalid (``you may only define one of `branches` and `branches-ignore` for a single event``), and so does a mapping where the patterns are (`A mapping was not expected`); a set that starts with `!` fails the run when the event comes (`push event contained invalid branches patterns: probe/on-[!x]ilters`).

The filters of `pull_request`, recorded on 2026-12-09 with a pull request (dil-eight/ions#4) from a branch into `main` that was opened, pushed to, renamed, closed and reopened, with a probe workflow for every filter:

- without `types` a workflow starts for `opened`, `synchronize` and `reopened`, and not for `edited` or `closed`; `types: []` is no filter; `types: opened` without a list is taken as `[opened]`; a type GitHub does not have starts nothing;
- `branches` and `branches-ignore` are held to the base branch, with the patterns of a push; the branch of the pull request is not looked at; `branches: []` is no filter;
- `paths` and `paths-ignore` are held to every file of the pull request against its base, not only to those of the last push: a file of the second commit started a workflow on `synchronize` and again on `reopened`; they hold for `closed` too;
- `tags` alone, without `branches`, starts nothing for a pull request.

`merge_group`, recorded on 2026-12-09 in the public repository [`dil-eight/ions-merge-queue`](https://github.com/dil-eight/ions-merge-queue), since a merge queue needs a public repository of an organization: a pull request to `main` went through the queue, and probe workflows started or not (`TestMergeGroupFiltersAsGitHubTookThem`, `TestEventRefs`):

- the run is on the branch of the queue: `github.ref` is `merge_group.head_ref` of the payload (`refs/heads/gh-readonly-queue/main/pr-1-<sha>`), `github.sha` is `merge_group.head_sha`, `github.head_ref` and `github.base_ref` are empty;
- `branches` and `branches-ignore` are held to the base branch of the queue (`main`), not to the branch of the queue; `tags` alone starts nothing; `paths` is not looked at; `types: [checks_requested]` starts it.

The refs of other events, recorded on 2026-12-09 in `dil-eight/ions-fidelity` with [`fidelity-events.yml`](../internal/fidelity/repos/ions-fidelity/.github/workflows/fidelity-events.yml), for an issue opened, commented on and closed, a `repository_dispatch`, a tag and a branch created and deleted, and a release published (`TestEventRefs`):

- `issues`, `issue_comment`, `repository_dispatch` and `delete` run on the default branch: `github.ref` is `refs/heads/<default branch>`, also when the ref deleted was a tag;
- `schedule` runs on the default branch too, recorded on 2026-12-10 with a probe that first ran twelve hours after it was pushed, though its cron asked for every five minutes. Its payload has only `schedule` (the cron), `workflow` (the path of the file), `repository` and `organization`, no `sender`; `github.actor` was the one who last changed the cron;
- `create` runs on the ref created, `refs/tags/<tag>` or `refs/heads/<branch>`, and `release` on `refs/tags/<tag of the release>`; publishing a release with a new tag also makes a `create` of that tag;
- `github.event.action` of a `repository_dispatch` is its `event_type`; an issue that is opened or closed also makes an `issues` event with the action `status_changed`;
- ions takes these refs from the payload given with `--event-file`: `repository.default_branch`, `ref` and `ref_type`, `release.tag_name`. Without them it takes the ref from git.

The filters of `workflow_run`, recorded on 2026-12-09 in `dil-eight/ions-fidelity` (`TestWorkflowRunFiltersAsGitHubTookThem`): a workflow was started there on `main` and on another branch, and probe workflows waited for it:

- without `types` a workflow starts three times for one run it waits for: `requested`, `in_progress` and `completed`;
- `workflows` names the workflow by its `name`, without case, and takes patterns (`Fidelity sour*`); its file name does not name it; a `workflow_run` without `workflows` makes the file invalid, and ions starts nothing for it;
- `branches` and `branches-ignore` are held to the branch of the run it waits for, with the patterns of a push; `tags` alone starts nothing; `paths` is not looked at;
- the run is on the default branch: `github.ref` is `refs/heads/<default branch>` and `github.workflow_ref` ends with it, whatever branch the run it waits for was on. ions takes the default branch from `repository.default_branch` of the payload, and the name and branch of that run from `workflow_run.name` and `workflow_run.head_branch`.

Actions:

- a Docker action: `args` of `docker://` steps are split on spaces and double quotes only (a single quote and `\ ` stay as they are), `entrypoint` is one program, and `with.args` and `with.entrypoint` reach an action that does not declare them;
- a folder with only a `Dockerfile` is an action that can run;
- `GITHUB_ACTION_REPOSITORY` and `GITHUB_ACTION_REF` are set for every step, empty where the step has no repository, and `github.action_repository` and `github.action_ref` are filled inside a remote composite action;
- a local action has no "Pre Run" step;
- a Docker action of another repository with a Dockerfile: its image is built in a step `Build <action>` before the first step of the job, once for the job however many steps use it; the image of an action of the repository itself is built by the step that uses it;
- a remote composite action that uses an action with a `pre`: GitHub runs that `pre` before the first step, in a "Pre Run" step of the composite action, once for every use of it, and so does ions.

JavaScript actions and Node, recorded with `fidelity-node-versions.yml`:

- an action that asks for `node12`, `node16`, `node20` or `node24` runs with Node 24;
- a job that ran actions asking for a Node before 24 has one warning at its end: `Node.js 20 is deprecated. The following actions target Node.js 20 but are being forced to run on Node.js 24: <actions>. For more information see: …`, with every such action once, as the step names it (`./.github/actions/x`, `actions/checkout@v4`), in the order of their names; a step that was skipped does not count, and `node12` and `node16` count as `node20` do;
- every `::set-output::` and `::save-state::` line gives a warning: ``The `set-output` command is deprecated and will be disabled soon. Please upgrade to using Environment Files. For more information see: …``; the command still works;
- `` `pre` execution is not supported for local action from '<action>' `` is said when the main of a local action with a `pre` runs, and again when its post does.

`GITHUB_STEP_SUMMARY`, recorded with `fidelity-step-summary.yml`:

- every step has a file of its own, empty at the start, and the files of the steps before it stay where they were; a step of a composite action has a file of its own too, and neither the next step of the action nor the next step of the job sees what it wrote;
- a step that removes its file, writes over it or fails does not fail for it, and the next step has its file as always;
- a summary of 1048576 bytes is taken. One byte more and the step gets the error `$GITHUB_STEP_SUMMARY upload aborted, supports content up to a size of 1024k, got 1024k. For more information see: …`, with the size in whole kibibytes; the summary is dropped (`step_summary` is empty in ions) and the step succeeds;
- a step that wrote a summary of one line of a mebibyte did not end on GitHub in fourteen minutes; ions does not copy that.
- on the page of the run, seen signed in: the summary of a job is what its steps wrote, one after the other in their order, masked values as `***`, the steps of a composite action in their place in it; a summary that was removed, dropped or only spaces shows nothing. ions tells the summary of a composite action's steps with the summary of the step that uses the action, after what that step wrote itself;
- a job with 22 steps that each wrote a summary shows 20 of them on the page and says "Summary truncated after exceeding limits"; the two missing ones were the 5th and the 14th, not the last ones, so which ones GitHub leaves out is not something to copy: ions reports every step's summary.

## Known differences

- **Not supported means not run.** A job for another machine than this one, and a job that needs Docker (a container action, a `docker://` step, `container:` or `services:`) on a machine that has none, is `not_supported` with the reason. The jobs behind it are not run either, and the run concludes `incomplete`, never `success`.
- **Containers.** `container:` and `services:` run through the `docker` command, with Linux containers. Steps in the container of a job run as `docker exec`; when a step is cancelled or times out, ions stops the `docker exec`, and what it started in the container goes on until the container is removed at the end of the job. JavaScript actions in the container run with the glibc build of Node from nodejs.org. An image that says it is Alpine (`ID=alpine` in `/etc/*release`, which is how GitHub's runner tells) gets a Node for musl: on x64 the build GitHub's runner has, from the releases of `actions/alpine_nodejs`, and on other architectures, where GitHub does not run such actions at all, the musl build of the Node.js project from unofficial-builds.nodejs.org, which needs `libstdc++` in the image. Another image with musl is not recognised. The `options` of a container are given to `docker create` as they are, so what Docker does not know is an error of Docker. A service has five minutes to become healthy. `github.workspace` is the path on this machine, as it is on GitHub's, but the path on GitHub is `/home/runner/work/...`. The `credentials` of a container log in to its registry in a configuration of Docker of the job's own, as GitHub's runner does, so your own login to that registry is neither replaced nor logged out.
- **A job in a container stays in its folders.** The container shares folders of this machine: the workspace, `RUNNER_TEMP` with its `HOME`, the folder of the files behind `GITHUB_ENV` and the like, and the tool cache. What ions does on this machine for such a job (those files, and the work of `checkout`, `upload-artifact`, `download-artifact`, `cache`, `hashFiles`, a local action and the Dockerfile it builds) does not follow a link out of them, so a step that puts a link there to another place of this machine reaches nothing through it, where GitHub's runner would follow it to a place of the runner. A file behind `GITHUB_ENV` and the like that a step replaced with a link, or with anything but a file, fails the step. The paths a step gives those actions are those of the container: `~` is its `HOME`, and an absolute path is one inside it; a path in none of the shared folders is left out of an upload or a cache, with a warning, and a download to it fails. On a Mac the workspace is on the Mac's disk, whose names ignore case and whose folders list their files in another order than GitHub's: a tool that runs files in the order a folder lists them, as bun's test runner does, runs them in another order than on GitHub.
- **Pulling images.** The image of a job's container, of a service, of a `docker://` step and of a container action is pulled before it is used, as GitHub's runner does, which asks the registry also for an image the machine has. `--pull=missing` pulls only an image this machine does not have: no registry is asked about one it has, and a tag that has moved on the registry runs as the copy that is here. The log then says `Docker pull <image> skipped`.
- **This machine is the runner.** A job runs when its `runs-on` fits the machine: `self-hosted`, the operating system and architecture, and the `ubuntu-*`, `macos-*` or `windows-*` labels of the same family. `--host-labels` adds labels, and `--no-host` keeps the machine's own labels away, so that only the labels of `--host-labels` run on it and the other jobs run only in a container. What is installed on a GitHub-hosted runner is not installed for you.
- **An image for the runner.** `--platform LABEL=IMAGE` runs a job whose `runs-on` has the label in a Linux container of the image, as if the job had it as its `container:`; a job with a container of its own runs in that one. The image is not GitHub's runner: what it has installed is what the image has, and the job gets what a job with a container gets on GitHub. Its steps run as the user of the image, in `/__w/<name>/<name>` with `HOME` at `/github/home`, where GitHub's runner has `/home/runner/work/<name>/<name>` and `/home/runner`. It has the steps "Initialize containers" and "Stop containers", which GitHub has only for a job with a container or services. Services are reached by their names on the network of the job, as from a container; on GitHub's runner a job without a container reaches them on `localhost` through the ports they publish, so a workflow that does that cannot reach them here. `--container-label`, `--container-cpus` and `--container-memory` are given to every container ions starts, and `--no-docker-socket` keeps the socket of Docker out of them, where GitHub's runner mounts it. A job in a container gets a tool cache of its own in `/__t`, empty, as a job on a GitHub-hosted runner starts without what an earlier job installed, so setup actions download their tool in every job; a job on this machine shares the tool cache of the cache folder with the other runs, as the jobs of a self-hosted runner do. A job's container gets the actions in `/__w/_actions` read-only, and only those the job uses, not the others this machine keeps for other repositories, where GitHub's runner mounts them writable: an action that writes into its own folder fails. `--strict-containers` refuses a `container:` or service whose `options` or `volumes` ask for `--privileged`, added capabilities, devices, security options, the namespaces or the networks of this machine, its folders, or its files that Docker would read or write (`--env-file`, `--label-file`, `--cidfile`, a driver of volumes or its options, `--link`): "Initialize containers" fails with the reason, where GitHub starts the container. With it a named volume is the job's own, as a GitHub-hosted runner starts with none: it is made for the job under a name of its own, its containers share it, and it is removed with them, where without it Docker gives the job the volume of that name this machine has.
- **The workspace of a job.** As on GitHub a job starts in an empty folder of its own, which a checkout step fills. `--in-place` makes the steps run in your folder itself, and then a checkout does nothing.
- **`actions/checkout` of the repository of the run** is done by ions, from the repository on this machine and not from GitHub. The folder gets what the action puts there: the commit as deep as `fetch-depth` says (one commit when it is not given, and all branches and tags for `0`), on the branch of the run or detached for a tag or a commit, in `path` when it is given, with `sparse-checkout` and `submodules`. The commit that is checked out here stands for the one of the run, and gets the changes that are not committed over it, without the files git ignores; a `ref` that names another commit gets that commit as it is. The differences:
  - `ref` is looked up here: a branch, a branch of `origin` that this repository knows, a tag or a full commit id. What the repository on GitHub has and this one does not is not found, and then the real action runs, which needs a token.
  - `origin` in the folder is the repository on this machine, not `https://github.com/...`.
  - `token`, `ssh-key`, `persist-credentials`, `filter` and `github-server-url` have no effect, since nothing is fetched from GitHub.
  - A submodule that is checked out here is taken from here, with its uncommitted changes; another is fetched from where `.gitmodules` says, with your own git credentials.
  - `lfs` needs `git-lfs` on this machine and takes the files from the repository here; without `lfs` the files stay pointers. This has not been tried against a repository with Git LFS.
  - With `--in-place` a checkout into the folder itself does nothing, also when `ref` names another commit (ions warns); a checkout into another `path` is done.
  - A step that asks for another repository runs the real action, which needs a token.
- **Artifacts and caches are ions' own.** `actions/upload-artifact`, `download-artifact` and `cache` are not run: they talk to services that exist only on GitHub's runners, so ions does what they do on this machine. Artifacts are those of the run, in `--temp`, and go with it. With `--artifacts DIR` they are kept: every run has a folder in `DIR` named by its id, with a folder for every artifact that holds its files as they are, so they can be looked at, removed, or put there by hand. Such a run gets the next number that is free in `DIR` as `github.run_id`, or the id given with `--github run_id=`, and says where its artifacts are. `download-artifact` with a `run-id` that names another folder of `DIR` takes the artifacts from there, with a token or without: on GitHub a `run-id` without a token is not looked at, and here it is, when that run is kept on this machine. With `github-token`, `download-artifact` takes the artifacts of the run and the repository that `run-id` and `repository` name from GitHub's API, with that token, which goes to the API and nowhere else; the run itself, asked for that way, is still answered from this machine. `--offline` fails such a step. Caches are in the cache folder (`--cache`) and last between runs; they are not kept apart by branch, and nothing expires or is evicted. The digest of an artifact is of the files, not of GitHub's archive. Every version of those actions behaves as v4.
- **Node.** A JavaScript action runs with Node 24, as on GitHub, whatever `node12` to `node24` it asks for: with the `node` on `PATH` when it is 24 or newer, else with the official build of Node 24, downloaded into the cache. `--node` names a binary. For the actions ions does itself (`checkout`, `upload-artifact`, `download-artifact`, `cache`) the warning about an old Node is told from the version the step names, `vN` or `vN.x.y`, by what their `action.yml` ask for; a step that names a commit gets none.
- **Containers on macOS and Windows.** GitHub's runners of macOS have no Docker, and those of Windows no Linux containers; ions answers by the labels a job asks for, not by the machine, as recorded on 2026-12-12 (`fidelity-containers-elsewhere.yml`). A job with `container:` or `services:` on `macos-*` fails before its first step with `docker: command not found`. On `windows-*` its "Initialize containers" fails with `Container operations are only supported on Linux runners`, the next step is skipped, an `always()` step fails with `Value cannot be null. (Parameter 'ContainerId')` in a job with a container and runs on the machine in a job with only services, and there is no "Stop containers". A container action or `docker://` step on either is not pulled or built, and fails with `Value cannot be null. (Parameter 'container')`.
- **Docker.** Container actions and `docker://` steps run through the `docker` command, with Linux containers. The mounts, `HOME` and the environment are those GitHub uses; the network, the user and what else `docker run` is given on GitHub are not. A job that asks for `macos` or `windows` labels fails a container step, as on GitHub, whatever this machine can do.
- **Actions from GitHub** are downloaded as archives with the token in `GITHUB_TOKEN` or `GH_TOKEN`, if there is one, and kept in the cache; a tag or a branch is asked about again on every run.
- **Reusable workflows.** For a workflow named with its repository, `job.workflow_ref` ends with `refs/tags/` and the ref when it looks like a version (`v4`, `1.2.3`) and with `refs/heads/` otherwise: ions does not ask GitHub which it is. `ions plan` shows the jobs of a called workflow after the job that calls it, and has to read that workflow for it, from GitHub when it is of another repository.
- **A job that cannot be worked out.** When the matrix of a job is wrong, or a key of it gives a value of the wrong type, GitHub fails the run and has no such job in it. ions reports the job, as planned and finished with `failure` and the reason `invalid`, with what GitHub says of it as the detail.
- **An event that does not start the workflow.** GitHub has no run for it; ions reports `run.not_started` with the reason and ends with the exit code 4, and `--always` runs the workflow all the same. What ions does not know of the event is not held against it: without a ref (a commit that is checked out with no branch), without the `action` of the payload, or without the files that changed, the filter on it lets the workflow start. The ref is the branch that is checked out, unless `--github ref=` names another. The files that changed are those given with `--changed`, or else what git names between `before` and `after` of the payload of a push, and between the `base.sha` and `head.sha` of a pull request, since the commit they share; when the payload has no such commits, or git does not have them, they are not known. The names of the events are not checked: GitHub refuses one it does not know (`Unexpected value 'nonsense'`), and adds new ones. A pattern GitHub refuses when the event comes (`[!x]`) ends ions with an error and no run, where GitHub has a failed run. A set did not take a `/` on GitHub (`[a-z/-]+` did not fit `probe/on-filters`), and ions lets no set take one; what else GitHub refuses in a pattern is not known.
- **Pull requests.** For `pull_request` and `pull_request_target` ions takes `github.head_ref`, `github.base_ref` and `github.ref` from the payload when they are not given: `refs/pull/<number>/merge` for `pull_request`, the base branch for `pull_request_target`. For `pull_request` `github.sha` is not the merge commit, see above. ions does not check out the base branch for `pull_request_target`: it runs the workflow and the files it is given.
- **Old workflow commands.** The old commands `::set-env::` and `::add-path::` are switched off, as on GitHub.
- **Step numbers.** The steps that `pre`, `post` and `Pull` make are numbered after the steps of the job; GitHub numbers them in the order they run. Events come in the order they run.
- **Jobs share one machine.** They run one at a time unless `--parallel` is given, and they see each other's files. On GitHub every job has its own machine.
- **Keys of `env` without case.** Two env keys that differ only in case are one key in ions. On GitHub's Linux and macOS runners they are two.
- **`github` values.** The repository, ref and sha come from git in the workspace, and can be set with `--github`. `github.actor` is `ions` unless given. `run_id`, `run_number` and `run_attempt` are `1`. `github.token` and `secrets.GITHUB_TOKEN` are empty unless a secret of that name is given.
- **`job.check_run_id`** is not there: it is the id of the job in GitHub's API.
- **`runner` values.** `runner.name` is `ions`, `runner.environment` is `self-hosted`, and `runner.os` and `runner.arch` are those of this machine.
- **`concurrency`** works between the jobs of one run, which is all a run on this machine knows: nothing waits for another run, and the group of the workflow itself has no other run to meet. The group of a workflow that a job calls is kept apart from the groups of the caller. Where GitHub picks one of several jobs that ask for a group at the same moment, as the jobs of a matrix do, ions takes them in their order: in two runs on GitHub of three such jobs, once the second was cancelled and once the third. A group or a `cancel-in-progress` that cannot be worked out, or is of another type, leaves the job out as one that cannot be worked out; what GitHub says then is not recorded. With one job at a time (`--parallel 1`) a job that would be stopped by `cancel-in-progress` may not have started yet, and is then cancelled without running.
- **`environment`.** ions keeps no environments: what one holds comes from outside, with `--environments-file`. A job that names an environment reads its secrets and variables over those of the run, from the moment it starts: its `if`, its matrix, its `runs-on`, its name and its `concurrency` are worked out before, with the values of the run; its `env`, its steps and its outputs read the environment. The name is compared without case, and an empty name is no environment. GitHub ran `fidelity-environment.yml` so: the condition, the name and the matrix of a job saw the variable of the repository, and the `env`, the steps and the outputs of the same job saw that of the environment, with the variables and secrets the environment does not hold still those of the repository. An environment that was not given adds nothing, as one that GitHub has just made for the job. Nothing waits for an approval or a timer, and no branch rule is looked at; `runs-on` and `concurrency` with the values of an environment are not recorded.
- **`permissions`.** The token of a run on this machine is the one it was given, so `permissions` cannot narrow it. Two things are done as on GitHub, both recorded there on 2026-12-08. The key is checked when the file is read: a word other than `read-all` and `write-all`, a level other than `read`, `write` and `none`, `id-token: read` and a sequence make the workflow invalid, with GitHub's words. And a called workflow may not ask for more than the job that calls it may do: that job fails with GitHub's message, `The nested job 'inner' is requesting 'contents: write', but is only allowed 'contents: read'.`, also through a workflow in between that asks for nothing; GitHub ends such a run with `startup_failure` and no job. A caller without `permissions`, in the job and in the workflow, has what the repository is set to on GitHub, which is not known here, and nothing is checked. The names of the scopes are not checked: GitHub refuses one it does not know (`Unexpected value 'nonsense'`), and adds new ones. `models: write` fails on GitHub with no message, and is taken here.
- **Secrets** are only those given with `--secret`, `--secrets-file` and `--environments-file`. They are masked in the output, as on GitHub.
- **Logs.** ions reports the output of the scripts and actions. GitHub's log also has its own lines: the set-up of the job, the script and env of every step, the clean-up.

## Not checked yet

- The scenarios other than those of the systems and their copies for macOS and Windows (above) are written for `ubuntu-latest`; on macOS and Windows ions answers `ubuntu-latest` with its own `bash`, so what they say there is about ions, not about GitHub's macOS and Windows runners. The self-checking scenarios are held to GitHub's macOS and Windows runners too (below). Those with Docker cannot run on GitHub's macOS and Windows runners.
- The events not named above: `github.ref` comes from git or `--github`, not from the event. The `github.event` payload of every event is what is given with `--event-file`; ions does not make one up.
- A `schedule` starts whenever it is asked for: its cron is not read, and GitHub runs it only from the default branch, late and at times not at all.
- `credentials` that Docker Hub takes: the job `good` of `fidelity-dockerhub-credentials.yml` runs with the variable `DOCKERHUB_USERNAME` and the secret `DOCKERHUB_TOKEN` of the repository, which it does not have yet, and the test runs it where the two are in the environment. Other registries than ghcr.io, Docker Hub and `registry:2` are not checked.
- Actions from other repositories than `actions/setup-go`, `actions/setup-node`, `actions/setup-python`, those of `fidelity-more-actions.yml` and the ones tested against fakes: ions has run others in tests with a stand-in for the API of GitHub.

## Self-checking scenarios

`internal/scenarios` holds workflows that test themselves: each folder of `testdata` is a small repository, `main.yml` is the workflow, and a step that finds something different from what GitHub does exits with an error. `TestScenarios` runs each with ions and expects success, or, where the table in `table_test.go` says `fails`, a failure. They cover what the recordings of `internal/fidelity` do not: shells, `defaults`, the env and path files, `if` and the status functions, `needs`, outputs, matrices (`include`, `exclude`, `insert`, expressions), local composite, JavaScript and Docker actions (`pre`, `post`, state, inputs and outputs, nesting), actions and workflows from other repositories, reusable workflows (inputs, secrets, outputs, the other notations of `on`), `workflow_dispatch` and `workflow_call` as the event, custom shells (`shell: perl {0}`), a container for a job, its `options`, volumes and user, an Alpine container with a JavaScript action, and services.

A scenario that needs Docker, a network or a tool (`python`, `pwsh`) is skipped on a machine that has none; CI shows what ran on each system.

What a scenario says is held to GitHub: `go run ./internal/scenarios/check` pushes the scenarios that start with `push` to a branch of their own, `scenarios-check`, lets GitHub run each, and says where a run ends otherwise than the table expects. A run that GitHub does not start (`startup_failure`) counts as a failure. It found, among others, that a job with `continue-on-error` has the result `success` in `needs`, that a local action needs `actions/checkout` on GitHub (ions has the folder already), and that the cache of another `path` is another cache.

On GitHub's macOS runner: `go run ./internal/scenarios/check -runs-on macos-latest` runs the jobs written for Ubuntu on `macos-latest` instead, and leaves out the scenarios that need Docker, which GitHub's runners of macOS do not have, and those with no job for Ubuntu. On 2026-12-21 the seventy-two such scenarios all ended on `macos-latest` as the table expects, so what they say holds for GitHub's macOS runner too. `SCENARIO_RUNS_ON=macos-latest` gives ions the same jobs, and on a Mac they all passed, `shells-python` with a `python` on the `PATH`, since that Mac had only `python3`. On a Mac ions runs a job for `macos-latest` as one for `ubuntu-latest` given with `--host-labels`: the label only says whether the job is for this machine, so the scenarios in CI on macOS run as they do with it. One run differed in time, not in kind: in `matrix-fail-fast` GitHub cancelled the two other jobs of the matrix, which were still running when the second failed, and on a Mac they had already ended with success. ions cancels a job of the matrix that is still running, as `TestFailFastCancelsRunning` checks.

On GitHub's Windows runner: `-runs-on windows-latest` also gives every workflow of a scenario `bash` as the default shell of `run`, as the copies for Windows above have it, since the scenarios are written for `bash`. On 2026-12-21 seventy of the seventy-two ended as the table expects, and two failed on GitHub, each at one step, which the table names (`windowsFails`):

- `path-handling`: a program in a folder added with `GITHUB_PATH` does not come before one of Git. GitHub's runner runs `bash` and `sh` of the `bin` folder of Git (`shell: C:\Program Files\Git\bin\bash.EXE`), which put `/ucrt64/bin`, `/usr/bin` and `~/bin` of Git before the `PATH` of the step, and Git has a `who`. ions runs the same ones. Started from Git Bash it finds the `bash` of `usr\bin` of Git first, which puts nothing before the `PATH`, and runs the one of `bin` next to it instead (`TestGitLauncher`);
- `shells-custom`: in `sh -c "test -f {0} && sh {0} one two"` the path of the script is one of Windows, whose backslashes `sh` takes as escapes.

CI runs the scenarios so on Windows with ions: `SCENARIO_RUNS_ON=windows-latest` runs also those that need the tools of Linux and macOS, with `bash`. Every job of every scenario ended as on GitHub, also when ions was started from Git Bash.

Not run on GitHub: the scenarios that start with another event than `push` (`pull_request`, `workflow_dispatch`, `workflow_call`), since a branch with new workflows cannot be dispatched; the recordings of `internal/fidelity` cover `workflow_dispatch`, `workflow_call`, `pull_request` and `pull_request_target` (the refs and the payload, from recorded pull requests).
