package rules

import "slices"

// pageCachePlugins are the slugs of plugins whose main job is a page cache.
// Two of them active at once work against each other. Every slug was checked
// against api.wordpress.org.
var pageCachePlugins = []string{
	"breeze", "cache-enabler", "comet-cache", "hyper-cache", "litespeed-cache", "nitropack",
	"powered-cache", "sg-cachepress", "swift-performance-lite", "w3-total-cache",
	"wp-cloudflare-page-cache", "wp-fastest-cache", "wp-rocket", "wp-super-cache",
}

// knownPlugin is a well-known plugin and the names it gives to what it leaves
// in the database. A prefix is only listed when no other plugin uses it:
// advising someone to delete data that is in use costs far more than missing a
// leftover, so anything doubtful is left out.
type knownPlugin struct {
	Name string
	// Slugs are the folder names of every edition, free and paid. The plugin
	// counts as installed when any of them is in the plugin list. The first
	// one names the plugin in finding IDs.
	Slugs []string
	// TablePrefixes match the start of a table's name without the site's
	// table prefix.
	TablePrefixes []string
	// OptionPrefixes match the start of an autoloaded option's name.
	OptionPrefixes []string
	// CronPrefixes match the start of a scheduled hook's name.
	CronPrefixes []string
}

// installed reports whether any edition of p is in the set of plugin names.
func (p knownPlugin) installed(names map[string]bool) bool {
	return slices.ContainsFunc(p.Slugs, func(s string) bool { return names[s] })
}

// knownPlugins is the table the three leftover rules share.
var knownPlugins = []knownPlugin{
	{
		Name:  "WooCommerce",
		Slugs: []string{"woocommerce"},
		TablePrefixes: []string{
			"woocommerce_", "wc_admin_", "wc_category_lookup", "wc_customer_lookup", "wc_download_log",
			"wc_order_addresses", "wc_order_coupon_lookup", "wc_order_operational_data", "wc_order_product_lookup",
			"wc_order_stats", "wc_order_tax_lookup", "wc_orders", "wc_product_attributes_lookup",
			"wc_product_download_directories", "wc_product_meta_lookup", "wc_rate_limits", "wc_reserved_stock",
			"wc_tax_rate_classes", "wc_webhooks",
		},
		OptionPrefixes: []string{"woocommerce_"},
		CronPrefixes:   []string{"woocommerce_"},
	},
	{
		Name:           "Yoast SEO",
		Slugs:          []string{"wordpress-seo", "wordpress-seo-premium"},
		TablePrefixes:  []string{"yoast_"},
		OptionPrefixes: []string{"wpseo", "yoast_"},
		CronPrefixes:   []string{"wpseo_"},
	},
	{
		Name:           "Elementor",
		Slugs:          []string{"elementor", "elementor-pro"},
		OptionPrefixes: []string{"elementor_"},
		CronPrefixes:   []string{"elementor/"},
	},
	{
		Name:           "Contact Form 7",
		Slugs:          []string{"contact-form-7"},
		OptionPrefixes: []string{"wpcf7"},
	},
	{
		Name:           "WPForms",
		Slugs:          []string{"wpforms-lite", "wpforms"},
		TablePrefixes:  []string{"wpforms_"},
		OptionPrefixes: []string{"wpforms_"},
		CronPrefixes:   []string{"wpforms_"},
	},
	{
		Name:  "Wordfence",
		Slugs: []string{"wordfence"},
		TablePrefixes: []string{
			"wfBadLeechers", "wfBlocks", "wfConfig", "wfCrawlers", "wfFileMods", "wfHits", "wfHoover", "wfIssues",
			"wfKnownFileList", "wfLiveTrafficHuman", "wfLocs", "wfLockedOut", "wfLogins", "wfNotifications",
			"wfPendingIssues", "wfReverseCache", "wfSNIPCache", "wfStatus", "wfTrafficRates",
		},
		OptionPrefixes: []string{"wordfence"},
		CronPrefixes:   []string{"wordfence"},
	},
	{
		Name:           "Akismet",
		Slugs:          []string{"akismet"},
		OptionPrefixes: []string{"akismet_"},
		CronPrefixes:   []string{"akismet_"},
	},
	{
		Name:           "Redirection",
		Slugs:          []string{"redirection"},
		TablePrefixes:  []string{"redirection_"},
		OptionPrefixes: []string{"redirection_"},
		CronPrefixes:   []string{"redirection_"},
	},
	{
		Name:           "UpdraftPlus",
		Slugs:          []string{"updraftplus"},
		OptionPrefixes: []string{"updraft_", "updraftplus_"},
		CronPrefixes:   []string{"updraft_", "updraftplus_"},
	},
	{
		Name:           "All in One SEO",
		Slugs:          []string{"all-in-one-seo-pack", "all-in-one-seo-pack-pro"},
		TablePrefixes:  []string{"aioseo_"},
		OptionPrefixes: []string{"aioseo_"},
		CronPrefixes:   []string{"aioseo_"},
	},
	{
		Name:           "Rank Math SEO",
		Slugs:          []string{"seo-by-rank-math", "seo-by-rank-math-pro"},
		TablePrefixes:  []string{"rank_math_"},
		OptionPrefixes: []string{"rank_math_", "rank-math-options-"},
		CronPrefixes:   []string{"rank_math/"},
	},
	{
		Name:           "WP Super Cache",
		Slugs:          []string{"wp-super-cache"},
		OptionPrefixes: []string{"wpsupercache_", "wp_super_cache_"},
		CronPrefixes:   []string{"wp_cache_gc"},
	},
	{
		Name:           "W3 Total Cache",
		Slugs:          []string{"w3-total-cache"},
		OptionPrefixes: []string{"w3tc_"},
		CronPrefixes:   []string{"w3_", "w3tc_"},
	},
	{
		Name:           "WP Rocket",
		Slugs:          []string{"wp-rocket"},
		TablePrefixes:  []string{"wpr_rocket_cache", "wpr_rucss_"},
		OptionPrefixes: []string{"wp_rocket_"},
		CronPrefixes:   []string{"rocket_"},
	},
	{
		Name:           "LiteSpeed Cache",
		Slugs:          []string{"litespeed-cache"},
		TablePrefixes:  []string{"litespeed_"},
		OptionPrefixes: []string{"litespeed."},
		CronPrefixes:   []string{"litespeed_"},
	},
	{
		Name:           "Gravity Forms",
		Slugs:          []string{"gravityforms"},
		TablePrefixes:  []string{"gf_addon_", "gf_draft_submissions", "gf_entry", "gf_form", "gf_rest_api_keys"},
		OptionPrefixes: []string{"gform_", "gravityformsaddon_", "rg_gforms_"},
		CronPrefixes:   []string{"gravityforms_"},
	},
	{
		Name:           "Advanced Custom Fields",
		Slugs:          []string{"advanced-custom-fields", "advanced-custom-fields-pro"},
		OptionPrefixes: []string{"acf_"},
	},
	{
		Name:           "Duplicator",
		Slugs:          []string{"duplicator", "duplicator-pro"},
		TablePrefixes:  []string{"duplicator_"},
		OptionPrefixes: []string{"duplicator_"},
		CronPrefixes:   []string{"duplicator_"},
	},
	{
		Name:           "Really Simple Security",
		Slugs:          []string{"really-simple-ssl", "really-simple-ssl-pro"},
		OptionPrefixes: []string{"rsssl_"},
		CronPrefixes:   []string{"rsssl_"},
	},
	{
		Name:           "WP Mail SMTP",
		Slugs:          []string{"wp-mail-smtp", "wp-mail-smtp-pro"},
		TablePrefixes:  []string{"wpmailsmtp_"},
		OptionPrefixes: []string{"wp_mail_smtp"},
		CronPrefixes:   []string{"wp_mail_smtp_"},
	},
	{
		Name:           "MonsterInsights",
		Slugs:          []string{"google-analytics-for-wordpress", "google-analytics-premium"},
		OptionPrefixes: []string{"monsterinsights_"},
		CronPrefixes:   []string{"monsterinsights_"},
	},
	{
		Name:           "MC4WP: Mailchimp for WordPress",
		Slugs:          []string{"mailchimp-for-wp"},
		OptionPrefixes: []string{"mc4wp"},
	},
}
