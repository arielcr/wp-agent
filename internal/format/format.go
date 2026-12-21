// Package format turns numbers into the short text used in findings and tool
// output.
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

// Bytes returns a size in decimal units with one decimal: "2.4 MB". A size
// under 1,000 bytes, or a negative one, has no decimal.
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
	return fmt.Sprintf("%.1f %s", v, unit)
}

// Cut shortens s to at most n characters, the ellipsis included.
func Cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
