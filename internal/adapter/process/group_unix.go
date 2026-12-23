//go:build unix

package process

import "syscall"

// ownGroup starts a program in a process group of its own, so a Ctrl-C at the
// terminal reaches only wp-agent, and a signal to wp-agent's group doesn't
// reach the program.
func ownGroup() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
