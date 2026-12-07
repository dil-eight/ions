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
	// CRLF: the lines of the file end the way Windows ends them.
	CRLF bool
	// Verbatim: the arguments make up the command line as they are, without
	// the quoting a Windows program expects. For cmd.
	Verbatim bool
}

// Windows as the family of ResolveShell: the runner the job asks for is a
// Windows one.
const Windows = "windows"

// ResolveShell works out how to run a script for the shell key of a step.
// family says which runner the job asks for, Windows or another; "" means
// this machine. With no shell key it is PowerShell on Windows, and bash
// elsewhere, or sh on a machine without bash, as on GitHub's runners.
func ResolveShell(name, family string) (Shell, error) {
	return ResolveShellIn(name, family, nil)
}

// ResolveShellIn is ResolveShell for a step that runs with an environment of
// its own: its PATH says where the programs are, and not the one of this
// process. A nil env is the environment of this process.
func ResolveShellIn(name, family string, env []string) (Shell, error) {
	if family == "" {
		family = runtime.GOOS
	}
	look := exec.LookPath
	if env != nil {
		look = func(program string) (string, error) { return LookPathIn(program, env) }
	}
	return resolveShell(name, family, runtime.GOOS, look)
}

// ResolveShellInContainer works out how to run a script for the shell key of
// a step that runs in a Linux container. Whether the program is there cannot
// be known from here, so it is not looked for; with no shell key the runner
// uses sh in a container, whatever else the image has.
func ResolveShellInContainer(name string) (Shell, error) {
	return resolveShell(name, "linux", "linux", func(program string) (string, error) {
		if name == "" && program == "bash" {
			return "", exec.ErrNotFound
		}
		return program, nil
	})
}

func resolveShell(name, family, goos string, lookPath func(string) (string, error)) (Shell, error) {
	s := Shell{Name: name}
	var command string
	switch name {
	case "":
		if family == Windows {
			command = `pwsh -command ". '{0}'"`
			if _, err := lookPath("pwsh"); err != nil {
				command = `powershell -command ". '{0}'"`
			}
			break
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
		if goos != Windows {
			return s, fmt.Errorf("the shell cmd exists on Windows only")
		}
		// cmd takes its command line as it is, quotes inside quotes.
		s.Program, s.Args = "cmd", []string{"/D", "/E:ON", "/V:OFF", "/S", "/C", `"CALL "{0}""`}
		s.Verbatim, s.CRLF = true, true
		s.Extension, s.Prefix = ".cmd", "@echo off\n"
		if _, err := lookPath(s.Program); err != nil {
			return s, fmt.Errorf("the shell needs the program '%s', and it was not found on this machine", s.Program)
		}
		return s, nil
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
