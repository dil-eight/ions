// Command check runs the scenarios of internal/scenarios on GitHub and
// compares how each ends with what the table in table_test.go expects of
// ions. It is how the claims the scenarios make are held to GitHub.
//
//	go run ./internal/scenarios/check [name ...]
//
// It needs the gh command, logged in, and a push to this repository: the
// scenarios go to a branch of their own, scenarios-check, that holds nothing
// else, so no other workflow starts. A run that GitHub does not start (startup_failure) counts as a failure. Only scenarios that start with push and
// need nothing the run on GitHub does not have are run.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const branch = "scenarios-check"

// skipped are the scenarios that rely on what the test gives and a run on
// GitHub does not: the values of the github context, secrets, a payload.
var skipped = map[string]bool{"github-context": true, "secrets": true, "event-payload": true, "runs-on": true, "matrix-expression": true}

type run struct {
	Path       string `json:"path"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	ID         int64  `json:"id"`
}

func main() {
	if err := check(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "check:", err)
		os.Exit(1)
	}
}

func check(only []string) error {
	fails, err := expectations("internal/scenarios/table_test.go")
	if err != nil {
		return err
	}
	remote, err := out("", "git", "remote", "get-url", "origin")
	if err != nil {
		return err
	}
	repo := regexp.MustCompile(`github\.com[:/](.+?)(\.git)?$`).FindStringSubmatch(strings.TrimSpace(remote))
	if repo == nil {
		return fmt.Errorf("cannot tell the repository from %s", remote)
	}

	tmp, err := os.MkdirTemp("", "scenarios-check")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, c := range [][]string{{"init", "-q"}, {"checkout", "-q", "-b", branch}, {"remote", "add", "origin", strings.TrimSpace(remote)}} {
		if _, err := out(tmp, "git", c...); err != nil {
			return err
		}
	}

	var chosen []string
	entries, _ := os.ReadDir("internal/scenarios/testdata")
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || len(only) > 0 && !contains(only, name) || skipped[name] {
			continue
		}
		main, err := os.ReadFile(filepath.Join("internal/scenarios/testdata", name, "main.yml"))
		if err != nil || !regexp.MustCompile(`(?m)^on: push\s*$`).Match(main) {
			continue
		}
		if err := copyScenario(name, tmp); err != nil {
			return err
		}
		chosen = append(chosen, name)
	}
	if len(chosen) == 0 {
		return fmt.Errorf("no scenario to run")
	}
	for _, c := range [][]string{{"add", "-A"}, {"-c", "user.name=ions", "-c", "user.email=ions@example.invalid", "commit", "-q", "-m", "scenarios"}} {
		if _, err := out(tmp, "git", c...); err != nil {
			return err
		}
	}
	sha, _ := out(tmp, "git", "rev-parse", "HEAD")
	sha = strings.TrimSpace(sha)
	if _, err := out(tmp, "git", "push", "-q", "--force", "origin", branch); err != nil {
		return err
	}
	fmt.Printf("%d scenarios pushed as %s, waiting\n", len(chosen), sha[:7])

	var runs []run
	for start := time.Now(); time.Since(start) < 25*time.Minute; time.Sleep(20 * time.Second) {
		data, err := out("", "gh", "api", fmt.Sprintf("repos/%s/actions/runs?head_sha=%s&per_page=100", repo[1], sha), "--jq", "[.workflow_runs[]|{path,status,conclusion,id}]")
		if err != nil {
			return err
		}
		runs = nil
		if err := json.Unmarshal([]byte(data), &runs); err != nil {
			return err
		}
		done := 0
		for _, r := range runs {
			if r.Status == "completed" {
				done++
			}
		}
		if len(runs) >= len(chosen) && done == len(runs) {
			break
		}
	}

	byName := map[string]run{}
	for _, r := range runs {
		byName[strings.TrimSuffix(filepath.Base(r.Path), ".yml")] = r
	}
	sort.Strings(chosen)
	differ := 0
	for _, name := range chosen {
		r, ok := byName["scn-"+name]
		want := "success"
		if fails[name] {
			want = "failure"
		}
		switch {
		case !ok:
			fmt.Printf("?  %-40s no run on GitHub\n", name)
			differ++
		case r.Conclusion == "startup_failure" && want == "failure":
			// GitHub did not start the run: ions fails the job.
			fmt.Printf("=  %-40s startup_failure\n", name)
		case r.Conclusion != want:
			fmt.Printf("!  %-40s GitHub: %s, expected %s  https://github.com/%s/actions/runs/%d\n", name, r.Conclusion, want, repo[1], r.ID)
			differ++
		default:
			fmt.Printf("=  %-40s %s\n", name, r.Conclusion)
		}
	}
	if differ > 0 {
		return fmt.Errorf("%d scenarios end on GitHub otherwise than expected", differ)
	}
	return nil
}

// copyScenario puts a scenario in the layout of a repository: its files get
// the name of the scenario as a prefix, so that scenarios do not meet.
func copyScenario(name, tmp string) error {
	root := filepath.Join("internal/scenarios/testdata", name)
	rewrite := func(s string) string {
		s = strings.ReplaceAll(s, "./.github/actions/", "./.github/actions/"+name+"--")
		return strings.ReplaceAll(s, "./.github/workflows/", "./.github/workflows/"+name+"--")
	}
	return filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		var target string
		switch {
		case rel == "main.yml":
			target = ".github/workflows/scn-" + name + ".yml"
		case strings.HasPrefix(rel, ".github/actions/"):
			target = ".github/actions/" + name + "--" + strings.TrimPrefix(rel, ".github/actions/")
		case strings.HasPrefix(rel, ".github/workflows/"):
			target = ".github/workflows/" + name + "--" + strings.TrimPrefix(rel, ".github/workflows/")
		default:
			return nil // event.json and the like: not for a push
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.HasSuffix(rel, ".yml") {
			data = []byte(rewrite(string(data)))
		}
		dst := filepath.Join(tmp, filepath.FromSlash(target))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, data, info.Mode())
	})
}

// expectations reads which scenarios must fail from the table.
func expectations(file string) (map[string]bool, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	fails := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\s*\{dir: "([^"]+)".*\bfails: true`).FindAllStringSubmatch(string(data), -1) {
		fails[m[1]] = true
	}
	return fails, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func out(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	b, err := cmd.CombinedOutput()
	if err != nil {
		return string(b), fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, b)
	}
	return string(b), nil
}
