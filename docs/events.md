# Events

`ions run --events json` and `ions plan --events json` write one JSON object per line to standard output. This stream is the contract of ions: a program or an agent that reads it never has to parse log text.

The version of the stream is `schema` in the first event, `run.started`. It is `1`. It changes when a field that exists changes its meaning or goes away. New fields and new kinds of event do not change it, so a reader ignores what it does not know.

Every event has `kind` and `time` (RFC 3339, UTC). A field that is empty, zero or false is left out, unless the tables below say "always".

## Order

```
run.started
job.planned        one for every job, and every job of a matrix, as soon as it can be worked out
job.started
  step.started
    log, annotation
  step.finished
job.finished       also for a job that was not run
run.finished
summary            the whole run again, in one object
```

When the event does not start the workflow, as its `on` key has it, the stream is one event, `run.not_started`, and nothing is run: on GitHub there is no run then. `--always` runs the workflow all the same.

A job that waits for other jobs is planned when they have finished, because its condition and its matrix may read their results. So `job.planned` events also come in the middle of a run. Jobs run one at a time unless `--parallel` is given; then events of different jobs mix, and `key` tells them apart.

`ions plan` writes `run.started` and the `job.planned` events, and runs nothing. The jobs of a workflow that a job calls are planned too, and come after the job that calls them. A job whose condition or matrix reads the results of other jobs cannot be worked out ahead of a run; a plan reports it as skipped with the reason `deferred`.

## Jobs, keys and names

- `job` is the id of the job in the workflow file.
- `key` tells the jobs of a matrix apart: `build` for a job without a matrix, `build[0]`, `build[1]` for the combinations of one, in the order GitHub makes them.
- `name` is the name GitHub shows: `build (1.26)`, or the `name` of the job with its expressions worked out.

A job that calls a reusable workflow (`uses:` on the job) has events of its own, and so do the jobs of the workflow it calls: their `job`, `key` and `name` start with the calling job, as `deploy/build`, `deploy[0]/build[1]` and `deploy / build (1.26)`; GitHub shows the name `deploy / build (1.26)`, and does not show the job that calls. `needs` of a called job holds ids with the same start. The summary lists the called jobs right after the job that calls them.

## Kinds

### run.not_started

| Field | |
| --- | --- |
| `schema` | The version of the stream. Always. |
| `workflow`, `path`, `event` | As in `run.started`. |
| `detail` | Why the event does not start the workflow: the event is not one of `on`, or a filter of it leaves out the branch, the tag, the type or the files. Always. |

### run.started

| Field | |
| --- | --- |
| `schema` | The version of the stream. Always. |
| `workflow` | The `name` of the workflow, or its path when it has none. |
| `path` | The workflow file, as given. |
| `event` | The event the run is for: `push`, `workflow_dispatch`, ... |
| `run_id` | `github.run_id`: `1`, the id given with `--github run_id=`, or with `--artifacts` the next number that is free in that folder. |
| `artifacts` | With `--artifacts`, the folder that keeps the artifacts of this run. |

### job.planned

| Field | |
| --- | --- |
| `job`, `key`, `name` | See above. |
| `matrix` | The matrix context of this job, for a job with a matrix. |
| `runs_on` | The labels of `runs-on`. |
| `image` | For a job without a container of its own whose `runs-on` has a label given with `--platform`: the image it runs in. |
| `needs` | The ids of the jobs it waits for. |
| `skipped` | `true` when the job will not run. Then `reason` says why. |
| `reason` | `condition`: its `if` is false. `needs`: a job it needs did not succeed or was not run. `not_supported`: it asks for something ions does not do. `runner`: `runs-on` asks for another machine. `invalid`: the job could not be worked out, for example its matrix is wrong. `concurrency`: the job is in the concurrency group of its own workflow. `deferred`: in a plan only, the job depends on results a plan does not have. |
| `detail` | A sentence for a person: which job, which label. |
| `unsupported` | A list of `{feature, line, reason}` for what a job asks for that ions does not do. There is nothing at present that a job can ask for and ions does not do, so the list is empty; a job for another machine, or without Docker, is `not_supported` with `reason` and `detail` instead. |

### job.started

`job`, `key`, `name`, and `environment` for a job that names one: the name as the job gives it.

### job.finished

Written for every planned job, also one that was not run.

| Field | |
| --- | --- |
| `job`, `key`, `name` | |
| `conclusion` | `success`, `failure`, `cancelled`, `skipped`, or `not_supported` for a job ions could not run. Always. |
| `allowed_failure` | `true` for a job that failed with `continue-on-error`. Its conclusion is `failure`, as GitHub shows it, but the run and the jobs that need it go on as after a success. |
| `reason`, `detail` | For a job that was not run, as in `job.planned`; also `cancelled` with a detail for a job that was stopped before it started. `concurrency` is for a job that lost its place in a concurrency group before it started, or that is in the group of its own workflow. |
| `outputs` | The outputs of the job. An output without a value, or one that holds a secret, is left out. |
| `duration_ms` | For a job that ran. |
| `environment_url` | The `url` of the `environment` of the job, for a job that ran and gives one. Left out when it cannot be worked out or holds a secret. |

### step.started

`job`, `key`, `step` (counts from 1), `step_id` (the `id` of the step, if it has one), `name` (as GitHub shows it: the `name`, or `Run ` and the first line of the script, or `Run ` and the action).

A step that uses an action with a `pre` or `post` has steps for them too, named `Pre Run <action>` and `Post Run <action>`, and an action that runs in a container has a step before the first step: `Pull <image>` for an image from a registry, `Build <action>` for an action from GitHub with a Dockerfile. A job with `container:` or `services:` has the steps `Initialize containers`, before the first, and `Stop containers`, after the last. They are numbered after the steps of the job, and their events come in the order they run. The steps of a composite action are not steps of their own: their output is told as part of the step that uses the action, and what they report as a problem has that step's number.

### step.finished

| Field | |
| --- | --- |
| `job`, `key`, `step`, `step_id`, `name` | |
| `conclusion` | `success`, `failure`, `cancelled` or `skipped`. With `continue-on-error` a failed step concludes as `success`. Always. |
| `outcome` | The result before `continue-on-error`. Always. |
| `exit_code` | The exit code of the script, when it ran to an end. |
| `outputs` | What the step wrote to `GITHUB_OUTPUT`. |
| `step_summary` | What the step wrote to `GITHUB_STEP_SUMMARY`, with the masked values hidden; for a step that uses a composite action, then what the steps of the action wrote. Empty when it was larger than 1048576 bytes: the step then has an error annotation, as on GitHub. |
| `duration_ms` | |

### log

One line of output of a step. Standard output and standard error are one stream, in the order the step wrote them.

| Field | |
| --- | --- |
| `job`, `key`, `step` | |
| `line` | The line, with secrets and masked values replaced by `***`. |
| `masked` | `true` when something was replaced. |
| `debug` | `true` for a `::debug::` line. |
| `group` | `start` for the line that opens a group, whose title is `line`; `end` for the one that closes it. |

Workflow commands (`::error::`, `::add-mask::`, ...) are not log lines. They become annotations or change what follows.

### annotation

An `::error::`, `::warning::` or `::notice::` of a step, or a message of ions about a step or job, such as the exit code of a failed script.

| Field | |
| --- | --- |
| `job`, `key`, `step` | `step` is left out for a message about the job, and `job` and `key` too for a message about the run. |
| `level` | `error`, `warning` or `notice`. |
| `message` | |
| `title`, `file`, `start_line`, `end_line`, `start_column`, `end_column` | As given to the command. |

### run.finished

| Field | |
| --- | --- |
| `conclusion` | `success`; `failure` when a job failed and was not allowed to; `cancelled` when the run was stopped; `incomplete` when nothing failed but some jobs were not supported. Always. |
| `duration_ms` | |

### summary

The last line: the conclusion of the run and `jobs`, a list with for every job `job`, `key`, `name`, `matrix`, `conclusion`, `allowed_failure`, `reason`, `detail`, `outputs`, `duration_ms` and `steps`; a step has `step`, `step_id`, `name`, `conclusion`, `outcome`, `exit_code` and `duration_ms`. A reader that only wants the result reads this line and nothing else.

## Exit codes

| Code | |
| --- | --- |
| 0 | The run concluded `success`. |
| 1 | `failure`. |
| 2 | Wrong arguments, or a workflow file that is not valid. Nothing was run. |
| 3 | `incomplete`: nothing failed, but some jobs were not supported. |
| 4 | Not started: the event does not start the workflow. Nothing was run. `ions plan` gives 0 for it. |
| 130 | `cancelled`. |

## Text

Without `--events json` the same events are written as text, one line each, every line starting with the key of its job in brackets. The text is for people and may change; programs read the JSON.
