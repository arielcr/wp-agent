//go:build linux

package terminal

import "golang.org/x/sys/unix"

// flushInput discards what was typed on the terminal fd and not read yet, as
// tcflush(fd, TCIFLUSH) does. It fails when fd isn't a terminal.
func flushInput(fd uintptr) error {
	return unix.IoctlSetInt(int(fd), unix.TCFLSH, unix.TCIFLUSH)
}
