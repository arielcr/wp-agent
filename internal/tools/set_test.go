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

func TestCLIInfoFailureIsNotCached(t *testing.T) {
	r := newFakeRunner(t).Answer(cliInfoArgv, Output{ExitCode: 1, Stderr: "Error: nope"})
	s := testSet(t, r)

	_, err := s.cliInfo(context.Background())
	require.Error(t, err)

	r.Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")})
	_, err = s.cliInfo(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, r.Count(cliInfoArgv))
}

func TestConstantsAreCached(t *testing.T) {
	r := newFakeRunner(t).Answer(constantsArgv, Output{Stdout: fixture(t, "3.0", "config_list.json")})
	s := testSet(t, r)

	c, err := s.constants(context.Background())
	require.NoError(t, err)
	assert.False(t, c.Get("WP_DEBUG").IsTrue())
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
	for _, argv := range [][]string{pluginListArgv, pluginListStrictArgv} {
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
// broken JSON, and output with no JSON at all, fail what the command was for.
// Only check_core_updates reads output without JSON as an answer: old WP-CLI
// prints nothing when core is up to date.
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
			"broken JSON": `[{"name":"acme",`,
			"no JSON":     loginBanner + "Success: nothing to say.\n",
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

				if tt.tool == "check_core_updates" && name == "no JSON" {
					require.NoError(t, err)
					assert.Empty(t, res.Facts.CoreUpdates.Updates, "old WP-CLI says nothing when core is up to date")
					return
				}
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
