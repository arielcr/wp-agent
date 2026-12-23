//go:build windows

package terminal

import "golang.org/x/sys/windows"

// flushInput discards what was typed in the console fd and not read yet. It
// fails when fd isn't a console.
func flushInput(fd uintptr) error {
	return windows.FlushConsoleInputBuffer(windows.Handle(fd))
}
