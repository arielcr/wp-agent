package tools

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // zone names work on machines without a zone database

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// entriesOf parses a log and returns its entries.
func entriesOf(log string, cut bool) []logEntry { return parseLog(log, cut).entries }

func TestGroupEntriesKeepsStackTraceTogether(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme() in /srv/a.php:12\n" +
		"Stack trace:\n#0 /srv/b.php(3): run()\n#1 {main}\n  thrown in /srv/a.php on line 12\n" +
		"[20-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme() in /srv/a.php:12\n"
	entries := entriesOf(log, false)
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
	entries := entriesOf("first line\n\n  second line  \nthird\n", false)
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

	cut := entriesOf(log, true)
	require.Len(t, cut, 2, "everything before the first timestamp is dropped")
	assert.Equal(t, "PHP Warning:  a", cut[0].first)

	whole := entriesOf(log, false)
	assert.Len(t, whole, 4, "an uncut log keeps lines before the first timestamp as entries of their own")
}

func TestParseEntriesCRLFAndTrailingBlankLines(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  a\r\nmore\r\n\r\n\r\n[19-Dec-2026 10:00:01 UTC] PHP Warning:  b\r\n"
	entries := entriesOf(log, false)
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
		{"ROK", time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		t.Run(tt.zone, func(t *testing.T) {
			entries := entriesOf("[19-Dec-2026 10:00:00 "+tt.zone+"] PHP Warning:  x\n", false)
			require.Len(t, entries, 1)
			assert.True(t, tt.want.Equal(entries[0].time), "got %s, want %s", entries[0].time, tt.want)
			assert.Equal(t, time.UTC, entries[0].time.Location(), "times are in UTC")
		})
	}
}

func TestParseEntriesBadDateIsNotATimestamp(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  a\n[99-Foo-2026 10:00:00 UTC] part of the entry\n"
	entries := entriesOf(log, false)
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
		{"PHP Fatal error:  Uncaught Exception: user raised", "fatal"},
		{"PHP Recoverable fatal error:  Object of class X could not be converted to string", "fatal"},
		{"PHP Core error:  x", "fatal"},
		{"PHP Core warning:  x", "warning"},
		{"PHP Compile error:  x", "fatal"},
		{"PHP Compile warning:  x", "warning"},
		{"PHP User warning:  x", "warning"},
		{"PHP User notice:  x", "notice"},
		{"PHP Strict Standards:  Declaration of A::b() should be compatible", "deprecated"},
		{"PHP User Deprecated:  x", "deprecated"},
		{"PHP Stack trace:", "other"},
		{"something else entirely", "other"},
		// The word is not at the start: the message is about something else.
		{"PHP Warning:  Fatal error handler registered", "warning"},
		{"Notice board updated", "other"},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			entries := entriesOf("[19-Dec-2026 10:00:00 UTC] "+tt.line+"\n", false)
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
			groups := groupEntries(entriesOf(log, false))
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
	groups := groupEntries(entriesOf(log, false))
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
	for _, g := range groupEntries(entriesOf(log, false)) {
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
	first := groupEntries(entriesOf(b.String(), false))
	for range 10 {
		assert.Equal(t, first, groupEntries(entriesOf(b.String(), false)))
	}
}

func TestGroupWithoutTimes(t *testing.T) {
	groups := groupEntries(entriesOf("something broke 1\nsomething broke 2\n", false))
	require.Len(t, groups, 1)
	assert.Equal(t, 2, groups[0].Count)
	assert.True(t, groups[0].FirstSeen.IsZero())
	assert.True(t, groups[0].LastSeen.IsZero())
}

func TestGroupMessageIsCapped(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  " + strings.Repeat("é", 5000) + "\n"
	groups := groupEntries(entriesOf(log, false))
	require.Len(t, groups, 1)
	assert.LessOrEqual(t, len([]rune(groups[0].Message)), maxGroupMessage+len("..."))
	assert.True(t, strings.HasSuffix(groups[0].Message, "..."))
}

func TestGroupingQuotesAndApostrophes(t *testing.T) {
	tests := []struct {
		name       string
		a, b       string
		wantSingle bool
	}{
		{"contractions with different plugins", "PHP Fatal error:  Can't load plugin alpha-1 because it's broken", "PHP Fatal error:  Can't load plugin beta-2 because it's broken", false},
		{"contractions, same plugin", "PHP Fatal error:  Can't load plugin alpha-1 because it's broken", "PHP Fatal error:  Can't load plugin alpha-2 because it's broken", true},
		{"single quoted ID", "PHP Warning:  no row 'acme_123' found", "PHP Warning:  no row 'acme_9' found", true},
		{"double quoted ID", `PHP Warning:  bad session "session-42" here`, `PHP Warning:  bad session "session-7" here`, true},
		{"quote at the end", `PHP Warning:  Undefined array key "item_1"`, `PHP Warning:  Undefined array key "item_2"`, true},
		{"quoted words stay apart", "PHP Warning:  no row 'alpha' found", "PHP Warning:  no row 'beta' found", false},
		{"an apostrophe then a quote", `PHP Warning:  it's "a_1" or "b_2" here`, `PHP Warning:  it's "a_9" or "b_8" here`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := "[19-Dec-2026 10:00:00 UTC] " + tt.a + "\n[19-Dec-2026 10:00:01 UTC] " + tt.b + "\n"
			groups := groupEntries(entriesOf(log, false))
			if tt.wantSingle {
				assert.Len(t, groups, 1)
			} else {
				assert.Len(t, groups, 2)
			}
		})
	}
}

func TestParseEntriesCutLogWithoutAnyTimestamp(t *testing.T) {
	entries := entriesOf("rt of a line\nsecond line\nthird line\n", true)
	require.Len(t, entries, 2, "only the first, partial line is dropped")
	assert.Equal(t, "second line", entries[0].first)
}

func TestParseEntriesWebServerFormats(t *testing.T) {
	tests := []struct {
		name      string
		log       string
		wantLevel string
		wantFirst string
		wantTime  time.Time
	}{
		{
			name:      "apache",
			log:       "[Sun Dec 20 10:00:00.123 2026] [php:error] [pid 7] PHP Fatal error:  x in /a.php:1\n",
			wantLevel: "fatal", wantFirst: "PHP Fatal error:  x in /a.php:1",
		},
		{
			name:      "apache with a client",
			log:       "[Sun Dec 20 10:00:00.123 2026] [php:warn] [pid 7] [client 10.0.0.1:5] PHP Warning:  y on line 3\n",
			wantLevel: "warning", wantFirst: "PHP Warning:  y on line 3",
		},
		{
			name:      "PHP message inside another line",
			log:       "[Sun Dec 20 10:00:00.123 2026] [proxy_fcgi:error] [pid 7] AH01071: Got error 'PHP message: PHP Notice:  z on line 4'\n",
			wantLevel: "notice", wantFirst: "PHP Notice:  z on line 4",
		},
		{
			name:      "nginx",
			log:       "2026/12/20 10:00:00 [error] 1#1: *2 FastCGI sent in stderr: \"PHP message: PHP Fatal error:  q in /a.php:1\" while reading\n",
			wantLevel: "fatal", wantFirst: "PHP Fatal error:  q in /a.php:1",
		},
		{
			name:      "php-fpm without a zone",
			log:       "[19-Dec-2026 10:05:00] WARNING: [pool www] child 12 said into stderr: \"NOTICE: PHP message: PHP Fatal error:  x in /a.php:1\"\n",
			wantLevel: "fatal", wantFirst: "PHP Fatal error:  x in /a.php:1\"",
			wantTime: time.Date(2026, 12, 19, 10, 5, 0, 0, time.UTC),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := entriesOf(tt.log, false)
			require.Len(t, entries, 1)
			assert.Equal(t, tt.wantLevel, entries[0].level)
			assert.Equal(t, tt.wantFirst, entries[0].first)
			assert.True(t, tt.wantTime.Equal(entries[0].time), "time %s", entries[0].time)
		})
	}

	t.Run("in another format every line is an entry of its own", func(t *testing.T) {
		log := "[Sun Dec 20 10:00:00.123 2026] [php:error] [pid 7] PHP Fatal error:  x\n#0 /a.php(1): run()\n#1 {main}\n"
		entries := entriesOf(log, false)
		require.Len(t, entries, 3)
		assert.Equal(t, "fatal", entries[0].level)
		assert.Equal(t, "other", entries[1].level)
	})
	t.Run("brackets without PHP stay plain lines", func(t *testing.T) {
		entries := entriesOf("[core:notice] [pid 1] AH00094: Command line\n", false)
		require.Len(t, entries, 1)
		assert.Equal(t, "other", entries[0].level)
		assert.Equal(t, "[core:notice] [pid 1] AH00094: Command line", entries[0].first)
	})
}

func TestParseEntriesXdebugTraceBelongsToTheEntryBefore(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Fatal error:  boom in /a.php on line 1\n" +
		"[19-Dec-2026 10:00:00 UTC] PHP Stack trace:\n" +
		"[19-Dec-2026 10:00:00 UTC] PHP   1. {main}() /a.php:0\n" +
		"[19-Dec-2026 10:00:00 UTC] PHP  12. foo() /b.php:3\n" +
		"[19-Dec-2026 10:00:01 UTC] PHP Warning:  next\n"
	entries := entriesOf(log, false)
	require.Len(t, entries, 2)
	assert.Contains(t, entries[0].text, "PHP  12. foo()")
	assert.Equal(t, "warning", entries[1].level)
}

func TestParseLogDecidesTheFormatOncePerFile(t *testing.T) {
	t.Run("PHP message inside a PHP entry is ordinary text", func(t *testing.T) {
		log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  foo PHP message: PHP Fatal error:  x in a.php\n"
		entries := entriesOf(log, false)
		require.Len(t, entries, 1)
		assert.Equal(t, "warning", entries[0].level)
		assert.True(t, strings.HasPrefix(entries[0].first, "PHP Warning:  foo"))
	})
	t.Run("PHP message in a trace line does not start an entry", func(t *testing.T) {
		log := "[19-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: x\nStack trace:\n#0 foo(PHP message: PHP Warning: y)\n#1 {main}\n"
		entries := entriesOf(log, false)
		require.Len(t, entries, 1)
		assert.Equal(t, "fatal", entries[0].level)
	})
	t.Run("web server looking lines inside an entry belong to it", func(t *testing.T) {
		log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  dump\nArray\n(\n" +
			"    [0] => [Sun Dec 20 10:00:00 2026] PHP Fatal error: nope\n" +
			"[1] PHP Fatal error: y\n" +
			"2026/12/20 10:00:00 [error] 1#1: PHP message: PHP Fatal error:  z\n)\n"
		entries := entriesOf(log, false)
		require.Len(t, entries, 1)
		assert.Equal(t, "warning", entries[0].level)
		assert.Contains(t, entries[0].text, "[1] PHP Fatal error: y")
	})
	t.Run("a PHP message text outside php-fpm lines is not unwrapped", func(t *testing.T) {
		// A timestamp without a zone, but not followed by a level and a pool.
		log := "[19-Dec-2026 10:05:00] PHP Warning:  q PHP message: PHP Fatal error:  x\n"
		entries := entriesOf(log, false)
		require.Len(t, entries, 1)
		assert.Equal(t, "warning", entries[0].level)
	})
}

func TestParseLogFormats(t *testing.T) {
	utc := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.UTC) }
	tests := []struct {
		name       string
		log        string
		wantLevels []string
		wantFirsts []string
		wantTimes  []time.Time
	}{
		{
			name: "PHP",
			log: "[19-Dec-2026 10:00:00 UTC] PHP Warning:  a in /x.php on line 1\n" +
				"[19-Dec-2026 10:01:00 UTC] PHP Fatal error:  Uncaught Error: b in /x.php:2\nStack trace:\n#0 {main}\n  thrown in /x.php on line 2\n" +
				"[19-Dec-2026 10:02:00 UTC] PHP Notice:  c\n",
			wantLevels: []string{"warning", "fatal", "notice"},
			wantFirsts: []string{"PHP Warning:  a in /x.php on line 1", "PHP Fatal error:  Uncaught Error: b in /x.php:2", "PHP Notice:  c"},
			wantTimes:  []time.Time{utc(19, 10, 0), utc(19, 10, 1), utc(19, 10, 2)},
		},
		{
			name: "php-fpm",
			log: "[19-Dec-2026 10:05:00] NOTICE: fpm is running, pid 1\n" +
				"[19-Dec-2026 10:05:01] WARNING: [pool www] child 12 said into stderr: \"PHP message: PHP Warning:  a in /x.php on line 1\"\n" +
				"[19-Dec-2026 10:05:02] WARNING: [pool www] child 12 said into stderr: \"NOTICE: PHP message: PHP Fatal error:  b in /x.php:2\"\n",
			wantLevels: []string{"notice", "warning", "fatal"},
			wantFirsts: []string{"NOTICE: fpm is running, pid 1", "PHP Warning:  a in /x.php on line 1\"", "PHP Fatal error:  b in /x.php:2\""},
			wantTimes: []time.Time{
				time.Date(2026, 12, 19, 10, 5, 0, 0, time.UTC), time.Date(2026, 12, 19, 10, 5, 1, 0, time.UTC), time.Date(2026, 12, 19, 10, 5, 2, 0, time.UTC),
			},
		},
		{
			name: "Apache",
			log: "[Sun Dec 20 10:00:00.123456 2026] [core:notice] [pid 1] AH00094: Command line: apache2\n" +
				"[Sun Dec 20 10:00:01.123456 2026] [php:error] [pid 7] [client 10.0.0.1:5] PHP Fatal error:  a in /x.php:1\n" +
				"[Sun Dec 20 10:00:02.123456 2026] [proxy_fcgi:error] [pid 7] AH01071: Got error 'PHP message: PHP Warning:  b on line 3'\n",
			wantLevels: []string{"other", "fatal", "warning"},
			wantFirsts: []string{
				"[Sun Dec 20 10:00:00.123456 2026] [core:notice] [pid 1] AH00094: Command line: apache2",
				"PHP Fatal error:  a in /x.php:1", "PHP Warning:  b on line 3",
			},
			wantTimes: []time.Time{{}, {}, {}},
		},
		{
			name: "nginx",
			log: "2026/12/20 10:00:00 [notice] 1#1: start worker processes\n" +
				"2026/12/20 10:00:01 [error] 7#7: *2 FastCGI sent in stderr: \"PHP message: PHP Fatal error:  a in /x.php:1\" while reading response header\n" +
				"2026/12/20 10:00:02 [error] 7#7: *3 FastCGI sent in stderr: \"PHP message: PHP Notice:  b\"\n",
			wantLevels: []string{"other", "fatal", "notice"},
			wantFirsts: []string{
				"2026/12/20 10:00:00 [notice] 1#1: start worker processes",
				"PHP Fatal error:  a in /x.php:1", "PHP Notice:  b",
			},
			wantTimes: []time.Time{{}, {}, {}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := entriesOf(tt.log, false)
			require.Len(t, entries, len(tt.wantLevels))
			for i, e := range entries {
				assert.Equal(t, tt.wantLevels[i], e.level, "level of entry %d", i)
				assert.Equal(t, tt.wantFirsts[i], e.first, "first line of entry %d", i)
				assert.True(t, tt.wantTimes[i].Equal(e.time), "time of entry %d: %s", i, e.time)
			}
		})
	}
}

func TestParseLogPHPLogQuotingOtherFormats(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  bad header in /x.php on line 1\n" +
		"Request log: [Sun Dec 20 10:00:00.123 2026] [php:error] [pid 7] PHP Fatal error:  apache\n" +
		"[Sun Dec 20 10:00:00.123 2026] [php:error] [pid 7] PHP Fatal error:  apache again\n" +
		"2026/12/20 10:00:00 [error] 1#1: *1 FastCGI sent in stderr: \"PHP message: PHP Fatal error:  nginx\"\n" +
		"[19-Dec-2026 10:01:00 Europe/Madrid] PHP Notice:  next\n"
	entries := entriesOf(log, false)
	require.Len(t, entries, 2)
	assert.Equal(t, "warning", entries[0].level)
	assert.Contains(t, entries[0].text, "nginx")
	assert.Equal(t, "notice", entries[1].level)
}

func TestParseLogCutPHPLogWithoutAStampInAnotherFormat(t *testing.T) {
	log := "00 2026] [php:error] cut line\n2026/12/20 10:00:01 [error] 7#7: \"PHP message: PHP Fatal error:  a\"\n"
	entries := entriesOf(log, true)
	require.Len(t, entries, 1)
	assert.Equal(t, "fatal", entries[0].level)
}

func TestParseLogWebServerMessages(t *testing.T) {
	type want struct{ level, first string }
	tests := []struct {
		name string
		line string
		want []want
	}{
		{
			name: "an Apache warning that quotes a fatal stays a warning",
			line: "[Sun Dec 20 10:00:00.123 2026] [php:warn] [pid 7] PHP Warning:  saw 'PHP message: PHP Fatal error:  zzz'",
			want: []want{{"warning", "PHP Warning:  saw 'PHP message: PHP Fatal error:  zzz'"}},
		},
		{
			name: "AH01071 with two messages",
			line: "[Sun Dec 20 10:00:00.123 2026] [proxy_fcgi:error] [pid 7] [client 1.2.3.4:5] AH01071: Got error " +
				"'PHP message: PHP Warning:  a in /x.php on line 1PHP message: PHP Fatal error:  b in /y.php on line 2', referer: http://example.com/",
			want: []want{{"warning", "PHP Warning:  a in /x.php on line 1"}, {"fatal", "PHP Fatal error:  b in /y.php on line 2"}},
		},
		{
			name: "nginx with two messages and trailing text",
			line: "2026/12/20 10:00:00 [error] 7#7: *2 FastCGI sent in stderr: \"PHP message: PHP Warning:  a in /x.php on line 1" +
				"PHP message: PHP Fatal error:  b in /y.php on line 2\" while reading response header from upstream, client: 10.0.0.1, request: \"GET / HTTP/1.1\"",
			want: []want{{"warning", "PHP Warning:  a in /x.php on line 1"}, {"fatal", "PHP Fatal error:  b in /y.php on line 2"}},
		},
		{
			name: "nginx with one message and trailing text",
			line: "2026/12/20 10:00:00 [error] 7#7: *2 FastCGI sent in stderr: \"PHP message: PHP Fatal error:  a in /x.php on line 1\" while reading response header from upstream, client: 10.0.0.1",
			want: []want{{"fatal", "PHP Fatal error:  a in /x.php on line 1"}},
		},
		{
			name: "a message with quotes inside is not cut at them",
			line: "2026/12/20 10:00:00 [error] 7#7: *2 FastCGI sent in stderr: \"PHP message: PHP Warning:  Undefined array key \"width\" in /x.php on line 1\" while reading response header from upstream",
			want: []want{{"warning", "PHP Warning:  Undefined array key \"width\" in /x.php on line 1"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := entriesOf(tt.line+"\n", false)
			require.Len(t, entries, len(tt.want))
			for i, w := range tt.want {
				assert.Equal(t, w.level, entries[i].level)
				assert.Equal(t, w.first, entries[i].first)
				assert.True(t, entries[i].time.IsZero())
				assert.Equal(t, tt.line, entries[i].text, "the whole line stays searchable")
			}
		})
	}
}
