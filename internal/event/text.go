package event

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Text gives a sink that writes the events for a person to read: a line for
// every job and step, and the output of the steps under them. Every line
// starts with the key of its job in brackets.
func Text(w io.Writer) Sink {
	var mu sync.Mutex
	// said holds the jobs whose end was told when they were planned.
	said := map[string]bool{}
	return func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case e.Kind == JobPlanned && e.Skipped:
			said[e.Key] = true
		case e.Kind == JobFinished && said[e.Key]:
			return
		}
		for _, line := range textLines(e) {
			fmt.Fprintln(w, line)
		}
	}
}

// PlanText gives a sink for a plan: as Text, and with a line for every job
// that would run.
func PlanText(w io.Writer) Sink {
	text := Text(w)
	return func(e Event) {
		if e.Kind != JobPlanned || e.Skipped {
			text(e)
			return
		}
		line := fmt.Sprintf("[%s] would run", e.Key)
		if len(e.RunsOn) > 0 {
			line += " on " + strings.Join(e.RunsOn, ", ")
		}
		if e.Image != "" {
			line += " in " + e.Image
		}
		if len(e.Needs) > 0 {
			line += " after " + strings.Join(e.Needs, ", ")
		}
		if e.Name != e.Key {
			line += ": " + e.Name
		}
		fmt.Fprintln(w, line)
	}
}

func textLines(e Event) []string {
	switch e.Kind {
	case RunStarted:
		name := e.Workflow
		if name == "" {
			name = e.Path
		}
		if e.Artifacts != "" {
			return []string{fmt.Sprintf("Run %s on %s", name, e.Event), fmt.Sprintf("Run %s: its artifacts are kept in %s", e.RunID, e.Artifacts)}
		}
		return []string{fmt.Sprintf("Run %s on %s", name, e.Event)}
	case RunNotStarted:
		name := e.Workflow
		if name == "" {
			name = e.Path
		}
		return []string{fmt.Sprintf("%s is not started: %s", name, e.Detail)}
	case JobPlanned:
		if !e.Skipped {
			return nil
		}
		line := fmt.Sprintf("[%s] not run: %s", e.Key, reasonText(e.Reason))
		if e.Detail != "" {
			line += ": " + e.Detail
		}
		lines := []string{line}
		for _, u := range e.Unsupported {
			lines = append(lines, fmt.Sprintf("[%s]   line %d: %s", e.Key, u.Line, u.Reason))
		}
		return lines
	case JobStarted:
		if e.Name != e.Key {
			return []string{fmt.Sprintf("[%s] started: %s", e.Key, e.Name)}
		}
		return []string{fmt.Sprintf("[%s] started", e.Key)}
	case JobFinished:
		if e.DurationMS == nil {
			// It never started: stopped between being planned and its turn.
			line := fmt.Sprintf("[%s] %s", e.Key, e.Conclusion)
			if e.Detail != "" {
				line += ": " + e.Detail
			}
			return []string{line}
		}
		if e.AllowedFailure {
			return []string{fmt.Sprintf("[%s] %s, which it is allowed to, in %s", e.Key, e.Conclusion, duration(e.DurationMS))}
		}
		return []string{fmt.Sprintf("[%s] %s in %s", e.Key, e.Conclusion, duration(e.DurationMS))}
	case StepStarted:
		return []string{fmt.Sprintf("[%s] step %d: %s", e.Key, e.Step, firstLine(e.Name))}
	case StepFinished:
		switch {
		case e.Conclusion == Skipped:
			return []string{fmt.Sprintf("[%s] step %d: %s: skipped", e.Key, e.Step, firstLine(e.Name))}
		case e.Outcome != e.Conclusion:
			return []string{fmt.Sprintf("[%s] step %d: %s, counted as %s, in %s", e.Key, e.Step, e.Outcome, e.Conclusion, duration(e.DurationMS))}
		}
		return []string{fmt.Sprintf("[%s] step %d: %s in %s", e.Key, e.Step, e.Conclusion, duration(e.DurationMS))}
	case Log:
		switch {
		case e.Debug:
			return nil
		case e.Group == "start":
			return []string{fmt.Sprintf("[%s]   > %s", e.Key, e.Line)}
		case e.Group == "end":
			return nil
		}
		return []string{fmt.Sprintf("[%s]   | %s", e.Key, e.Line)}
	case Annotation:
		where := ""
		if e.File != "" {
			where = " " + e.File
			if e.StartLine > 0 {
				where += fmt.Sprintf(":%d", e.StartLine)
			}
		}
		prefix := "ions"
		if e.Key != "" {
			prefix = e.Key
		}
		return []string{fmt.Sprintf("[%s]   %s%s: %s", prefix, e.Level, where, strings.ReplaceAll(e.Message, "\n", " "))}
	case RunFinished:
		return []string{fmt.Sprintf("Run finished: %s in %s", e.Conclusion, duration(e.DurationMS))}
	}
	return nil
}

func reasonText(reason string) string {
	switch reason {
	case ReasonCondition:
		return "its condition is false"
	case ReasonNeeds:
		return "a job it needs did not succeed"
	case ReasonNotSupported:
		return "not supported by ions"
	case ReasonRunner:
		return "it asks for another machine"
	case ReasonCancelled:
		return "cancelled"
	case ReasonInvalid:
		return "it could not be worked out"
	case ReasonDeferred:
		return "decided when the jobs it needs have run"
	}
	return reason
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func duration(ms *int64) string {
	if ms == nil {
		return "0s"
	}
	d := time.Duration(*ms) * time.Millisecond
	if d < time.Second {
		return d.String()
	}
	return d.Round(100 * time.Millisecond).String()
}
