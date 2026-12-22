//go:build unix

package runner

import "syscall"

// openNoWait is the flag that keeps opening a named pipe from waiting for
// what writes it; a regular file is read as without it.
const openNoWait = syscall.O_NONBLOCK
