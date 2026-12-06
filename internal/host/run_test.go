package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func found(string) (string, error)   { return "/bin/x", nil }
func missing(string) (string, error) { return "", errors.New("not found") }

func TestResolveShell(t *testing.T) {
	cases := []struct {
		name      string
		command   string
		extension string
	}{
		{"", "bash -e {0}", ".sh"},
		{"bash", "bash --noprofile --norc -eo pipefail {0}", ".sh"},
		{"sh", "sh -e {0}", ".sh"},
		{"pwsh", "pwsh -command . '{0}'", ".ps1"},
		{"python", "python {0}", ".py"},
		{"perl {0}", "perl {0}", ""},
		{"bash -x  {0}", "bash -x {0}", ".sh"},
	}
	for _, c := range cases {
		s, err := resolveShell(c.name, "linux", found)
		if err != nil {
			t.Errorf("%q: %v", c.name, err)
			continue
		}
		if s.String() != c.command || s.Extension != c.extension || s.Name != c.name {
			t.Errorf("%q: %q with %q, want %q with %q", c.name, s.String(), s.Extension, c.command, c.extension)
		}
	}

	pwsh, _ := resolveShell("pwsh", "linux", found)
	program, args := pwsh.Command("/tmp/a b.ps1")
	if program != "pwsh" || !reflect.DeepEqual(args, []string{"-command", ". '/tmp/a b.ps1'"}) {
		t.Errorf("pwsh command = %q %q", program, args)
	}
	if !strings.HasPrefix(pwsh.Prefix, "$ErrorActionPreference = 'stop'") || !strings.Contains(pwsh.Suffix, "LASTEXITCODE") {
		t.Errorf("pwsh prefix and suffix = %q, %q", pwsh.Prefix, pwsh.Suffix)
	}
}

func TestResolveShellFallsBackToSh(t *testing.T) {
	onlySh := func(name string) (string, error) {
		if name == "bash" {
			return "", errors.New("not found")
		}
		return "/bin/" + name, nil
	}
	s, err := resolveShell("", "linux", onlySh)
	if err != nil || s.String() != "sh -e {0}" {
		t.Errorf("without bash: %q, %v", s.String(), err)
	}
}

func TestResolveShellErrors(t *testing.T) {
	for _, name := range []string{"zsh", "cmd", "\"\" {0}"} {
		if _, err := resolveShell(name, "linux", found); err == nil {
			t.Errorf("%q: no error", name)
		}
	}
	if _, err := resolveShell("pwsh", "linux", missing); err == nil || !strings.Contains(err.Error(), "'pwsh'") {
		t.Errorf("a missing program: %v", err)
	}
	if _, err := resolveShell("", "windows", found); err == nil {
		t.Error("no shell on Windows: no error")
	}
}

func script(t *testing.T, body string) (Script, *[]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("steps do not run on Windows yet")
	}
	shell, err := ResolveShell("sh")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var lines []string
	dir := t.TempDir()
	return Script{
		Shell:   shell,
		Body:    body,
		Dir:     dir,
		Env:     append(os.Environ(), "IONS_TEST=value"),
		TempDir: dir,
		Output: func(line string) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, line)
		},
	}, &lines
}

func TestRun(t *testing.T) {
	s, lines := script(t, "echo one\necho two >&2\necho \"$IONS_TEST\"\nprintf 'no newline'\n")
	code, err := s.Run(context.Background())
	if err != nil || code != 0 {
		t.Fatalf("Run = %d, %v", code, err)
	}
	if got := strings.Join(*lines, "|"); got != "one|two|value|no newline" {
		t.Errorf("lines = %s", got)
	}
	left, _ := filepath.Glob(filepath.Join(s.TempDir, "*.sh"))
	if len(left) != 0 {
		t.Errorf("the script file was left behind: %v", left)
	}
}

func TestRunExitCodeAndDir(t *testing.T) {
	s, lines := script(t, "pwd\necho\nexit 7\necho never\n")
	code, err := s.Run(context.Background())
	if err != nil || code != 7 {
		t.Fatalf("Run = %d, %v", code, err)
	}
	dir, _ := filepath.EvalSymlinks(s.Dir)
	got, _ := filepath.EvalSymlinks((*lines)[0])
	if got != dir || len(*lines) != 2 || (*lines)[1] != "" {
		t.Errorf("lines = %q, want the folder %s and an empty line", *lines, dir)
	}
}

func TestRunStopsAtTheFirstFailure(t *testing.T) {
	s, lines := script(t, "echo before\nfalse\necho after\n")
	code, err := s.Run(context.Background())
	if err != nil || code != 1 || strings.Join(*lines, "|") != "before" {
		t.Errorf("Run = %d, %v, %q", code, err, *lines)
	}
}

func TestRunCannotStart(t *testing.T) {
	s, _ := script(t, "echo")
	s.Shell.Program = filepath.Join(s.Dir, "no-such-program")
	if _, err := s.Run(context.Background()); err == nil {
		t.Error("no error")
	}
}

func TestRunIsStoppedWithItsChildren(t *testing.T) {
	s, lines := script(t, "echo started\nsleep 60 &\nwait\necho never\n")
	s.InterruptGrace, s.TerminateGrace = 200*time.Millisecond, 200*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := s.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("stopping took %v", took)
	}
	if strings.Join(*lines, "|") != "started" {
		t.Errorf("lines = %q", *lines)
	}
}

func TestRunGivesTheScriptTimeToCleanUp(t *testing.T) {
	s, lines := script(t, "trap 'echo cleaned; exit 3' INT\necho started\nsleep 60 &\nwait\n")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	code, err := s.Run(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || code != 3 {
		t.Errorf("Run = %d, %v", code, err)
	}
	if strings.Join(*lines, "|") != "started|cleaned" {
		t.Errorf("lines = %q", *lines)
	}
}
