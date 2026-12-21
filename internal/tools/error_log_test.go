package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

func wcArgv(p string) []string { return []string{"env", "LC_ALL=C", "wc", "-c", p} }
func tailArgv(p string) []string {
	return []string{"env", "LC_ALL=C", "tail", "-c", "2097152", p}
}

const (
	pathDebug = "/srv/acme/wp-content/debug.log"
	pathPHP   = "/srv/acme/php_errorlog"
	pathRoot  = "/srv/acme/error_log"
	fatalLine = "[19-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme_render() in /srv/acme/wp-content/plugins/acme-forms/render.php:42\n" +
		"Stack trace:\n#0 /srv/acme/wp-content/plugins/acme-forms/shortcode.php(17): run()\n#1 {main}\n  thrown in /srv/acme/wp-content/plugins/acme-forms/render.php on line 42\n"
	warnLine  = "[20-Dec-2026 08:00:00 UTC] PHP Warning:  Undefined array key \"width\" in /srv/acme/wp-content/plugins/acme-gallery/render.php on line 88\n"
	sampleLog = fatalLine + warnLine + warnLine
)

// constantsOut is the answer to the constants command with these entries,
// written as JSON object members such as `"WP_DEBUG_LOG":"/x"`.
func constantsOut(entries ...string) Output {
	var rows []string
	for _, e := range entries {
		name, value, _ := strings.Cut(e, "=")
		rows = append(rows, fmt.Sprintf(`{"name":%q,"value":%s,"type":"constant"}`, name, value))
	}
	return Output{Stdout: "[" + strings.Join(rows, ",") + "]"}
}

// logRunner answers the constants command and the commands for the logs in files:
// a path with content is a readable file, and a path with no entry does not exist.
type logRunner struct{ *fakeRunner }

func newLogRunner(t *testing.T, consts Output) logRunner {
	return logRunner{newFakeRunner(t).Answer(constantsArgv, consts)}
}

func (r logRunner) file(p, content string) logRunner {
	r.Answer(wcArgv(p), Output{Stdout: fmt.Sprintf("%d %s\n", len(content), p)})
	if content != "" {
		r.Answer(tailArgv(p), Output{Stdout: content})
	}
	return r
}

func (r logRunner) missing(p string) logRunner {
	r.Answer(wcArgv(p), Output{ExitCode: 1, Stderr: "wc: " + p + ": No such file or directory\n"})
	return r
}

func (r logRunner) denied(p string) logRunner {
	r.Answer(wcArgv(p), Output{ExitCode: 1, Stderr: "wc: " + p + ": Permission denied\n"})
	return r
}

func runErrorLog(t *testing.T, s *Set, params string) (agent.Result, error) {
	t.Helper()
	res, err := s.readErrorLog().Execute(context.Background(), json.RawMessage(params))
	return res, err
}

func errorLogSet(r Runner, p Prober, configLog string) *Set {
	return New(Env{Runner: r, Prober: p, WP: acme, ErrorLog: configLog})
}

func wcPaths(r *fakeRunner) []string {
	var out []string
	for _, c := range r.Calls {
		if len(c.Argv) == 5 && c.Argv[2] == "wc" {
			out = append(out, c.Argv[4])
		}
	}
	return out
}

func TestErrorLogDiscovery(t *testing.T) {
	const defaultConsts = `"WP_DEBUG_LOG=false"`
	tests := []struct {
		name       string
		configLog  string
		consts     Output
		files      func(logRunner) logRunner
		wantPath   string
		wantChecks []string
	}{
		{
			name:      "the site config wins",
			configLog: "/var/log/acme.log",
			consts:    constantsOut(`WP_DEBUG_LOG="/srv/acme/custom.log"`),
			files:     func(r logRunner) logRunner { return r.file("/var/log/acme.log", sampleLog) },
			wantPath:  "/var/log/acme.log", wantChecks: []string{"/var/log/acme.log"},
		},
		{
			name:     "WP_DEBUG_LOG as an absolute path",
			consts:   constantsOut(`WP_DEBUG_LOG="/var/log/wp/debug.log"`),
			files:    func(r logRunner) logRunner { return r.file("/var/log/wp/debug.log", sampleLog) },
			wantPath: "/var/log/wp/debug.log", wantChecks: []string{"/var/log/wp/debug.log"},
		},
		{
			name:     "WP_DEBUG_LOG as a relative path is joined to the WordPress path",
			consts:   constantsOut(`WP_DEBUG_LOG="logs/wp.log"`),
			files:    func(r logRunner) logRunner { return r.file("/srv/acme/logs/wp.log", sampleLog) },
			wantPath: "/srv/acme/logs/wp.log", wantChecks: []string{"/srv/acme/logs/wp.log"},
		},
		{
			name:     "a relative path that looks like an option stays a path",
			consts:   constantsOut(`WP_DEBUG_LOG="-n"`),
			files:    func(r logRunner) logRunner { return r.file("/srv/acme/-n", sampleLog) },
			wantPath: "/srv/acme/-n", wantChecks: []string{"/srv/acme/-n"},
		},
		{
			name:     "WP_DEBUG_LOG true means debug.log in the content directory",
			consts:   constantsOut(`WP_DEBUG_LOG=true`, `WP_CONTENT_DIR="/data/content"`),
			files:    func(r logRunner) logRunner { return r.file("/data/content/debug.log", sampleLog) },
			wantPath: "/data/content/debug.log", wantChecks: []string{"/data/content/debug.log"},
		},
		{
			name:   "a missing file moves on to the next",
			consts: constantsOut(`WP_DEBUG_LOG="/var/log/wp/debug.log"`),
			files: func(r logRunner) logRunner {
				return r.missing("/var/log/wp/debug.log").file(pathDebug, sampleLog)
			},
			wantPath: pathDebug, wantChecks: []string{"/var/log/wp/debug.log", pathDebug},
		},
		{
			name:   "then php_errorlog and error_log in the WordPress path",
			consts: constantsOut(defaultConsts),
			files: func(r logRunner) logRunner {
				return r.missing(pathDebug).missing(pathPHP).file(pathRoot, sampleLog)
			},
			wantPath: pathRoot, wantChecks: []string{pathDebug, pathPHP, pathRoot},
		},
		{
			name:      "no duplicates",
			configLog: pathDebug,
			consts:    constantsOut(`WP_DEBUG_LOG="/srv/acme/wp-content/../wp-content/debug.log"`),
			files: func(r logRunner) logRunner {
				return r.file(pathDebug, "").missing(pathPHP).missing(pathRoot)
			},
			wantPath: pathDebug, wantChecks: []string{pathDebug, pathPHP, pathRoot},
		},
		{
			name:   "the first non-empty log wins over an empty one",
			consts: constantsOut(defaultConsts),
			files: func(r logRunner) logRunner {
				return r.file(pathDebug, "").file(pathPHP, sampleLog)
			},
			wantPath: pathPHP, wantChecks: []string{pathDebug, pathPHP},
		},
		{
			name:   "without a non-empty log, the first empty one",
			consts: constantsOut(defaultConsts),
			files: func(r logRunner) logRunner {
				return r.missing(pathDebug).file(pathPHP, "").file(pathRoot, "")
			},
			wantPath: pathPHP, wantChecks: []string{pathDebug, pathPHP, pathRoot},
		},
		{
			name:   "an unreadable file is skipped when another log has content",
			consts: constantsOut(defaultConsts),
			files: func(r logRunner) logRunner {
				return r.denied(pathDebug).file(pathPHP, sampleLog)
			},
			wantPath: pathPHP, wantChecks: []string{pathDebug, pathPHP},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.files(newLogRunner(t, tt.consts))
			res, err := runErrorLog(t, errorLogSet(r, nil, tt.configLog), "")
			require.NoError(t, err)
			require.NotNil(t, res.Facts.ErrorLog)
			assert.Equal(t, tt.wantPath, res.Facts.ErrorLog.Path)
			assert.Equal(t, tt.wantChecks, wcPaths(r.fakeRunner))
			assert.True(t, strings.HasPrefix(res.Content, "Log: "+tt.wantPath+"\n"), res.Content)
		})
	}
}

func TestErrorLogConstantsUnreadableUsesDefaultDirectory(t *testing.T) {
	r := newFakeRunner(t).
		Answer(constantsArgv, Output{ExitCode: 1, Stderr: "Error: Parse error in wp-config.php"})
	logRunner{r}.file(pathDebug, sampleLog)
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	assert.Equal(t, pathDebug, res.Facts.ErrorLog.Path)
	assert.Contains(t, res.Content, "wp-config.php constants could not be read")
}

func TestErrorLogEndsTheRun(t *testing.T) {
	lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "ssh gone"}
	t.Run("constants", func(t *testing.T) {
		r := newFakeRunner(t).Fail(constantsArgv, lost)
		_, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
	})
	t.Run("wc", func(t *testing.T) {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`))
		r.Fail(wcArgv(pathDebug), lost)
		_, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
	})
	t.Run("tail", func(t *testing.T) {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`))
		r.Answer(wcArgv(pathDebug), Output{Stdout: "10 x"}).Fail(tailArgv(pathDebug), context.Canceled)
		_, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		assert.ErrorIs(t, err, context.Canceled)
	})
	t.Run("cancelled context after a failed command", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`))
		r.Answer(wcArgv(pathDebug), Output{ExitCode: 137})
		cancel()
		_, err := errorLogSet(r, nil, "").readErrorLog().Execute(ctx, nil)
		require.Error(t, err)
	})
}

func TestErrorLogNothingFound(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).
		missing("/var/log/acme.log").missing(pathDebug).missing(pathPHP).missing(pathRoot)
	res, err := runErrorLog(t, errorLogSet(r, nil, "/var/log/acme.log"), "")
	require.NoError(t, err)

	assert.Nil(t, res.Facts.ErrorLog)
	require.Len(t, res.Facts.Missing, 1)
	m := res.Facts.Missing[0]
	assert.Equal(t, domain.FactErrorLog, m.Kind)
	assert.False(t, m.Failed, "there is nothing to judge, which is not a failure")
	for _, p := range []string{"/var/log/acme.log", pathDebug, pathPHP, pathRoot} {
		assert.Contains(t, m.Reason, p)
		assert.Contains(t, res.Content, p)
	}
	assert.Equal(t, "no error log found", res.Summary)
}

func TestErrorLogOnlyUnreadable(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).
		denied(pathDebug).missing(pathPHP).missing(pathRoot)
	_, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), pathDebug)
	assert.Contains(t, err.Error(), "Permission denied")
}

func TestErrorLogUnreadableCases(t *testing.T) {
	tests := []struct {
		name string
		wc   Output
		tail *Output
		want string
	}{
		{name: "wc times out", wc: Output{ExitCode: 124}, want: "did not finish"},
		{name: "wc is killed", wc: Output{ExitCode: 137}, want: "host killed"},
		{name: "wc output is odd", wc: Output{Stdout: "lots\n"}, want: "unexpected output"},
		{name: "wc fails without a message", wc: Output{ExitCode: 2}, want: "code 2"},
		{name: "it is a directory", wc: Output{ExitCode: 1, Stdout: "0 x\n", Stderr: "wc: x: Is a directory\n"}, want: "Is a directory"},
		{name: "tail fails", wc: Output{Stdout: "50 x\n"}, tail: &Output{ExitCode: 1, Stderr: "tail: cannot open: Permission denied"}, want: "Permission denied"},
		{name: "tail times out", wc: Output{Stdout: "50 x\n"}, tail: &Output{ExitCode: 124}, want: "did not finish"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).missing(pathPHP).missing(pathRoot)
			r.Answer(wcArgv(pathDebug), tt.wc)
			if tt.tail != nil {
				r.Answer(tailArgv(pathDebug), *tt.tail)
			}
			_, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
			require.Error(t, err)
			assert.Equal(t, domain.KindFailed, domain.KindOf(err))
			assert.Contains(t, err.Error(), pathDebug)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestErrorLogUnreadableIsMentionedWhenAnotherLogIsRead(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).denied(pathDebug).file(pathPHP, sampleLog)
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	assert.Contains(t, res.Content, pathDebug)
	assert.Contains(t, res.Content, "Permission denied")
	notices := noticesWith(res, "exists but could not be read")
	require.Len(t, notices, 1, "the report shows it too")
	assert.Contains(t, notices[0], "The error log "+pathDebug+" exists but could not be read (")
	assert.Contains(t, notices[0], "Permission denied")
	assert.Contains(t, notices[0], "so its errors are not in this report")
}

func TestErrorLogCommandsNeverCarryTheFilter(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
	_, err := runErrorLog(t, errorLogSet(r, nil, ""), `{"contains":"acme-forms; rm -rf /","limit":3}`)
	require.NoError(t, err)
	assert.Equal(t, [][]string{constantsArgv, wcArgv(pathDebug), tailArgv(pathDebug)}, argvs(r.fakeRunner))
	for _, c := range r.Calls {
		assert.NotContains(t, strings.Join(c.Argv, " "), "acme-forms")
	}
}

func TestErrorLogFilterChangesContentNotFacts(t *testing.T) {
	newRun := func(params string) agent.Result {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
		res, err := runErrorLog(t, errorLogSet(r, nil, ""), params)
		require.NoError(t, err)
		return res
	}
	all := newRun("")
	filtered := newRun(`{"contains":"ACME-FORMS"}`)

	assert.Equal(t, all.Facts, filtered.Facts)
	require.Len(t, all.Facts.ErrorLog.Groups, 2)
	assert.Contains(t, all.Content, "acme-gallery")
	assert.Contains(t, filtered.Content, "acme-forms", "the stack trace is searched too")
	assert.NotContains(t, filtered.Content, "acme-gallery")
	assert.Contains(t, filtered.Content, `"ACME-FORMS"`, "the filter is named in the content")
	assert.Equal(t, all.Summary, filtered.Summary)

	// A word found only in a stack trace line.
	trace := newRun(`{"contains":"shortcode.php"}`)
	assert.Contains(t, trace.Content, "Uncaught Error")

	none := newRun(`{"contains":"nothing like this"}`)
	assert.Contains(t, none.Content, "matched no entries")
	assert.Equal(t, all.Facts, none.Facts)
}

func TestErrorLogContent(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(res.Content), "\n")
	assert.Equal(t, "Log: "+pathDebug, lines[0])
	assert.Contains(t, res.Content, fmt.Sprintf("Size: %s (read all of it)", format.Bytes(int64(len(sampleLog)))))
	assert.Contains(t, res.Content, "3 entries in 2 groups")
	assert.Contains(t, res.Content, "Times are UTC.")
	assert.Contains(t, res.Content,
		"- fatal, 1 time, first 2026-12-19 10:00, last 2026-12-19 10:00: PHP Fatal error:  Uncaught Error: Call to undefined function acme_render()")
	assert.Contains(t, res.Content,
		`- warning, 2 times, first 2026-12-20 08:00, last 2026-12-20 08:00: PHP Warning:  Undefined array key "width"`)
	assert.Less(t, strings.Index(res.Content, "- fatal"), strings.Index(res.Content, "- warning"))
	assert.NotContains(t, res.Content, "Stack trace", "only the first line of an entry is shown")
	assert.NotContains(t, res.Content, "limit")
	assert.Equal(t, "3 entries in 2 groups, last fatal 2026-12-19", res.Summary)
}

func TestErrorLogMessagesAreCutAt300Characters(t *testing.T) {
	long := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  " + strings.Repeat("é", 500) + "\n"
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, long)
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	// The 300 characters include "PHP Warning:  " and the ellipsis.
	assert.Contains(t, res.Content, ": PHP Warning:  "+strings.Repeat("é", 300-len("PHP Warning:  ")-1)+"…\n")
}

func TestErrorLogLimit(t *testing.T) {
	var b strings.Builder
	for i := range 30 {
		fmt.Fprintf(&b, "[19-Dec-2026 10:00:00 UTC] PHP Warning:  distinct problem %c\n", 'a'+i%26)
		if i >= 26 {
			b.WriteString("[19-Dec-2026 10:00:00 UTC] PHP Notice:  extra " + string(rune('a'+i-26)) + "x\n")
		}
	}
	log := b.String()
	run := func(params string) agent.Result {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, log)
		res, err := runErrorLog(t, errorLogSet(r, nil, ""), params)
		require.NoError(t, err)
		return res
	}
	groupLines := func(res agent.Result) int { return strings.Count(res.Content, "\n- ") }

	def := run("")
	assert.Equal(t, 20, groupLines(def), "20 by default")
	assert.Contains(t, def.Content, "Showing 20 of 30 groups")
	assert.Contains(t, def.Content, "`contains`")
	assert.Contains(t, def.Content, "`limit`")

	three := run(`{"limit":3}`)
	assert.Equal(t, 3, groupLines(three))
	assert.Contains(t, three.Content, "Showing 3 of 30 groups")

	all := run(`{"limit":50}`)
	assert.Equal(t, 30, groupLines(all))
	assert.NotContains(t, all.Content, "Showing")
	assert.Len(t, all.Facts.ErrorLog.Groups, 30, "facts are not limited")
}

func TestErrorLogContentIsLimitedInBytes(t *testing.T) {
	var b strings.Builder
	for i := range 50 {
		fmt.Fprintf(&b, "[19-Dec-2026 10:00:00 UTC] PHP Warning:  %s%c\n", strings.Repeat("w", 290), 'a'+i%26)
		fmt.Fprintf(&b, "[19-Dec-2026 10:00:00 UTC] PHP Notice:  %s%c\n", strings.Repeat("n", 290), 'a'+i%26)
	}
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, b.String())
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), `{"limit":50}`)
	require.NoError(t, err)
	assert.Contains(t, res.Content, "more not shown")
	assert.Contains(t, res.Content, "`contains`", "a cut list says how to narrow it")
	assert.Less(t, len(res.Content), maxListBytes+800)
}

func TestErrorLogWindowCut(t *testing.T) {
	const size = 3_000_000
	tail := "e of an older entry\n#1 {main}\n" + warnLine
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`))
	r.Answer(wcArgv(pathDebug), Output{Stdout: fmt.Sprintf("%d %s\n", size, pathDebug)}).
		Answer(tailArgv(pathDebug), Output{Stdout: tail})
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)

	f := res.Facts.ErrorLog
	assert.Equal(t, int64(size), f.Bytes)
	require.Len(t, f.Groups, 1, "the lines of the cut entry are dropped")
	assert.Equal(t, 1, f.Groups[0].Count)
	assert.Contains(t, res.Content, "read the last "+format.Bytes(int64(len(tail))))
	assert.Contains(t, res.Content, "older entries are not covered")
	assert.Equal(t, "1 entry in 1 group, no fatal errors", res.Summary)
}

func TestErrorLogEmptyAndNoTimestamps(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, "").missing(pathPHP).missing(pathRoot)
		res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		require.NoError(t, err)
		assert.Equal(t, int64(0), res.Facts.ErrorLog.Bytes)
		assert.Empty(t, res.Facts.ErrorLog.Groups)
		assert.Contains(t, res.Content, "The log is empty.")
		assert.Equal(t, "empty log", res.Summary)
	})
	t.Run("no timestamps", func(t *testing.T) {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, "one\ntwo\n")
		res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		require.NoError(t, err)
		require.Len(t, res.Facts.ErrorLog.Groups, 2)
		assert.Contains(t, res.Content, "no timestamp")
		assert.Equal(t, "2 entries in 2 groups, no fatal errors", res.Summary)
	})
}

func TestErrorLogInvalidParams(t *testing.T) {
	tests := []struct{ name, params string }{
		{"limit zero", `{"limit":0}`},
		{"limit negative", `{"limit":-1}`},
		{"limit too big", `{"limit":51}`},
		{"limit not a number", `{"limit":"3"}`},
		{"contains too long", `{"contains":"` + strings.Repeat("a", 201) + `"}`},
		{"contains too long in characters", `{"contains":"` + strings.Repeat("é", 201) + `"}`},
		{"unknown", `{"path":"/etc/passwd"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner(t)
			_, err := runErrorLog(t, errorLogSet(r, nil, ""), tt.params)
			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.Empty(t, r.Calls, "nothing runs for bad parameters")
		})
	}
	t.Run("limits are accepted", func(t *testing.T) {
		for _, params := range []string{`{"limit":1}`, `{"limit":50}`, `{"contains":"` + strings.Repeat("é", 200) + `"}`, `{"contains":""}`, `null`} {
			r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
			_, err := runErrorLog(t, errorLogSet(r, nil, ""), params)
			assert.NoError(t, err, params)
		}
	})
}

func TestErrorLogSchema(t *testing.T) {
	tool := New(Env{}).readErrorLog()
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(tool.Schema(), &schema))
	require.Contains(t, schema.Properties, "contains")
	require.Contains(t, schema.Properties, "limit")
	assert.Contains(t, schema.Properties["contains"]["description"], "200")
	assert.Contains(t, schema.Properties["limit"]["description"], "1 to 50")
	// The provider's strict mode rejects these keywords: the ranges are in the descriptions.
	for _, keyword := range []string{"minimum", "maximum", "maxLength", "minLength", "pattern"} {
		assert.NotContains(t, string(tool.Schema()), keyword)
	}
	assert.Equal(t, "read_error_log", tool.Name())
	assert.Equal(t, domain.PermissionReadOnly, tool.Permission())
}

func publicResponse(url string, status int, contentType string) Response {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	return Response{URL: url, Status: status, Header: h}
}

func TestErrorLogPublic(t *testing.T) {
	const url = "https://example.com/wp-content/debug.log"
	tests := []struct {
		name       string
		res        Response
		err        error
		wantPublic bool
		wantNotice string
	}{
		{name: "200 as plain text", res: publicResponse(url, 200, "text/plain"), wantPublic: true},
		{name: "200 with a charset", res: publicResponse(url, 200, "text/plain; charset=UTF-8"), wantPublic: true},
		{name: "200 as a download", res: publicResponse(url, 200, "application/octet-stream"), wantPublic: true},
		{name: "200 without a content type", res: publicResponse(url, 200, ""), wantPublic: true},
		{name: "200 with an HTML page", res: publicResponse(url, 200, "text/html; charset=UTF-8")},
		{name: "200 with an HTML page in capitals", res: publicResponse(url, 200, "Text/HTML")},
		{name: "403", res: publicResponse(url, 403, "text/html")},
		{name: "404", res: publicResponse(url, 404, "text/plain")},
		{name: "301 not followed", res: Response{URL: url, Status: 301, RefusedRedirect: "https://other.example/x", RefusedReason: "it goes to another host"}},
		{name: "200 after a redirect to another page", res: publicResponse("https://example.com/login/", 200, "text/plain")},
		{name: "200 after a redirect to the same path", res: publicResponse(url, 200, "text/plain"), wantPublic: true},
		{name: "request failed", err: &domain.ToolError{Kind: domain.KindFailed, Message: "TLS certificate expired"}, wantNotice: "TLS certificate expired"},
		{name: "path refused", err: &domain.ToolError{Kind: domain.KindInvalidParams, Message: "Invalid path"}, wantNotice: "Invalid path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
			p := newFakeProber(t).Then("/wp-content/debug.log", tt.res, tt.err)
			res, err := runErrorLog(t, errorLogSet(r, p, ""), "")
			require.NoError(t, err)

			assert.Equal(t, tt.wantPublic, res.Facts.ErrorLog.Public)
			assert.Equal(t, []string{"/wp-content/debug.log"}, p.Calls)
			if tt.wantNotice == "" {
				assert.Empty(t, res.Facts.Notices)
			} else {
				require.Len(t, res.Facts.Notices, 1)
				assert.Contains(t, res.Facts.Notices[0], "could not be checked")
				assert.Contains(t, res.Facts.Notices[0], tt.wantNotice)
				assert.Contains(t, res.Facts.Notices[0], pathDebug)
			}
			if tt.wantPublic {
				assert.Contains(t, res.Content, "Publicly readable over HTTP: yes")
			}
		})
	}
}

// TestErrorLogKeepsThePublicURL uses a site in a subdirectory: the prober
// adds the site's path, so the address is the one it answered at.
func TestErrorLogKeepsThePublicURL(t *testing.T) {
	const blog = "https://example.com/blog/wp-content/debug.log"
	for _, tt := range []struct {
		name string
		res  Response
		err  error
		want string
	}{
		{"public", publicResponse(blog, 200, "text/plain"), nil, blog},
		{"not public", publicResponse(blog, 403, "text/html"), nil, ""},
		{"not checked", Response{}, &domain.ToolError{Kind: domain.KindFailed, Message: "TLS certificate expired"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
			p := newFakeProber(t).Then("/wp-content/debug.log", tt.res, tt.err)
			res, err := runErrorLog(t, errorLogSet(r, p, ""), "")
			require.NoError(t, err)
			assert.Equal(t, tt.want, res.Facts.ErrorLog.URL)
			assert.Equal(t, pathDebug, res.Facts.ErrorLog.Path)
		})
	}
}

func TestErrorLogReadsTheSizeAfterALoginBanner(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`))
	r.Answer(wcArgv(pathDebug), Output{Stdout: loginBanner + fmt.Sprintf("%d %s\n", len(sampleLog), pathDebug)}).
		Answer(tailArgv(pathDebug), Output{Stdout: sampleLog})

	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")

	require.NoError(t, err)
	assert.Equal(t, int64(len(sampleLog)), res.Facts.ErrorLog.Bytes)
	assert.Len(t, res.Facts.ErrorLog.Groups, 2)
}

func TestErrorLogPublicEndsTheRun(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
	p := newFakeProber(t).Then("/wp-content/debug.log", Response{}, context.Canceled)
	_, err := runErrorLog(t, errorLogSet(r, p, ""), "")
	assert.ErrorIs(t, err, context.Canceled)
}

func TestErrorLogOutsideTheWordPressPathIsNotRequested(t *testing.T) {
	// The second one starts with the WordPress path, but is another directory.
	// The third leaves it with "..".
	for configured, outside := range map[string]string{
		"/var/log/acme.log":         "/var/log/acme.log",
		"/srv/acme-other/debug.log": "/srv/acme-other/debug.log",
		"/srv/acme/../log/x.log":    "/srv/log/x.log",
	} {
		t.Run(configured, func(t *testing.T) {
			r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(outside, sampleLog)
			p := newFakeProber(t)
			res, err := runErrorLog(t, errorLogSet(r, p, configured), "")
			require.NoError(t, err)
			assert.False(t, res.Facts.ErrorLog.Public)
			assert.Empty(t, p.Calls)
			assert.Empty(t, res.Facts.Notices)
			assert.Contains(t, res.Content, "Publicly readable over HTTP: no")
		})
	}
}

func TestErrorLogPublicPathIsEscaped(t *testing.T) {
	const name = "/srv/acme/logs/my log.txt"
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG="`+name+`"`)).file(name, sampleLog)
	p := newFakeProber(t).Then("/logs/my%20log.txt", publicResponse("https://example.com/logs/my%20log.txt", 200, "text/plain"), nil)
	res, err := runErrorLog(t, errorLogSet(r, p, ""), "")
	require.NoError(t, err)
	assert.True(t, res.Facts.ErrorLog.Public)
}

func TestErrorLogWithoutProber(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	assert.False(t, res.Facts.ErrorLog.Public)
	require.Len(t, res.Facts.Notices, 1)
	assert.Contains(t, res.Facts.Notices[0], "could not be checked")
}

func TestErrorLogFactsContent(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
	p := newFakeProber(t).Then("/wp-content/debug.log", publicResponse("https://example.com/wp-content/debug.log", 200, "text/plain"), nil)
	res, err := runErrorLog(t, errorLogSet(r, p, ""), "")
	require.NoError(t, err)

	f := res.Facts.ErrorLog
	assert.Equal(t, pathDebug, f.Path)
	assert.Equal(t, int64(len(sampleLog)), f.Bytes)
	assert.True(t, f.Public)
	require.Len(t, f.Groups, 2)
	assert.Equal(t, "fatal", f.Groups[0].Level)
	assert.Equal(t, time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC), f.Groups[0].LastSeen)
	assert.Equal(t, 2, f.Groups[1].Count)
	assert.Empty(t, res.Facts.Missing)
}

func TestErrorLogCommandOutputIsSanitizedLater(t *testing.T) {
	// The tool keeps the log's text as it is, bar the size limit: a wrapper
	// masks secrets. Invalid UTF-8 from a cut multi-byte character is repaired.
	log := "[19-Dec-2026 10:00:00 UTC] PHP Warning:  bad \xff byte\n"
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, log)
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	assert.Contains(t, res.Content, "bad \uFFFD byte")
}

func TestErrorLogUnexpectedRunnerErrorIsAnUnreadableLog(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).missing(pathPHP).missing(pathRoot)
	r.Fail(wcArgv(pathDebug), errors.New("boom"))
	_, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), pathDebug)
	assert.Contains(t, err.Error(), "boom")
}

func TestErrorLogCutWithoutTimestampsStillReadsLines(t *testing.T) {
	tail := "rt of a line\nsecond problem\nthird problem\n"
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`))
	r.Answer(wcArgv(pathDebug), Output{Stdout: "3000000 x\n"}).Answer(tailArgv(pathDebug), Output{Stdout: tail})
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	assert.Len(t, res.Facts.ErrorLog.Groups, 2)
	assert.Equal(t, "2 entries in 2 groups, no fatal errors", res.Summary)
}

func TestErrorLogContentWithoutEntries(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, "  \n\n")
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	assert.Equal(t, "no entries could be read", res.Summary)
	assert.Contains(t, res.Content, "No entries could be read")
	notices := noticesWith(res, "no entries could be read")
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], pathDebug)
}

func TestErrorLogFullWindowCountsAsCut(t *testing.T) {
	// The file grew after wc: the text fills the whole window.
	head := "partial line of an older entry\n"
	body := warnLine
	const line = "[20-Dec-2026 08:00:01 UTC] PHP Notice:  x\n"
	text := head + body + strings.Repeat(line, (logReadBytes-len(head)-len(body))/len(line))
	text += strings.Repeat("\n", logReadBytes-len(text))
	require.Equal(t, logReadBytes, len(text))
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`))
	r.Answer(wcArgv(pathDebug), Output{Stdout: "100 x\n"}).Answer(tailArgv(pathDebug), Output{Stdout: text})
	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
	require.NoError(t, err)
	assert.Len(t, res.Facts.ErrorLog.Groups, 2, "the partial first line is not an entry")
	assert.Contains(t, res.Content, "older entries are not covered")
}

func TestErrorLogNotPublicNamesThePath(t *testing.T) {
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
	p := newFakeProber(t).Then("/wp-content/debug.log", publicResponse("https://example.com/wp-content/debug.log", 403, "text/html"), nil)
	res, err := runErrorLog(t, errorLogSet(r, p, ""), "")
	require.NoError(t, err)
	assert.Contains(t, res.Content, "Publicly readable over HTTP: no (not at /wp-content/debug.log)")
}

func TestErrorLogUnknownZoneGivesOneNotice(t *testing.T) {
	for _, zone := range []string{"Not/AZone", "europe/madrid", "EUROPE/MADRID", "Local"} {
		t.Run(zone, func(t *testing.T) {
			log := "[19-Dec-2026 10:00:00 " + zone + "] PHP Warning:  a\n[19-Dec-2026 11:00:00 " + zone + "] PHP Warning:  b\n"
			r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, log)
			res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
			require.NoError(t, err)
			notices := noticesWith(res, "time zone")
			require.Len(t, notices, 1)
			assert.Contains(t, notices[0], `"`+zone+`"`)
			assert.Contains(t, notices[0], "UTC")
			assert.Equal(t, time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC), res.Facts.ErrorLog.Groups[1].FirstSeen)
		})
	}
	t.Run("known zones give none", func(t *testing.T) {
		log := "[19-Dec-2026 10:00:00 Europe/Madrid] PHP Warning:  a\n[19-Dec-2026 10:00:00 Etc/GMT+5] PHP Warning:  b\n[19-Dec-2026 10:00:00 EST] PHP Warning:  c\n[19-Dec-2026 10:00:00 America/Port-au-Prince] PHP Warning:  d\n"
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, log)
		res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		require.NoError(t, err)
		assert.Empty(t, noticesWith(res, "time zone"))
	})
}

func TestErrorLogListsAtMostFiveUnknownZones(t *testing.T) {
	var log strings.Builder
	for i := 1; i <= 7; i++ {
		fmt.Fprintf(&log, "[19-Dec-2026 10:00:00 Not/Zone%d] PHP Warning:  a\n", i)
	}
	r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, log.String())

	res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")

	require.NoError(t, err)
	notices := noticesWith(res, "time zone")
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], `time zones "Not/Zone1", "Not/Zone2", "Not/Zone3", "Not/Zone4", "Not/Zone5" and 2 more, which are not recognized`)
	assert.NotContains(t, notices[0], "Not/Zone6")
}

// noticesWith returns the notices of a result that contain text.
func noticesWith(res agent.Result, text string) []string {
	var out []string
	for _, n := range res.Facts.Notices {
		if strings.Contains(n, text) {
			out = append(out, n)
		}
	}
	return out
}

// A reason that ends in a period can go in the middle of a sentence.
func TestErrorLogReasonsInSentences(t *testing.T) {
	const stopped = "The tail command did not finish within 30s and was stopped"
	t.Run("unreadable log", func(t *testing.T) {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathPHP, sampleLog)
		r.Answer(wcArgv(pathDebug), Output{Stdout: "10 x\n"}).Answer(tailArgv(pathDebug), Output{ExitCode: 124})
		res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		require.NoError(t, err)
		notices := noticesWith(res, "exists but could not be read")
		require.Len(t, notices, 1)
		assert.Contains(t, notices[0], "("+stopped+"), so its errors")
	})
	t.Run("publicness", func(t *testing.T) {
		r := newLogRunner(t, constantsOut(`WP_DEBUG_LOG=false`)).file(pathDebug, sampleLog)
		p := newFakeProber(t).Then("/wp-content/debug.log", Response{}, &domain.ToolError{Kind: domain.KindTimeout, Message: "The site did not answer within 10s."})
		res, err := runErrorLog(t, errorLogSet(r, p, ""), "")
		require.NoError(t, err)
		require.Len(t, res.Facts.Notices, 1)
		assert.True(t, strings.HasSuffix(res.Facts.Notices[0], ": The site did not answer within 10s."), res.Facts.Notices[0])
	})
	t.Run("constants", func(t *testing.T) {
		r := newFakeRunner(t).Answer(constantsArgv, Output{ExitCode: 1, Stderr: "Error: Parse error in wp-config.php."})
		logRunner{r}.file(pathDebug, sampleLog)
		res, err := runErrorLog(t, errorLogSet(r, nil, ""), "")
		require.NoError(t, err)
		assert.Contains(t, res.Content, "wp-config.php), so the default")
	})
}
