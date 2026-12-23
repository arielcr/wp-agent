package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

var (
	cliInfoArgv   = wpcli.Builder{Path: "/srv/acme"}.Args(false, "cli", "info")
	constantsArgv = wpcli.Builder{Path: "/srv/acme"}.Args(false,
		"config", "list", "WP_DEBUG", "WP_DEBUG_LOG", "WP_DEBUG_DISPLAY", "WP_CONTENT_DIR", "MULTISITE", "table_prefix", "--strict")
)

func TestCLIInfoIsCached(t *testing.T) {
	for _, v := range wpVersions {
		t.Run(v, func(t *testing.T) {
			r := newFakeRunner(t).Answer(cliInfoArgv, Output{Stdout: fixture(t, v, "cli_info.json")})
			s := testSet(t, r)

			info, err := s.cliInfo(context.Background())
			require.NoError(t, err)
			assert.NotEmpty(t, info.WPCLIVersion)
			assert.Regexp(t, `^8\.`, info.PHPVersion)

			again, err := s.cliInfo(context.Background())
			require.NoError(t, err)
			assert.Equal(t, info, again)
			assert.Equal(t, 1, r.Count(cliInfoArgv))
		})
	}
}

// TestCLIInfoFailureIsCached checks that a failed "wp cli info" is kept for
// the run, with its error: every tool that loads WordPress needs it first, and
// would otherwise run it again over SSH, only to fail the same way.
func TestCLIInfoFailureIsCached(t *testing.T) {
	tests := []struct {
		name string
		out  Output
		err  error
	}{
		{name: "failed", out: Output{ExitCode: 1, Stderr: "Error: nope"}},
		{name: "not JSON", out: Output{Stdout: "<html>maintenance</html>"}},
		{name: "connection lost", err: &domain.ToolError{Kind: domain.KindConnectionLost, Message: "ssh gone"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner(t).Answer(cliInfoArgv, tt.out)
			if tt.err != nil {
				r.Fail(cliInfoArgv, tt.err)
			}
			s := testSet(t, r)

			_, first := s.cliInfo(context.Background())
			require.Error(t, first)

			r.Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")})
			_, again := s.cliInfo(context.Background())
			assert.Equal(t, first, again, "the same error")
			assert.Equal(t, 1, r.Count(cliInfoArgv))
		})
	}
}

// TestCLIInfoTimeoutIsNotCached checks that a "wp cli info" that timed out is
// tried again by the next tool while the run's context is live: a slow host
// may answer the next time, and every tool that loads WordPress needs it.
func TestCLIInfoTimeoutIsNotCached(t *testing.T) {
	tests := []struct {
		name string
		out  Output
		err  error
	}{
		{name: "the host's timeout", out: Output{ExitCode: 124}},
		{name: "the runner's timeout", err: &domain.ToolError{Kind: domain.KindTimeout, Message: "wp did not finish within 30s"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner(t).Answer(cliInfoArgv, tt.out)
			if tt.err != nil {
				r.Fail(cliInfoArgv, tt.err)
			}
			s := testSet(t, r)

			_, err := s.cliInfo(context.Background())
			require.Error(t, err)
			require.Equal(t, domain.KindTimeout, domain.KindOf(err))

			r.Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")})
			info, err := s.cliInfo(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "3.0.1", info.WPCLIVersion)
			_, err = s.cliInfo(context.Background())
			require.NoError(t, err)
			assert.Equal(t, 2, r.Count(cliInfoArgv), "tried again once, then the success is kept")
		})
	}
}

// TestCLIInfoFailureOfAnEndedContextIsNotCached checks that a "wp cli info"
// that failed because the run's context ended is not kept: it says nothing
// about WP-CLI, and the last turn of an investigation gets a context with
// time left.
func TestCLIInfoFailureOfAnEndedContextIsNotCached(t *testing.T) {
	r := newFakeRunner(t).Fail(cliInfoArgv, context.DeadlineExceeded)
	s := testSet(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := s.cliInfo(ctx)
	require.Error(t, err)

	r.Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")})
	info, err := s.cliInfo(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "3.0.1", info.WPCLIVersion)
	assert.Equal(t, 2, r.Count(cliInfoArgv))
}

// TestARunReadsTheWPCLIInformationOnce runs every tool of one Set, as a run
// does, and counts the "wp cli info" calls, whether it works or fails.
func TestARunReadsTheWPCLIInformationOnce(t *testing.T) {
	for _, tt := range []struct{ name, version string }{{"fails", ""}, {"works", "3.0.1"}} {
		t.Run(tt.name, func(t *testing.T) {
			r := &anyWPRunner{t: t, version: tt.version}
			s := New(Env{Runner: r, Prober: anyProber{}, WP: acme})

			for _, tool := range slices.Concat(s.Baseline(), s.Investigation()) {
				_, _ = tool.Execute(context.Background(), toolParams[tool.Name()])
			}

			n := 0
			for _, argv := range r.calls {
				if argv[0] == "wp" && subcommand(argv) == "cli info" {
					n++
				}
			}
			assert.Equal(t, 1, n)
		})
	}
}

func TestConstantsAreCached(t *testing.T) {
	r := newFakeRunner(t).Answer(constantsArgv, Output{Stdout: fixture(t, "3.0", "config_list.json")})
	s := testSet(t, r)

	c, err := s.constants(context.Background())
	require.NoError(t, err)
	assert.True(t, c.Get("WP_DEBUG").IsTrue())
	assert.False(t, c.Get("WP_DEBUG_DISPLAY").IsTrue())
	assert.Equal(t, "wp_", c.Get("table_prefix").String())
	assert.Equal(t, "/var/www/html/wp-content", c.Get("WP_CONTENT_DIR").String())

	_, err = s.constants(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, r.Count(constantsArgv))
}

func TestConstantsFailureIsNotCached(t *testing.T) {
	r := newFakeRunner(t).Answer(constantsArgv, Output{ExitCode: 1, Stderr: "Error: Missing fields"})
	s := testSet(t, r)
	_, err := s.constants(context.Background())
	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	_, err = s.constants(context.Background())
	require.Error(t, err)
	assert.Equal(t, 2, r.Count(constantsArgv))
}

func TestConfigValue(t *testing.T) {
	c, err := wpcli.Decode[[]configEntry](`[
		{"name":"A","value":true},
		{"name":"B","value":"1"},
		{"name":"C","value":1},
		{"name":"D","value":false},
		{"name":"E","value":"false"},
		{"name":"F","value":0},
		{"name":"G","value":"/var/log/debug.log"},
		{"name":"H","value":"true"},
		{"name":"I","value":null}]`)
	require.NoError(t, err)
	consts := newWPConstants(c)

	truthy := map[string]bool{"A": true, "B": true, "C": true, "H": true}
	for _, name := range []string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "Z"} {
		assert.Equal(t, truthy[name], consts.Get(name).IsTrue(), name)
	}
	assert.Equal(t, "/var/log/debug.log", consts.Get("G").String())
	assert.Equal(t, "1", consts.Get("C").String())
	assert.Equal(t, "true", consts.Get("A").String())
	assert.Empty(t, consts.Get("Z").String())
	assert.True(t, consts.Has("D"))
	assert.False(t, consts.Has("Z"))
}

func TestContentDir(t *testing.T) {
	t.Run("from constant", func(t *testing.T) {
		r := newFakeRunner(t).Answer(constantsArgv, Output{Stdout: fixture(t, "3.0", "config_list.json")})
		dir, err := testSet(t, r).contentDir(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "/var/www/html/wp-content", dir)
	})
	t.Run("default", func(t *testing.T) {
		r := newFakeRunner(t).Answer(constantsArgv, Output{Stdout: `[{"name":"WP_DEBUG","value":false,"type":"constant"}]`})
		dir, err := testSet(t, r).contentDir(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "/srv/acme/wp-content", dir)
	})
}

func TestBaselineToolsAreUnique(t *testing.T) {
	var names []string
	seen := map[string]bool{}
	for _, tool := range New(Env{}).Baseline() {
		assert.False(t, seen[tool.Name()], "duplicate tool %s", tool.Name())
		seen[tool.Name()] = true
		names = append(names, tool.Name())
	}
	assert.Equal(t, []string{"site_info", "check_core_updates", "list_plugins", "list_themes", "db_overview", "list_cron_events", "read_error_log", "http_check"}, names,
		"the order of the design's table, with http_check last")
}

// allKinds are the kinds of facts there are.
var allKinds = []domain.FactKind{
	domain.FactSite, domain.FactCoreUpdates, domain.FactPlugins, domain.FactPluginBlocks, domain.FactCodeLoad,
	domain.FactThemes, domain.FactThemeBlocks, domain.FactTables, domain.FactOptions, domain.FactCron,
	domain.FactErrorLog, domain.FactHomeResponse, domain.FactHomePage,
}

// kindsOf returns the kinds that facts either hold or say are missing.
func kindsOf(f domain.Facts) []domain.FactKind {
	var out []domain.FactKind
	for _, k := range allKinds {
		if f.Has(k) || slices.ContainsFunc(f.Missing, func(m domain.MissingFact) bool { return m.Kind == k }) {
			out = append(out, k)
		}
	}
	return out
}

// baselineRunner answers every baseline command with the fixtures of a WP-CLI
// version. The error log is in the content directory of the fixtures, unless
// noLog is set.
func baselineRunner(t *testing.T, version string, noLog bool) *fakeRunner {
	t.Helper()
	const logPath = "/var/www/html/wp-content/debug.log"
	r := siteRunner(t, version).
		Answer(coreCheckArgv, Output{Stdout: fixture(t, version, "core_check_update.json")})
	list, _, strict := pluginLists(version)
	for _, argv := range [][]string{list, strict} {
		r.Answer(argv, Output{Stdout: fixture(t, version, "plugin_list.json")})
	}
	for _, argv := range [][]string{themeListArgv, themeListStrictArgv} {
		r.Answer(argv, Output{Stdout: fixture(t, version, "theme_list.json")})
	}
	r.Answer(dbSizeArgv, Output{Stdout: fixture(t, version, "db_size.json")}).
		Answer(optionListArg, Output{Stdout: fixture(t, version, "option_list.json")}).
		Answer(transientsArg, Output{Stdout: fixture(t, version, "option_list_transients.json")}).
		Answer(cronArgv, Output{Stdout: fixture(t, version, "cron_event_list.json")})
	for _, p := range []string{logPath, "/srv/acme/php_errorlog", "/srv/acme/error_log"} {
		r.Answer(wcArgv(p), Output{ExitCode: 1, Stderr: "wc: " + p + ": No such file or directory\n"})
	}
	if !noLog {
		r.Answer(wcArgv(logPath), Output{Stdout: fmt.Sprintf("%d %s\n", len(sampleLog), logPath)}).
			Answer(tailArgv(logPath), Output{Stdout: sampleLog})
	}
	return r
}

// TestEveryBaselineToolProvidesFacts runs each baseline tool and checks that
// the kinds it gathers or says are missing are those of Provides. A kind that
// Provides leaves out would not be marked as failed when the tool fails: its
// rules would say "needs" the tool, and the audit would exit with 0, not 3.
func TestEveryBaselineToolProvidesFacts(t *testing.T) {
	home := func(status int) *fakeProber {
		p := newFakeProber(t)
		for range homeRequests {
			p.Then("/", Response{URL: "https://example.com/", Status: status, Header: http.Header{}}, nil)
		}
		return p
	}
	type scenario struct {
		name, version string
		strict, noLog bool
		status        int
	}
	scenarios := []scenario{
		{name: "strict read-only", version: "3.0", strict: true, status: 200},
		{name: "no error log, site down", version: "3.0", noLog: true, status: 503},
	}
	for _, v := range wpVersions {
		scenarios = append(scenarios, scenario{name: "WP-CLI " + v, version: v, status: 200})
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			set := New(Env{Runner: baselineRunner(t, sc.version, sc.noLog), Prober: home(sc.status), WP: acme, StrictReadOnly: sc.strict})
			for _, tool := range set.Baseline() {
				res, err := tool.Execute(context.Background(), nil)
				require.NoError(t, err, tool.Name())
				assert.Equal(t, Provides(tool.Name(), nil), kindsOf(res.Facts), tool.Name())
			}
		})
	}
	t.Run("another page", func(t *testing.T) {
		p := newFakeProber(t).Then("/about/", Response{URL: "https://example.com/about/", Status: 200}, nil)
		params := json.RawMessage(`{"path":"/about/"}`)
		res, err := New(Env{Prober: p}).httpCheck().Execute(context.Background(), params)
		require.NoError(t, err)
		assert.Empty(t, kindsOf(res.Facts))
		assert.Empty(t, Provides("http_check", params))
	})

	assert.Empty(t, Provides("nope", nil))
	got := Provides("http_check", nil)
	got[0] = domain.FactSite
	assert.Equal(t, domain.FactHomeResponse, Provides("http_check", nil)[0], "a caller can not change the map")
}

// TestBadJSONFailsEveryCaller checks each command whose output is decoded:
// broken JSON, a line that only looks like JSON, and output with no JSON at
// all fail what the command was for. check_core_updates reads output without
// JSON as an answer only when it is blank or says core is up to date, which
// TestCheckCoreUpdates covers.
func TestBadJSONFailsEveryCaller(t *testing.T) {
	tests := []struct {
		tool string
		argv []string
		// kind is the fact that fails when the tool itself still works.
		kind domain.FactKind
	}{
		{tool: "site_info", argv: cliInfoArgv},
		{tool: "site_info", argv: constantsArgv},
		{tool: "site_info", argv: activeThemeArgv},
		{tool: "list_plugins", argv: pluginListArgv},
		{tool: "list_themes", argv: themeListArgv},
		{tool: "db_overview", argv: dbSizeArgv, kind: domain.FactTables},
		{tool: "db_overview", argv: optionListArg, kind: domain.FactOptions},
		{tool: "db_overview", argv: transientsArg, kind: domain.FactOptions},
		{tool: "list_cron_events", argv: cronArgv},
		{tool: "check_core_updates", argv: coreCheckArgv},
	}
	for _, tt := range tests {
		for name, out := range map[string]string{
			"broken JSON":     `[{"name":"acme",`,
			"looks like JSON": "[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom\n",
			"no JSON":         loginBanner + "Success: nothing to say.\n",
		} {
			t.Run(tt.tool+" "+subcommand(tt.argv)+", "+name, func(t *testing.T) {
				r := baselineRunner(t, "3.0", false).Answer(tt.argv, Output{Stdout: out})
				var tool agent.Tool
				for _, b := range New(Env{Runner: r, Prober: newFakeProber(t), WP: acme}).Baseline() {
					if b.Name() == tt.tool {
						tool = b
					}
				}

				res, err := tool.Execute(context.Background(), nil)

				if tt.kind == "" {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				assert.False(t, res.Facts.Has(tt.kind))
				require.Len(t, res.Facts.Missing, 1)
				assert.Equal(t, tt.kind, res.Facts.Missing[0].Kind)
				assert.True(t, res.Facts.Missing[0].Failed)
			})
		}
	}
}

// anyWPRunner answers every WP-CLI command with the 3.0 fixtures, chosen by
// subcommand, and "wp cli info" with the WP-CLI version under test, or with
// an error when the version is empty. Other programs find nothing: wc finds
// no log and grep no match. It records the commands.
type anyWPRunner struct {
	t       *testing.T
	version string
	calls   [][]string
}

func (r *anyWPRunner) Run(_ context.Context, c Command) (Output, error) {
	r.calls = append(r.calls, c.Argv)
	if c.Argv[0] != "wp" {
		return Output{ExitCode: 1, Stderr: "No such file or directory\n"}, nil
	}
	sub := subcommand(c.Argv)
	if sub == "cli info" {
		if r.version == "" {
			return Output{ExitCode: 1, Stderr: "Error: no"}, nil
		}
		return Output{Stdout: fmt.Sprintf(`{"wp_cli_version":%q,"php_version":"8.3.38"}`, r.version)}, nil
	}
	for _, fx := range []struct{ prefix, file string }{
		{"core version", "core_version.txt"},
		{"config list", "config_list.json"},
		{"core check-update", "core_check_update.json"},
		{"plugin list", "plugin_list.json"},
		{"db size", "db_size.json"},
		{"cron event list", "cron_event_list.json"},
	} {
		if strings.HasPrefix(sub, fx.prefix) {
			return Output{Stdout: fixture(r.t, "3.0", fx.file)}, nil
		}
	}
	switch {
	case sub == "theme list" && slices.Contains(c.Argv, "--status=active"):
		return Output{Stdout: fixture(r.t, "3.0", "theme_list_active.json")}, nil
	case sub == "theme list":
		return Output{Stdout: fixture(r.t, "3.0", "theme_list.json")}, nil
	case sub == "option list" && slices.Contains(c.Argv, "--transients"):
		return Output{Stdout: fixture(r.t, "3.0", "option_list_transients.json")}, nil
	case sub == "option list":
		return Output{Stdout: fixture(r.t, "3.0", "option_list.json")}, nil
	}
	r.t.Errorf("unexpected command: %q", c.Argv)
	return Output{ExitCode: 1}, nil
}

// anyProber answers every request with an empty page.
type anyProber struct{}

func (anyProber) Get(_ context.Context, path string) (Response, error) {
	return Response{URL: "https://example.com" + path, Status: 200, Header: http.Header{}}, nil
}

// loadsWordPress reports whether a command is a WP-CLI command that loads
// WordPress. Only "cli info", "core version" and "config list" run before it
// loads.
func loadsWordPress(argv []string) bool {
	if argv[0] != "wp" {
		return false
	}
	sub := subcommand(argv)
	return sub != "cli info" && sub != "core version" && !strings.HasPrefix(sub, "config list")
}

// toolParams are the parameters of the tools that need some. Every other tool
// runs without any, so a new tool that needs some fails the tests below until
// it is added here.
var toolParams = map[string]json.RawMessage{"find_in_code": json.RawMessage(`{"text":"acme_"}`)}

// toolRun is what one tool did, alone in a new Set.
type toolRun struct {
	res agent.Result
	err error
	// loaded are its WP-CLI commands that loaded WordPress.
	loaded [][]string
}

// runEveryTool runs each tool of the Set, the investigation tools included,
// alone in a new Set, so that no tool uses what another one cached.
func runEveryTool(t *testing.T, version string, strict bool) map[string]toolRun {
	t.Helper()
	newSet := func(r Runner) *Set {
		return New(Env{Runner: r, Prober: anyProber{}, WP: acme, StrictReadOnly: strict})
	}
	all := func(s *Set) []agent.Tool { return slices.Concat(s.Baseline(), s.Investigation()) }
	runs := map[string]toolRun{}
	for i, tool := range all(newSet(nil)) {
		r := &anyWPRunner{t: t, version: version}
		res, err := all(newSet(r))[i].Execute(context.Background(), toolParams[tool.Name()])
		run := toolRun{res: res, err: err}
		for _, argv := range r.calls {
			if loadsWordPress(argv) {
				run.loaded = append(run.loaded, argv)
			}
		}
		runs[tool.Name()] = run
	}
	require.Len(t, runs, len(all(newSet(nil))), "tool names are unique")
	return runs
}

// TestCommandsThatLoadWordPressRunInTheCLIContext checks that WordPress always
// loads as for a command-line run. WP-CLI 3.0's default context runs plugin
// and theme commands as the first administrator: that writes a login session
// to wp_usermeta, which two commands at once can leave behind, and it loads
// wp-admin, whose hooks refresh stale update data even under
// --strict-read-only. WP-CLI before 2.6 has only the cli context and doesn't
// take the flag, so it gets none. Neither does a version that can't be read,
// except under --strict-read-only, where no command that loads WordPress runs
// at all, and every tool that would run one says why.
func TestCommandsThatLoadWordPressRunInTheCLIContext(t *testing.T) {
	const (
		flag    = "flag"
		noFlag  = "no flag"
		refused = "refused"
	)
	tests := []struct {
		version string
		strict  bool
		want    string
	}{
		{"3.0.1", false, flag},
		{"3.0.1", true, flag},
		{"3.1.0-alpha-1a2b3c4", false, flag},
		{"3.1.0-alpha-1a2b3c4", true, flag},
		{"2.6.0", false, flag},
		{"2.6.0", true, flag},
		{"2.5.0", false, noFlag},
		{"2.5.0", true, noFlag},
		{"not-a-version", false, noFlag},
		{"not-a-version", true, refused},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("WP-CLI %s, strict %t", tt.version, tt.strict), func(t *testing.T) {
			runs := runEveryTool(t, tt.version, tt.strict)

			if tt.want == refused {
				known := runEveryTool(t, "3.0.1", true)
				for name, run := range runs {
					assert.Empty(t, run.loaded, name)
					if len(known[name].loaded) == 0 {
						assert.NoError(t, run.err, "%s loads no WordPress, so it runs", name)
						continue
					}
					reasons := []string{fmt.Sprint(run.err)}
					for _, m := range run.res.Facts.Missing {
						if m.Failed {
							reasons = append(reasons, m.Reason)
						}
					}
					assert.Contains(t, strings.Join(reasons, "\n"),
						"can't tell whether it supports --context=cli, and --strict-read-only doesn't load WordPress without it",
						"%s says why it failed", name)
					if run.err != nil {
						// The audit marks the facts of a tool as failed for this
						// kind, and not for denied ones.
						assert.Equal(t, domain.KindFailed, domain.KindOf(run.err), name)
					}
				}
				return
			}
			loaded := 0
			for name, run := range runs {
				require.NoError(t, run.err, name)
				for _, argv := range run.loaded {
					loaded++
					assert.Equal(t, tt.want == flag, slices.Contains(argv, "--context=cli"), "%s: %q", name, argv)
				}
			}
			assert.Positive(t, loaded)
		})
	}
}

// TestNoWordPressCommandWithoutTheWPCLIVersion checks that a tool that loads
// WordPress fails, rather than guess whether WP-CLI takes --context, when
// "wp cli info" fails.
func TestNoWordPressCommandWithoutTheWPCLIVersion(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict %t", strict), func(t *testing.T) {
			known := runEveryTool(t, "3.0.1", strict)
			for name, run := range runEveryTool(t, "", strict) {
				assert.Empty(t, run.loaded, name)
				if len(known[name].loaded) == 0 {
					continue
				}
				if run.err == nil {
					require.NotEmpty(t, run.res.Facts.Missing, "%s says what it couldn't read", name)
					for _, m := range run.res.Facts.Missing {
						assert.True(t, m.Failed, "%s: %s", name, m.Kind)
					}
				}
			}
		})
	}
}

// subcommand returns the words of a WP-CLI command line that aren't flags.
func subcommand(argv []string) string {
	var words []string
	for _, a := range argv[1:] {
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	return strings.Join(words, " ")
}

func TestProvidesDependsOnTheCall(t *testing.T) {
	home := []domain.FactKind{domain.FactHomeResponse, domain.FactHomePage}
	tests := []struct {
		name, tool, params string
		want               []domain.FactKind
	}{
		{"no parameters", "http_check", ``, home},
		{"empty object", "http_check", `{}`, home},
		{"home page", "http_check", `{"path":"/"}`, home},
		{"empty path", "http_check", `{"path":""}`, home},
		{"another page", "http_check", `{"path":"/about/"}`, nil},
		{"a query string", "http_check", `{"path":"/shop?add-to-cart=1"}`, nil},
		{"invalid parameters", "http_check", `{"path":3}`, nil},
		{"unknown parameter", "http_check", `{"url":"/"}`, nil},
		{"filtered log", "read_error_log", `{"contains":"acme"}`, []domain.FactKind{domain.FactErrorLog}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Provides(tc.tool, json.RawMessage(tc.params)))
		})
	}
}

// TestToolListsKeepTheirPermissions: the baseline and the investigation only
// read, and every tool that Mutating gives can change the site. An audit runs
// the baseline without asking, so a mutating tool there would run unapproved.
func TestToolListsKeepTheirPermissions(t *testing.T) {
	s := testSet(t, newFakeRunner(t))
	for _, tool := range slices.Concat(s.Baseline(), s.Investigation()) {
		assert.Equal(t, domain.PermissionReadOnly, tool.Permission(), tool.Name())
	}
	for _, tool := range s.Mutating() {
		assert.Equal(t, domain.PermissionMutating, tool.Permission(), tool.Name())
	}
	assert.Empty(t, s.Mutating(), "update_plugin comes in the next task")
}
