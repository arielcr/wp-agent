package sanitize_test

import (
	"fmt"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/sanitize"
)

func TestText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		// Masking.
		{"define constant", `define('DB_PASSWORD', 'hunter2')`, `define('DB_PASSWORD', '[redacted]')`},
		{"define constant double quotes", `define( "AUTH_SALT", "s3cr3t value" );`, `define( "AUTH_SALT", "[redacted]" );`},
		{"define constant with KEY", `define('SECURE_AUTH_KEY','abc');`, `define('SECURE_AUTH_KEY','[redacted]');`},
		{"array entry", `'api_token' => 'abc123',`, `'api_token' => '[redacted]',`},
		{"url credentials", `https://bob:pw@example.com/x`, `https://[redacted]@example.com/x`},
		{"url user only", `ftp://deploy@example.com/x`, `ftp://[redacted]@example.com/x`},
		{"authorization header", `Authorization: Bearer abc.def`, `Authorization: [redacted]`},
		{"cookie header", `GET / Cookie: wordpress_logged_in=abc; other=1`, `GET / Cookie: [redacted]`},
		{"set-cookie header", "Set-Cookie: sid=abc; HttpOnly\nnext line", "Set-Cookie: [redacted]\nnext line"},
		{"json header", `{"Authorization": "Bearer abc"}`, `{"Authorization": [redacted]`},
		{"api key pair", `api_key=sk-ant-abc123&x=1`, `api_key=[redacted]&x=1`},
		{"password pair upper", `DB_PASSWORD=hunter2 other`, `DB_PASSWORD=[redacted] other`},
		{"colon pair", `client_secret: abc123`, `client_secret: [redacted]`},
		{"quoted pair", `pwd="two words"`, `pwd=[redacted]`},
		{"access key pair", `access_key=AbCdEf`, `access_key=[redacted]`},
		{"openai-style token", `leaked sk-fake0000000000000000 here`, `leaked [redacted] here`},
		{"github token", `ghp_fake0000000000000000000000 end`, `[redacted] end`},
		{"github fine-grained token", `github_pat_fake00000000000000000000`, `[redacted]`},
		{"aws key id", `key AKIAFAKE0000000000XX.`, `key [redacted].`},
		{"slack token", `xoxb-fake-0000000000-0000`, `[redacted]`},
		{"email", `mail to jane@example.com failed`, `mail to [email] failed`},

		// Cleaning.
		{"ansi colors and bell", "\x1b[31mred\x1b[0m\a", `red`},
		{"osc window title", "\x1b]0;evil title\x07shown", `shown`},
		{"osc terminated by st", "\x1b]8;;http://x\x1b\\link", `link`},
		{"other control chars", "a\x00b\x7fc\x01d", `abcd`},
		{"c1 control", "a\u009bb", `ab`},
		{"keeps newline and tab", "a\tb\nc", "a\tb\nc"},
		{"crlf", "a\r\nb", "a\nb"},
		{"lone cr", "downloading 10%\rdone", "downloading 10%done"},
		{"bidi override", "file\u202egpj.exe", `filegpj.exe`},
		{"invalid utf8", "a\xffb", "a\uFFFDb"},
		{"clean before mask", "pass\x00word=hunter2", `password=[redacted]`},
		{"split by zero width space", "api_\u200bkey=abc", `api_key=[redacted]`},
		{"split by escape sequence", "AKIA\x1b[0mFAKE0000000000XX", `[redacted]`},

		// Ordinary content stays as it is.
		{"table name", `Table wp_users is 12 KB`, `Table wp_users is 12 KB`},
		{"option name with api_key", `acme_api_key_settings`, `acme_api_key_settings`},
		{"woocommerce db version", `woocommerce_db_version`, `woocommerce_db_version`},
		{"undefined array key", `Undefined array key "width"`, `Undefined array key "width"`},
		{"password reset sentence", `Password reset for user 12`, `Password reset for user 12`},
		{"version numbers", `acme-seo 4.2.1 -> 4.3.0, WordPress 6.8.1, PHP 8.3.4`, `acme-seo 4.2.1 -> 4.3.0, WordPress 6.8.1, PHP 8.3.4`},
		{"path with line", `in /var/www/html/wp-content/plugins/acme/acme.php:123`, `in /var/www/html/wp-content/plugins/acme/acme.php:123`},
		{"foreign key error", `Cannot add row: foreign key constraint fails`, `Cannot add row: foreign key constraint fails`},
		{"url without credentials", `https://example.com/@acme/post`, `https://example.com/@acme/post`},
		{"disk word", `disk-cache-directory-is-full-now`, `disk-cache-directory-is-full-now`},
		{"empty", ``, ``},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitize.Text(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, sanitize.Text(got), "must be idempotent")
		})
	}
}

func checkText(t *testing.T, s string) {
	t.Helper()
	got := sanitize.Text(s)
	require.True(t, utf8.ValidString(got), "invalid UTF-8 in %q", got)
	for _, r := range got {
		if r != '\n' && r != '\t' {
			require.False(t, unicode.IsControl(r), "control character %U in %q", r, got)
		}
	}
	require.Equal(t, got, sanitize.Text(got), "not idempotent for %q", s)
}

func FuzzText(f *testing.F) {
	// Seeds cover each pattern; entries after these were found by the fuzzer.
	for _, s := range []string{
		`define('DB_PASSWORD', 'hunter2')`,
		`'api_token' => 'abc123',`,
		`https://bob:pw@example.com/x`,
		`Authorization: Bearer abc.def`,
		`api_key=sk-ant-abc123&x=1`,
		"\x1b]0;title\x07\x1b[31mred\x1b[0m\r\n",
		"a\u202eb\xff",
		`mail jane@example.com`,
	} {
		f.Add(s)
	}
	f.Fuzz(checkText)
}

// TestTextFuzzFindings keeps inputs that once broke a property of Text.
func TestTextFuzzFindings(t *testing.T) {
	for _, s := range []string{
		"\"a\xe7\x9b\xe7\xde\xf4Cb_token' ='0'00000000", // text right after a quoted value
	} {
		checkText(t, s)
	}
}

func TestLimitReportsOmissions(t *testing.T) {
	lines := make([]string, 500)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %03d with multi-byte text: café ✓", i)
	}
	const maxBytes = 1000
	got := sanitize.Limit(lines, maxBytes)

	assert.LessOrEqual(t, len(got), maxBytes)
	assert.True(t, utf8.ValidString(got))

	shown := strings.Split(got, "\n")
	notice := shown[len(shown)-1]
	shown = shown[:len(shown)-1]
	assert.Equal(t, lines[:len(shown)], shown, "whole lines, in order")
	assert.Equal(t, fmt.Sprintf("… %d more not shown", 500-len(shown)), notice)
	assert.Greater(t, len(shown), 20, "uses most of the budget")
}

func TestLimit(t *testing.T) {
	tests := []struct {
		name     string
		lines    []string
		maxBytes int
		want     string
	}{
		{"no lines", nil, 100, ""},
		{"everything fits", []string{"a", "b"}, 3, "a\nb"},
		{"empty line kept", []string{"a", "", "b"}, 4, "a\n\nb"},
		{"omits whole lines", []string{"aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc", "dddddddddd"}, 35, "aaaaaaaaaa\n… 3 more not shown"},
		{"first line cut when the notice leaves no room", []string{"aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc", "dddddddddd"}, 30, "aaaaaa…\n… 3 more not shown"},
		{"first line cut on rune boundary", []string{"ééééééééé", "xxxxxxxxxxxxxxxx"}, 28, "éé…\n… 1 more not shown"},
		{"single long line cut", []string{"ééééééééé"}, 8, "éé…"},
		{"budget below notice", []string{"aaaa", "bbbb"}, 3, "… 2 more not shown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitize.Limit(tt.lines, tt.maxBytes)
			assert.Equal(t, tt.want, got)
			assert.True(t, utf8.ValidString(got))
		})
	}
}
