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
		s, err := resolveShell(c.name, "linux", "linux", found)
		if err != nil {
			t.Errorf("%q: %v", c.name, err)
			continue
		}
		if s.String() != c.command || s.Extension != c.extension || s.Name != c.name {
			t.Errorf("%q: %q with %q, want %q with %q", c.name, s.String(), s.Extension, c.command, c.extension)
		}
	}

	pwsh, _ := resolveShell("pwsh", "linux", "linux", found)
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
	s, err := resolveShell("", "linux", "linux", onlySh)
	if err != nil || s.String() != "sh -e {0}" {
		t.Errorf("without bash: %q, %v", s.String(), err)
	}
}

func TestResolveShellErrors(t *testing.T) {
	for _, name := range []string{"zsh", "cmd", "\"\" {0}"} {
		if _, err := resolveShell(name, "linux", "linux", found); err == nil {
			t.Errorf("%q: no error", name)
		}
	}
	if _, err := resolveShell("pwsh", "linux", "linux", missing); err == nil || !strings.Contains(err.Error(), "'pwsh'") {
		t.Errorf("a missing program: %v", err)
	}
}

func TestResolveShellOnWindows(t *testing.T) {
	// A job for a Windows runner runs its scripts in PowerShell, on any
	// machine that has it.
	s, err := resolveShell("", Windows, "linux", found)
	if err != nil || s.String() != "pwsh -command . '{0}'" || s.Extension != ".ps1" {
		t.Errorf("no shell: %q %q, %v", s.String(), s.Extension, err)
	}
	onlyOld := func(name string) (string, error) {
		if name == "pwsh" {
			return "", errors.New("not found")
		}
		return name, nil
	}
	if s, err := resolveShell("", Windows, Windows, onlyOld); err != nil || s.Program != "powershell" {
		t.Errorf("without pwsh: %q, %v", s.String(), err)
	}
	// And a job for another runner in bash, also on Windows.
	if s, err := resolveShell("", "linux", Windows, found); err != nil || s.String() != "bash -e {0}" {
		t.Errorf("a Linux job on Windows: %q, %v", s.String(), err)
	}

	cmd, err := resolveShell("cmd", Windows, Windows, found)
	if err != nil || !cmd.Verbatim || !cmd.CRLF || cmd.Extension != ".cmd" {
		t.Fatalf("cmd: %+v, %v", cmd, err)
	}
	if _, args := cmd.Command(`C:\a b\x.cmd`); args[len(args)-1] != `"CALL "C:\a b\x.cmd""` {
		t.Errorf("cmd arguments = %q", args)
	}
}

func TestRunOnWindows(t *testing.T) {
	if runtime.GOOS != Windows {
		t.Skip("PowerShell and cmd as they are on Windows")
	}
	// PowerShell started with -command, as GitHub starts it, ends with 1 for
	// any exit code of the script but 0.
	for _, c := range []struct {
		shell, body, want string
		code              int
	}{
		{"", "Write-Output \"one $env:IONS_TEST\"\nexit 4", "one value", 1},
		{"cmd", "echo one %IONS_TEST%\nexit /b 4", "one value", 4},
	} {
		shell, err := ResolveShell(c.shell, "")
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		dir := t.TempDir()
		code, err := Script{Shell: shell, Body: c.body, Dir: dir, TempDir: dir,
			Env:    append(os.Environ(), "IONS_TEST=value"),
			Output: func(line string) { lines = append(lines, line) },
		}.Run(context.Background())
		if err != nil || code != c.code || strings.Join(lines, "|") != c.want {
			t.Errorf("%q: Run = %d, %v, %q", c.shell, code, err, lines)
		}
	}
}

func script(t *testing.T, body string) (Script, *[]string) {
	t.Helper()
	// On Windows the scripts of these tests run in the bash of Git.
	name := "sh"
	if runtime.GOOS == Windows {
		name = "bash -e {0}"
	}
	shell, err := ResolveShell(name, "")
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
	if runtime.GOOS == Windows {
		// The bash of Git names folders its own way.
		got = dir
	}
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
		// A slow machine, Windows in CI above all, may take a while to start
		// the shell.
		time.Sleep(2 * time.Second)
		cancel()
	}()
	start := time.Now()
	_, err := s.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if took := time.Since(start); took > 6*time.Second {
		t.Errorf("stopping took %v", took)
	}
	if strings.Join(*lines, "|") != "started" {
		t.Errorf("lines = %q", *lines)
	}
}

func TestRunGivesTheScriptTimeToCleanUp(t *testing.T) {
	if runtime.GOOS == Windows {
		t.Skip("Windows has no signal a script can catch this way")
	}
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

func TestGitLauncher(t *testing.T) {
	git := t.TempDir()
	for _, file := range []string{"bin/bash.exe", "bin/sh.exe", "usr/bin/bash.exe", "usr/bin/sh.exe", "usr/bin/env.exe"} {
		path := filepath.Join(git, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	usrBash := filepath.Join(git, "usr", "bin", "bash.exe")
	for _, c := range []struct{ program, goos, want string }{
		{usrBash, "windows", filepath.Join(git, "bin", "bash.exe")},
		{filepath.Join(git, "usr", "bin", "sh.exe"), "windows", filepath.Join(git, "bin", "sh.exe")},
		// The launcher itself, another program, another system: kept.
		{filepath.Join(git, "bin", "bash.exe"), "windows", filepath.Join(git, "bin", "bash.exe")},
		{filepath.Join(git, "usr", "bin", "env.exe"), "windows", filepath.Join(git, "usr", "bin", "env.exe")},
		{usrBash, "linux", usrBash},
	} {
		if got := gitLauncher(c.program, c.goos); got != c.want {
			t.Errorf("gitLauncher(%s, %s) = %s, want %s", c.program, c.goos, got, c.want)
		}
	}
	// Without a bin\bash.exe next to usr there is nothing else to run.
	alone := filepath.Join(t.TempDir(), "usr", "bin", "bash.exe")
	if got := gitLauncher(alone, "windows"); got != alone {
		t.Errorf("gitLauncher(%s) = %s", alone, got)
	}
}
