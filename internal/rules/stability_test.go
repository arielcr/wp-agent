package rules

import (
	"math/rand/v2"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// demoFacts are the facts the demo site gives: every kind is present, and most
// rules have something to say.
func demoFacts() domain.Facts {
	return domain.Facts{
		Site: &domain.SiteFacts{WPVersion: "6.4.2", PHPVersion: "8.1.27", Theme: "acme-theme", DebugDisplay: true},
		CoreUpdates: &domain.CoreUpdateFacts{Updates: []domain.CoreUpdate{
			{Version: "6.4.3", Type: "minor"}, {Version: "6.9", Type: "major"},
		}},
		Plugins: &domain.PluginFacts{MayBeBlocked: true, Items: []domain.Extension{
			{Name: "akismet", Status: "active", Version: "5.0", UpdateVersion: "5.3"},
			{Name: "acme-forms", Status: "active", Version: "1.4.0", UpdateVersion: ""},
			{Name: "cache-enabler", Status: "active", Version: "1.8"},
			{Name: "wp-super-cache", Status: "active", Version: "1.12"},
			{Name: "hello", Status: "inactive", Version: "1.7"},
			{Name: "acme-demo-blocked-update", Status: "must-use", Version: "1.0"},
		}},
		PluginBlocks: &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Kind: "plugin", Name: "acme-forms", RequiresPHP: "99.0"}}},
		ThemeBlocks:  &domain.UpdateBlockFacts{},
		Themes:       &domain.ThemeFacts{Items: []domain.Extension{{Name: "acme-theme", Status: "active", Version: "1.0", UpdateVersion: "1.1"}}},
		CodeLoad:     &domain.CodeLoadFacts{},
		Tables: &domain.TableFacts{Items: []domain.Table{
			{Name: "wp_posts", Suffix: "posts", Bytes: 1000},
			{Name: "wp_woocommerce_sessions", Suffix: "woocommerce_sessions", Bytes: 16384},
			{Name: "wp_woocommerce_log", Suffix: "woocommerce_log", Bytes: 16384},
		}},
		Options: &domain.OptionFacts{AutoloadedBytes: 2400000, Transients: 1500, Autoloaded: []domain.Option{
			{Name: "acme_cache_01", Bytes: 100000},
			{Name: "acme_cache_02", Bytes: 100000},
			{Name: "acme_sync_state_01", Bytes: 100000},
			{Name: "woocommerce_db_version", Bytes: 5},
			{Name: "woocommerce_version", Bytes: 5},
		}},
		Cron: &domain.CronFacts{Events: []domain.CronEvent{
			{Hook: "woocommerce_cleanup_sessions"}, {Hook: "wp_version_check"}, {Hook: "woocommerce_scheduled_sales"},
		}},
		ErrorLog: &domain.ErrorLogFacts{Path: "wp-content/debug.log", Public: true, Groups: []domain.LogGroup{
			{Level: "warning", Message: "w", Count: 12, LastSeen: testNow.Add(-time.Hour)},
			{Level: domain.LogLevelFatal, Message: "Uncaught Error: Call to undefined function acme_forms_render_field()", Count: 1, LastSeen: testNow.Add(-48 * time.Hour)},
			{Level: domain.LogLevelFatal, Message: "Uncaught Error: other", Count: 2, LastSeen: testNow.Add(-72 * time.Hour)},
		}},
		HomeResponse: &domain.HomeResponseFacts{URL: "http://localhost:8080/", Status: 200},
		HomePage: &domain.HomePageFacts{TTFB: 900 * time.Millisecond, Header: http.Header{
			"X-Cache-Status": {"MISS"}, "X-Powered-By": {"PHP/8.2.1"},
		}},
	}
}

func evaluateAll(f domain.Facts) ([]domain.Finding, []domain.Skipped) {
	return Evaluate(All(clock), f)
}

func TestDemoFactsGiveFindings(t *testing.T) {
	got, skipped := evaluateAll(demoFacts())

	assert.Empty(t, skipped)
	seen := map[string]bool{}
	for _, f := range got {
		seen[f.ID] = true
	}
	for _, id := range []string{
		"recent-fatal-errors", "php-end-of-life", "core-update", "plugin-updates", "theme-updates", "blocked-update/acme-forms",
		"public-error-log", "debug-display", "autoload-size", "cache-overlap", "page-cache-miss", "leftover-tables/woocommerce",
		"leftover-options/woocommerce", "orphaned-cron/woocommerce", "inactive-plugins", "slow-ttfb", "php-version-mismatch",
		"security-headers", "many-transients",
	} {
		assert.True(t, seen[id], "missing %s", id)
	}
}

func TestFindingIDsAreUniqueAndStable(t *testing.T) {
	got, _ := evaluateAll(demoFacts())

	seen := map[string]bool{}
	for _, f := range got {
		assert.False(t, seen[f.ID], "%s is twice in the result", f.ID)
		seen[f.ID] = true
		assert.NotEmpty(t, f.Title, f.ID)
		assert.NotEmpty(t, f.Detail, f.ID)
		assert.NotEmpty(t, f.Recommendation, f.ID)
		assert.NotZero(t, f.Severity, f.ID)
	}
	assert.True(t, seen["blocked-update/acme-forms"])
	assert.True(t, seen["leftover-tables/woocommerce"])
	assert.True(t, seen["leftover-options/woocommerce"])
	assert.True(t, seen["orphaned-cron/woocommerce"])
}

func TestEvaluatingTwiceGivesTheSameResult(t *testing.T) {
	f := demoFacts()
	first, firstSkipped := evaluateAll(f)
	second, secondSkipped := evaluateAll(f)

	assert.Equal(t, first, second)
	assert.Equal(t, firstSkipped, secondSkipped)
}

func TestOrderOfFactListsDoesNotMatter(t *testing.T) {
	want, wantSkipped := evaluateAll(demoFacts())
	require.NotEmpty(t, want)

	for seed := uint64(1); seed <= 20; seed++ {
		f := shuffled(demoFacts(), rand.New(rand.NewPCG(seed, seed))) //nolint:gosec // a fixed seed keeps the test repeatable
		got, skipped := evaluateAll(f)
		assert.Equal(t, want, got, "seed %d", seed)
		assert.Equal(t, wantSkipped, skipped, "seed %d", seed)
	}
}

// shuffled puts every list in the facts in a random order.
func shuffled(f domain.Facts, r *rand.Rand) domain.Facts {
	shuffle := func(n int, swap func(i, j int)) { r.Shuffle(n, swap) }
	shuffle(len(f.CoreUpdates.Updates), func(i, j int) { u := f.CoreUpdates.Updates; u[i], u[j] = u[j], u[i] })
	shuffle(len(f.Plugins.Items), func(i, j int) { u := f.Plugins.Items; u[i], u[j] = u[j], u[i] })
	shuffle(len(f.Themes.Items), func(i, j int) { u := f.Themes.Items; u[i], u[j] = u[j], u[i] })
	shuffle(len(f.Tables.Items), func(i, j int) { u := f.Tables.Items; u[i], u[j] = u[j], u[i] })
	shuffle(len(f.Options.Autoloaded), func(i, j int) { u := f.Options.Autoloaded; u[i], u[j] = u[j], u[i] })
	shuffle(len(f.Cron.Events), func(i, j int) { u := f.Cron.Events; u[i], u[j] = u[j], u[i] })
	shuffle(len(f.ErrorLog.Groups), func(i, j int) { u := f.ErrorLog.Groups; u[i], u[j] = u[j], u[i] })
	shuffle(len(f.PluginBlocks.Items), func(i, j int) { u := f.PluginBlocks.Items; u[i], u[j] = u[j], u[i] })
	return f
}

func TestUpdatesMentionPossibleBlocks(t *testing.T) {
	got, _ := evaluateAll(demoFacts())

	for _, f := range got {
		if f.ID == "plugin-updates" {
			assert.Contains(t, f.Detail, "some may not be installable")
			return
		}
	}
	require.Fail(t, "no plugin-updates finding")
}

func TestRulesDoNotChangeTheFacts(t *testing.T) {
	f := demoFacts()
	before := demoFacts()

	evaluateAll(f)

	assert.Equal(t, before, f)
}
