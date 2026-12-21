package wpcli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// ErrNoJSON is the error of Decode for output with no line that starts like
// JSON: empty output, or only text such as PHP notices or what an account
// prints on login. A line that looks like JSON and doesn't parse is a
// different error.
var ErrNoJSON = errors.New("wp-cli printed no JSON")

// maxQuote limits how much of the output an error message repeats, in characters.
const maxQuote = 200

// Decode finds the JSON value in the output of a WP-CLI command and decodes
// it into T.
//
// PHP can print notices before the JSON, and those lines can start with "["
// too, as in "[21-Dec-2026 10:00:00 UTC] PHP Warning: ...". Decode tries each
// line that starts with "[" or "{", after spaces, tabs or a byte order mark,
// and uses the first one where a complete
// JSON value parses into T. Text after that value is ignored. If a value
// parses as JSON but has the wrong shape for T, Decode goes on to the next
// candidate, and returns the first such error when none fits.
//
// When no candidate parses, such as JSON cut short or a timestamped notice,
// Decode says that a line looks like JSON but isn't. It returns ErrNoJSON only
// when there is no candidate at all, so that a caller can never read broken
// output as an empty answer.
func Decode[T any](stdout string) (T, error) {
	var zero T
	if strings.TrimSpace(stdout) == "" {
		return zero, fmt.Errorf("%w: the output is empty", ErrNoJSON)
	}
	var shapeErr, syntaxErr error
	rest := stdout
	for rest != "" {
		line, next, _ := strings.Cut(rest, "\n")
		trimmed := strings.TrimLeft(line, " \t\ufeff")
		if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
			// The value may span lines, so decode from here to the end.
			start := len(stdout) - len(rest) + (len(line) - len(trimmed))
			var raw json.RawMessage
			err := json.NewDecoder(strings.NewReader(stdout[start:])).Decode(&raw)
			switch {
			case err != nil && syntaxErr == nil:
				syntaxErr = fmt.Errorf("wp-cli printed a line that looks like JSON but isn't: %q", sanitize.Cut(trimmed, maxQuote))
			case err == nil:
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
	if err := cmp.Or(shapeErr, syntaxErr); err != nil {
		return zero, err
	}
	return zero, fmt.Errorf("%w, first line: %q", ErrNoJSON, sanitize.Cut(format.FirstLine(stdout), maxQuote))
}
