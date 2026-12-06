//go:build !windows

package host

import (
	"os/exec"
	"syscall"
)

const (
	sigInterrupt = syscall.SIGINT
	sigTerminate = syscall.SIGTERM
	sigKill      = syscall.SIGKILL
)

// ownGroup puts the script into a process group of its own, so that a signal
// reaches everything it started and nothing else.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// verbatim is for cmd, which is not here.
func verbatim(cmd *exec.Cmd, args []string) {}

// group is a started script with everything it started.
type group struct{ pid int }

func newGroup(cmd *exec.Cmd) *group { return &group{pid: cmd.Process.Pid} }

func (g *group) signal(sig syscall.Signal) { _ = syscall.Kill(-g.pid, sig) }

func (g *group) close() {}
