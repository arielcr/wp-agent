package wpcli

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/arielcr/wp-agent/internal/sanitize"
)

// versionPattern is a version, with an optional suffix after a hyphen. The
// suffix can hold hyphens itself: nightly builds of WP-CLI are versioned like
// 3.1.0-alpha-1a2b3c4, and WordPress trunk like 7.3-alpha-61234-src.
var versionPattern = regexp.MustCompile(`^\d+(\.\d+)*(-[0-9A-Za-z.-]+)?$`)

// ParseVersion reads the output of "wp core version": a single version on the
// last non-empty line, such as "7.2", "6.8.1", "7.0-beta2" or
// "7.3-alpha-61234".
func ParseVersion(stdout string) (string, error) {
	lines := strings.Split(stdout, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if !versionPattern.MatchString(line) {
			return "", fmt.Errorf("not a WordPress version: %q", sanitize.Cut(line, maxQuote))
		}
		return line, nil
	}
	return "", fmt.Errorf("wp-cli printed no version")
}

// AtLeast reports whether version is the same as or newer than minimum.
// Missing parts count as 0 and a pre-release counts as its release. A version
// that cannot be parsed is not at least anything.
func AtLeast(version, minimum string) bool {
	v, ok := numericParts(version)
	if !ok {
		return false
	}
	m, ok := numericParts(minimum)
	if !ok {
		return false
	}
	for i := range max(len(v), len(m)) {
		var a, b int
		if i < len(v) {
			a = v[i]
		}
		if i < len(m) {
			b = m[i]
		}
		if a != b {
			return a > b
		}
	}
	return true
}

func numericParts(version string) ([]int, bool) {
	if !versionPattern.MatchString(version) {
		return nil, false
	}
	release, _, _ := strings.Cut(version, "-")
	var parts []int
	for _, p := range strings.Split(release, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		parts = append(parts, n)
	}
	return parts, true
}
