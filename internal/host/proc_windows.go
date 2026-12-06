//go:build windows

package host

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const (
	sigInterrupt = iota
	sigTerminate
	sigKill
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObject          = kernel32.NewProc("CreateJobObjectW")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	procGenerateConsoleCtrlEvent = kernel32.NewProc("GenerateConsoleCtrlEvent")
)

// ownGroup starts the script as the head of a process group, so that it can
// be asked to stop without asking ions itself.
func ownGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
}

// verbatim hands the arguments to the program as they are written.
func verbatim(cmd *exec.Cmd, args []string) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CmdLine = syscall.EscapeArg(cmd.Path) + " " + strings.Join(args, " ")
}

// group is a started script with everything it started: a job object, which
// is what Windows has for ending a tree of processes.
type group struct {
	pid int
	job syscall.Handle
}

func newGroup(cmd *exec.Cmd) *group {
	g := &group{pid: cmd.Process.Pid}
	job, _, _ := procCreateJobObject.Call(0, 0)
	if job == 0 {
		return g
	}
	const processTerminate, processSetQuota = 0x0001, 0x0100
	process, err := syscall.OpenProcess(processTerminate|processSetQuota, false, uint32(g.pid))
	if err != nil {
		syscall.CloseHandle(syscall.Handle(job))
		return g
	}
	defer syscall.CloseHandle(process)
	if ok, _, _ := procAssignProcessToJobObject.Call(job, uintptr(process)); ok == 0 {
		syscall.CloseHandle(syscall.Handle(job))
		return g
	}
	g.job = syscall.Handle(job)
	return g
}

// signal asks the script to stop with Ctrl+Break, the one request Windows
// can send to a process group, and ends the whole tree for sigKill.
func (g *group) signal(sig int) {
	if sig != sigKill {
		procGenerateConsoleCtrlEvent.Call(syscall.CTRL_BREAK_EVENT, uintptr(g.pid))
		return
	}
	if g.job != 0 {
		procTerminateJobObject.Call(uintptr(g.job), 1)
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(g.pid)).Run()
}

func (g *group) close() {
	if g.job != 0 {
		syscall.CloseHandle(g.job)
	}
}
