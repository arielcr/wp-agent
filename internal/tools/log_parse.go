package tools

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
)

// Levels of a log entry, from the most to the least serious. The order is the
// order of the groups in a result.
const (
	levelFatal      = domain.LogLevelFatal
	levelWarning    = "warning"
	levelNotice     = "notice"
	levelDeprecated = "deprecated"
	levelDatabase   = "database"
	levelOther      = "other"
)

var levelOrder = []string{levelFatal, levelWarning, levelNotice, levelDeprecated, levelDatabase, levelOther}

// maxGroupMessage caps the message of a group in the facts, in characters.
const maxGroupMessage = 1000

// stampLayout is the date PHP writes in front of each entry.
const stampLayout = "02-Jan-2006 15:04:05"

// stampRe matches the start of a PHP entry: "[19-Dec-2026 10:00:00 UTC] text".
// php-fpm writes no zone.
var stampRe = regexp.MustCompile(`^\[(\d{2}-[A-Za-z]{3}-\d{4} \d{2}:\d{2}:\d{2})(?: ([^\]]+))?\] ?(.*)$`)

// offsetRe matches a zone written as an offset, such as "+02:00".
var offsetRe = regexp.MustCompile(`^([+-])(\d{2}):?(\d{2})$`)

// traceRe matches the text of an Xdebug stack trace line: "PHP   1. {main}()".
var traceRe = regexp.MustCompile(`^PHP\s+\d+\.`)

// phpMessage is what web servers put in front of the text PHP wrote.
const phpMessage = "PHP message: "

// logEntry is one entry of a PHP error log: a line that starts with a
// timestamp and the lines that follow it, such as a stack trace.
type logEntry struct {
	// time is in UTC, or the zero time when the entry has no timestamp.
	time  time.Time
	level string
	// first is the first line without the timestamp, starting at PHP's label
	// when a web server wrapped it.
	first string
	// text is the whole entry, timestamp included.
	text string
}

// parsedLog is the result of reading a log.
type parsedLog struct {
	entries []logEntry
	// unknownZones are the time zones that were not recognized, so their
	// times were read as UTC.
	unknownZones []string
}

// parseLog splits a log into entries. The format is decided once for the whole
// file, never line by line, because a log can quote any format inside an entry
// (a request dump, print_r output, a stack trace argument).
//
// The four formats:
//
//   - PHP: "[19-Dec-2026 10:00:00 UTC] PHP Warning:  ...". If at least one line
//     starts with PHP's timestamp, entries start only at those lines. Every other
//     line belongs to the entry before it, whatever it contains. Xdebug's trace
//     lines also carry a timestamp but belong to the entry before.
//   - php-fpm: "[19-Dec-2026 10:05:00] WARNING: [pool www] ... PHP message: PHP
//     Fatal error:  ...". It is read in the same log as PHP's: a timestamp without
//     a zone, a level and a pool. Only on these lines does the text after
//     "PHP message: " replace the entry's text.
//   - Apache: "[Sun Dec 20 10:00:00.123 2026] [php:error] [pid 7] PHP Fatal
//     error:  ...". No PHP timestamp in the log, so each non-empty line is an
//     entry with a zero time. The leading [...] groups are skipped and PHP's
//     label, or "PHP message: ", is expected after them. A line that joins several
//     messages gives one entry for each.
//   - nginx: "2026/12/20 10:00:00 [error] 1#1: ... "PHP message: PHP Fatal
//     error:  ..."". Same: each "PHP message: " starts an entry.
//
// Any other line of a log without PHP timestamps is an entry whose level comes
// from how it starts.
//
// Lines before the first entry have none to belong to. If cut is true, the log
// is the end of a longer file, so they are the rest of an entry that was cut and
// are dropped, but if the log has no PHP timestamp, only the first line is
// dropped and the rest is read line by line. Otherwise each non-empty one is an
// entry of its own.
func parseLog(log string, cut bool) parsedLog {
	zones := newZoneCache()
	lines := strings.Split(log, "\n")
	stamps := make([]*start, len(lines))
	phpFormat := false
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, "\r")
		if st, ok := zones.stampStart(lines[i]); ok {
			stamps[i] = &st
			phpFormat = true
		}
	}
	if cut && !phpFormat {
		drop := min(1, len(lines))
		lines, stamps = lines[drop:], stamps[drop:]
		cut = false
	}

	var (
		entries   []logEntry
		cur       *logEntry
		curLines  []string
		seenEntry bool
	)
	flush := func() {
		if cur == nil {
			return
		}
		cur.text = strings.TrimRight(strings.Join(curLines, "\n"), "\n ")
		entries = append(entries, *cur)
		cur, curLines = nil, nil
	}
	for i, line := range lines {
		st := stamps[i]
		switch {
		case st != nil && st.trace && cur != nil:
			curLines = append(curLines, line)
		case st != nil:
			flush()
			seenEntry = true
			cur = &logEntry{time: st.time, level: levelOf(st.first), first: st.first}
			curLines = []string{line}
		case cur != nil:
			curLines = append(curLines, line)
		case !seenEntry && !cut && strings.TrimSpace(line) != "":
			for _, first := range plainEntry(line) {
				entries = append(entries, logEntry{level: levelOf(first), first: first, text: strings.TrimSpace(line)})
			}
		}
	}
	flush()
	return parsedLog{entries: entries, unknownZones: zones.unknown}
}

// zoneCache loads each time zone once per log and remembers the ones it could
// not read.
type zoneCache struct {
	zones   map[string]*time.Location
	unknown []string
}

func newZoneCache() *zoneCache { return &zoneCache{zones: map[string]*time.Location{}} }

// start describes a line that starts a PHP entry.
type start struct {
	time  time.Time
	first string
	// trace is true for a line of an Xdebug stack trace, which belongs to the
	// entry before it.
	trace bool
}

// fpmRe matches what php-fpm writes after its timestamp: a level and a pool.
var fpmRe = regexp.MustCompile(`^[A-Z]+: \[pool [^\]]*\]`)

// apacheRe and nginxRe match the start of a web server's line.
var (
	apacheRe = regexp.MustCompile(`^\[[A-Za-z]{3} [A-Za-z]{3} +\d{1,2} \d{2}:\d{2}:\d{2}(?:\.\d+)? \d{4}\]`)
	nginxRe  = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} \[`)
)

// stampStart reads a line that starts with PHP's timestamp. php-fpm's lines
// have no zone: it is read as UTC.
func (z *zoneCache) stampStart(line string) (start, bool) {
	m := stampRe.FindStringSubmatch(line)
	if m == nil {
		return start{}, false
	}
	zone := m[2]
	if zone == "" {
		zone = "UTC"
	}
	t, err := time.ParseInLocation(stampLayout, m[1], z.location(zone))
	if err != nil {
		return start{}, false
	}
	rest := m[3]
	if m[2] == "" && fpmRe.MatchString(rest) {
		if _, text, ok := strings.Cut(rest, phpMessage); ok {
			rest = text
		}
	}
	return start{time: t.UTC(), first: rest, trace: isTraceLine(rest)}, true
}

// isTraceLine reports whether text is a line of an Xdebug stack trace.
func isTraceLine(text string) bool {
	return text == "PHP Stack trace:" || traceRe.MatchString(text)
}

// plainEntry returns the entries of a line of a log without PHP timestamps.
//
// A web server's line is reduced to the PHP text inside it. If the text after
// Apache's leading [...] groups starts with PHP's label, that is the entry,
// whatever it quotes. Otherwise each part after a "PHP message: " marker is an
// entry of its own, because nginx and Apache join several messages in one line.
// Any other line is one entry, as it is.
func plainEntry(line string) []string {
	line = strings.TrimSpace(line)
	text := line
	switch {
	case apacheRe.MatchString(line):
		rest := line
		for strings.HasPrefix(rest, "[") {
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				break
			}
			rest = strings.TrimLeft(rest[end+1:], " ")
		}
		if strings.HasPrefix(rest, "PHP ") && levelOf(rest) != levelOther {
			return []string{rest}
		}
		text = rest
	case !nginxRe.MatchString(line):
		return []string{line}
	}
	if msgs := phpMessages(text); len(msgs) > 0 {
		return msgs
	}
	return []string{line}
}

// phpMessages returns the parts of a line after each "PHP message: " marker.
// The last part ends at the closing quote the web server wrote after the
// messages, which is the quote just before the first marker: nginx writes
// `"PHP message: ..." while reading ...` and Apache `'PHP message: ...', referer`.
func phpMessages(text string) []string {
	parts := strings.Split(text, phpMessage)
	if len(parts) < 2 {
		return nil
	}
	msgs := parts[1:]
	if quote, ok := lastByte(parts[0]); ok && (quote == '"' || quote == '\'') {
		last := len(msgs) - 1
		if end := closingAfterMessage(msgs[last], quote); end >= 0 {
			msgs[last] = msgs[last][:end]
		}
	}
	for i := range msgs {
		msgs[i] = strings.TrimSpace(msgs[i])
	}
	return msgs
}

func lastByte(s string) (byte, bool) {
	if s == "" {
		return 0, false
	}
	return s[len(s)-1], true
}

// afterMessage is what a web server writes after the quote that closes the
// PHP messages: the end of the line, nginx's " while ..." or the ", client:" and
// ", referer:" of both.
var afterMessage = []string{" while ", ", client:", ", referer:"}

// closingAfterMessage returns the index of the quote that ends the messages in
// s, or -1. A quote inside a message is not followed by what a web server
// writes next, so it does not end it.
func closingAfterMessage(s string, quote byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] != quote {
			continue
		}
		rest := s[i+1:]
		if rest == "" || slices.ContainsFunc(afterMessage, func(p string) bool { return strings.HasPrefix(rest, p) }) {
			return i
		}
	}
	return -1
}

// location returns the zone named in a log, which can be "UTC", a name from
// the IANA database or an offset. A zone that can't be read is taken as UTC and
// remembered.
func (z *zoneCache) location(name string) *time.Location {
	if loc, ok := z.zones[name]; ok {
		return loc
	}
	loc := time.UTC
	switch m := offsetRe.FindStringSubmatch(name); {
	case m != nil:
		secs := atoi(m[2])*3600 + atoi(m[3])*60
		if m[1] == "-" {
			secs = -secs
		}
		loc = time.FixedZone(name, secs)
	case name == "UTC":
	case ianaSpelling(name):
		l, err := time.LoadLocation(name)
		if err == nil {
			loc = l
			break
		}
		z.unknown = append(z.unknown, name)
	default:
		z.unknown = append(z.unknown, name)
	}
	z.zones[name] = loc
	return loc
}

// allCapsZones are the zone names of the IANA database that have no lower case.
var allCapsZones = []string{
	"UTC", "GMT", "UCT", "CET", "EET", "MET", "WET", "EST", "MST", "HST", "NZ", "PRC", "ROC", "ROK", "GB",
	"EST5EDT", "CST6CDT", "MST7MDT", "PST8PDT", "GMT0", "GMT+0", "GMT-0", "NZ-CHAT", "W-SU",
}

// ianaSpelling reports whether name is spelled the way the IANA database does:
// each part starts with a capital and has lower case letters. Some machines
// find a zone file whatever its case, others don't, and a result must not
// depend on that. Etc/GMT+5, US/Pacific and the names in allCapsZones are the
// ones that are in capitals.
func ianaSpelling(name string) bool {
	// "Local" is the machine's own zone, which says nothing about the log's.
	if name == "Local" {
		return false
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if part == "" || part[0] < 'A' || part[0] > 'Z' {
			return false
		}
		hasLower := strings.ContainsAny(part, "abcdefghijklmnopqrstuvwxyz")
		allowed := (len(parts) == 1 && slices.Contains(allCapsZones, part)) ||
			parts[0] == "Etc" || (i == 0 && part == "US")
		if !hasLower && !allowed {
			return false
		}
	}
	return true
}

// atoi converts two ASCII digits.
func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// levelPrefixes maps the start of an entry, in lower case and without "php ",
// to its level. PHP's own labels end in a colon, so that "Notice board" is not
// a notice.
var levelPrefixes = []struct{ prefix, level string }{
	{"wordpress database error", levelDatabase},
	{"uncaught ", levelFatal},
	{"fatal error:", levelFatal},
	{"parse error:", levelFatal},
	{"catchable fatal error:", levelFatal},
	{"recoverable fatal error:", levelFatal},
	{"core error:", levelFatal},
	{"compile error:", levelFatal},
	{"warning:", levelWarning},
	{"core warning:", levelWarning},
	{"compile warning:", levelWarning},
	{"user warning:", levelWarning},
	{"notice:", levelNotice},
	{"user notice:", levelNotice},
	{"deprecated:", levelDeprecated},
	{"user deprecated:", levelDeprecated},
	{"strict standards:", levelDeprecated},
}

// levelOf classifies an entry by its first line, without the timestamp.
func levelOf(first string) string {
	s := strings.ToLower(strings.TrimSpace(first))
	s = strings.TrimPrefix(s, "php ")
	for _, p := range levelPrefixes {
		if strings.HasPrefix(s, p.prefix) {
			return p.level
		}
	}
	return levelOther
}

var (
	hexRe    = regexp.MustCompile(`\b(?:0x[0-9a-fA-F]+|[0-9a-fA-F]{8,})\b`)
	numberRe = regexp.MustCompile(`\d+`)
)

// maxQuoted is the longest quoted string normalize looks for.
const maxQuoted = 100

// normalize removes what varies between repeats of one error: quoted strings
// that contain a digit, hex IDs and numbers.
func normalize(first string) string {
	s := hexRe.ReplaceAllString(normalizeQuoted(first), "?")
	return numberRe.ReplaceAllString(s, "?")
}

// normalizeQuoted replaces a quoted string that holds a digit, such as a key
// or a table name with an ID in it, with an empty one. "width" has no digit and
// stays. A quote opens a string only when no letter or digit comes before it,
// and closes it only when none follows, so that the apostrophes of "can't" and
// "it's" do not make a string of the text between them.
func normalizeQuoted(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		if c == '"' || c == '\'' {
			if end := closingQuote(s, i); end > 0 {
				if strings.ContainsAny(s[i+1:end], "0123456789") {
					b.WriteString(s[i:i+1] + "?" + s[i:i+1])
				} else {
					b.WriteString(s[i : end+1])
				}
				i = end + 1
				continue
			}
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

// closingQuote returns the index of the quote that closes the string opened at
// s[i], or -1 if a quote at i opens none.
func closingQuote(s string, i int) int {
	if i > 0 && isAlnum(s[i-1]) {
		return -1
	}
	for j := i + 1; j < len(s) && j-i <= maxQuoted; j++ {
		if s[j] == '\n' {
			return -1
		}
		if s[j] == s[i] && (j+1 == len(s) || !isAlnum(s[j+1])) {
			return j
		}
	}
	return -1
}

func isAlnum(b byte) bool {
	return '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

// groupEntries groups entries that repeat the same error: the same level and
// the same first line once numbers, IDs and quoted IDs are removed. The result
// is ordered by level, then count, then last seen, then message, so it is the
// same on every run.
func groupEntries(entries []logEntry) []domain.LogGroup {
	type key struct{ level, first string }
	type acc struct {
		domain.LogGroup
		latest int // index of the entry the message comes from
	}
	var order []key
	byKey := map[key]*acc{}
	for i, e := range entries {
		k := key{e.level, normalize(e.first)}
		g, ok := byKey[k]
		if !ok {
			g = &acc{LogGroup: domain.LogGroup{Level: e.level}, latest: i}
			byKey[k] = g
			order = append(order, k)
		}
		g.Count++
		if !e.time.IsZero() {
			if g.FirstSeen.IsZero() || e.time.Before(g.FirstSeen) {
				g.FirstSeen = e.time
			}
			// On a tie the later line wins: it is the more recent one.
			if !e.time.Before(g.LastSeen) {
				g.LastSeen = e.time
				g.latest = i
			}
		} else if g.LastSeen.IsZero() {
			g.latest = i
		}
	}

	groups := make([]domain.LogGroup, len(order))
	for i, k := range order {
		g := byKey[k]
		g.Message = cutChars(entries[g.latest].first, maxGroupMessage)
		groups[i] = g.LogGroup
	}
	slices.SortStableFunc(groups, func(a, b domain.LogGroup) int {
		return cmp.Or(
			cmp.Compare(slices.Index(levelOrder, a.Level), slices.Index(levelOrder, b.Level)),
			cmp.Compare(b.Count, a.Count),
			b.LastSeen.Compare(a.LastSeen),
			strings.Compare(a.Message, b.Message))
	})
	return groups
}

// cutChars shortens s to n characters, with "..." when it cut something.
func cutChars(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
