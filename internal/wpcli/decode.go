package wpcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/arielcr/wp-agent/internal/sanitize"
)

// ErrNoJSON is the error of Decode for output that holds no JSON value at all:
// empty output, or only text such as PHP notices or what an account prints on
// login.
var ErrNoJSON = errors.New("wp-cli printed no JSON")

// maxQuote limits how much of the output an error message repeats, in characters.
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
		return zero, fmt.Errorf("%w: the output is empty", ErrNoJSON)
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
	return zero, fmt.Errorf("%w, first line: %q", ErrNoJSON, firstLine(stdout))
}

// firstLine returns the first non-empty line of s, masked and cut, for an error.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return sanitize.Cut(line, maxQuote)
		}
	}
	return ""
}
