//go:build integration

package tools_test

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/adapter/dockerexec"
	"github.com/arielcr/wp-agent/internal/adapter/httpprobe"
	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/testenv"
	"github.com/arielcr/wp-agent/internal/tools"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

const (
	demoContainer = "wp-agent-demo-cli"
	demoURL       = "http://localhost:8080"
)

// TestIntegrationBaselineAgainstDemo runs the WP-CLI baseline tools against the
// demo site and checks the problems the seed script plants. It reads from the
// demo, which other tests share, and refreshes its update data, as an audit
// does.
func TestIntegrationBaselineAgainstDemo(t *testing.T) {
	r := dockerexec.New(demoContainer, nil)
	if err := r.Open(t.Context()); err != nil {
		testenv.Unavailable(t, "the demo container is not running (%v): run `make demo-up`", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	testenv.ChangesDemo(t)

	siteURL, err := url.Parse(demoURL)
	require.NoError(t, err)
	set := tools.New(tools.Env{
		Runner: r,
		Prober: httpprobe.New(siteURL, nil, "wp-agent-integration-test"),
		WP:     wpcli.Builder{Path: "/var/www/html"},
	})
	results := map[string]agent.Result{}
	for _, tool := range set.Baseline() {
		switch tool.Name() {
		case "site_info", "check_core_updates", "list_plugins", "list_themes", "db_overview", "list_cron_events", "read_error_log":
			res, err := tool.Execute(context.Background(), nil)
			require.NoError(t, err, tool.Name())
			results[tool.Name()] = res
			t.Logf("%s: %s\n%s", tool.Name(), res.Summary, res.Content)
		}
	}
	require.Len(t, results, 7)

	site := results["site_info"].Facts.Site
	require.NotNil(t, site)
	assert.NotEmpty(t, site.WPVersion)
	assert.Equal(t, "ipsum", site.Theme)
	assert.True(t, site.Debug && site.DebugLog, "WordPress writes the seeded log")
	assert.False(t, site.DebugDisplay, "and shows no errors on pages")

	require.NotNil(t, results["check_core_updates"].Facts.CoreUpdates)

	plugins := results["list_plugins"].Facts
	require.NotNil(t, plugins.Plugins)
	require.NotNil(t, plugins.PluginBlocks, "the demo's WP-CLI can tell blocked updates")
	assert.Equal(t, []domain.UpdateBlock{{Kind: "plugin", Name: "acme-forms", RequiresPHP: "8.4"}}, plugins.PluginBlocks.Items,
		"WordPress meets the update's other requirement")
	byName := map[string]domain.Extension{}
	active := 0
	for _, p := range plugins.Plugins.Items {
		byName[p.Name] = p
		if p.Status == "active" && (p.Name == "wp-super-cache" || p.Name == "cache-enabler") {
			active++
		}
	}
	assert.NotEmpty(t, byName["akismet"].UpdateVersion, "akismet has an installable update")
	assert.Empty(t, byName["acme-forms"].UpdateVersion, "a blocked update is not installable")
	assert.Equal(t, 2, active, "two page-cache plugins are active")
	require.NotNil(t, plugins.CodeLoad)
	assert.Empty(t, plugins.CodeLoad.FatalError, "the site's code loads")

	themes := results["list_themes"].Facts
	require.NotNil(t, themes.Themes)
	assert.Contains(t, themes.Themes.Items, domain.Extension{Name: "acme-theme", Status: "inactive", Version: "2.3.1"},
		"the theme the site used before ipsum")
	assert.NotNil(t, themes.ThemeBlocks)
	assert.Nil(t, themes.CodeLoad)

	db := results["db_overview"].Facts
	require.NotNil(t, db.Tables)
	var suffixes []string
	for _, tb := range db.Tables.Items {
		suffixes = append(suffixes, tb.Suffix)
	}
	assert.Contains(t, suffixes, "woocommerce_sessions", "the seeded leftover table")
	require.NotNil(t, db.Options)
	assert.GreaterOrEqual(t, db.Options.AutoloadedBytes, int64(2_400_000), "the seeded autoloaded options")
	assert.Positive(t, db.Options.Transients, "the demo has transients")
	assert.Empty(t, db.Missing)

	cron := results["list_cron_events"].Facts
	require.NotNil(t, cron.Cron)
	var hooks []string
	for _, e := range cron.Cron.Events {
		hooks = append(hooks, e.Hook)
	}
	assert.Contains(t, hooks, "woocommerce_cleanup_sessions", "the seeded cron hook")

	errLog := results["read_error_log"].Facts
	require.NotNil(t, errLog.ErrorLog, "the demo has an error log")
	assert.Equal(t, "/var/www/html/wp-content/debug.log", errLog.ErrorLog.Path)
	assert.True(t, errLog.ErrorLog.Public, "the seeded log is served over HTTP")
	assert.Equal(t, demoURL+"/wp-content/debug.log", errLog.ErrorLog.URL)
	assert.Empty(t, errLog.Notices)
	var fatal []domain.LogGroup
	for _, g := range errLog.ErrorLog.Groups {
		if g.Level == "fatal" {
			fatal = append(fatal, g)
		}
	}
	require.Len(t, fatal, 1, "one seeded fatal error")
	// The seed dates its entries back from when it runs: the newest one hour
	// before, the fatal error two days and an hour and a half before.
	var newest time.Time
	for _, g := range errLog.ErrorLog.Groups {
		if g.LastSeen.After(newest) {
			newest = g.LastSeen
		}
	}
	assert.Equal(t, 2*24*time.Hour+30*time.Minute, newest.Sub(fatal[0].LastSeen), "the fatal error's time is read right")
	assert.Contains(t, fatal[0].Message, "acme_forms_render_field")
}

// TestIntegrationDemoLogMatchesItsCode checks that every entry the seed puts
// in the demo's error log names code that is on the site, at the line the
// entry states, so an investigation can follow it. It only reads from the
// demo, which other tests share.
func TestIntegrationDemoLogMatchesItsCode(t *testing.T) {
	r := dockerexec.New(demoContainer, nil)
	if err := r.Open(t.Context()); err != nil {
		testenv.Unavailable(t, "the demo container is not running (%v): run `make demo-up`", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	testenv.ReadsDemo(t)
	siteURL, err := url.Parse(demoURL)
	require.NoError(t, err)
	set := tools.New(tools.Env{
		Runner: r,
		Prober: httpprobe.New(siteURL, nil, "wp-agent-integration-test"),
		WP:     wpcli.Builder{Path: "/var/www/html"},
	})
	byName := map[string]agent.Tool{}
	for _, tool := range slices.Concat(set.Baseline(), set.Investigation()) {
		byName[tool.Name()] = tool
	}

	res, err := byName["read_error_log"].Execute(t.Context(), nil)
	require.NoError(t, err)
	require.NotNil(t, res.Facts.ErrorLog)
	var messages []string
	counts := map[string]int{}
	for _, g := range res.Facts.ErrorLog.Groups {
		messages = append(messages, g.Level+": "+g.Message)
		counts[g.Level] = g.Count
	}
	// The theme's deprecation is on every page it rendered, so it comes with
	// most gallery warnings and on other pages too, until the theme switch.
	assert.Equal(t, map[string]int{"fatal": 1, "warning": 13, "deprecated": 12}, counts)
	tests := []struct {
		entry string // what the log says
		text  string // what find_in_code looks for
		code  string // where find_in_code must find it
	}{
		{
			entry: "fatal: PHP Fatal error:  Uncaught Error: Call to undefined function acme_forms_render_field() in " +
				"/var/www/html/wp-content/plugins/acme-forms/includes/render.php:42",
			text: "acme_forms_render_field(",
			code: "plugins/acme-forms/includes/render.php line 42",
		},
		{
			entry: `warning: PHP Warning:  Undefined array key "width" in ` +
				"/var/www/html/wp-content/plugins/acme-gallery/includes/render.php on line 38",
			text: "$settings['width']",
			code: "plugins/acme-gallery/includes/render.php line 38",
		},
		{
			entry: "deprecated: PHP Deprecated:  strpos(): Passing null to parameter #1 ($haystack) of type string is deprecated in " +
				"/var/www/html/wp-content/themes/acme-theme/functions.php on line 37",
			text: "strpos( $campaign",
			code: "themes/acme-theme/functions.php line 37",
		},
	}
	require.Len(t, messages, len(tests), "the log holds the seeded entries only: %q", messages)
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			assert.Contains(t, strings.Join(messages, "\n"), tt.entry)
			found, err := byName["find_in_code"].Execute(t.Context(), []byte(fmt.Sprintf(`{"text":%q}`, tt.text)))
			require.NoError(t, err)
			assert.Contains(t, found.Content, ": "+tt.code+"\n")
		})
	}
}

// TestIntegrationDemoAnswersLikePlainPermalinks checks that the demo's pages
// are reached only by ID, as on a real site with plain permalinks: a pretty
// path is not found, rather than the home page. It requests no page that
// logs an error.
func TestIntegrationDemoAnswersLikePlainPermalinks(t *testing.T) {
	siteURL, err := url.Parse(demoURL)
	require.NoError(t, err)
	p := httpprobe.New(siteURL, nil, "wp-agent-integration-test")
	home, err := p.Get(t.Context(), "/")
	if err != nil {
		testenv.Unavailable(t, "the demo site is not running (%v): run `make demo-up`", err)
	}
	assert.Equal(t, 200, home.Status)
	for _, path := range []string{"/contact/", "/gallery/", "/sample-page/"} {
		res, err := p.Get(t.Context(), path)
		require.NoError(t, err)
		assert.Equal(t, 404, res.Status, path)
	}
}

// TestIntegrationInvestigationToolsAgainstDemo runs the tools that only the
// model calls against the demo, whose containers use BusyBox grep. It only
// reads from the demo, which other tests share.
func TestIntegrationInvestigationToolsAgainstDemo(t *testing.T) {
	r := dockerexec.New(demoContainer, nil)
	if err := r.Open(t.Context()); err != nil {
		testenv.Unavailable(t, "the demo container is not running (%v): run `make demo-up`", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	testenv.ReadsDemo(t)

	set := tools.New(tools.Env{Runner: r, WP: wpcli.Builder{Path: "/var/www/html"}})
	byName := map[string]agent.Tool{}
	for _, tool := range set.Investigation() {
		byName[tool.Name()] = tool
	}
	run := func(name, params string) agent.Result {
		t.Helper()
		res, err := byName[name].Execute(context.Background(), []byte(params))
		require.NoError(t, err, name)
		t.Logf("%s %s: %s\n%s", name, params, res.Summary, res.Content)
		return res
	}

	opts := run("list_autoloaded_options", `{"prefix":"acme_cache_","limit":3}`)
	assert.Contains(t, opts.Content, "autoloaded options starting with the prefix")
	assert.Contains(t, opts.Content, "- acme_cache_")
	assert.Contains(t, opts.Content, "more options not listed because of the limit.")
	assert.NotContains(t, opts.Content, "acme-cache-entry", "values are never shown")
	assert.Empty(t, opts.Facts)

	none := run("find_in_code", `{"text":"acme_cache_"}`)
	assert.Equal(t, "no matches in installed code", none.Summary, "the design's example: nothing uses acme_cache_")

	// The seeded fatal error: the call is where the log says, and the function
	// is defined nowhere, because the file that defines it is missing.
	found := run("find_in_code", `{"text":"acme_forms_render_field"}`)
	assert.Equal(t, "1 match", found.Summary)
	assert.Contains(t, found.Content, "- plugins/acme-forms: plugins/acme-forms/includes/render.php line 42")
	assert.NotContains(t, found.Content, "$html", "the matched line is never shown")
	assert.NotContains(t, found.Content, "/var/www/html")
	assert.Contains(t, found.Content, "\nThe content directory has no mu-plugins directory.\n", "the demo has none, like a fresh install")
	assert.NotContains(t, found.Content, "could not be read", "a directory that doesn't exist hides no code")
	definition := run("find_in_code", `{"text":"function acme_forms_render_field"}`)
	assert.Equal(t, "no matches in installed code", definition.Summary)

	hostile := run("find_in_code", `{"text":"--include=*"}`)
	assert.Equal(t, "no matches in installed code", hostile.Summary)
}
