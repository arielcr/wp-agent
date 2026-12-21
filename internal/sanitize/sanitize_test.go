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
		{"json header", `{"Authorization": "Bearer abc"}`, `{"Authorization": "[redacted]"}`},
		{"api key pair", `api_key=sk-ant-abc123&x=1`, `api_key=[redacted]&x=1`},
		{"password pair upper", `DB_PASSWORD=hunter2 other`, `DB_PASSWORD=[redacted] other`},
		{"colon pair", `client_secret: abc123`, `client_secret: [redacted]`},
		{"quoted pair", `pwd="two words"`, `pwd="[redacted]"`},
		{"access key pair", `access_key=AbCdEf`, `access_key=[redacted]`},
		{"openai-style token", `leaked sk-fake0000000000000000 here`, `leaked [redacted] here`},
		{"github token", `ghp_fake0000000000000000000000 end`, `[redacted] end`},
		{"github fine-grained token", `github_pat_fake00000000000000000000`, `[redacted]`},
		{"aws key id", `key AKIAFAKE0000000000XX.`, `key [redacted].`},
		{"slack token", `xoxb-fake-0000000000-0000`, `[redacted]`},
		{"email", `mail to jane@example.com failed`, `mail to [email] failed`},

		// Review fix round 1: escaped quotes.
		{"escaped quote in define", `define('DB_PASSWORD', 'pa\'ss')`, `define('DB_PASSWORD', '[redacted]')`},
		{"escaped quote in array entry", `'DB_PASSWORD' => 'a\'b',`, `'DB_PASSWORD' => '[redacted]',`},
		{"escaped double quote in define", `define("DB_PASSWORD", "pa\"ss");`, `define("DB_PASSWORD", "[redacted]");`},
		{"escaped double quote in array entry", `"DB_PASSWORD" => "a\"b",`, `"DB_PASSWORD" => "[redacted]",`},
		{"escaped quote in json", `{"password":"pa\"ss","x":1}`, `{"password":"[redacted]","x":1}`},

		// Review fix round 1: URL credentials with @ and / inside.
		{"url password with at and slash", `mysql://root:p@ss/w0rd@db:3306/wp`, `mysql://[redacted]@db:3306/wp`},
		{"url password with slash", `https://user:pa/ss@host/path`, `https://[redacted]@host/path`},
		{"url empty user", `redis://:pw@cache:6379`, `redis://[redacted]@cache:6379`},
		{"url credentials and at in path", `https://bob:pw@example.com/@acme/post`, `https://[redacted]@example.com/@acme/post`},
		{"url with port and at in path", `https://example.com:8080/@acme/post`, `https://example.com:8080/@acme/post`},
		{"url with colon in path and at", `https://example.com/a:b/@acme`, `https://example.com/a:b/@acme`},

		// Review fix round 1: MySQL diagnostics and status words stay.
		{"mysql denied yes", `Access denied for user 'root'@'localhost' (using password: YES) in /x.php:3`, `Access denied for user 'root'@'localhost' (using password: YES) in /x.php:3`},
		{"mysql denied no", `Access denied for user 'root'@'localhost' (using password: NO) in /x.php:3`, `Access denied for user 'root'@'localhost' (using password: NO) in /x.php:3`},
		{"status word required", `token: required`, `token: required`},
		{"status word any case", `secret: Expired`, `secret: Expired`},
		{"status word null", `password: NULL`, `password: NULL`},
		{"word that only starts like a status", `password: yesterday`, `password: [redacted]`},
		{"status word without space", `password:yes`, `password:[redacted]`},
		{"status word with equals", `password=yes`, `password=[redacted]`},
		{"closing paren survives", `(password: abc)`, `(password: [redacted])`},
		{"closing bracket survives", `[token=abc]`, `[token=[redacted]]`},
		{"balanced brackets are part of the value", `password=a(b)c`, `password=[redacted]`},

		// Review fix round 1: print_r and var_dump.
		{"print_r bracket key", "[DB_PASSWORD] => hunter2 abc", `[DB_PASSWORD] => [redacted]`},
		{"print_r bare key", `password => hunter2`, `password => [redacted]`},
		{"print_r keeps next line", "[db_password] => hunter2\n[db_user] => root", "[db_password] => [redacted]\n[db_user] => root"},
		{"var_dump value on next line", "[\"password\"]=>\n  string(7) \"hunter2\"", "[\"password\"]=>\n  string(7) \"[redacted]\""},

		// Review fix round 1: emails, key names, quoted headers, array keys.
		{"package at version path", `vendor/wp-cli@2.12.0/php`, `vendor/wp-cli@2.12.0/php`},
		{"scoped package at version", `node_modules/@wordpress/api-fetch@6.1.0`, `node_modules/@wordpress/api-fetch@6.1.0`},
		{"x-api-key header", `X-Api-Key: abc123`, `X-Api-Key: [redacted]`},
		{"api-key pair", `api-key=abc123&x=1`, `api-key=[redacted]&x=1`},
		{"access-key pair", `access-key=abc123`, `access-key=[redacted]`},
		{"json header keeps the rest", `{"cookie":"a=b","x":"y"}`, `{"cookie":"[redacted]","x":"y"}`},
		{"quoted curl header keeps the url", `curl -H 'Authorization: Bearer abc' https://example.com`, `curl -H 'Authorization: [redacted]' https://example.com`},
		{"meta_key is not a secret", `'meta_key' => 'color'`, `'meta_key' => 'color'`},
		{"primary_key is not a secret", `'primary_key' => 'id'`, `'primary_key' => 'id'`},
		{"foreign_key is not a secret", `'foreign_key' => 'user_id'`, `'foreign_key' => 'user_id'`},
		{"auth_key entry", `'auth_key' => 'x1'`, `'auth_key' => '[redacted]'`},
		{"logged in key entry", `'LOGGED_IN_KEY' => 'x1'`, `'LOGGED_IN_KEY' => '[redacted]'`},
		{"license key entry", `'license_key' => 'x1'`, `'license_key' => '[redacted]'`},
		{"define keeps the broad match", `define('MY_CUSTOM_KEY', 'x1');`, `define('MY_CUSTOM_KEY', '[redacted]');`},

		// Review fix round 2: quoted values cut off at the end of the line.
		{"cut define", `define('DB_PASSWORD', 'hunt`, `define('DB_PASSWORD', '[redacted]`},
		{"cut define double quotes", `define("DB_PASSWORD", "hunt er`, `define("DB_PASSWORD", "[redacted]`},
		{"cut define after backslash", `define('DB_PASSWORD', 'hunt\`, `define('DB_PASSWORD', '[redacted]`},
		{"cut array entry", `'DB_PASSWORD' => 'hunt er`, `'DB_PASSWORD' => '[redacted]`},
		{"cut json pair", `"password": "hunt er`, `"password": "[redacted]`},
		{"cut pair", `pwd='hunt er`, `pwd='[redacted]`},
		{"cut value ends at the line", "'DB_PASSWORD' => 'hunt\n'name' => 'acme'", "'DB_PASSWORD' => '[redacted]\n'name' => 'acme'"},
		{"cut var_dump", "[\"password\"]=>\n  string(7) \"hunt", "[\"password\"]=>\n  string(7) \"[redacted]"},
		{"cut json header", `{"cookie":"a=b`, `{"cookie":"[redacted]`},
		{"cut quoted header", `curl -H 'Authorization: Bearer abc`, `curl -H 'Authorization: [redacted]`},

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

func TestKeepHosts(t *testing.T) {
	in := "\x1b]0;title\x07could not connect\r\n\tto \x1b[31mdeploy@example.com\x1b[0m\u202e, password=hunter2"

	assert.Equal(t, "could not connect\n\tto deploy@example.com, password=[redacted]", sanitize.KeepHosts(in))
}

const failedURL = "failed for mysql://root:hunter2hunter2@db/wp" //nolint:gosec // Made up.

func TestCut(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"shorter", "größe", 10, "größe"},
		{"exactly as long", "größe", 5, "größe"},
		{"longer", "größer", 5, "größ…"},
		{"counts characters, not bytes", "日本語テキスト", 4, "日本語…"},
		{"limit 1", "ab", 1, "…"},
		{"limit 1, fits", "é", 1, "é"},
		{"limit 0", "ab", 0, ""},
		{"negative limit", "ab", -1, ""},
		{"empty", "", 0, ""},
		{"URL password crosses the limit", failedURL, 30, "failed for mysql://[redacted]…"},
		{"quoted secret crosses the limit", `define( 'DB_PASSWORD', 'hunter2 hunter2' );`, 32, `define( 'DB_PASSWORD', '[redact…`},
		{"fits once it is masked", "password=" + strings.Repeat("s", 100), 20, "password=[redacted]"},
		{"email address", "mail to jane.doe@example.com", 12, "mail to [em…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitize.Cut(tt.in, tt.max)
			assert.Equal(t, tt.want, got)
			assert.LessOrEqual(t, utf8.RuneCountInString(got), max(tt.max, 0))
		})
	}
	// Wherever the cut falls, no part of the password is left.
	for n := range len(failedURL) {
		assert.NotContains(t, sanitize.Cut(failedURL, n), "hun", "cut at %d", n)
	}
}

func TestCutKeepHosts(t *testing.T) {
	in := "deploy@example.com: Permission denied, tried mysql://root:hunter2hunter2@db/wp"

	assert.Equal(t, "deploy@example.com: Permission denied, tried mysql://[re…", sanitize.CutKeepHosts(in, 57))
	assert.Equal(t, "deploy@example.com: Permission denied, tried mysql://[redacted]@db/wp", sanitize.CutKeepHosts(in, 100))
}

func TestLimitMasksTheLineItCuts(t *testing.T) {
	for n := range len(failedURL) {
		assert.NotContains(t, sanitize.Limit([]string{failedURL}, n), "hun", "cut at %d", n)
	}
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
		`mysql://root:p@ss/w0rd@db:3306/wp`,
		`curl -H 'Authorization: Bearer abc' https://example.com`,
		`{"cookie":"a=b","x":"y"}`,
		`(using password: YES)`,
		`define('DB_PASSWORD', 'hunt`,
		"'DB_PASSWORD' => 'hunt\n'name' => 'acme'",
		"[\"password\"]=>\n  string(7) \"hunter2\"",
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
