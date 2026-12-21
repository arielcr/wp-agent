package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestEveryBaselineToolProvidesFacts(t *testing.T) {
	for _, tool := range New(Env{}).Baseline() {
		assert.NotEmpty(t, Provides(tool.Name(), nil), "Provides has no entry for %s", tool.Name())
	}
	assert.Equal(t, []domain.FactKind{domain.FactSite}, Provides("site_info", nil))
	assert.Equal(t, []domain.FactKind{domain.FactCoreUpdates}, Provides("check_core_updates", nil))
	assert.Equal(t, []domain.FactKind{domain.FactPlugins, domain.FactPluginBlocks, domain.FactCodeLoad}, Provides("list_plugins", nil))
	assert.Equal(t, []domain.FactKind{domain.FactThemes, domain.FactThemeBlocks}, Provides("list_themes", nil))
	assert.Equal(t, []domain.FactKind{domain.FactTables, domain.FactOptions}, Provides("db_overview", nil))
	assert.Equal(t, []domain.FactKind{domain.FactCron}, Provides("list_cron_events", nil))
	assert.Equal(t, []domain.FactKind{domain.FactErrorLog}, Provides("read_error_log", nil))
	assert.Equal(t, []domain.FactKind{domain.FactHomeResponse, domain.FactHomePage}, Provides("http_check", nil))
	assert.Empty(t, Provides("nope", nil))

	got := Provides("http_check", nil)
	got[0] = domain.FactSite
	assert.Equal(t, domain.FactHomeResponse, Provides("http_check", nil)[0], "a caller can not change the map")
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
