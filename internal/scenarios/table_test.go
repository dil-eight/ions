package scenarios

// scenarios are the folders of testdata, in the order of what they check.
var scenarios = []scenario{
	// Shells and what a step sees
	{dir: "shells-default", needs: []string{needUnix}},
	{dir: "shells-bash", needs: []string{needUnix}},
	{dir: "shells-sh", needs: []string{needUnix}},
	{dir: "shells-python", needs: []string{needPython}},
	// On Windows {0} is a path with backslashes, which sh -c takes as escapes.
	{dir: "shells-custom", needs: []string{needUnix}, windowsFails: "quotes keep an argument together"},
	{dir: "shells-pwsh", needs: []string{needPwsh}},
	{dir: "defaults-run", needs: []string{needUnix}},
	{dir: "working-directory", needs: []string{needUnix}},
	{dir: "env-and-path", needs: []string{needUnix}},
	{dir: "env-file-per-step", needs: []string{needUnix}},
	{dir: "env-context-from-file", needs: []string{needUnix}},
	{dir: "expressions-in-env", needs: []string{needUnix}},
	// On Windows $RUNNER_TEMP is a path of Windows, and command -v gives one
	// of bash.
	{dir: "path-handling", needs: []string{needUnix}, windowsFails: `Run test "$(who)" = one`},
	{dir: "workflow-commands", needs: []string{needUnix}},
	{dir: "workflow-commands-old", needs: []string{needUnix}},
	{dir: "step-summary", needs: []string{needUnix}},
	{dir: "mask-values", needs: []string{needUnix}, secrets: map[string]string{"GITHUB_TOKEN": "mysecret"}, hidden: []string{"topsecretvalue", "mysecret", "bXlzZWNyZXQ="}},
	{dir: "secrets", needs: []string{needUnix}, secrets: map[string]string{"GITHUB_TOKEN": "mysecret"}},
	{dir: "github-context", needs: []string{needUnix}},
	{dir: "pull-request", event: "pull_request", needs: []string{needUnix}},
	{dir: "event-payload", needs: []string{needUnix}},
	{dir: "runs-on"},

	// Status, needs and outputs
	{dir: "steps-outcome-conclusion", needs: []string{needUnix}},
	{dir: "job-status-functions", needs: []string{needUnix}, fails: true},
	{dir: "if-expressions", needs: []string{needUnix}},
	{dir: "needs-context", needs: []string{needUnix}},
	{dir: "needs-failed-skips", needs: []string{needUnix}, fails: true},
	{dir: "outputs", needs: []string{needUnix}},
	{dir: "timeout-and-continue", needs: []string{needUnix}},

	// Matrices
	{dir: "matrix", needs: []string{needUnix}},
	{dir: "matrix-include-exclude", needs: []string{needUnix}},
	{dir: "matrix-fail-fast", needs: []string{needUnix}, fails: true},
	{dir: "matrix-continue", needs: []string{needUnix}},
	{dir: "matrix-expression", needs: []string{needUnix}},
	{dir: "matrix-insert", needs: []string{needUnix}},
	{dir: "strategy-contexts", needs: []string{needUnix}},

	// Failures
	{dir: "fail", needs: []string{needUnix}, fails: true},
	{dir: "fail-skips-the-rest", needs: []string{needUnix}, fails: true},
	{dir: "action-not-found", fails: true},
	{dir: "invalid-composite", fails: true},

	// Actions of the repository
	{dir: "action-js", needs: []string{needUnix}, files: map[string]string{"post-ran": "yes\n"}},
	{dir: "action-pre-post-order", needs: []string{needUnix}, files: map[string]string{"order": "main one\nmain two\npost two\npost one\n"}},
	{dir: "action-composite", needs: []string{needUnix}},
	{dir: "action-composite-fails", needs: []string{needUnix}, fails: true},
	{dir: "action-composite-outputs-on-failure", needs: []string{needUnix}},
	{dir: "action-composite-inputs", needs: []string{needUnix}},
	{dir: "action-composite-nested", needs: []string{needUnix}},
	{dir: "action-composite-env", needs: []string{needUnix}},
	{dir: "action-docker", needs: []string{needUnix, needDocker}},
	{dir: "action-docker-only-dockerfile", needs: []string{needDocker}},
	{dir: "docker-step", needs: []string{needDocker}},
	{dir: "docker-env-and-workspace", needs: []string{needUnix, needDocker}},

	// Actions of other repositories
	{dir: "checkout", needs: []string{needUnix}},
	{dir: "action-remote-js", needs: []string{needNetwork}},
	{dir: "action-remote-docker", needs: []string{needNetwork, needDocker}},
	{dir: "action-remote-composite", needs: []string{needNetwork, needUnix}},
	{dir: "action-remote-setup", needs: []string{needNetwork, needUnix}},
	{dir: "action-remote-composite-pre", needs: []string{needNetwork, needUnix}},
	{dir: "action-remote-missing", needs: []string{needNetwork}, fails: true},
	{dir: "artifacts-and-cache", needs: []string{needNetwork, needUnix}},

	// Workflows that call and are called
	{dir: "workflow-call", needs: []string{needUnix}},
	{dir: "workflow-call-notation"},
	{dir: "workflow-call-matrix-needs", needs: []string{needUnix}},
	{dir: "workflow-call-missing-secret", fails: true},
	{dir: "permissions"},
	{dir: "permissions-call-more", fails: true},
	{dir: "permissions-call-unlisted", fails: true},
	{dir: "permissions-call-top", fails: true},
	{dir: "permissions-call-read-all", fails: true},
	{dir: "permissions-call-through", fails: true},
	{dir: "workflow-call-undeclared-secret", fails: true},
	{dir: "workflow-call-event", event: "workflow_call", needs: []string{needUnix}, inputs: map[string]string{"who": "tester"}},
	{dir: "workflow-dispatch", event: "workflow_dispatch", needs: []string{needUnix}},
	{dir: "workflow-dispatch-no-inputs", event: "workflow_dispatch", needs: []string{needUnix}},
	{dir: "workflow-dispatch-scalar", event: "workflow_dispatch", needs: []string{needUnix}},

	// Containers and services
	{dir: "job-container", needs: []string{needDocker}},
	{dir: "job-container-user", needs: []string{needDocker}},
	{dir: "job-container-options", needs: []string{needDocker}},
	{dir: "job-container-volumes", needs: []string{needDocker}},
	{dir: "job-container-steps-actions", needs: []string{needDocker, needNetwork}},
	{dir: "job-container-alpine", needs: []string{needDocker, needNetwork}},
	{dir: "job-container-bad-credentials", needs: []string{needDocker}, fails: true},
	{dir: "job-container-bad-image", needs: []string{needDocker}, fails: true},
	{dir: "services", needs: []string{needDocker, needUnix}},
	{dir: "services-talk", needs: []string{needDocker}},
	{dir: "services-empty-image", needs: []string{needUnix}},
	{dir: "services-unhealthy", needs: []string{needDocker}, fails: true},

	{dir: "post-runs-after-failure", needs: []string{needUnix}, fails: true, files: map[string]string{"post-ran": "yes\n"}},
	{dir: "post-failure", needs: []string{needUnix}, fails: true},
	{dir: "post-if", needs: []string{needUnix}, files: map[string]string{"on-success": "yes\n", "always": "yes\n"}, absent: []string{"on-failure"}},
	{dir: "env-file-values", needs: []string{needUnix}},
	{dir: "composite-inputs-env", needs: []string{needUnix}},
	{dir: "docker-action-image-path", needs: []string{needUnix, needDocker}},
	{dir: "docker-action-registry-image", needs: []string{needUnix, needDocker}},
	{dir: "docker-action-in-composite", needs: []string{needUnix, needDocker}},
	{dir: "services-host-network", needs: []string{needDocker}, fails: true},
	{dir: "services-health-check", needs: []string{needDocker, needUnix}},
	{dir: "remote-ref-missing", needs: []string{needNetwork}, fails: true},
	{dir: "windows-cmd-files", needs: []string{needWindows}},
	{dir: "windows-powershell", needs: []string{needWindows}},

	// Windows
	{dir: "windows-default-shell", needs: []string{needWindows}},
	{dir: "windows-env-and-path", needs: []string{needWindows}},
}
