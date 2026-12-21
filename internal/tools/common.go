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

// formatBytes returns a size in decimal units with one decimal: "2.4 MB". A
// size under 1,000 bytes, or a negative one, has no decimal.
func formatBytes(n int64) string {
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
	return fmt.Sprintf("%.1f %s", v, unit)
}
