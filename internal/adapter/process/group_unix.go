//go:build unix

package process

import (
	"errors"
	"os"
	"syscall"
)

// ownGroup starts a program in a process group of its own, so a Ctrl-C at the
// terminal reaches only wp-agent, and a signal to wp-agent's group doesn't
// reach the program.
func ownGroup() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// killGroup kills the process group that p leads, which holds p and the
// children it started that kept its group.
func killGroup(p *os.Process) error {
	err := syscall.Kill(-p.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}
