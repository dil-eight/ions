package event

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestJSONLines(t *testing.T) {
	var buf bytes.Buffer
	sink := JSONLines(&buf)
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	code := 0
	ms := int64(1500)
	sink(Event{Kind: RunStarted, Time: at, Schema: Schema, Workflow: "CI", Path: "ci.yml", Event: "push"})
	sink(Event{Kind: Log, Time: at, Job: "build", Key: "build[0]", Step: 1, Line: "a <b> & c"})
	sink(Event{Kind: StepFinished, Time: at, Job: "build", Key: "build[0]", Step: 1, Conclusion: Success, Outcome: Success, ExitCode: &code, DurationMS: &ms})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines = %q", lines)
	}
	want := []string{
		`{"kind":"run.started","time":"2026-12-06T10:00:00Z","schema":1,"workflow":"CI","path":"ci.yml","event":"push"}`,
		`{"kind":"log","time":"2026-12-06T10:00:00Z","job":"build","key":"build[0]","step":1,"line":"a <b> & c"}`,
		`{"kind":"step.finished","time":"2026-12-06T10:00:00Z","job":"build","key":"build[0]","step":1,"conclusion":"success","outcome":"success","exit_code":0,"duration_ms":1500}`,
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d:\n  %s\nwant\n  %s", i, lines[i], want[i])
		}
		var back Event
		if err := json.Unmarshal([]byte(lines[i]), &back); err != nil {
			t.Errorf("line %d does not read back: %v", i, err)
		}
	}
}

func TestText(t *testing.T) {
	var buf bytes.Buffer
	sink := Text(&buf)
	ms := int64(2300)
	short := int64(40)
	code := 1
	for _, e := range []Event{
		{Kind: RunStarted, Workflow: "CI", Event: "push"},
		{Kind: JobPlanned, Job: "build", Key: "build", Name: "build"},
		{Kind: JobPlanned, Job: "deploy", Key: "deploy", Name: "Deploy", Skipped: true, Reason: ReasonNotSupported,
			Unsupported: []Unsupported{{Feature: "uses", Line: 12, Reason: "Step 1 uses the action actions/checkout@v7, and ions runs only run steps yet."}}},
		{Kind: JobFinished, Job: "deploy", Key: "deploy", Name: "Deploy", Conclusion: NotSupported},
		{Kind: JobStarted, Job: "build", Key: "build", Name: "build"},
		{Kind: JobStarted, Job: "test", Key: "test[0]", Name: "test (linux)"},
		{Kind: StepStarted, Job: "build", Key: "build", Step: 1, Name: "Run make\nmore"},
		{Kind: Log, Job: "build", Key: "build", Step: 1, Line: "compiling"},
		{Kind: Log, Job: "build", Key: "build", Step: 1, Line: "hidden", Debug: true},
		{Kind: Annotation, Job: "build", Key: "build", Step: 1, Level: "error", Message: "broke", File: "a.go", StartLine: 3},
		{Kind: StepFinished, Job: "build", Key: "build", Step: 1, Conclusion: Failure, Outcome: Failure, ExitCode: &code, DurationMS: &short},
		{Kind: StepFinished, Job: "build", Key: "build", Step: 2, Name: "After", Conclusion: Skipped, Outcome: Skipped},
		{Kind: JobFinished, Job: "build", Key: "build", Name: "build", Conclusion: Failure, DurationMS: &ms},
		{Kind: JobFinished, Job: "test", Key: "test[1]", Name: "test (mac)", Conclusion: Cancelled, Reason: ReasonCancelled, Detail: "another job of its matrix failed"},
		{Kind: RunFinished, Conclusion: Failure, DurationMS: &ms},
		{Kind: Summary, Conclusion: Failure},
	} {
		sink(e)
	}
	want := `Run CI on push
[deploy] not run: not supported by ions
[deploy]   line 12: Step 1 uses the action actions/checkout@v7, and ions runs only run steps yet.
[build] started
[test[0]] started: test (linux)
[build] step 1: Run make
[build]   | compiling
[build]   error a.go:3: broke
[build] step 1: failure in 40ms
[build] step 2: After: skipped
[build] failure in 2.3s
[test[1]] cancelled: another job of its matrix failed
Run finished: failure in 2.3s
`
	if buf.String() != want {
		t.Errorf("text:\n%s\nwant:\n%s", buf.String(), want)
	}
}
