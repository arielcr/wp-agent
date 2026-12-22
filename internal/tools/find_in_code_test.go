package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

const contentDir = "/var/www/html/wp-content"

func grepArgv(text string) []string {
	return []string{"env", "LC_ALL=C", "grep", "-rnoF", "-e", text, "--", contentDir + "/plugins", contentDir + "/themes", contentDir + "/mu-plugins"}
}

func codeRunner(t *testing.T, text string, out Output) *fakeRunner {
	t.Helper()
	return newFakeRunner(t).
		Answer(constantsArgv, Output{Stdout: fixture(t, "3.0", "config_list.json")}).
		Answer(grepArgv(text), out)
}

func findParams(text string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"text": text})
	return b
}

func TestFindInCodeCommand(t *testing.T) {
	r := codeRunner(t, "acme_cache_", Output{ExitCode: 1})
	res, err := testSet(t, r).findInCode().Execute(context.Background(), findParams("acme_cache_"))
	require.NoError(t, err)
	assert.Equal(t, "no matches in installed code", res.Summary)
	assert.Contains(t, res.Content, "no matches in installed code")
	require.Len(t, r.Calls, 2)
	assert.Equal(t, 20*time.Second, r.Calls[1].Timeout)
	assert.Positive(t, r.Calls[1].MaxOutput)
	assert.Empty(t, res.Facts)
}

func TestFindInCodeHostileTextStaysOneArgument(t *testing.T) {
	for _, text := range []string{"--include=*", "$(id)", "-rf", "-ee", "---", "a;b", "`id`", "it's \"x\"", "a b", "%s%s", "\\n\\"} {
		t.Run(text, func(t *testing.T) {
			r := codeRunner(t, text, Output{ExitCode: 1})
			_, err := testSet(t, r).findInCode().Execute(context.Background(), findParams(text))
			require.NoError(t, err)
			require.Len(t, r.Calls, 2)
			argv := r.Calls[1].Argv
			assert.Len(t, argv, 10)
			assert.Equal(t, []string{"-e", text, "--"}, argv[4:7], "the text is the argument of -e, before --")
		})
	}
}

func TestFindInCodeInvalidParams(t *testing.T) {
	tests := []struct{ name, params string }{
		{"missing text", `{}`},
		{"too short", `{"text":"ab"}`},
		{"two multibyte characters", `{"text":"éé"}`},
		{"too long", `{"text":"` + strings.Repeat("a", 201) + `"}`},
		{"line break", `{"text":"abc\ndef"}`},
		{"carriage return", `{"text":"abc\rdef"}`},
		{"NUL", `{"text":"abc\u0000def"}`},
		{"limit 0", `{"text":"abcd","limit":0}`},
		{"limit 51", `{"text":"abcd","limit":51}`},
		{"unknown parameter", `{"text":"abcd","path":"/etc"}`},
		{"wrong type", `{"text":5}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner(t)
			_, err := testSet(t, r).findInCode().Execute(context.Background(), json.RawMessage(tt.params))
			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.Empty(t, r.Calls)
		})
	}
}

func TestFindInCodeAcceptsTheLimits(t *testing.T) {
	for _, text := range []string{"abc", strings.Repeat("a", 200), "ééé"} {
		r := codeRunner(t, text, Output{ExitCode: 1})
		_, err := testSet(t, r).findInCode().Execute(context.Background(), findParams(text))
		require.NoError(t, err, text)
	}
}

func TestFindInCodeMatches(t *testing.T) {
	const text = "acme_cache_"
	stdout := strings.Join([]string{
		contentDir + "/plugins/acme-forms/includes/b.php:30:" + text,
		contentDir + "/plugins/acme-forms/acme-forms.php:7:" + text,
		contentDir + "/plugins/acme-forms/acme-forms.php:7:" + text,
		contentDir + "/themes/acme-theme/functions.php:214:" + text,
		contentDir + "/mu-plugins/acme-demo.php:3:" + text,
		contentDir + "/plugins/acme-forms/readme.txt:1:" + text,
		contentDir + "/plugins/acme-forms/assets/app.js:9:" + text,
		contentDir + "/plugins/odd:name/x.php:12:" + text,
		"Binary file " + contentDir + "/plugins/acme-forms/logo.png matches",
		"garbage without the text",
		contentDir + "/plugins/acme-forms/noline.php:abc:" + text,
		"",
	}, "\n")

	res, err := testSet(t, codeRunner(t, text, Output{Stdout: stdout})).findInCode().Execute(context.Background(), findParams(text))

	require.NoError(t, err)
	assert.Equal(t, "5 matches", res.Summary)
	want := []string{
		"5 matches in 4 components.",
		"- plugins/acme-forms: plugins/acme-forms/acme-forms.php line 7\n",
		"- plugins/acme-forms: plugins/acme-forms/includes/b.php line 30",
		"- plugins/odd:name: plugins/odd:name/x.php line 12",
		"- themes/acme-theme: themes/acme-theme/functions.php line 214",
		"- mu-plugins/acme-demo.php: mu-plugins/acme-demo.php line 3",
		"2 lines of grep output did not fit the expected format and was ignored.",
	}
	for _, w := range want {
		assert.Contains(t, res.Content, w)
	}
	assert.Equal(t, 1, strings.Count(res.Content, "acme-forms.php line 7"), "a file and line count once")
	assert.NotContains(t, res.Content, "readme.txt")
	assert.NotContains(t, res.Content, "app.js")
	assert.NotContains(t, res.Content, contentDir, "paths are relative to the content directory")
	assert.NotContains(t, res.Content, "could not be read")
}

func TestFindInCodeLimit(t *testing.T) {
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("%s/plugins/acme-forms/a.php:%d:needle", contentDir, i))
	}
	r := codeRunner(t, "needle", Output{Stdout: strings.Join(lines, "\n")})
	res, err := testSet(t, r).findInCode().Execute(context.Background(), json.RawMessage(`{"text":"needle","limit":5}`))
	require.NoError(t, err)
	assert.Contains(t, res.Content, "30 matches in 1 component.")
	assert.Equal(t, 5, strings.Count(res.Content, "\n- "))
	assert.Contains(t, res.Content, "25 more not listed because of the limit.")
	assert.Contains(t, res.Content, "a.php line 5\n")
	assert.NotContains(t, res.Content, "a.php line 6\n")
}

func TestFindInCodeDefaultLimitIs20(t *testing.T) {
	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, fmt.Sprintf("%s/plugins/acme-forms/a.php:%d:needle", contentDir, i))
	}
	res, err := testSet(t, codeRunner(t, "needle", Output{Stdout: strings.Join(lines, "\n")})).
		findInCode().Execute(context.Background(), findParams("needle"))
	require.NoError(t, err)
	assert.Equal(t, 20, strings.Count(res.Content, "\n- "))
	assert.Contains(t, res.Content, "5 more not listed")
}

func TestFindInCodeTextWithColonsAndPathWithColons(t *testing.T) {
	const text = "a:1:b"
	stdout := contentDir + "/plugins/x:y:7/f.php:12:" + text + "\n"
	res, err := testSet(t, codeRunner(t, text, Output{Stdout: stdout})).findInCode().Execute(context.Background(), findParams(text))
	require.NoError(t, err)
	assert.Contains(t, res.Content, "- plugins/x:y:7: plugins/x:y:7/f.php line 12")
}

func TestFindInCodeNeverShowsTheLine(t *testing.T) {
	// A runner that prints more than path:line:text is not expected, but
	// whatever else is on a line must not reach the result.
	stdout := contentDir + "/plugins/p/f.php:3:secret_key\n" + contentDir + "/plugins/p/f.php:4:secret_key = 'hunter2';\n"
	res, err := testSet(t, codeRunner(t, "secret_key", Output{Stdout: stdout})).findInCode().Execute(context.Background(), findParams("secret_key"))
	require.NoError(t, err)
	assert.NotContains(t, res.Content, "hunter2")
	assert.Equal(t, "1 match", res.Summary)
	assert.Contains(t, res.Content, "1 line of grep output did not fit")
}

func TestFindInCodeExitTwo(t *testing.T) {
	const text = "needle"
	match := contentDir + "/plugins/acme-forms/a.php:3:needle\n"
	tests := []struct {
		name      string
		out       Output
		wantErr   string
		want      []string
		wantAbsnt string
	}{
		{
			"a missing mu-plugins directory is a fact, not a gap",
			Output{
				ExitCode: 2, Stdout: match,
				Stderr: "grep: " + contentDir + "/mu-plugins: No such file or directory\n",
			},
			"",
			[]string{"1 match in 1 component", "\nThe content directory has no mu-plugins directory.\n"},
			"could not be read",
		},
		{
			"no match and no mu-plugins directory",
			Output{ExitCode: 2, Stderr: "grep: " + contentDir + "/mu-plugins: No such file or directory\n"},
			"",
			[]string{"no matches in installed code.\n", "\nThe content directory has no mu-plugins directory.\n"},
			"could not be read",
		},
		{
			"a missing plugins directory is a gap",
			Output{ExitCode: 2, Stdout: contentDir + "/themes/t/a.php:3:needle\n", Stderr: "grep: " + contentDir + "/plugins: No such file or directory\n"},
			"",
			[]string{"1 match", "1 path could not be read, so any code there was not searched: plugins (missing)."},
			"no mu-plugins directory",
		},
		{
			"a missing themes directory is a gap",
			Output{ExitCode: 2, Stdout: match, Stderr: "grep: " + contentDir + "/themes: No such file or directory\n"},
			"",
			[]string{"1 path could not be read, so any code there was not searched: themes (missing)."},
			"",
		},
		{
			"mixed permission errors",
			Output{ExitCode: 2, Stdout: match, Stderr: "grep: " + contentDir + "/plugins/x/a.php: Permission denied\n" +
				"grep: " + contentDir + "/plugins/x/b: Permission denied\ngrep: " + contentDir + "/mu-plugins: No such file or directory"},
			"",
			[]string{
				"1 match", "2 paths could not be read", "plugins/x/a.php (permission denied)", "plugins/x/b (permission denied)",
				"The content directory has no mu-plugins directory.",
			},
			"mu-plugins (missing)",
		},
		{
			"only unreadable paths",
			Output{ExitCode: 2, Stderr: "grep: " + contentDir + "/themes: Permission denied\n"},
			"",
			[]string{"no matches in installed code", "1 path could not be read"},
			"",
		},
		{
			"another error fails even with matches",
			Output{
				ExitCode: 2, Stdout: match,
				Stderr: "grep: " + contentDir + "/mu-plugins: No such file or directory\ngrep: out of memory\n",
			},
			"grep exited with code 2: grep: " + contentDir + "/mu-plugins: No such file or directory", nil, "",
		},
		{"no error text", Output{ExitCode: 2, Stdout: match}, "grep exited with code 2 and printed no error.", nil, ""},
		{"unknown exit code", Output{ExitCode: 3, Stderr: "boom"}, "grep exited with code 3: boom", nil, ""},
		{
			"a translated message fails: the locale makes the English ones reliable",
			Output{
				ExitCode: 2, Stdout: match,
				Stderr: "grep: " + contentDir + "/mu-plugins: Datei oder Verzeichnis nicht gefunden\n",
			},
			"grep exited with code 2: grep: " + contentDir + "/mu-plugins: Datei oder Verzeichnis nicht gefunden", nil, "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := testSet(t, codeRunner(t, text, tt.out)).findInCode().Execute(context.Background(), findParams(text))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, domain.KindFailed, domain.KindOf(err))
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Empty(t, res.Content)
				return
			}
			require.NoError(t, err)
			for _, w := range tt.want {
				assert.Contains(t, res.Content, w)
			}
			if tt.wantAbsnt != "" {
				assert.NotContains(t, res.Content, tt.wantAbsnt)
			}
		})
	}
}

func TestFindInCodeSpecialExitCodes(t *testing.T) {
	tests := []struct {
		code int
		kind domain.ErrorKind
	}{{124, domain.KindTimeout}, {137, domain.KindKilledByHost}, {127, domain.KindFailed}}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.code), func(t *testing.T) {
			_, err := testSet(t, codeRunner(t, "needle", Output{ExitCode: tt.code})).findInCode().Execute(context.Background(), findParams("needle"))
			require.Error(t, err)
			assert.Equal(t, tt.kind, domain.KindOf(err))
		})
	}
}

func TestFindInCodeOutputOverTheLimit(t *testing.T) {
	over := fmt.Errorf("%w: stopped", domain.ErrOutputLimit)
	r := newFakeRunner(t).
		Answer(constantsArgv, Output{Stdout: fixture(t, "3.0", "config_list.json")}).
		Fail(grepArgv("needle"), over)
	_, err := testSet(t, r).findInCode().Execute(context.Background(), findParams("needle"))
	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "more specific text")

	big := Output{Stdout: strings.Repeat("x", maxCodeOutput+1)}
	_, err = testSet(t, codeRunner(t, "needle", big)).findInCode().Execute(context.Background(), findParams("needle"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more specific text")
}

func TestFindInCodeOtherRunnerErrorsPassThrough(t *testing.T) {
	lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "lost"}
	r := newFakeRunner(t).
		Answer(constantsArgv, Output{Stdout: fixture(t, "3.0", "config_list.json")}).
		Fail(grepArgv("needle"), lost)
	_, err := testSet(t, r).findInCode().Execute(context.Background(), findParams("needle"))
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
}

func TestFindInCodeUsesTheContentDirOfTheSite(t *testing.T) {
	r := newFakeRunner(t).
		Answer(constantsArgv, Output{Stdout: `[{"name":"WP_CONTENT_DIR","value":"/srv/acme/content/"}]`}).
		Answer([]string{"env", "LC_ALL=C", "grep", "-rnoF", "-e", "needle", "--", "/srv/acme/content/plugins", "/srv/acme/content/themes", "/srv/acme/content/mu-plugins"},
			Output{Stdout: "/srv/acme/content/plugins/p/f.php:2:needle\n"})
	res, err := testSet(t, r).findInCode().Execute(context.Background(), findParams("needle"))
	require.NoError(t, err)
	assert.Contains(t, res.Content, "plugins/p/f.php line 2")
}

func TestFindInCodeRunsGrepInTheCLocale(t *testing.T) {
	r := codeRunner(t, "needle", Output{ExitCode: 1})
	_, err := testSet(t, r).findInCode().Execute(context.Background(), findParams("needle"))
	require.NoError(t, err)
	assert.Equal(t, []string{"env", "LC_ALL=C", "grep"}, r.Calls[1].Argv[:3])
}

func TestFindInCodeBinaryNotices(t *testing.T) {
	const text = "needle"
	match := contentDir + "/plugins/acme-forms/a.php:3:needle\n"
	missing := "grep: " + contentDir + "/mu-plugins: No such file or directory\n"
	tests := []struct {
		name string
		out  Output
		want []string
		not  []string
	}{
		{
			"exit 2: a missing path plus a binary .mo notice keeps the matches",
			Output{
				ExitCode: 2, Stdout: match,
				Stderr: missing + "grep: " + contentDir + "/plugins/acme-forms/x.mo: binary file matches\n",
			},
			[]string{"1 match in 1 component", "The content directory has no mu-plugins directory."},
			[]string{"x.mo", "line unknown"},
		},
		{
			"exit 0: a stderr notice for a .php file is a match without a line",
			Output{
				ExitCode: 0,
				Stderr:   "grep: " + contentDir + "/plugins/enc/enc.php: binary file matches\n",
			},
			[]string{"1 match in 1 component", "- plugins/enc: plugins/enc/enc.php line unknown (binary file)"},
			nil,
		},
		{
			"exit 2: a .php notice and a missing path",
			Output{
				ExitCode: 2, Stdout: match,
				Stderr: missing + "grep: " + contentDir + "/themes/t/enc.php: binary file matches\n",
			},
			[]string{"2 matches in 2 components", "- themes/t: themes/t/enc.php line unknown (binary file)", "The content directory has no mu-plugins directory."},
			nil,
		},
		{
			"the old stdout format",
			Output{ExitCode: 0, Stdout: match + "Binary file " + contentDir + "/plugins/enc/enc.php matches\nBinary file " + contentDir + "/plugins/p/logo.png matches\n"},
			[]string{"2 matches in 2 components", "plugins/enc/enc.php line unknown (binary file)"},
			[]string{"logo.png", "did not fit"},
		},
		{
			"a file name that contains the notice text",
			Output{
				ExitCode: 0,
				Stderr:   "grep: " + contentDir + "/plugins/p/a: binary file matches.php: binary file matches\n",
			},
			[]string{"1 match in 1 component", "plugins/p/a: binary file matches.php line unknown (binary file)"},
			nil,
		},
		{
			"only non-php notices mean no matches",
			Output{
				ExitCode: 0,
				Stderr:   "grep: " + contentDir + "/plugins/p/logo.png: binary file matches\n",
			},
			[]string{"no matches in installed code"},
			[]string{"logo.png"},
		},
		{
			"the same binary file twice counts once",
			Output{
				ExitCode: 0,
				Stdout:   "Binary file " + contentDir + "/plugins/enc/enc.php matches\n",
				Stderr:   "grep: " + contentDir + "/plugins/enc/enc.php: binary file matches\n",
			},
			[]string{"1 match in 1 component"},
			nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := testSet(t, codeRunner(t, text, tt.out)).findInCode().Execute(context.Background(), findParams(text))
			require.NoError(t, err)
			for _, w := range tt.want {
				assert.Contains(t, res.Content, w)
			}
			for _, n := range tt.not {
				assert.NotContains(t, res.Content, n)
			}
		})
	}
}

func TestFindInCodeNamesAtMostFiveUnreadablePaths(t *testing.T) {
	var stderr strings.Builder
	for i := 1; i <= 7; i++ {
		fmt.Fprintf(&stderr, "grep: %s/plugins/p%d: Permission denied\n", contentDir, i)
	}
	res, err := testSet(t, codeRunner(t, "needle", Output{ExitCode: 2, Stderr: stderr.String()})).
		findInCode().Execute(context.Background(), findParams("needle"))
	require.NoError(t, err)
	assert.Contains(t, res.Content, "7 paths could not be read")
	assert.Contains(t, res.Content, "plugins/p5 (permission denied)")
	assert.NotContains(t, res.Content, "plugins/p6")
	assert.Contains(t, res.Content, "and 2 more")
	assert.NotContains(t, res.Content, contentDir)
}

func TestFindInCodeContentDirOfRootOrWithTrailingSlash(t *testing.T) {
	for dir, prefix := range map[string]string{"/": "/", "/srv/acme/content/": "/srv/acme/content/"} {
		r := newFakeRunner(t).
			Answer(constantsArgv, Output{Stdout: `[{"name":"WP_CONTENT_DIR","value":"` + dir + `"}]`}).
			Answer([]string{"env", "LC_ALL=C", "grep", "-rnoF", "-e", "needle", "--", prefix + "plugins", prefix + "themes", prefix + "mu-plugins"},
				Output{Stdout: prefix + "plugins/p/f.php:2:needle\n"})
		res, err := testSet(t, r).findInCode().Execute(context.Background(), findParams("needle"))
		require.NoError(t, err, dir)
		assert.Contains(t, res.Content, "- plugins/p: plugins/p/f.php line 2", dir)
	}
}

func TestFindInCodeCapsSearchesPerRun(t *testing.T) {
	r := codeRunner(t, "needle", Output{ExitCode: 1})
	s := testSet(t, r)
	for i := 1; i <= 20; i++ {
		_, err := s.findInCode().Execute(context.Background(), findParams("needle"))
		require.NoError(t, err, i)
	}
	grepCalls := r.Count(grepArgv("needle"))

	_, err := s.findInCode().Execute(context.Background(), findParams("needle"))

	require.Error(t, err)
	assert.Equal(t, domain.KindDenied, domain.KindOf(err))
	assert.Contains(t, err.Error(), "limit of 20 code searches")
	assert.Equal(t, grepCalls, r.Count(grepArgv("needle")), "the 21st call runs nothing")
}

func TestFindInCodeInvalidCallsDoNotCountTowardsTheCap(t *testing.T) {
	r := codeRunner(t, "needle", Output{ExitCode: 1})
	s := testSet(t, r)
	for range 30 {
		_, err := s.findInCode().Execute(context.Background(), findParams("ab"))
		require.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
	}
	_, err := s.findInCode().Execute(context.Background(), findParams("needle"))
	require.NoError(t, err)
}

func TestFindInCodeDescriptionAdmitsWhatItDoesNotSearch(t *testing.T) {
	d := (&findInCode{}).Description()
	assert.Contains(t, d, "Symlinked directories")
	assert.Contains(t, d, "20 searches")
}
