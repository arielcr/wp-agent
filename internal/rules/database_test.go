package rules

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func options(bytes int64, transients int, autoloaded ...domain.Option) domain.Facts {
	return domain.Facts{Options: &domain.OptionFacts{AutoloadedBytes: bytes, Transients: transients, Autoloaded: autoloaded}}
}

func TestAutoloadSize(t *testing.T) {
	big := []domain.Option{{Name: "acme_cache_01", Bytes: 100000}, {Name: "acme_sync_state_01", Bytes: 300000}, {Name: "acme_b", Bytes: 100000}, {Name: "a_small", Bytes: 5}}
	runCases(t, "autoload-size", []ruleCase{
		{"small", options(100000, 0), nil},
		{"exactly 800,000", options(800000, 0), nil},
		{"800,001", options(800001, 0, big...), &want{
			domain.SeverityWarning, "Autoloaded options are 800.0 kB",
			[]string{"800.0 kB, over the 800.0 kB", "The largest: acme_sync_state_01 (300.0 kB), acme_b (100.0 kB), acme_cache_01 (100.0 kB)."},
			[]string{"Back up"},
		}},
		{"2.4 MB", options(2400000, 0, big...), &want{domain.SeverityWarning, "Autoloaded options are 2.4 MB", nil, nil}},
		{"no option list", options(900000, 0), &want{domain.SeverityWarning, "Autoloaded options are 900.0 kB", nil, nil}},
	})
}

func TestManyTransients(t *testing.T) {
	runCases(t, "many-transients", []ruleCase{
		{"none", options(0, 0), nil},
		{"exactly 1,000", options(0, 1000), nil},
		{"1,001", options(0, 1001), &want{
			domain.SeverityInfo, "1001 transients in the database", []string{"1001 transients, over 1000"}, []string{"wp transient delete --expired"},
		}},
	})
}

func tables(names ...string) domain.Facts {
	var ts []domain.Table
	for _, n := range names {
		ts = append(ts, domain.Table{Name: "wp_" + n, Suffix: n, Bytes: 16384})
	}
	return domain.Facts{Tables: &domain.TableFacts{Items: ts}, Plugins: &domain.PluginFacts{}}
}

func TestLeftoverTables(t *testing.T) {
	t.Run("a known plugin that is not installed", func(t *testing.T) {
		got := run(t, "leftover-tables", tables("woocommerce_sessions", "woocommerce_log", "posts"))
		require.Len(t, got, 1)
		assert.Equal(t, "leftover-tables/woocommerce", got[0].ID)
		assert.Equal(t, "leftover-tables", got[0].RuleID)
		assert.Equal(t, domain.SeverityInfo, got[0].Severity)
		assert.Equal(t, "WooCommerce is not installed: 2 tables left behind (32.8 kB)", got[0].Title)
		assert.Contains(t, got[0].Detail, "wp_woocommerce_log, wp_woocommerce_sessions")
		assert.Contains(t, got[0].Recommendation, "backup")
		assert.Contains(t, got[0].Recommendation, "nothing else uses the data")
	})
	t.Run("installed in any status", func(t *testing.T) {
		for _, status := range []string{"active", "inactive", "must-use"} {
			f := tables("woocommerce_sessions")
			f.Plugins.Items = []domain.Extension{{Name: "woocommerce", Status: status}}
			assert.Empty(t, run(t, "leftover-tables", f), status)
		}
	})
	t.Run("any slug of the plugin counts", func(t *testing.T) {
		f := tables("yoast_indexable")
		f.Plugins.Items = []domain.Extension{{Name: "wordpress-seo-premium", Status: "inactive"}}
		assert.Empty(t, run(t, "leftover-tables", f))
	})
	t.Run("unknown tables and core tables", func(t *testing.T) {
		assert.Empty(t, run(t, "leftover-tables", tables("posts", "options", "acme_forms_entries")))
	})
	t.Run("the prefix matches the start of the suffix", func(t *testing.T) {
		assert.Empty(t, run(t, "leftover-tables", tables("my_woocommerce_sessions", "x_yoast_indexable")))
	})
	t.Run("one finding per plugin, by slug", func(t *testing.T) {
		got := run(t, "leftover-tables", tables("yoast_indexable", "woocommerce_log", "wpforms_entries"))
		var ids []string
		for _, f := range got {
			ids = append(ids, f.ID)
		}
		assert.Equal(t, []string{"leftover-tables/woocommerce", "leftover-tables/wordpress-seo", "leftover-tables/wpforms-lite"}, ids)
	})
	t.Run("a long list is cut", func(t *testing.T) {
		got := run(t, "leftover-tables", tables(
			"woocommerce_sessions", "woocommerce_log", "woocommerce_api_keys", "woocommerce_tax_rates",
			"woocommerce_order_items", "woocommerce_order_itemmeta", "woocommerce_attribute_taxonomies"))
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Detail, "wp_woocommerce_api_keys, wp_woocommerce_attribute_taxonomies, wp_woocommerce_log, wp_woocommerce_order_itemmeta, wp_woocommerce_order_items and 2 more")
	})
}

func TestLeftoverOptions(t *testing.T) {
	facts := func(opts ...domain.Option) domain.Facts {
		return domain.Facts{Options: &domain.OptionFacts{Autoloaded: opts}, Plugins: &domain.PluginFacts{}}
	}
	t.Run("a known plugin that is not installed", func(t *testing.T) {
		got := run(t, "leftover-options", facts(
			domain.Option{Name: "woocommerce_db_version", Bytes: 6}, domain.Option{Name: "woocommerce_version", Bytes: 6},
			domain.Option{Name: "siteurl", Bytes: 20}, domain.Option{Name: "acme_cache_01", Bytes: 100000}))
		require.Len(t, got, 1)
		assert.Equal(t, "leftover-options/woocommerce", got[0].ID)
		assert.Equal(t, domain.SeverityInfo, got[0].Severity)
		assert.Equal(t, "WooCommerce is not installed: 2 autoloaded options left behind (12 B)", got[0].Title)
		assert.Contains(t, got[0].Detail, "woocommerce_db_version, woocommerce_version")
		assert.Contains(t, got[0].Recommendation, "backup")
	})
	t.Run("installed", func(t *testing.T) {
		f := facts(domain.Option{Name: "woocommerce_db_version", Bytes: 6})
		f.Plugins.Items = []domain.Extension{{Name: "woocommerce", Status: "inactive"}}
		assert.Empty(t, run(t, "leftover-options", f))
	})
	t.Run("unknown options", func(t *testing.T) {
		assert.Empty(t, run(t, "leftover-options", facts(domain.Option{Name: "acme_woocommerce_db_version", Bytes: 6})))
	})
}

func TestOrphanedCron(t *testing.T) {
	facts := func(hooks ...string) domain.Facts {
		var evs []domain.CronEvent
		for _, h := range hooks {
			evs = append(evs, domain.CronEvent{Hook: h, Recurrence: "hourly"})
		}
		return domain.Facts{Cron: &domain.CronFacts{Events: evs}, Plugins: &domain.PluginFacts{}}
	}
	t.Run("a known plugin that is not installed", func(t *testing.T) {
		got := run(t, "orphaned-cron", facts("woocommerce_cleanup_sessions", "woocommerce_cleanup_sessions", "wp_version_check", "acme_sync"))
		require.Len(t, got, 1)
		assert.Equal(t, "orphaned-cron/woocommerce", got[0].ID)
		assert.Equal(t, domain.SeverityInfo, got[0].Severity)
		assert.Equal(t, "WooCommerce is not installed: 1 cron hook left scheduled", got[0].Title)
		assert.Contains(t, got[0].Detail, "woocommerce_cleanup_sessions")
		assert.Contains(t, got[0].Recommendation, "backup")
	})
	t.Run("installed", func(t *testing.T) {
		f := facts("woocommerce_cleanup_sessions")
		f.Plugins.Items = []domain.Extension{{Name: "woocommerce", Status: "active"}}
		assert.Empty(t, run(t, "orphaned-cron", f))
	})
	t.Run("core and unknown hooks", func(t *testing.T) {
		assert.Empty(t, run(t, "orphaned-cron", facts("wp_version_check", "acme_sync")))
	})
}

func TestLeftoversOnlyNameWhatIsCertain(t *testing.T) {
	t.Run("a payment gateway's options and an add-on's tables are not WooCommerce's", func(t *testing.T) {
		f := domain.Facts{
			Options: &domain.OptionFacts{Autoloaded: []domain.Option{{Name: "woocommerce_stripe_settings", Bytes: 10}, {Name: "wpseo_local", Bytes: 10}, {Name: "wpcf7_redirect_version", Bytes: 10}, {Name: "acf_custom_thing", Bytes: 10}}},
			Tables:  &domain.TableFacts{Items: []domain.Table{{Name: "wp_woocommerce_stripe_log", Suffix: "woocommerce_stripe_log"}, {Name: "wp_gf_addon_feed", Suffix: "gf_addon_feed"}}},
			Cron:    &domain.CronFacts{Events: []domain.CronEvent{{Hook: "woocommerce_stripe_sync"}, {Hook: "wpseo_local_sync"}, {Hook: "aioseo_scheduled"}}},
			Plugins: &domain.PluginFacts{},
		}
		assert.Empty(t, run(t, "leftover-options", f))
		assert.Empty(t, run(t, "leftover-tables", f))
		assert.Empty(t, run(t, "orphaned-cron", f))
	})
	t.Run("exact names are found", func(t *testing.T) {
		f := domain.Facts{
			Options: &domain.OptionFacts{Autoloaded: []domain.Option{{Name: "wpcf7", Bytes: 10}, {Name: "wpseo_titles", Bytes: 10}, {Name: "acf_version", Bytes: 10}}},
			Plugins: &domain.PluginFacts{},
		}
		var ids []string
		for _, x := range run(t, "leftover-options", f) {
			ids = append(ids, x.ID)
		}
		assert.ElementsMatch(t, []string{"leftover-options/wordpress-seo", "leftover-options/contact-form-7", "leftover-options/advanced-custom-fields"}, ids)
	})
	t.Run("table names are matched without regard to case", func(t *testing.T) {
		f := domain.Facts{
			Tables:  &domain.TableFacts{Items: []domain.Table{{Name: "wp_wfconfig", Suffix: "wfconfig", Bytes: 5}, {Name: "wp_wfblocks7", Suffix: "wfblocks7", Bytes: 5}}},
			Plugins: &domain.PluginFacts{},
		}
		got := run(t, "leftover-tables", f)
		assert.Len(t, got, 1)
		assert.Equal(t, "leftover-tables/wordfence", got[0].ID)
		assert.Contains(t, got[0].Title, "2 tables")
	})
	t.Run("option names are matched with case", func(t *testing.T) {
		f := domain.Facts{
			Options: &domain.OptionFacts{Autoloaded: []domain.Option{{Name: "WPCF7", Bytes: 10}}},
			Plugins: &domain.PluginFacts{},
		}
		assert.Empty(t, run(t, "leftover-options", f))
	})
	t.Run("a plugin counts as installed through any of its slugs, also by prefix", func(t *testing.T) {
		for _, slug := range []string{"wpforms-form-locker", "wp-optimize", "wordfence-login-security"} {
			f := domain.Facts{
				Options: &domain.OptionFacts{Autoloaded: []domain.Option{{Name: "wpforms_settings"}, {Name: "updraft_interval"}, {Name: "wordfence_version"}}},
				Plugins: &domain.PluginFacts{Items: []domain.Extension{{Name: slug, Status: "active"}}},
			}
			var found []string
			for _, x := range run(t, "leftover-options", f) {
				found = append(found, x.ID)
			}
			switch slug {
			case "wpforms-form-locker":
				assert.NotContains(t, found, "leftover-options/wpforms-lite")
			case "wp-optimize":
				assert.NotContains(t, found, "leftover-options/updraftplus")
			default:
				assert.NotContains(t, found, "leftover-options/wordfence")
			}
		}
	})
}
