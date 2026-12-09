// Command record runs a scenario workflow on GitHub and writes down what it
// did there, for the test of package fidelity to compare ions with.
//
//	go run ./internal/fidelity/record -repo owner/name fidelity.yml
//
// It needs the gh command, signed in with access to the repository, and the
// workflow on the default branch.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dil-eight/ions/internal/fidelity"
)

func main() {
	repo := flag.String("repo", "dil-eight/ions", "the repository on GitHub")
	ref := flag.String("ref", "main", "the branch to run the workflow on")
	out := flag.String("out", "internal/fidelity/testdata", "the folder for the recording")
	runID := flag.String("run", "", "record this run instead of starting one")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: record [-repo owner/name] [-ref branch] [-run id] <workflow file name>")
		os.Exit(2)
	}
	workflow := flag.Arg(0)
	if err := record(*repo, *ref, workflow, *runID, *out); err != nil {
		fmt.Fprintln(os.Stderr, "record:", err)
		os.Exit(1)
	}
}

func gh(args ...string) (string, error) {
	cmd := exec.Command("gh", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	return string(out), err
}

func record(repo, ref, workflow, id, outDir string) error {
	if id == "" {
		started := time.Now().UTC().Add(-5 * time.Second)
		if _, err := gh("workflow", "run", workflow, "--repo", repo, "--ref", ref); err != nil {
			return err
		}
		var err error
		if id, err = findRun(repo, workflow, started); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "watching run", id)
		// A run that fails makes gh exit with an error; that is a result too.
		watch := exec.Command("gh", "run", "watch", id, "--repo", repo, "--interval", "5")
		watch.Stdout, watch.Stderr = os.Stderr, os.Stderr
		_ = watch.Run()
	}

	var run struct {
		Conclusion, URL, Status string
		Jobs                    []struct {
			DatabaseID int64
			Name       string
			Conclusion string
			Steps      []struct {
				Name       string
				Conclusion string
				Number     int
			}
		}
	}
	// GitHub tells the steps of a job some time after the job has finished,
	// and a job that succeeded has steps: wait for them, a few minutes.
	for try := 0; ; try++ {
		view, err := gh("run", "view", id, "--repo", repo, "--json", "jobs,conclusion,url,status")
		if err != nil {
			return err
		}
		run.Jobs = nil
		if err := json.Unmarshal([]byte(view), &run); err != nil {
			return err
		}
		if run.Status != "completed" {
			return fmt.Errorf("the run %s is %s, not completed", id, run.Status)
		}
		missing := ""
		for _, job := range run.Jobs {
			if job.Conclusion == "success" && len(job.Steps) == 0 {
				missing = job.Name
			}
		}
		if missing == "" {
			break
		}
		if try == 20 {
			return fmt.Errorf("GitHub does not tell the steps of the job %s", missing)
		}
		fmt.Fprintln(os.Stderr, "waiting for the steps of", missing)
		time.Sleep(15 * time.Second)
	}

	rec := fidelity.Recording{
		Workflow:   workflow,
		Run:        run.URL,
		Recorded:   time.Now().UTC().Format("2006-01-02"),
		Conclusion: run.Conclusion,
	}
	if repo != fidelity.Home {
		rec.Repository = repo
	}
	for _, job := range run.Jobs {
		j := fidelity.Job{Name: job.Name, Conclusion: job.Conclusion}
		sort.Slice(job.Steps, func(a, b int) bool { return job.Steps[a].Number < job.Steps[b].Number })
		for _, step := range job.Steps {
			if step.Name == "Set up job" || step.Name == "Complete job" {
				continue
			}
			j.Steps = append(j.Steps, fidelity.Step{Name: step.Name, Conclusion: step.Conclusion})
		}
		if len(job.Steps) > 0 {
			// The log of one job: every line is a time and the text.
			// The log holds colour codes, which gh prints only when told to.
			log, err := gh("api", "--allow-escape-sequences", fmt.Sprintf("repos/%s/actions/jobs/%d/logs", repo, job.DatabaseID))
			if err != nil {
				return fmt.Errorf("the log of the job %s: %v", job.Name, err)
			}
			for _, line := range strings.Split(log, "\n") {
				line = strings.TrimSuffix(strings.TrimPrefix(line, "\xef\xbb\xbf"), "\r")
				if _, text, ok := strings.Cut(line, " "); ok && strings.HasPrefix(text, fidelity.Marker) {
					j.Lines = append(j.Lines, strings.TrimPrefix(text, fidelity.Marker))
				}
			}
		}
		// The id of a job is the id of its check run, which has the
		// annotations.
		list, err := gh("api", "--paginate", fmt.Sprintf("repos/%s/check-runs/%d/annotations?per_page=100", repo, job.DatabaseID))
		if err != nil {
			return fmt.Errorf("the annotations of the job %s: %v", job.Name, err)
		}
		var annotations []struct {
			Path        string
			StartLine   int    `json:"start_line"`
			EndLine     int    `json:"end_line"`
			StartColumn *int   `json:"start_column"`
			EndColumn   *int   `json:"end_column"`
			Level       string `json:"annotation_level"`
			Title       string
			Message     string
		}
		if err := json.Unmarshal([]byte(list), &annotations); err != nil {
			return fmt.Errorf("the annotations of the job %s: %v", job.Name, err)
		}
		for _, a := range annotations {
			level := a.Level
			if level == "failure" {
				level = "error"
			}
			out := fidelity.Annotation{Level: level, Title: a.Title, Message: a.Message}
			if a.Path != ".github" {
				out.File, out.StartLine, out.EndLine = a.Path, a.StartLine, a.EndLine
				if a.StartColumn != nil {
					out.StartColumn = *a.StartColumn
				}
				if a.EndColumn != nil {
					out.EndColumn = *a.EndColumn
				}
			}
			j.Annotations = append(j.Annotations, out)
		}
		rec.Jobs = append(rec.Jobs, j)
	}
	rec.Annotations = true
	sort.SliceStable(rec.Jobs, func(a, b int) bool { return rec.Jobs[a].Name < rec.Jobs[b].Name })

	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(outDir, strings.TrimSuffix(workflow, filepath.Ext(workflow))+".json")
	fmt.Fprintln(os.Stderr, "writing", file)
	return os.WriteFile(file, append(data, '\n'), 0o644)
}

// findRun waits for the run that was just started to show up.
func findRun(repo, workflow string, since time.Time) (string, error) {
	for attempt := 0; attempt < 30; attempt++ {
		time.Sleep(2 * time.Second)
		list, err := gh("run", "list", "--repo", repo, "--workflow", workflow, "--event", "workflow_dispatch",
			"--limit", "5", "--json", "databaseId,createdAt")
		if err != nil {
			return "", err
		}
		var runs []struct {
			DatabaseID int64
			CreatedAt  time.Time
		}
		if err := json.Unmarshal([]byte(list), &runs); err != nil {
			return "", err
		}
		for _, run := range runs {
			if run.CreatedAt.After(since) {
				return fmt.Sprint(run.DatabaseID), nil
			}
		}
	}
	return "", fmt.Errorf("the run of %s did not show up", workflow)
}
