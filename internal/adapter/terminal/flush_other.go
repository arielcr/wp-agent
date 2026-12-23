//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd && !windows

package terminal

import "errors"

// flushInput can't discard pending terminal input on this system, so every
// question that reads a file is denied rather than risk a stale answer.
func flushInput(uintptr) error {
	return errors.New("this system has no way for wp-agent to clear pending terminal input")
}
