package wpcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// maxQuote limits how much of the output an error message repeats.
const maxQuote = 200

// Decode finds the JSON value in the output of a WP-CLI command and decodes
// it into T.
//
// PHP can print notices before the JSON, and those lines can start with "["
// too, as in "[21-Dec-2026 10:00:00 UTC] PHP Warning: ...". Decode tries each
// line that starts with "[" or "{" and uses the first one where a complete
// JSON value parses into T. Text after that value is ignored. If a value
// parses as JSON but has the wrong shape for T, Decode goes on to the next
// candidate, and returns the first such error when none fits.
func Decode[T any](stdout string) (T, error) {
	var zero T
	if strings.TrimSpace(stdout) == "" {
		return zero, errors.New("wp-cli printed empty output, expected JSON")
	}
	var shapeErr error
	rest := stdout
	for rest != "" {
		line, next, _ := strings.Cut(rest, "\n")
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
			// The value may span lines, so decode from here to the end.
			start := len(stdout) - len(rest) + (len(line) - len(trimmed))
			var raw json.RawMessage
			if err := json.NewDecoder(strings.NewReader(stdout[start:])).Decode(&raw); err == nil {
				var v T
				err := json.Unmarshal(raw, &v)
				if err == nil {
					return v, nil
				}
				if shapeErr == nil {
					shapeErr = fmt.Errorf("decode wp-cli JSON: %w", err)
				}
			}
		}
		rest = next
	}
	if shapeErr != nil {
		return zero, shapeErr
	}
	return zero, fmt.Errorf("wp-cli printed no JSON, first line: %q", firstLine(stdout, maxQuote))
}

// firstLine returns the first non-empty line of s, cut to limit characters.
func firstLine(s string, limit int) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if r := []rune(line); len(r) > limit {
			return string(r[:limit])
		}
		return line
	}
	return ""
}
