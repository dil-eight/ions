package host

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// Shell says how a script is run: the program, its arguments with {0} where
// the path of the script file goes, and how the file is written.
type Shell struct {
	// Name is the shell as the workflow asks for it; "" when it asks for
	// none.
	Name    string
	Program string
	Args    []string
	// Extension is what the name of the script file ends with.
	Extension string
	// Prefix and Suffix are put around the script in the file.
	Prefix, Suffix string
}

// ResolveShell works out how to run a script for the shell key of a step.
// With no shell it is bash, or sh on a machine without bash, as on GitHub's
// runners for Linux and macOS.
func ResolveShell(name string) (Shell, error) {
	return resolveShell(name, runtime.GOOS, exec.LookPath)
}

func resolveShell(name, goos string, lookPath func(string) (string, error)) (Shell, error) {
	s := Shell{Name: name}
	var command string
	switch name {
	case "":
		if goos == "windows" {
			return s, fmt.Errorf("a step without a shell runs in PowerShell on Windows, and ions does not run steps on Windows yet")
		}
		command = "bash -e {0}"
		if _, err := lookPath("bash"); err != nil {
			command = "sh -e {0}"
		}
	case "bash":
		command = "bash --noprofile --norc -eo pipefail {0}"
	case "sh":
		command = "sh -e {0}"
	case "pwsh", "powershell":
		command = name + ` -command ". '{0}'"`
	case "python":
		command = "python {0}"
	case "cmd":
		return s, fmt.Errorf("the shell cmd exists on Windows only")
	default:
		if !strings.Contains(name, "{0}") {
			return s, fmt.Errorf("invalid shell '%s': it must be one of bash, sh, pwsh, powershell, python, cmd, or a command with {0} where the script file goes", name)
		}
		command = name
	}

	words := splitCommand(command)
	if len(words) == 0 || words[0] == "" {
		return s, fmt.Errorf("invalid shell '%s': there is no command in it", name)
	}
	s.Program, s.Args = words[0], words[1:]
	switch s.Program {
	case "bash", "sh":
		s.Extension = ".sh"
	case "pwsh", "powershell":
		s.Extension = ".ps1"
		s.Prefix = "$ErrorActionPreference = 'stop'\n"
		s.Suffix = "\nif ((Test-Path -LiteralPath variable:\\LASTEXITCODE)) { exit $LASTEXITCODE }"
	case "python":
		s.Extension = ".py"
	case "cmd":
		s.Extension = ".cmd"
	}
	if _, err := lookPath(s.Program); err != nil {
		return s, fmt.Errorf("the shell needs the program '%s', and it was not found on this machine", s.Program)
	}
	return s, nil
}

// splitCommand splits a command at spaces, keeping what is between double
// quotes together.
func splitCommand(command string) []string {
	var words []string
	var word strings.Builder
	quoted, started := false, false
	for _, r := range command {
		switch {
		case r == '"':
			quoted = !quoted
			started = true
		case (r == ' ' || r == '\t') && !quoted:
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if started {
		words = append(words, word.String())
	}
	return words
}

// Command gives the program and arguments for a script file.
func (s Shell) Command(scriptFile string) (string, []string) {
	args := make([]string, len(s.Args))
	for i, arg := range s.Args {
		args[i] = strings.ReplaceAll(arg, "{0}", scriptFile)
	}
	return s.Program, args
}

// String is the command as GitHub prints it in the log of a step.
func (s Shell) String() string {
	return strings.Join(append([]string{s.Program}, s.Args...), " ")
}
