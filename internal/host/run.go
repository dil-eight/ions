package host

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Script is one script to run.
type Script struct {
	Shell Shell
	// Body is the text of the run key.
	Body string
	// Dir is the folder the script runs in.
	Dir string
	// Env is the whole environment, as NAME=value.
	Env []string
	// TempDir is where the script file is written.
	TempDir string
	// Output is called for every line the script writes to its output or
	// its error output, in the order they are written.
	Output func(line string)

	// InterruptGrace is how long the script has to end after it is asked to,
	// before it is told to; TerminateGrace how long after that before it is
	// killed. Zero means the times of GitHub's runner: 7.5 and 2.5 seconds.
	InterruptGrace, TerminateGrace time.Duration
}

// drainTimeout is how long the output of a script is read after the script
// has ended, in case something it started keeps the output open.
const drainTimeout = 5 * time.Second

// Run runs the script and gives its exit code. The error is not nil when the
// script could not be started, or when ctx ended before the script did: then
// the script is stopped, and the error is the one of ctx.
func (s Script) Run(ctx context.Context) (int, error) {
	file, err := s.write()
	if err != nil {
		return -1, err
	}
	defer os.Remove(file)

	program, args := s.Shell.Command(file)
	return Exec{
		Program:        program,
		Args:           args,
		Verbatim:       s.Shell.Verbatim,
		Dir:            s.Dir,
		Env:            s.Env,
		Output:         s.Output,
		InterruptGrace: s.InterruptGrace,
		TerminateGrace: s.TerminateGrace,
	}.Run(ctx)
}

// Exec is one program to run, such as node with the file of an action.
type Exec struct {
	Program string
	Args    []string
	// Verbatim says that Args make up the command line as they are, which
	// cmd needs on Windows.
	Verbatim bool
	// Dir is the folder it runs in, and Env its whole environment.
	Dir string
	Env []string
	// Output is called for every line the program writes to its output or
	// its error output, in the order they are written.
	Output func(line string)

	// InterruptGrace and TerminateGrace are as for Script.
	InterruptGrace, TerminateGrace time.Duration
}

// Run runs the program as Script.Run does.
func (e Exec) Run(ctx context.Context) (int, error) {
	program := e.Program
	// The program is looked for where the PATH of the program says, as a
	// shell does for a command, and not where the PATH of this process does.
	if e.Env != nil {
		if found, err := LookPathIn(program, e.Env); err == nil {
			program = gitLauncher(found, runtime.GOOS)
		}
	}
	cmd := exec.Command(program, e.Args...)
	cmd.Dir = e.Dir
	cmd.Env = e.Env
	ownGroup(cmd)
	if e.Verbatim {
		verbatim(cmd, e.Args)
	}

	r, w, err := os.Pipe()
	if err != nil {
		return -1, err
	}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return -1, err
	}
	w.Close()
	group := newGroup(cmd)
	defer group.close()

	read := make(chan struct{})
	go func() {
		defer close(read)
		lines(r, e.Output)
	}()

	exited := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-exited:
			return
		case <-ctx.Done():
		}
		interrupt, terminate := e.InterruptGrace, e.TerminateGrace
		if interrupt == 0 {
			interrupt = 7500 * time.Millisecond
		}
		if terminate == 0 {
			terminate = 2500 * time.Millisecond
		}
		group.signal(sigInterrupt)
		select {
		case <-exited:
			return
		case <-time.After(interrupt):
		}
		group.signal(sigTerminate)
		select {
		case <-exited:
			return
		case <-time.After(terminate):
		}
		group.signal(sigKill)
	}()

	waitErr := cmd.Wait()
	close(exited)
	<-stopped
	if ctx.Err() != nil {
		// What the program left running would keep its output open.
		group.signal(sigKill)
	}

	select {
	case <-read:
	case <-time.After(drainTimeout):
	}
	r.Close()

	if ctx.Err() != nil {
		return cmd.ProcessState.ExitCode(), ctx.Err()
	}
	var exit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exit) {
		return -1, waitErr
	}
	return cmd.ProcessState.ExitCode(), nil
}

// write puts the script into a file of its own in the temporary folder.
func (s Script) write() (string, error) {
	return WriteScript(s.TempDir, s.Shell, s.Body)
}

// WriteScript puts a script into a file of its own in a folder, the way a
// shell wants it, and gives the path of the file.
func WriteScript(dir string, sh Shell, body string) (string, error) {
	name := make([]byte, 16)
	if _, err := rand.Read(name); err != nil {
		return "", err
	}
	file := filepath.Join(dir, hex.EncodeToString(name)+sh.Extension)
	body = sh.Prefix + strings.ReplaceAll(body, "\r\n", "\n") + sh.Suffix
	if sh.CRLF {
		body = strings.ReplaceAll(body, "\n", "\r\n")
	}
	// Readable by others: a script that a container runs is run by a user
	// that this machine may not know.
	if err := os.WriteFile(file, []byte(body), 0o755); err != nil {
		return "", err
	}
	return file, nil
}

// lines calls output for every line read, however long.
func lines(r io.Reader, output func(string)) {
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadString('\n')
		if line != "" || err == nil {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			if output != nil && (line != "" || err == nil) {
				output(line)
			}
		}
		if err != nil {
			return
		}
	}
}
