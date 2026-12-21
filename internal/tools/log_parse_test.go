package tools

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // zone names work on machines without a zone database

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupEntriesKeepsStackTraceTogether(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme() in /srv/a.php:12\n" +
		"Stack trace:\n#0 /srv/b.php(3): run()\n#1 {main}\n  thrown in /srv/a.php on line 12\n" +
		"[20-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme() in /srv/a.php:12\n"
	entries := parseEntries(log, false)
	require.Len(t, entries, 2)
	assert.Contains(t, entries[0].text, "#1 {main}")
	assert.NotContains(t, entries[1].text, "Stack trace")

	groups := groupEntries(entries)
	require.Len(t, groups, 1)
	assert.Equal(t, 2, groups[0].Count)
	assert.Equal(t, "fatal", groups[0].Level)
	assert.Equal(t, time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC), groups[0].FirstSeen)
	assert.Equal(t, time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), groups[0].LastSeen)
	assert.Equal(t, "PHP Fatal error:  Uncaught Error: Call to undefined function acme() in /srv/a.php:12", groups[0].Message)
}

func TestParseEntriesWithoutTimestamps(t *testing.T) {
	entries := parseEntries("first line\n\n  second line  \nthird\n", false)
	require.Len(t, entries, 3, "every non-empty line is an entry")
	for _, e := range entries {
		assert.True(t, e.time.IsZero())
	}
	assert.Equal(t, "second line", entries[1].first)
}

func TestParseEntriesWindowCut(t *testing.T) {
	log := "tail of a cut line\n#3 {main}\n" +
		"[19-Dec-2026 10:00:00 UTC] PHP Warning:  a\n" +
		"[19-Dec-2026 10:00:01 UTC] PHP Warning:  b\n"

	cut := parseEntries(log, true)
	require.Len(t, cut, 2, "everything before the first timestamp is dropped")
	assert.Equal(t, "PHP Warning:  a", cut[0].first)

	whole := parseEntries(log, false)
	assert.Len(t, whole, 4, "an uncut log keeps lines before the first timestamp as entries of their own")
}

func TestParseEntriesCRLFAndTrailingBlankLines(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  a\r\nmore\r\n\r\n\r\n[19-Dec-2026 10:00:01 UTC] PHP Warning:  b\r\n"
	entries := parseEntries(log, false)
	require.Len(t, entries, 2)
	assert.Equal(t, "[19-Dec-2026 10:00:00 UTC] PHP Warning:  a\nmore", entries[0].text)
}

func TestParseEntriesZones(t *testing.T) {
	tests := []struct {
		zone string
		want time.Time
	}{
		{"UTC", time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)},
		{"America/New_York", time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)},
		{"Europe/Madrid", time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)},
		{"+02:00", time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)},
		{"-05:30", time.Date(2026, 12, 19, 15, 30, 0, 0, time.UTC)},
		{"Not/AZone", time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)},
		{"Local", time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)},
		{"EST", time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		t.Run(tt.zone, func(t *testing.T) {
			entries := parseEntries("[19-Dec-2026 10:00:00 "+tt.zone+"] PHP Warning:  x\n", false)
			require.Len(t, entries, 1)
			assert.True(t, tt.want.Equal(entries[0].time), "got %s, want %s", entries[0].time, tt.want)
			assert.Equal(t, time.UTC, entries[0].time.Location(), "times are in UTC")
		})
	}
}

func TestParseEntriesBadDateIsNotATimestamp(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  a\n[99-Foo-2026 10:00:00 UTC] part of the entry\n"
	entries := parseEntries(log, false)
	require.Len(t, entries, 1)
	assert.Contains(t, entries[0].text, "part of the entry")
}

func TestLevels(t *testing.T) {
	tests := []struct {
		line string
		want string
	}{
		{"PHP Fatal error:  Uncaught Error: x in /a.php:1", "fatal"},
		{"PHP Fatal error:  Allowed memory size of 1 bytes exhausted", "fatal"},
		{"PHP Parse error:  syntax error, unexpected '}' in /a.php on line 3", "fatal"},
		{"PHP Catchable fatal error:  Object could not be converted", "fatal"},
		{"Uncaught Exception: boom", "fatal"},
		{"PHP Warning:  Undefined array key \"x\"", "warning"},
		{"PHP Notice:  Undefined variable $x", "notice"},
		{"PHP Deprecated:  strpos(): Passing null", "deprecated"},
		{"WordPress database error Table 'wp_x' doesn't exist for query SELECT 1", "database"},
		{"PHP Stack trace:", "other"},
		{"something else entirely", "other"},
		// The word is not at the start: the message is about something else.
		{"PHP Warning:  Fatal error handler registered", "warning"},
		{"Notice board updated", "other"},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			entries := parseEntries("[19-Dec-2026 10:00:00 UTC] "+tt.line+"\n", false)
			require.Len(t, entries, 1)
			assert.Equal(t, tt.want, entries[0].level)
		})
	}
}

func TestGroupingNormalization(t *testing.T) {
	tests := []struct {
		name       string
		a, b       string
		wantSingle bool
	}{
		{"line numbers", "PHP Warning:  x in /a.php on line 88", "PHP Warning:  x in /a.php on line 91", true},
		{"counts", "PHP Warning:  5 items", "PHP Warning:  12 items", true},
		{"hex ids", "PHP Warning:  no row for 9f86d081884c7d65", "PHP Warning:  no row for 5994471abb01112a", true},
		{"0x ids", "PHP Warning:  at 0x7f3a2c", "PHP Warning:  at 0x1", true},
		{"quoted ids", `PHP Warning:  Undefined array key "item_42"`, `PHP Warning:  Undefined array key "item_7"`, true},
		{"single quoted ids", "WordPress database error Table 'wp_17_posts' doesn't exist", "WordPress database error Table 'wp_3_posts' doesn't exist", true},
		{"quoted words stay apart", `PHP Warning:  Undefined array key "width"`, `PHP Warning:  Undefined array key "height"`, false},
		{"other words stay apart", "PHP Warning:  a", "PHP Warning:  b", false},
		{"short hex-looking words stay apart", "PHP Warning:  bad cafe", "PHP Warning:  bad face", false},
		{"levels stay apart", "PHP Warning:  x", "PHP Notice:  x", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := "[19-Dec-2026 10:00:00 UTC] " + tt.a + "\n[19-Dec-2026 10:00:01 UTC] " + tt.b + "\n"
			groups := groupEntries(parseEntries(log, false))
			if tt.wantSingle {
				require.Len(t, groups, 1)
				assert.Equal(t, 2, groups[0].Count)
				return
			}
			assert.Len(t, groups, 2)
		})
	}
}

func TestGroupMessageIsTheLatestEntrys(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  value 1 in /a.php on line 1\n" +
		"[21-Dec-2026 10:00:00 UTC] PHP Warning:  value 2 in /a.php on line 2\n" +
		"[20-Dec-2026 10:00:00 UTC] PHP Warning:  value 3 in /a.php on line 3\n"
	groups := groupEntries(parseEntries(log, false))
	require.Len(t, groups, 1)
	assert.Equal(t, "PHP Warning:  value 2 in /a.php on line 2", groups[0].Message)
	assert.Equal(t, time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC), groups[0].LastSeen)
	assert.Equal(t, time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC), groups[0].FirstSeen)
}

func TestGroupOrder(t *testing.T) {
	log := strings.Join([]string{
		"[19-Dec-2026 10:00:00 UTC] PHP Notice:  n",
		"[19-Dec-2026 10:00:01 UTC] PHP Deprecated:  d",
		"[19-Dec-2026 10:00:02 UTC] PHP Deprecated:  d",
		"[19-Dec-2026 10:00:03 UTC] WordPress database error db",
		"[19-Dec-2026 10:00:04 UTC] PHP Warning:  w-old",
		"[20-Dec-2026 10:00:05 UTC] PHP Warning:  w-new",
		"[20-Dec-2026 10:00:06 UTC] PHP Warning:  w-frequent",
		"[20-Dec-2026 10:00:07 UTC] PHP Warning:  w-frequent",
		"[19-Dec-2026 10:00:08 UTC] PHP Fatal error:  boom",
		"[19-Dec-2026 10:00:09 UTC] other",
		"[19-Dec-2026 10:00:10 UTC] PHP Warning:  a-same-time",
		"[20-Dec-2026 10:00:05 UTC] PHP Warning:  b-same-time",
	}, "\n") + "\n"
	var got []string
	for _, g := range groupEntries(parseEntries(log, false)) {
		got = append(got, g.Message)
	}
	assert.Equal(t, []string{
		"PHP Fatal error:  boom",
		// Warnings: most frequent first, then the most recent, then by message.
		"PHP Warning:  w-frequent",
		"PHP Warning:  b-same-time", "PHP Warning:  w-new", "PHP Warning:  a-same-time", "PHP Warning:  w-old",
		"PHP Notice:  n",
		"PHP Deprecated:  d",
		"WordPress database error db",
		"other",
	}, got)
}

func TestGroupOrderIsStable(t *testing.T) {
	var b strings.Builder
	for i := range 30 {
		b.WriteString("[19-Dec-2026 10:00:00 UTC] PHP Warning:  distinct word " + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "\n")
	}
	first := groupEntries(parseEntries(b.String(), false))
	for range 10 {
		assert.Equal(t, first, groupEntries(parseEntries(b.String(), false)))
	}
}

func TestGroupWithoutTimes(t *testing.T) {
	groups := groupEntries(parseEntries("something broke 1\nsomething broke 2\n", false))
	require.Len(t, groups, 1)
	assert.Equal(t, 2, groups[0].Count)
	assert.True(t, groups[0].FirstSeen.IsZero())
	assert.True(t, groups[0].LastSeen.IsZero())
}

func TestGroupMessageIsCapped(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  " + strings.Repeat("é", 5000) + "\n"
	groups := groupEntries(parseEntries(log, false))
	require.Len(t, groups, 1)
	assert.LessOrEqual(t, len([]rune(groups[0].Message)), maxGroupMessage+len("..."))
	assert.True(t, strings.HasSuffix(groups[0].Message, "..."))
}
