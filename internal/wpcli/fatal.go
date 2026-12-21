package wpcli

import "strings"

const criticalError = "There has been a critical error on this website"

// FatalError reports whether the output of a command, stdout and stderr
// together, holds a PHP fatal error. It recognizes "PHP Fatal error:",
// "Fatal error:" and WP-CLI's own critical error message.
//
// The message is the first line of the error without the log timestamp. When
// nothing follows the marker on its line, it is the next non-empty line. If
// only the critical error message is there, it is the message.
func FatalError(output string) (string, bool) {
	const marker = "Fatal error:"
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		if _, msg, ok := strings.Cut(line, marker); ok {
			if msg = strings.TrimSpace(msg); msg != "" {
				return msg, true
			}
			for _, next := range lines[i+1:] {
				if next = strings.TrimSpace(next); next != "" {
					return next, true
				}
			}
			return criticalError + ".", true
		}
	}
	if strings.Contains(output, criticalError) {
		return criticalError + ".", true
	}
	return "", false
}
