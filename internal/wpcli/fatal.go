package wpcli

import "strings"

const criticalError = "There has been a critical error on this website"

// FatalError reports whether the output of a command, stdout and stderr
// together, holds a PHP fatal error. It recognizes "PHP Fatal error:",
// "Fatal error:" and WP-CLI's own critical error message.
//
// The message is the first line of the error without the log timestamp. If
// only the critical error message is there, it is the message.
func FatalError(output string) (string, bool) {
	const marker = "Fatal error:"
	for _, line := range strings.Split(output, "\n") {
		if _, msg, ok := strings.Cut(line, marker); ok {
			if msg = strings.TrimSpace(msg); msg != "" {
				return msg, true
			}
			return criticalError + ".", true
		}
	}
	if strings.Contains(output, criticalError) {
		return criticalError + ".", true
	}
	return "", false
}
