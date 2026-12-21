// Package sshexec runs commands on a remote host with the system ssh program.
package sshexec

import (
	"errors"
	"strings"
)

// quote turns an argument list into one command line for a POSIX shell. It is
// the only place where wp-agent builds shell syntax. Every argument goes in
// single quotes, inside which nothing is special except the quote itself,
// which is closed, escaped and reopened. A NUL byte can't be sent through a shell, so it is
// an error.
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
	return b.String(), nil
}
