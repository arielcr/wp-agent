//go:build windows

package process

import "syscall"

// ownGroup starts a program in a process group of its own, which Windows
// keeps out of the console's Ctrl+C. Ctrl+Break still reaches it.
func ownGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
