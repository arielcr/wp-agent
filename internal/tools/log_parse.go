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
	levelFatal      = "fatal"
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

// stampRe matches the start of an entry: "[19-Dec-2026 10:00:00 UTC] message".
var stampRe = regexp.MustCompile(`^\[(\d{2}-[A-Za-z]{3}-\d{4} \d{2}:\d{2}:\d{2}) ([^\]]+)\] ?(.*)$`)

// offsetRe matches a zone written as an offset, such as "+02:00".
var offsetRe = regexp.MustCompile(`^([+-])(\d{2}):?(\d{2})$`)

// logEntry is one entry of a PHP error log: a line that starts with a
// timestamp and the lines that follow it, such as a stack trace.
type logEntry struct {
	// time is in UTC, or the zero time when the entry has no timestamp.
	time  time.Time
	level string
	// first is the first line without the timestamp.
	first string
	// text is the whole entry, timestamp included.
	text string
}

// parseEntries splits a log into entries. A line that is not an entry's first
// belongs to the entry before it.
//
// Lines before the first timestamp have no entry to belong to. If cut is true,
// the log is the end of a longer file, so they are the rest of an entry that
// was cut and are dropped. Otherwise each non-empty one is an entry of its own,
// with a zero time: that is also how a log in another format is read.
func parseEntries(log string, cut bool) []logEntry {
	var (
		entries []logEntry
		zones   = zoneCache{}
		lines   []string
		cur     *logEntry
	)
	flush := func() {
		if cur == nil {
			return
		}
		cur.text = strings.TrimRight(strings.Join(lines, "\n"), "\n ")
		entries = append(entries, *cur)
		cur, lines = nil, nil
	}
	seenStamp := false
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(line, "\r")
		if t, rest, ok := zones.parseStamp(line); ok {
			flush()
			seenStamp = true
			cur = &logEntry{time: t, level: levelOf(rest), first: rest}
			lines = []string{line}
			continue
		}
		switch {
		case cur != nil:
			lines = append(lines, line)
		case !seenStamp && !cut && strings.TrimSpace(line) != "":
			line = strings.TrimSpace(line)
			entries = append(entries, logEntry{level: levelOf(line), first: line, text: line})
		}
	}
	flush()
	return entries
}

// zoneCache loads each time zone once per log.
type zoneCache map[string]*time.Location

// parseStamp reads a line that starts an entry. It returns the time in UTC and
// the rest of the line.
func (z zoneCache) parseStamp(line string) (t time.Time, rest string, ok bool) {
	m := stampRe.FindStringSubmatch(line)
	if m == nil {
		return time.Time{}, "", false
	}
	t, err := time.ParseInLocation(stampLayout, m[1], z.location(m[2]))
	if err != nil {
		return time.Time{}, "", false
	}
	return t.UTC(), m[3], true
}

// location returns the zone named in a log, which can be "UTC", a name from
// the IANA database or an offset. A zone that can't be read is taken as UTC.
func (z zoneCache) location(name string) *time.Location {
	if loc, ok := z[name]; ok {
		return loc
	}
	loc := time.UTC
	if m := offsetRe.FindStringSubmatch(name); m != nil {
		secs := atoi(m[2])*3600 + atoi(m[3])*60
		if m[1] == "-" {
			secs = -secs
		}
		loc = time.FixedZone(name, secs)
	} else if name != "Local" {
		// "Local" is the machine's zone, which says nothing about the log's.
		if l, err := time.LoadLocation(name); err == nil {
			loc = l
		}
	}
	z[name] = loc
	return loc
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
	// quotedRe matches a quoted string that holds a digit, such as a key or a
	// table name with an ID in it. "width" has none and stays as it is.
	quotedRe = regexp.MustCompile(`"[^"\n]{0,100}"|'[^'\n]{0,100}'`)
	hexRe    = regexp.MustCompile(`\b(?:0x[0-9a-fA-F]+|[0-9a-fA-F]{8,})\b`)
	numberRe = regexp.MustCompile(`\d+`)
	digitRe  = regexp.MustCompile(`\d`)
)

// normalize removes what varies between repeats of one error: numbers, hex IDs
// and quoted strings that contain a digit.
func normalize(first string) string {
	s := quotedRe.ReplaceAllStringFunc(first, func(q string) string {
		if digitRe.MatchString(q) {
			return q[:1] + "?" + q[len(q)-1:]
		}
		return q
	})
	s = hexRe.ReplaceAllString(s, "?")
	return numberRe.ReplaceAllString(s, "?")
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
