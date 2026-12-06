//go:build windows

package host

import "os/exec"

const (
	sigInterrupt = iota
	sigTerminate
	sigKill
)

func ownGroup(cmd *exec.Cmd) {}

// signalGroup can only end the script on Windows: there is no signal to ask
// it with.
func signalGroup(cmd *exec.Cmd, sig int) {
	if cmd.Process != nil && sig == sigKill {
		_ = cmd.Process.Kill()
	}
}
