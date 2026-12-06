# ions

A local runner for GitHub Actions workflows, written in Go.

> **Status: design stage.** Nothing runs yet. [docs/design.md](docs/design.md) says what the first milestone will do and what it will not.

ions runs a workflow file on your own machine and tells you, as structured events, what it started, what it skipped and why, and how each step ended. It is built to repeat what GitHub does rather than approximate it, and to be read by people and by AI agents alike.

It is the engine behind the local runs of [Runnir](https://github.com/dil-eight/runnir), a macOS app for GitHub Actions, and is meant to be useful without it: a single static binary, no Docker needed for the first milestone.

## Goals

- **Repeat GitHub closely.** Expressions, contexts, matrices, `needs`, `if` and file commands behave as on GitHub. Where they cannot, the difference is written down, not hidden.
- **A contract for agents.** `ions run --events json` writes versioned JSON lines: what was planned, what ran, what was skipped and why. No log scraping.
- **Own the engine.** A small, tested Go codebase with no `cgo` and no dependency on another runner's internals.

## Not a goal

- Replacing GitHub as the place where workflows really run.
- Running every action on day one. The first milestone runs `run` steps on the host; `uses:` actions, containers and services come later.

## License

Apache-2.0, see [LICENSE](LICENSE).
