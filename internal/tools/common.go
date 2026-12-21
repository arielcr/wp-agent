package tools

import "fmt"

// strictReason is the reason a check gives when --strict-read-only turns it off.
const strictReason = "turned off by --strict-read-only"

// count returns "1 plugin" or "3 plugins".
func count(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
