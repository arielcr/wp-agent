// Package sshexec runs commands on a remote host with the system ssh program,
// so the user's own SSH setup works. It needs OpenSSH 7.6 or later.
//
// With ProxyJump, ssh doesn't pass BatchMode to the jump host, so that hop can
// still prompt for a password or passphrase. Use ssh-agent for jump hosts too.
package sshexec

import (
	"errors"
	"fmt"
	"strings"
)

// maxCommandLen is the longest command string we send. Linux refuses to pass
// a longer argument to the shell (128 KiB, with some room for the rest).
const maxCommandLen = 120_000

// quote turns an argument list into one command line for a POSIX shell. It is
// the only place where wp-agent builds shell syntax. Every argument goes in
// single quotes, inside which nothing is special except the quote itself,
// which is closed, escaped and reopened. A NUL byte can't be sent through a
// shell, so it is an error.
func quote(argv []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("the command has no program to run")
	}
	var b strings.Builder
	for i, arg := range argv {
		if strings.IndexByte(arg, 0) >= 0 {
			return "", errors.New("an argument contains a NUL byte, which can't be sent to a shell")
		}
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteByte('\'')
		b.WriteString(strings.ReplaceAll(arg, "'", `'\''`))
		b.WriteByte('\'')
	}
	if b.Len() > maxCommandLen {
		return "", fmt.Errorf("the command is too long: %d bytes, and the limit is %d", b.Len(), maxCommandLen)
	}
	return b.String(), nil
}
