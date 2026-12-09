# ions-fidelity

What the private repository `dil-eight/ions-fidelity` holds: the scenarios of
ions that cannot run in the public repository `dil-eight/ions`. GitHub blocks
`pull_request_target` in a public repository unless an Actions policy allows
it, and does not in a private one.

The folder is the whole repository. To bring it there, copy it into a clone
of `dil-eight/ions-fidelity` and push to `main`. A recording made there names
the repository (`"repository"` in `internal/fidelity/testdata`), and the test
runs the workflow from this folder.
