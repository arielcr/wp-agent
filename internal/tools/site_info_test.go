package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

var (
	acme = wpcli.Builder{Bin: "wp", Path: "/srv/acme"}
	// acmeCLI builds the commands that load WordPress, which run in WP-CLI's
	// cli context: every fixture's WP-CLI takes --context.
	acmeCLI         = wpcli.Builder{Bin: "wp", Path: "/srv/acme", CLIContext: true}
	coreVersionArgv = acme.CoreVersion()
	activeThemeArgv = acmeCLI.Args(false, "theme", "list", "--status=active", "--skip-update-check")
)

// strictSet is a Set with --strict-read-only.
func strictSet(r Runner) *Set {
	return New(Env{Runner: r, WP: acme, StrictReadOnly: true})
}

// assertNoSecrets fails when a command asked for database credentials, keys
// or salts.
func assertNoSecrets(t *testing.T, r *fakeRunner) {
	t.Helper()
	for _, c := range r.Calls {
		for _, arg := range c.Argv {
			assert.NotContains(t, arg, "DB_")
			assert.NotContains(t, arg, "_KEY")
			assert.NotContains(t, arg, "_SALT")
		}
	}
}

func siteRunner(t *testing.T, version string) *fakeRunner {
	t.Helper()
	return newFakeRunner(t).
		Answer(coreVersionArgv, Output{Stdout: fixture(t, version, "core_version.txt")}).
		Answer(cliInfoArgv, Output{Stdout: fixture(t, version, "cli_info.json")}).
		Answer(constantsArgv, Output{Stdout: fixture(t, version, "config_list.json")}).
		Answer(activeThemeArgv, Output{Stdout: fixture(t, version, "theme_list_active.json")})
}

func TestSiteInfo(t *testing.T) {
	for _, v := range wpVersions {
		t.Run(v, func(t *testing.T) {
			r := siteRunner(t, v)

			res, err := testSet(t, r).siteInfo().Execute(context.Background(), nil)

			require.NoError(t, err)
			require.NotNil(t, res.Facts.Site)
			site := *res.Facts.Site
			assert.Equal(t, "7.2", site.WPVersion)
			assert.Regexp(t, `^8\.`, site.PHPVersion)
			assert.True(t, strings.HasPrefix(site.WPCLIVersion, v), site.WPCLIVersion)
			assert.Equal(t, "ipsum", site.Theme)
			assert.Equal(t, "/var/www/html/wp-content", site.ContentDir)
			assert.False(t, site.Multisite)
			assert.True(t, site.Debug && site.DebugLog, "the demo logs PHP errors")
			assert.False(t, site.DebugDisplay, "and doesn't show them")
			assert.Empty(t, site.DebugLogPath, "to the default file")
			assert.Empty(t, res.Facts.Missing)

			assert.Equal(t, [][]string{coreVersionArgv, cliInfoArgv, constantsArgv, activeThemeArgv}, argvs(r))
			assertNoSecrets(t, r)

			assert.Contains(t, res.Content, "WordPress 7.2")
			assert.Contains(t, res.Content, "Active theme: ipsum")
			assert.Contains(t, res.Content, "WP_DEBUG is on.\n")
			assert.Contains(t, res.Content, "WP_DEBUG_LOG is on and writes to the default file (wp-content/debug.log).\n")
			assert.Contains(t, res.Content, "the version WP-CLI runs with")
			assert.Contains(t, res.Content, "can differ from the web server's")
			assert.NotContains(t, res.Content, "Only the main site")
			assert.Equal(t, "WordPress 7.2, PHP "+site.PHPVersion+", WP-CLI "+site.WPCLIVersion, res.Summary)
		})
	}
}

func argvs(r *fakeRunner) [][]string {
	var out [][]string
	for _, c := range r.Calls {
		out = append(out, c.Argv)
	}
	return out
}

func TestSiteInfoDebugSettings(t *testing.T) {
	tests := []struct {
		name       string
		config     string
		wantDebug  bool
		wantLog    bool
		wantPath   string
		wantShown  bool
		wantMulti  bool
		wantInText string
	}{
		{name: "everything off", config: `[{"name":"WP_DEBUG","value":false}]`},
		{
			name:   "debug on, display undefined means shown",
			config: `[{"name":"WP_DEBUG","value":true}]`, wantDebug: true, wantShown: true,
			wantInText: "WP_DEBUG is on",
		},
		{
			name:   "debug on, display off",
			config: `[{"name":"WP_DEBUG","value":true},{"name":"WP_DEBUG_DISPLAY","value":false}]`, wantDebug: true,
		},
		{
			name:   "debug off, display on shows nothing",
			config: `[{"name":"WP_DEBUG","value":false},{"name":"WP_DEBUG_DISPLAY","value":true}]`,
		},
		{
			name:   "log true",
			config: `[{"name":"WP_DEBUG","value":true},{"name":"WP_DEBUG_LOG","value":true},{"name":"WP_DEBUG_DISPLAY","value":false}]`, wantDebug: true, wantLog: true,
			wantInText: "default file",
		},
		{
			name:   "relative log path",
			config: `[{"name":"WP_DEBUG_LOG","value":"logs/debug.log"}]`, wantLog: true, wantPath: "logs/debug.log",
			wantInText: "logs/debug.log (a relative path)",
		},
		{name: "log 1", config: `[{"name":"WP_DEBUG_LOG","value":1}]`, wantLog: true},
		{name: "log string true", config: `[{"name":"WP_DEBUG_LOG","value":"true"}]`, wantLog: true},
		{name: "log string 1", config: `[{"name":"WP_DEBUG_LOG","value":"1"}]`, wantLog: true},
		{
			name:   "log path",
			config: `[{"name":"WP_DEBUG_LOG","value":"/var/log/acme-debug.log"}]`, wantLog: true, wantPath: "/var/log/acme-debug.log",
			wantInText: "/var/log/acme-debug.log",
		},
		{name: "log false", config: `[{"name":"WP_DEBUG_LOG","value":false}]`},
		{name: "log 0", config: `[{"name":"WP_DEBUG_LOG","value":0}]`},
		{name: "log empty string", config: `[{"name":"WP_DEBUG_LOG","value":""}]`},
		{name: "log string 0", config: `[{"name":"WP_DEBUG_LOG","value":"0"}]`},
		{name: "log null", config: `[{"name":"WP_DEBUG_LOG","value":null}]`},
		{
			name:   "multisite",
			config: `[{"name":"MULTISITE","value":true}]`, wantMulti: true,
			wantInText: "Only the main site is audited",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := siteRunner(t, "3.0").Answer(constantsArgv, Output{Stdout: tt.config})

			res, err := testSet(t, r).siteInfo().Execute(context.Background(), nil)

			require.NoError(t, err)
			site := res.Facts.Site
			assert.Equal(t, tt.wantDebug, site.Debug, "Debug")
			assert.Equal(t, tt.wantLog, site.DebugLog, "DebugLog")
			assert.Equal(t, tt.wantPath, site.DebugLogPath, "DebugLogPath")
			assert.Equal(t, tt.wantShown, site.DebugDisplay, "DebugDisplay")
			assert.Equal(t, tt.wantMulti, site.Multisite, "Multisite")
			assert.Contains(t, res.Content, tt.wantInText)
		})
	}
}

func TestSiteInfoNoticesAMultisite(t *testing.T) {
	for config, want := range map[string][]string{
		`[{"name":"MULTISITE","value":true}]`:  {"The site is a multisite network: only its main site is audited."},
		`[{"name":"MULTISITE","value":false}]`: nil,
	} {
		r := siteRunner(t, "3.0").Answer(constantsArgv, Output{Stdout: config})

		res, err := testSet(t, r).siteInfo().Execute(context.Background(), nil)

		require.NoError(t, err)
		assert.Equal(t, want, res.Facts.Notices, config)
	}
}

func TestSiteInfoFailsWhenACommandFails(t *testing.T) {
	for _, argv := range [][]string{coreVersionArgv, cliInfoArgv, constantsArgv, activeThemeArgv} {
		t.Run(strings.Join(argv[len(argv)-3:], " "), func(t *testing.T) {
			r := siteRunner(t, "3.0").Answer(argv, Output{ExitCode: 1, Stderr: "Error: nope"})

			res, err := testSet(t, r).siteInfo().Execute(context.Background(), nil)

			require.Error(t, err)
			assert.Equal(t, domain.KindFailed, domain.KindOf(err))
			assert.Nil(t, res.Facts.Site)
		})
	}
}

func TestSiteInfoBadOutputFails(t *testing.T) {
	for name, answer := range map[string]struct {
		argv []string
		out  string
	}{
		"version":     {coreVersionArgv, "Error: not a version\n"},
		"theme list":  {activeThemeArgv, "not json"},
		"config list": {constantsArgv, "{}"},
	} {
		t.Run(name, func(t *testing.T) {
			r := siteRunner(t, "3.0").Answer(answer.argv, Output{Stdout: answer.out})
			_, err := testSet(t, r).siteInfo().Execute(context.Background(), nil)
			require.Error(t, err)
		})
	}
}

func TestSiteInfoWithoutActiveTheme(t *testing.T) {
	r := siteRunner(t, "3.0").Answer(activeThemeArgv, Output{Stdout: "[]"})
	res, err := testSet(t, r).siteInfo().Execute(context.Background(), nil)
	require.NoError(t, err)
	assert.Empty(t, res.Facts.Site.Theme)
	assert.Contains(t, res.Content, "Active theme: none")
}

func TestSiteInfoRunsInStrictMode(t *testing.T) {
	r := siteRunner(t, "3.0")
	res, err := strictSet(r).siteInfo().Execute(context.Background(), nil)
	require.NoError(t, err)
	assert.NotNil(t, res.Facts.Site)
}

func TestNoParameterToolsRejectParameters(t *testing.T) {
	s := testSet(t, newFakeRunner(t))
	for _, tool := range s.Baseline() {
		// These two take parameters of their own.
		if tool.Name() == "http_check" || tool.Name() == "read_error_log" {
			continue
		}
		t.Run(tool.Name(), func(t *testing.T) {
			assert.JSONEq(t, `{"type":"object","properties":{},"additionalProperties":false}`, string(tool.Schema()))
			assert.Equal(t, domain.PermissionReadOnly, tool.Permission())

			_, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"/etc"}`))

			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
		})
	}
}

var _ agent.Tool = (*siteInfo)(nil)

func TestWordPressVersion(t *testing.T) {
	r := newFakeRunner(t).Answer(coreVersionArgv, Output{Stdout: "6.8.1\n"})

	v, err := New(Env{Runner: r, WP: acme}).WordPressVersion(t.Context())

	require.NoError(t, err)
	assert.Equal(t, "6.8.1", v)
	assert.Equal(t, 1, r.Count(coreVersionArgv), "the one read-only command, and nothing else")
	assert.Len(t, r.Calls, 1)
}

func TestWordPressVersionFails(t *testing.T) {
	r := newFakeRunner(t).Answer(coreVersionArgv, Output{Stderr: "Error: This does not seem to be a WordPress installation.\n", ExitCode: 1})

	_, err := New(Env{Runner: r, WP: acme}).WordPressVersion(t.Context())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "WordPress")
}
