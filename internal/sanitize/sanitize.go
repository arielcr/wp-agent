// Package sanitize cleans and masks untrusted text, such as tool output,
// before it reaches the model, the logs or the report.
//
// It imports only the standard library so every other package can use it.
package sanitize

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	redacted = "[redacted]"
	ellipsis = "…"
)

// maskRule replaces what its pattern matches. In repl, ${1} and ${2} keep the
// name and separator in front of a secret.
type maskRule struct {
	pattern *regexp.Regexp
	repl    string
}

// Names that mark a value as secret, for define() constants and array keys.
const secretNames = `(?:PASSWORD|SECRET|TOKEN|KEY|SALT)`

// Values: a quoted PHP string (the quote style is kept, in group 2 or 3), or
// a bare word for name=value pairs.
const (
	quoted = `(?:(')[^']*'|(")[^"]*")`
	bare   = `[^\s&"',;>][^\s&,;]*`
)

// maskRules run in order. Each has to leave its own output unchanged, so
// that Text is idempotent.
var maskRules = []maskRule{
	// define('DB_PASSWORD', 'value')
	{regexp.MustCompile(`(?i)(define\(\s*['"][^'"]*` + secretNames + `[^'"]*['"]\s*,\s*)` + quoted), "${1}${2}${3}" + redacted + "${2}${3}"},
	// 'AUTH_KEY' => 'value'
	{regexp.MustCompile(`(?i)(['"][^'"]*` + secretNames + `[^'"]*['"]\s*=>\s*)` + quoted), "${1}${2}${3}" + redacted + "${2}${3}"},
	// https://user:password@host/
	{regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^\s/@]+@`), "${1}" + redacted + "@"},
	// Authorization: ..., Cookie: ... and Set-Cookie: ... up to the end of the line
	{regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie)(["']?\s*:\s*)[^\n]+`), "${1}${2}" + redacted},
	// db_password=value, client_secret: value, api_key=value
	{regexp.MustCompile(`(?i)\b([a-z0-9_.-]*(?:password|passwd|pwd|secret|token|api_key|apikey|access_key))(["']?\s*[=:]\s*)(?:` + quoted + `[^\s&,;]*|` + bare + `)`), "${1}${2}" + redacted},
	// OpenAI and Anthropic style API keys
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`), redacted},
	// GitHub tokens
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), redacted},
	// AWS access key IDs
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), redacted},
	// Slack tokens
	{regexp.MustCompile(`\bxox[a-z]-[A-Za-z0-9-]{10,}`), redacted},
	// Email addresses
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`), "[email]"},
}

// Terminal escape sequences, removed whole so no fragment of them stays.
var (
	// OSC, such as a window title: ESC ] ... BEL or ESC \ (or the end of the line).
	oscSequence = regexp.MustCompile(`\x1b\][^\x07\x1b\n]*(?:\x07|\x1b\\)?`)
	// CSI, such as colors: ESC [ parameters final-byte.
	csiSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
)

// Text removes terminal escape sequences and control characters, then masks
// credentials and email addresses. Newlines and tabs stay.
//
// Cleaning runs first so a secret can't be hidden by splitting it with a
// control character. Text(Text(s)) equals Text(s).
func Text(s string) string {
	return mask(clean(s))
}

func clean(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = oscSequence.ReplaceAllString(s, "")
	s = csiSequence.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		// Control characters include ESC and \r. A lone \r can overwrite a
		// terminal line, so it goes too, and \r\n becomes \n.
		case unicode.IsControl(r):
			return -1
		// Format characters include bidirectional overrides and zero-width
		// spaces, which can disguise text or split a secret.
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
}

func mask(s string) string {
	for _, rule := range maskRules {
		s = rule.pattern.ReplaceAllString(s, rule.repl)
	}
	return s
}

func omittedNotice(n int) string {
	return fmt.Sprintf("%s %d more not shown", ellipsis, n)
}

// Limit joins lines with newlines and keeps as many whole lines as fit in
// maxBytes. When some don't fit, the last line says how many were left out.
// The result, notice included, is at most maxBytes, unless maxBytes can't
// even hold the notice.
//
// If not even the first line fits, it is cut on a rune boundary and ends
// with an ellipsis. It still counts as shown.
func Limit(lines []string, maxBytes int) string {
	if len(lines) == 0 {
		return ""
	}
	if all := strings.Join(lines, "\n"); len(all) <= maxBytes {
		return all
	}

	// Find the most lines that leave room for the notice.
	kept, size := 0, 0
	for i, line := range lines {
		if i > 0 {
			size++
		}
		size += len(line)
		if size+1+len(omittedNotice(len(lines)-i-1)) > maxBytes {
			break
		}
		if i < len(lines)-1 {
			kept = i + 1
		}
	}
	if kept > 0 {
		return strings.Join(lines[:kept], "\n") + "\n" + omittedNotice(len(lines)-kept)
	}
	return cutFirstLine(lines, maxBytes)
}

// cutFirstLine handles the case where not even one whole line fits.
func cutFirstLine(lines []string, maxBytes int) string {
	rest := len(lines) - 1
	notice := ""
	if rest > 0 {
		notice = "\n" + omittedNotice(rest)
	}
	room := maxBytes - len(notice) - len(ellipsis)
	if room < 0 {
		// The budget can't hold even the shortest useful output.
		return omittedNotice(len(lines))
	}
	line := lines[0]
	cut := min(room, len(line))
	for cut > 0 && cut < len(line) && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + ellipsis + notice
}
