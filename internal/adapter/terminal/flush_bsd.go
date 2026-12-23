//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package terminal

import "golang.org/x/sys/unix"

// fread is FREAD from <sys/fcntl.h>: the input queue, for TIOCFLUSH.
const fread = 0x1

// flushInput discards what was typed on the terminal fd and not read yet, as
// tcflush(fd, TCIFLUSH) does on the BSDs and macOS. It fails when fd isn't a
// terminal.
func flushInput(fd uintptr) error {
	return unix.IoctlSetPointerInt(int(fd), unix.TIOCFLUSH, fread)
}
