// Package format turns numbers into the short text used in findings and tool
// output, and picks lines out of what a command printed.
package format

import (
	"fmt"
	"strings"
)

// Count returns "1 plugin" or "3 plugins". A noun that ends in a consonant and
// "y" takes "ies": "2 entries".
func Count(n int, noun string) string {
	switch {
	case n == 1:
		return fmt.Sprintf("1 %s", noun)
	case strings.HasSuffix(noun, "y") && !strings.ContainsAny(noun[len(noun)-2:len(noun)-1], "aeiou"):
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(noun, "y"))
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// Bytes returns a size in decimal units, with one decimal unless it is zero:
// "2.4 MB", "800 kB". A size under 1,000 bytes, or a negative one, is in bytes.
func Bytes(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", max(n, 0))
	}
	v := float64(n)
	units := []string{"kB", "MB", "GB", "TB"}
	unit := ""
	for _, unit = range units {
		v /= 1000
		// 999.95 would print as 1000.0: it belongs to the next unit.
		if v < 999.95 || unit == "TB" {
			break
		}
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " " + unit
}

// OneLine replaces every run of white space, line breaks included, with one
// space, and trims the ends.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Clause returns s without the period that ends it, so that a sentence can go
// on after it, as in "could not be read (%s), so".
func Clause(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), ".") }

// FirstLine returns the first line of s that isn't blank, without the spaces
// around it, or "" if there is none.
func FirstLine(s string) string {
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// LastLine returns the last line of s that isn't blank, without the spaces
// around it, or "" if there is none.
func LastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
