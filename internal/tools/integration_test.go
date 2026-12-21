//go:build integration

package tools_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/adapter/dockerexec"
	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

const demoContainer = "wp-agent-demo-cli"

// TestIntegrationBaselineAgainstDemo runs the WP-CLI baseline tools against the
// demo site and checks the problems the seed script plants. It only reads from
// the demo, which other tests share.
func TestIntegrationBaselineAgainstDemo(t *testing.T) {
	r := dockerexec.New(demoContainer)
	if err := r.Open(t.Context()); err != nil {
		t.Skipf("the demo container is not running (%v): run `make demo-up`", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	set := tools.New(tools.Env{Runner: r, WP: wpcli.Builder{Path: "/var/www/html"}})
	results := map[string]agent.Result{}
	for _, tool := range set.Baseline() {
		switch tool.Name() {
		case "site_info", "check_core_updates", "list_plugins", "list_themes", "db_overview", "list_cron_events":
			res, err := tool.Execute(context.Background(), nil)
			require.NoError(t, err, tool.Name())
			results[tool.Name()] = res
			t.Logf("%s: %s\n%s", tool.Name(), res.Summary, res.Content)
		}
	}
	require.Len(t, results, 6)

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
}

func blockedNames(b *domain.UpdateBlockFacts) []string {
	var names []string
	for _, item := range b.Items {
		names = append(names, item.Name)
	}
	return names
}
