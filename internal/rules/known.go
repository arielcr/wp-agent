package rules

import "strings"

// pageCachePlugins are the slugs of plugins whose main job is a page cache.
// Two of them active at once work against each other. Every slug exists on
// wordpress.org, except wp-rocket, which is paid and whose folder name other
// plugins' code names. wp-optimize has a page cache, but it is mainly a
// database and image optimizer, so it is left out.
var pageCachePlugins = []string{
	"aruba-hispeed-cache", "breeze", "cache-enabler", "cachify", "comet-cache",
	"hummingbird-performance", "hyper-cache", "litespeed-cache", "nitropack", "powered-cache", "sg-cachepress",
	"speedycache", "swift-performance-lite", "w3-total-cache", "wp-cloudflare-page-cache", "wp-fastest-cache",
	"wp-rocket", "wp-super-cache",
}

// knownPlugin is a well-known plugin and the names it gives to what it leaves
// in the database.
//
// Every entry in Slugs, Tables, Options and Hooks is an exact name, or a
// prefix when it ends in "*" ("yoast_*"); see matches. Leftover rules tell a
// person to delete data, so an entry is only here when it is certain: it was
// found in the plugin's own source (its CREATE TABLE statements, its
// get_option and wp_schedule_event calls, its uninstall.php) or in its
// official documentation, and no other plugin uses the name. A prefix is only
// used when no add-on or other plugin can own a name that starts with it. When
// one can (WooCommerce payment gateways own "woocommerce_<gateway>_settings"),
// list the exact names instead. A name that is missing only hides a leftover,
// but a wrong one calls data in use a leftover, so leave out anything in doubt.
//
// To add a plugin or an entry: read the source of the current version, note the
// file and line that proves each name, search other plugins for the same name,
// and run TestKnownPluginsAreConsistent.
//
// Tables are the names without the site's table prefix. On multisite some
// plugins (W3 Total Cache, Wordfence) build their names from the base prefix
// of the network, not the site's.
type knownPlugin struct {
	Name string
	// Slugs are the folder names of every edition, free and paid, and of the
	// plugins that share its data. The plugin counts as installed when any of
	// them is in the plugin list, whatever its status. The first one names the
	// plugin in finding IDs. An extra slug only hides a finding, while a
	// missing one would call data in use a leftover.
	Slugs []string
	// Tables are matched without regard to case: Wordfence creates its tables
	// in lower case on some hosts.
	Tables []string
	// Options are the autoloaded options the plugin owns.
	Options []string
	// Hooks are the WP-Cron hooks the plugin schedules.
	Hooks []string
}

// matches reports whether name equals one of the patterns, or starts with the
// part before the "*" of one that ends in it. With foldCase, case is ignored.
func matches(patterns []string, name string, foldCase bool) bool {
	if foldCase {
		name = strings.ToLower(name)
	}
	for _, p := range patterns {
		if foldCase {
			p = strings.ToLower(p)
		}
		if stem, ok := strings.CutSuffix(p, "*"); ok {
			if strings.HasPrefix(name, stem) {
				return true
			}
		} else if p == name {
			return true
		}
	}
	return false
}

// installed reports whether any edition of p is among the plugin names.
func (p knownPlugin) installed(names []string) bool {
	for _, n := range names {
		if matches(p.Slugs, n, false) {
			return true
		}
	}
	return false
}

// knownPlugins is the table the three leftover rules share.
var knownPlugins = []knownPlugin{
	{
		Name:  "WooCommerce",
		Slugs: []string{"woocommerce"},
		Tables: []string{
			"woocommerce_sessions", "woocommerce_api_keys", "woocommerce_attribute_taxonomies",
			"woocommerce_downloadable_product_permissions", "woocommerce_order_items", "woocommerce_order_itemmeta",
			"woocommerce_tax_rates", "woocommerce_tax_rate_locations", "woocommerce_shipping_zones",
			"woocommerce_shipping_zone_locations", "woocommerce_shipping_zone_methods", "woocommerce_payment_tokens",
			"woocommerce_payment_tokenmeta", "woocommerce_log",
			"wc_admin_notes", "wc_admin_note_actions", "wc_category_lookup", "wc_customer_lookup", "wc_download_log",
			"wc_order_addresses", "wc_order_coupon_lookup", "wc_order_fulfillments", "wc_order_fulfillment_meta",
			"wc_order_operational_data", "wc_order_product_lookup", "wc_order_stats", "wc_order_tax_lookup", "wc_orders",
			"wc_orders_meta", "wc_product_attributes_lookup", "wc_product_download_directories", "wc_product_meta_lookup",
			"wc_rate_limits", "wc_reserved_stock", "wc_tax_rate_classes", "wc_webhooks",
		},
		// Payment gateways and extensions own "woocommerce_<name>_settings"
		// and stay installed without WooCommerce, so only its own names.
		Options: []string{
			"woocommerce_db_version", "woocommerce_version", "woocommerce_schema_version",
			"woocommerce_admin_notices", "woocommerce_admin_install_timestamp",
		},
		// The hooks WooCommerce's uninstall.php clears.
		Hooks: []string{
			"woocommerce_scheduled_sales", "woocommerce_cancel_unpaid_orders", "woocommerce_cleanup_sessions",
			"woocommerce_cleanup_personal_data", "woocommerce_cleanup_logs", "woocommerce_geoip_updater",
			"woocommerce_tracker_send_event", "woocommerce_cleanup_rate_limits", "wc_admin_daily",
		},
	},
	{
		Name:   "Yoast SEO",
		Slugs:  []string{"wordpress-seo", "wordpress-seo-premium"},
		Tables: []string{"yoast_*"},
		// Add-ons own wpseo_local, wpseo_woo, wpseo_news and wpseo_video.
		Options: []string{
			"yoast_*", "wpseo", "wpseo_titles", "wpseo_social", "wpseo_ms", "wpseo_taxonomy_meta", "wpseo_llmstxt", "wpseo_premium",
		},
		Hooks: []string{
			"wpseo_cleanup_cron", "wpseo_start_cleanup_indexables", "wpseo_expiring_store_cleanup",
			"wpseo_detect_default_seo_data", "wpseo_myyoast_key_rotation",
		},
	},
	{
		Name:    "Elementor",
		Slugs:   []string{"elementor", "elementor-pro"},
		Tables:  []string{"e_events"},
		Options: []string{"elementor_*"},
		Hooks:   []string{"elementor/*"},
	},
	{
		Name:  "Contact Form 7",
		Slugs: []string{"contact-form-7"},
		// Only this exact name: "wpcf7_redirect_*" belongs to another plugin.
		Options: []string{"wpcf7"},
	},
	{
		Name:    "WPForms",
		Slugs:   []string{"wpforms-lite", "wpforms", "wpforms-*"}, // its add-ons are plugins of their own
		Tables:  []string{"wpforms_*"},
		Options: []string{"wpforms_*"},
		Hooks:   []string{"wpforms_*"},
	},
	{
		Name: "Wordfence",
		// The login-security plugin is a separate plugin that reads
		// Wordfence's options and schedules hooks that start with "wordfence".
		Slugs: []string{"wordfence", "wordfence-login-security", "wordfence-assistant"},
		Tables: []string{
			"wfAuditEvents", "wfBadLeechers", "wfBlocks*", "wfConfig", "wfCrawlers", "wfFileChanges", "wfFileMods", "wfHits",
			"wfHoover", "wfIssues", "wfKnownFileList", "wfLiveTrafficHuman", "wfLocs", "wfLockedOut", "wfLogins",
			"wfNotifications", "wfPendingIssues", "wfReverseCache", "wfSecurityEvents", "wfSNIPCache", "wfStatus",
			"wfTrafficRates", "wfWafFailures",
		},
		Options: []string{"wordfence*"},
		Hooks:   []string{"wordfence_*"},
	},
	{
		Name:    "Akismet",
		Slugs:   []string{"akismet"},
		Options: []string{"akismet_*"},
		Hooks:   []string{"akismet_*"},
	},
	{
		Name:    "Redirection",
		Slugs:   []string{"redirection"},
		Tables:  []string{"redirection_*"},
		Options: []string{"redirection_*"},
		Hooks:   []string{"redirection_*"},
	},
	{
		Name: "UpdraftPlus",
		// WP-Optimize is a separate plugin by the same vendor that uses
		// UpdraftPlus's "updraft_" options.
		Slugs:   []string{"updraftplus", "wp-optimize"},
		Options: []string{"updraft_*", "updraftplus_*"},
		Hooks:   []string{"updraft_*", "updraftplus_*"},
	},
	{
		// Its jobs run through Action Scheduler, so no WP-Cron hooks.
		Name:    "All in One SEO",
		Slugs:   []string{"all-in-one-seo-pack", "all-in-one-seo-pack-pro"},
		Tables:  []string{"aioseo_*"},
		Options: []string{"aioseo_*"},
	},
	{
		Name:    "Rank Math SEO",
		Slugs:   []string{"seo-by-rank-math", "seo-by-rank-math-pro"},
		Tables:  []string{"rank_math_*"},
		Options: []string{"rank_math_*", "rank-math-options-*"},
		Hooks:   []string{"rank_math/*"},
	},
	{
		Name:    "WP Super Cache",
		Slugs:   []string{"wp-super-cache"},
		Options: []string{"wpsupercache_*", "wp_super_cache_*"},
		// Exact names: "wp_cache_*" is also used by other cache plugins.
		Hooks: []string{
			"wp_cache_gc", "wp_cache_gc_watcher", "wp_cache_check_site_hook", "wp_cache_add_site_cache_index",
			"wp_cache_full_preload_hook", "wp_cache_preload_hook",
		},
	},
	{
		Name:    "W3 Total Cache",
		Slugs:   []string{"w3-total-cache"},
		Tables:  []string{"w3tc_cdn_queue", "w3tc_cdn_pathmap", "w3tc_alwayscached_queue"},
		Options: []string{"w3tc_*"},
		Hooks: []string{
			"w3tc_*", "w3_pgcache_cleanup", "w3_pgcache_prime", "w3_fragmentcache_cleanup", "w3_dbcache_cleanup",
			"w3_objectcache_cleanup", "w3_minify_cleanup", "w3_cdn_cron_queue_process", "w3_cdn_cron_upload",
		},
	},
	{
		Name:  "WP Rocket",
		Slugs: []string{"wp-rocket"},
		Tables: []string{
			"wpr_rocket_cache", "wpr_rucss_*", "wpr_above_the_fold", "wpr_lazy_render_content", "wpr_preload_fonts",
			"wpr_preconnect_external_domains", "wpr_performance_monitoring", "wpr_rocket_cdn",
		},
		Options: []string{"wp_rocket_*", "rocketcdn_*"},
		// The events its own uninstaller clears. "rocket_*" is not used: the
		// same vendor's other plugins share it.
		Hooks: []string{
			"rocket_purge_time_event", "rocket_database_optimization_time_event", "rocket_cache_dir_size_check",
			"rocketcdn_check_subscription_status_event", "rocket_cron_deactivate_cloudflare_devmode",
			"rocket_saas_clean_rows_time_event", "rocket_saas_on_submit_jobs", "rocket_saas_pending_jobs",
			"rocket_remove_saas_failed_jobs", "rocket_performance_hints_cleanup", "action_scheduler_run_queue_rucss",
			"rocket_update_dynamic_lists", "rocket_preload_clean_rows_time_event", "rocket_preload_process_pending",
			"rocket_preload_revert_old_failed_rows", "rocket_cdn_create_request_timeout",
			"rocket_cdn_create_request_timeout_active", "rocket_cron_refresh_trial_customer_data",
			"rocket_rucss_delete_duplicate_rows",
		},
	},
	{
		Name:    "LiteSpeed Cache",
		Slugs:   []string{"litespeed-cache"},
		Tables:  []string{"litespeed_*"},
		Options: []string{"litespeed.*", "litespeed-cache-conf", "litespeed-optimize-*"},
		Hooks:   []string{"litespeed_*"},
	},
	{
		// Paid, with no public source: the tables come from its official
		// documentation, and no options or hooks are listed.
		Name:  "Gravity Forms",
		Slugs: []string{"gravityforms"},
		Tables: []string{
			"gf_form", "gf_form_meta", "gf_form_revisions", "gf_form_view", "gf_entry", "gf_entry_meta", "gf_entry_notes",
			"gf_draft_submissions",
		},
	},
	{
		Name: "Advanced Custom Fields",
		// Secure Custom Fields is the wordpress.org fork and keeps the options.
		Slugs: []string{"advanced-custom-fields", "advanced-custom-fields-pro", "secure-custom-fields"},
		// Exact names: "acf_*" also belongs to plugins built on ACF.
		Options: []string{
			"acf_version", "acf_first_activated_version", "acf_escaped_html_log", "acf_escaped_html_notice_dismissed",
			"acf_will_escape_html_log",
		},
		Hooks: []string{"acf_update_site_health_data"},
	},
	{
		Name:    "Duplicator",
		Slugs:   []string{"duplicator", "duplicator-pro"},
		Tables:  []string{"duplicator_*"},
		Options: []string{"duplicator_*"},
		Hooks:   []string{"duplicator_*"},
	},
	{
		Name:  "Really Simple Security",
		Slugs: []string{"really-simple-ssl", "really-simple-ssl-pro", "really-simple-ssl-pro-multisite"},
		Tables: []string{
			"rsssl_login_attempts", "rsssl_geo_block", "rsssl_xmlrpc", "rsssl_event_logs", "rsssl_csp_log",
		},
		Options: []string{"rsssl_*"},
		Hooks:   []string{"rsssl_*"},
	},
	{
		// Its jobs run through Action Scheduler, so no WP-Cron hooks.
		Name:    "WP Mail SMTP",
		Slugs:   []string{"wp-mail-smtp", "wp-mail-smtp-pro"},
		Tables:  []string{"wpmailsmtp_*"},
		Options: []string{"wp_mail_smtp*"},
	},
	{
		Name:    "MonsterInsights",
		Slugs:   []string{"google-analytics-for-wordpress", "google-analytics-premium"},
		Tables:  []string{"monsterinsights_cache", "monsterinsights_tracking_events"},
		Options: []string{"monsterinsights_*"},
		Hooks:   []string{"monsterinsights_*"},
	},
	{
		Name:    "MC4WP: Mailchimp for WordPress",
		Slugs:   []string{"mailchimp-for-wp", "mc4wp-premium"},
		Options: []string{"mc4wp*"},
		Hooks:   []string{"mc4wp_*"},
	},
}
