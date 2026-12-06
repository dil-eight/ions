# ions and GitHub

ions is built to do what GitHub does with a workflow file. This page says how that is checked, what has been checked, and where ions is known to differ. What is not on the "checked" list is implemented from GitHub's documentation and the source of its runner, and has not been compared with a real run.

## How it is checked

Two workflows in this repository hold scenarios made of `run` steps:

- [`.github/workflows/fidelity.yml`](../.github/workflows/fidelity.yml), which succeeds;
- [`.github/workflows/fidelity-failing.yml`](../.github/workflows/fidelity-failing.yml), in which jobs fail and time out, so its runs are red on purpose.

`go run ./internal/fidelity/record <file name>` starts one of them on GitHub with `workflow_dispatch`, waits for it, and writes to `internal/fidelity/testdata` what GitHub reported: the name and conclusion of every job, the name and conclusion of every step, and the lines of output that start with `=> `. The test `TestAgainstGitHub` then runs the same file with ions and compares all of it. The test runs in CI on Linux and macOS.

The recordings in the repository are of these runs:

- `fidelity.yml`: <https://github.com/dil-eight/ions/actions/runs/47713764238>
- `fidelity-failing.yml`: <https://github.com/dil-eight/ions/actions/runs/47714279988>

A recording is a fact about GitHub on the day it was made. Record again to see whether GitHub has changed.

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

## Known differences

- **Only `run` steps.** A job with a `uses` step, a reusable workflow, a `container` or `services` is not run. ions reports it as `not_supported` with the line and the reason, and the jobs behind it are not run either. The run then concludes `incomplete`, never `success`.
- **This machine is the runner.** A job runs when its `runs-on` fits the machine: `self-hosted`, the operating system and architecture, and the `ubuntu-*`, `macos-*` or `windows-*` labels of the same family. `--host-labels` adds labels. What is installed on a GitHub-hosted runner is not installed for you.
- **The workspace is your folder.** There is no fresh checkout: steps run in the folder given with `--workspace` and change it. On GitHub a job without a checkout step starts in an empty folder.
- **Jobs share one machine.** They run one at a time unless `--parallel` is given, and they see each other's files. On GitHub every job has its own machine.
- **`timeout-minutes` with a part of a minute.** ions takes `0.5` as thirty seconds. GitHub took no notice of `0.05`: the script ran for its whole two minutes. What GitHub does with other fractions has not been checked.
- **Keys of `env` without case.** Two env keys that differ only in case are one key in ions. On GitHub's Linux and macOS runners they are two.
- **`github` values.** The repository, ref and sha come from git in the workspace, and can be set with `--github`. `github.actor` is `ions` unless given. `run_id`, `run_number` and `run_attempt` are `1`. `github.token` and `secrets.GITHUB_TOKEN` are empty unless a secret of that name is given.
- **`job.check_run_id`** is not there: it is the id of the job in GitHub's API.
- **`runner` values.** `runner.name` is `ions`, `runner.environment` is `self-hosted`, and `runner.os` and `runner.arch` are those of this machine.
- **`permissions`, `concurrency` and `environment`** are read and not acted on. Nothing waits for another run or for an approval.
- **Secrets** are only those given with `--secret` and `--secrets-file`. They are masked in the output, as on GitHub.
- **Logs.** ions reports the output of the scripts. GitHub's log also has its own lines: the set-up of the job, the script and env of every step, the clean-up.

## Not checked yet

- Windows as the machine ions runs on. It builds for Windows, and nothing more is known.
- `pwsh`, `python` and custom shells against GitHub; `working-directory`; `defaults.run`.
- `max-parallel` above 1. With `max-parallel: 1` the jobs of a matrix ran in the order of their combinations, on GitHub and in ions.
- Cancelling a run from outside while it runs, compared with cancelling one on GitHub.
- Events other than `workflow_dispatch`: the `github.event` payload is what is given with `--event-file`, and ions does not make one up.
- `hashFiles` on a file system that ignores case, and with `--follow-symbolic-links`.
- Expressions in `runs-on`, `strategy`, `timeout-minutes` and `continue-on-error`.
- Annotations (`::error::`, `::warning::`, `::notice::`) and `GITHUB_STEP_SUMMARY` against what GitHub stores.
