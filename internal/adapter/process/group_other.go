//go:build !unix && !windows

package process

import (
	"os"
	"syscall"
)

// ownGroup does nothing on systems without process groups.
func ownGroup() *syscall.SysProcAttr { return nil }

// killGroup kills p.
func killGroup(p *os.Process) error { return p.Kill() }
