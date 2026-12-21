package render

import (
	"strings"
	"unicode/utf8"
)

// maxWidth is how many columns a line may take up.
const maxWidth = 100

// style is a terminal style: the parameters of an SGR escape sequence.
type style string

const (
	bold    style = "1"
	dim     style = "2"
	red     style = "31"
	green   style = "32"
	yellow  style = "33"
	cyan    style = "36"
	boldRed style = "1;31"
)

// paint applies a style to s when color is on. Painting comes last: every width
// is measured on the plain text.
func paint(color bool, st style, s string) string {
	if !color || s == "" {
		return s
	}
	return "\x1b[" + string(st) + "m" + s + "\x1b[0m"
}

// oneLine replaces every run of white space with one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// pad returns the spaces that fill s up to n columns, at least two so that
// neighbors never touch.
func pad(s string, n int) string {
	return strings.Repeat(" ", max(n-utf8.RuneCountInString(s), 2))
}

// wrap breaks text into lines of at most width runes. Words are never broken,
// so that a long path can be copied: one that doesn't fit has a line of its
// own.
func wrap(text string, width int) []string {
	var lines []string
	var line string
	for _, word := range strings.Fields(text) {
		switch {
		case line == "":
			line = word
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= width:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
