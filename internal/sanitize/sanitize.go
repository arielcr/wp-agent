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

// Names that mark a define() constant as secret. The match is broad: a
// constant called MY_CUSTOM_KEY is masked.
const defineNames = `(?:PASSWORD|SECRET|TOKEN|KEY|SALT)`

// Names that mark an array entry as secret. "key" alone is too common
// (meta_key, primary_key), so it counts only after a word that implies a secret.
const arrayNames = `(?:password|passwd|pwd|secret|token|salt|(?:api|private|access|auth|secure_auth|logged_in|nonce|license|encryption)[_-]?key)`

// Names that mark a name=value pair as secret when the name ends with one.
const pairNames = `(?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)`

// A quoted PHP or JSON string, with backslash escapes. It ends at its closing
// quote or at the end of the line, so a value cut off by a size limit is still
// masked. The opening quotes are groups n and n+2, the closing ones (empty
// when the line ended first) n+1 and n+3.
const quoted = `(?:(')(?:[^'\\\n]|\\.?)*(')?|(")(?:[^"\\\n]|\\.?)*(")?)`

// quotedRepl keeps the quote style around a mask. It follows a rule whose
// first group is the text before the value.
const quotedRepl = "${1}${2}${4}" + redacted + "${3}${5}"

// secretRules run in order, each over the whole text. A rule must leave its own
// output unchanged, so that Text is idempotent. Rules that a pattern can't
// express use a function.
var secretRules = []func(string) string{
	// define('DB_PASSWORD', 'value')
	replacer(`(?i)(define\(\s*['"][^'"]*`+defineNames+`[^'"]*['"]\s*,\s*)`+quoted, quotedRepl),
	// 'AUTH_KEY' => 'value'
	replacer(`(?i)(['"][^'"]*`+arrayNames+`[^'"]*['"]\s*=>\s*)`+quoted, quotedRepl),
	// var_dump: ["password"]=>  string(7) "value" (the value is on the next line)
	replacer(`(?i)(\[[^\]\n]*`+arrayNames+`[^\]\n]*\]=>\s*(?:[a-z_]+\(\d+\)\s+)?)`+quoted, quotedRepl),
	// print_r: [DB_PASSWORD] => value, up to the end of the line
	replacer(`(?i)(\[[^\]\n]*`+arrayNames+`[^\]\n]*\][ \t]*=>[ \t]*)[^\n]+`, "${1}"+redacted),
	// password => value, up to the end of the line
	replacer(`(?i)\b([a-z0-9_.-]*`+arrayNames+`[ \t]*=>[ \t]*)[^\n]+`, "${1}"+redacted),
	// https://user:password@host/
	urlCredentials,
	// Authorization, Cookie and Set-Cookie headers, plain or quoted
	headerValues,
	// db_password=value, client_secret: value, X-Api-Key: value
	pairValues,
	// OpenAI and Anthropic style API keys
	replacer(`\bsk-[A-Za-z0-9_-]{16,}`, redacted),
	// GitHub tokens
	replacer(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`, redacted),
	// AWS access key IDs
	replacer(`\bAKIA[0-9A-Z]{16}\b`, redacted),
	// Slack tokens
	replacer(`\bxox[a-z]-[A-Za-z0-9-]{10,}`, redacted),
}

// maskEmails masks email addresses. The last label has to be letters, so that
// vendor/wp-cli@2.12.0 is not taken for one.
var maskEmails = replacer(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`, "[email]")

// replacer returns a rule that replaces every match of pattern with repl.
func replacer(pattern, repl string) func(string) string {
	re := regexp.MustCompile(pattern)
	return func(s string) string { return re.ReplaceAllString(s, repl) }
}

// funcReplacer returns a rule that replaces every match of pattern with what
// fn returns for it. fn gets the match and its groups, as in FindStringSubmatch.
func funcReplacer(pattern string, fn func(sub []string) string) func(string) string {
	re := regexp.MustCompile(pattern)
	return func(s string) string {
		var b strings.Builder
		last := 0
		for _, loc := range re.FindAllStringSubmatchIndex(s, -1) {
			sub := make([]string, len(loc)/2)
			for i := range sub {
				if loc[2*i] >= 0 {
					sub[i] = s[loc[2*i]:loc[2*i+1]]
				}
			}
			b.WriteString(s[last:loc[0]])
			b.WriteString(fn(sub))
			last = loc[1]
		}
		b.WriteString(s[last:])
		return b.String()
	}
}

// urlCredentials masks the userinfo of a URL. A password can contain @ and /,
// so the userinfo ends at the last @ that is not at the start of a path
// segment: in https://example.com/@acme/post the @ belongs to the path.
var urlCredentials = funcReplacer(`([A-Za-z][A-Za-z0-9+.-]*://)([^\s"'<>]*)`, func(sub []string) string {
	rest := sub[2]
	end := userinfoEnd(rest)
	if end < 0 {
		return sub[0]
	}
	return sub[1] + redacted + rest[end:]
})

// userinfoEnd returns the index of the @ that ends the userinfo in the part
// of a URL after "://", or -1 if there is no userinfo.
func userinfoEnd(rest string) int {
	at := strings.IndexByte(rest, '@')
	if at < 0 {
		return -1
	}
	if slash := strings.IndexByte(rest, '/'); slash >= 0 && slash < at {
		// A slash comes first. That is host/path unless the text before it
		// is user:password. A port is digits, so host:8080/ is not.
		host, after, hasColon := strings.Cut(rest[:slash], ":")
		if !hasColon || host == "" && after == "" || isDigits(after) {
			return -1
		}
	}
	end := at
	for {
		next := strings.IndexByte(rest[end+1:], '@')
		if next < 0 {
			return end
		}
		next += end + 1
		segment := rest[end+1 : next]
		if i := strings.LastIndexByte(segment, '/'); i >= 0 {
			segment = segment[i+1:]
		}
		if segment == "" {
			return end // /@acme: the @ starts a path segment
		}
		end = next
	}
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// headerValues masks the value of Authorization, Cookie and Set-Cookie
// headers. In a JSON object or inside quotes the value ends at its closing
// quote. Otherwise it runs to the end of the line.
var headerValues = funcReplacer(`(?i)(["']?)\b(authorization|cookie|set-cookie)(["']?[ \t]*:[ \t]*)([^\n]*)`, func(sub []string) string {
	quote, prefix, value := sub[1], sub[1]+sub[2]+sub[3], sub[4]
	switch {
	case value == "":
		return sub[0]
	case strings.HasPrefix(sub[3], `"`) || strings.HasPrefix(sub[3], "'"):
		// JSON-style "name": "value"
		if q := value[0]; q == '"' || q == '\'' {
			if end := closingQuote(value[1:], q); end >= 0 {
				return prefix + value[:1] + redacted + value[1+end:]
			}
			return prefix + value[:1] + redacted // cut off
		}
	case quote != "":
		// 'Authorization: value' inside a quoted string
		if end := closingQuote(value, quote[0]); end >= 0 {
			return prefix + redacted + value[end:]
		}
	}
	return prefix + redacted
})

// closingQuote returns the index of the first unescaped q in s, or -1.
func closingQuote(s string, q byte) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case q:
			return i
		}
	}
	return -1
}

// statusWords are values that say the state of a secret, not the secret.
// "(using password: YES)" is a MySQL diagnostic worth keeping.
var statusWords = []string{
	"yes", "no", "true", "false", "null", "none", "empty",
	"expired", "invalid", "missing", "required", "incorrect",
}

// pairValues masks the value of name=value and name: value pairs whose name
// ends in a secret word. The value is a quoted string (the quote style is
// kept) or the rest of the word, without closing brackets that have no opener.
var pairValues = funcReplacer(`(?i)\b([a-z0-9_.-]*`+pairNames+`)(["']?[ \t]*[=:][ \t]*)(?:`+quoted+`\w*|([^\s&"',;>][^\s&"',;]*))`, func(sub []string) string {
	name, sep, bare := sub[1], sub[2], sub[7]
	if bare == "" {
		return name + sep + sub[3] + sub[5] + redacted + sub[4] + sub[6]
	}
	value, closers := splitClosers(bare)
	if sep == ": " && isStatusWord(value) {
		return sub[0]
	}
	return name + sep + redacted + closers
})

func isStatusWord(s string) bool {
	for _, w := range statusWords {
		if strings.EqualFold(s, w) {
			return true
		}
	}
	return false
}

// splitClosers splits off trailing ) ] } that close something outside the
// token, as in "(password: abc)". Balanced ones, as in a(b), stay in value.
func splitClosers(token string) (value, closers string) {
	end := len(token)
	for end > 0 {
		closer, opener := token[end-1], byte(0)
		switch closer {
		case ')':
			opener = '('
		case ']':
			opener = '['
		case '}':
			opener = '{'
		default:
			return token[:end], token[end:]
		}
		if strings.Count(token[:end], string(closer)) <= strings.Count(token[:end], string(opener)) {
			break
		}
		end--
	}
	return token[:end], token[end:]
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
	return maskEmails(KeepHosts(s))
}

// KeepHosts is Text for messages about a connection. It doesn't mask email
// addresses, because user@host looks like one, and the host is what the user
// has to check when a connection fails.
func KeepHosts(s string) string {
	return maskSecrets(clean(s))
}

// Cut is Text, shortened to at most maxRunes characters. An ellipsis takes the
// place of what was left out.
//
// Untrusted text must never be shortened in another way. A secret that lost its
// end no longer looks like one, so masking has to come first.
func Cut(s string, maxRunes int) string {
	return cut(Text(s), maxRunes)
}

// CutKeepHosts is KeepHosts, shortened like Cut.
func CutKeepHosts(s string, maxRunes int) string {
	return cut(KeepHosts(s), maxRunes)
}

func cut(s string, maxRunes int) string {
	r := []rune(s)
	switch {
	case len(r) <= maxRunes:
		return s
	case maxRunes <= 0:
		return ""
	}
	return string(r[:maxRunes-1]) + ellipsis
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

func maskSecrets(s string) string {
	for _, rule := range secretRules {
		s = rule(s)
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
// If not even the first line fits, it is masked like Text, cut on a rune
// boundary and ends with an ellipsis. It still counts as shown.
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
	line := Text(lines[0]) // before cutting, as in Cut
	end := min(room, len(line))
	for end > 0 && end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	return line[:end] + ellipsis + notice
}
