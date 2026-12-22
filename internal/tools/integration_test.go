//go:build integration

package tools_test

import (
	"context"
	"net/url"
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
// demo site and checks the problems the seed script plants. It only reads from
// the demo, which other tests share.
func TestIntegrationBaselineAgainstDemo(t *testing.T) {
	r := dockerexec.New(demoContainer, nil)
	if err := r.Open(t.Context()); err != nil {
		testenv.Unavailable(t, "the demo container is not running (%v): run `make demo-up`", err)
	}
	t.Cleanup(func() { _ = r.Close() })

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
	assert.NotEmpty(t, site.Theme)

	require.NotNil(t, results["check_core_updates"].Facts.CoreUpdates)

	plugins := results["list_plugins"].Facts
	require.NotNil(t, plugins.Plugins)
	require.NotNil(t, plugins.PluginBlocks, "the demo's WP-CLI can tell blocked updates")
	assert.Equal(t, []string{"acme-forms"}, blockedNames(plugins.PluginBlocks))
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

func blockedNames(b *domain.UpdateBlockFacts) []string {
	var names []string
	for _, item := range b.Items {
		names = append(names, item.Name)
	}
	return names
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

	found := run("find_in_code", `{"text":"Fictional form builder"}`)
	assert.Equal(t, "1 match", found.Summary)
	assert.Contains(t, found.Content, "- plugins/acme-forms: plugins/acme-forms/acme-forms.php line 4")
	assert.NotContains(t, found.Content, "wp-agent demo", "the matched line is never shown")
	assert.NotContains(t, found.Content, "/var/www/html")

	hostile := run("find_in_code", `{"text":"--include=*"}`)
	assert.Equal(t, "no matches in installed code", hostile.Summary)
}
