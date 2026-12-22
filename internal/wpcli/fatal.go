package wpcli

import "strings"

const criticalError = "There has been a critical error on this website"

// FatalError reports whether the output of a command, stdout and stderr
// together, holds a PHP fatal error. It recognizes "PHP Fatal error:",
// "Fatal error:" and WP-CLI's own critical error message.
//
// The message is the first line of the error without the log timestamp. When
// nothing follows the marker on its line, it is the next non-empty line.
// Without a marker, which is how WP-CLI 3.0 reports a fatal error that PHP
// logs to a file, the error is the line after the critical error message.
// When nothing but WP-CLI's hints follows, the critical error message is the
// message.
func FatalError(output string) (string, bool) {
	const marker = "Fatal error:"
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		if _, msg, ok := strings.Cut(line, marker); ok {
			if msg = strings.TrimSpace(msg); msg != "" {
				return msg, true
			}
			if next := nextLine(lines[i+1:]); next != "" {
				return next, true
			}
			return criticalError + ".", true
		}
	}
	for i, line := range lines {
		if !strings.Contains(line, criticalError) {
			continue
		}
		if strings.HasSuffix(strings.TrimSpace(line), criticalError+".") {
			if next := nextLine(lines[i+1:]); next != "" && !isHint(next) {
				return next, true
			}
		}
		return criticalError + ".", true
	}
	return "", false
}

// nextLine returns the first non-empty line, trimmed, or "".
func nextLine(lines []string) string {
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// isHint reports whether a line is WP-CLI's advice after a fatal error, which
// it prints after the error itself.
func isHint(line string) bool {
	return strings.HasPrefix(line, "This error may have been caused by") ||
		strings.HasPrefix(line, "An unexpected functions.php file")
}
