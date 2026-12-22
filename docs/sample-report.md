# A sample report

This is the output of one real audit of the [demo site](../README.md#quick-start). It was made on 2026-12-22 with `claude-sonnet-5-5` at the default effort, `high`, with the run's limits lowered to 10 model turns and 100,000 tokens. The [README](../README.md#audit) shows an excerpt.

The demo is fictional: the `acme` plugins and theme, the data and the problems were planted by [`demo/seed.sh`](../demo/seed.sh). Everything under "per the model" and in the model's own sections was written by the model. Everything else, including every severity, comes from the rules.

## Progress, on standard error

The run used `--verbose`. Its log lines are left out here, and nothing else is.

```
  ✓ site_info           WordPress 7.2, PHP 8.3.38, WP-CLI 3.0.1
  ✓ check_core_updates  up to date
  ✓ list_plugins        6 plugins, 1 update, 1 blocked
  ✓ list_themes         5 themes
  ✓ db_overview         13 tables, 2.5 MB autoloaded
  ✓ list_cron_events    16 events, 16 hooks
  ✓ read_error_log      26 entries in 3 groups, last fatal 2026-12-20
  ✓ http_check          200, first byte in 1 ms
Baseline   8 checks, 12 findings
Investigating
  → find_in_code("acme_forms_render_field")  1 match
  → list_autoloaded_options(limit=10)  148 options, 2.5 MB
  → find_in_code("acme_cache_")      no matches in installed code
  → find_in_code("woocommerce")      9 matches
  → read_error_log("acme-forms")     26 entries in 3 groups, last fatal 2026-12-20
  → list_autoloaded_options(prefix="acme_cache_", limit=3)  19 options, 1.9 MB
  → find_in_code("acme_cache")       no matches in installed code
  → find_in_code("WP_CACHE")         37 matches
  → submit_report(summary="The most urgent problem is a fa…", …)  12 explanations, 2 observations
```

## Report, on standard output

```
Audit of demo (http://localhost:8080)
2026-12-22 19:29 UTC. 8 checks, 12 findings: 1 critical, 5 warnings, 6 info.

CRITICAL  Fatal error last seen 2 days ago                     [rule: recent-fatal-errors]
          The log holds 1 fatal error (1 different). Latest of each:
          - 2026-12-20 17:49 UTC, 1 time: PHP Fatal error: Uncaught Error: Call to undefined
            function acme_forms_render_field() in
            /var/www/html/wp-content/plugins/acme-forms/includes/render.php:42
          Next: The file named in the message belongs to a plugin or theme. Fix the cause first:
          update or replace that plugin or theme, and deactivate it meanwhile if it breaks the site.
          Cause, per the model: The log reports a call to acme_forms_render_field() at
                                acme-forms/includes/render.php:42. find_in_code for that name finds
                                only that one line, so no installed code defines the function. The
                                call exists but the definition is missing, which fits a broken or
                                incomplete plugin install or a partial update. This is an inference.
                                Only one fatal was logged, on 2026-12-20.
          Advice, per the model: Reinstall acme-forms 1.4.0 from a clean copy, or fix or replace it.
                                 Deactivate it if the forms page is breaking. Check that the file
                                 that should define the function is present.

WARNING   1 plugin has an update available                     [rule: plugin-updates]
          Current to new version: akismet 5.0 to 5.7.2.
          Next: Back up the site, then update the plugins and check the site afterwards. Updates
          often carry security fixes.
          Cause, per the model: list_plugins shows akismet 5.0 is inactive with 5.7.2 available. The
                                only update that is not blocked is for a plugin that is not running.
          Advice, per the model: Update akismet if you will use it. Otherwise delete it, which also
                                 clears part of the inactive-plugins finding.

WARNING   Update for plugin acme-forms is blocked              [rule: blocked-update]
          The plugin acme-forms has an update that needs PHP 8.4, which this site doesn't meet.
          Next: Ask the host for PHP 8.4 or later, then update the plugin. Until then it stays on
          its current version and misses the fixes.
          Cause, per the model: list_plugins shows acme-forms 1.4.0 with update 2.0.0 blocked
                                because it needs PHP 8.4. WP-CLI runs PHP 8.3.38. The site cannot
                                take the update until PHP is upgraded. The update may also resolve
                                the fatal error, but I could not verify that.
          Advice, per the model: Ask the host for PHP 8.4 or later, test, then update. Meanwhile
                                 repair the existing install.

WARNING   The error log can be read over HTTP                  [rule: public-error-log]
          Anyone can fetch the error log at http://localhost:8080/wp-content/debug.log (the file
          /var/www/html/wp-content/debug.log). It shows file paths, plugin names and error details.
          Next: Block web access to the file in the web server's configuration, or move the log
          outside the web root (point WP_DEBUG_LOG to a path there). Don't just delete it: it is the
          record of the site's errors.
          Cause, per the model: WP_DEBUG and WP_DEBUG_LOG are on and write to the default
                                wp-content/debug.log (site_info). read_error_log confirms the file
                                is readable over HTTP. It exposes paths and plugin names.
          Advice, per the model: Block access to debug.log in the Apache configuration, or point
                                 WP_DEBUG_LOG outside the web root. Turn WP_DEBUG off on production.

WARNING   Autoloaded options are 2.5 MB                        [rule: autoload-size]
          WordPress loads autoloaded options on every request. They add up to 2.5 MB, over the 800
          kB that Site Health warns about. The largest: acme_cache_01 (100 kB), acme_cache_02 (100
          kB), acme_cache_03 (100 kB).
          Next: Find which plugin owns the largest options (the name usually starts with its prefix)
          and clean them up or set them not to autoload. Back up the database first.
          Cause, per the model: list_autoloaded_options shows 19 autoloaded options with the prefix
                                acme_cache_, 1.9 MB in total. Each of the largest is 100 kB. That is
                                most of the 2.5 MB. find_in_code finds no use of acme_cache in any
                                installed plugin, theme or mu-plugin, so the owner is unknown. They
                                are probably leftovers from a removed plugin or custom code. This is
                                an inference.
          Advice, per the model: After a database backup, confirm the owner. If nothing uses them,
                                 delete them, or set autoload to no.

WARNING   2 page-cache plugins are active                      [rule: cache-overlap]
          These page-cache plugins are all active: cache-enabler, wp-super-cache. They write to the
          same files and filters, so they can serve stale or broken pages.
          Next: Keep one and deactivate the others, then clear the cache and test the site.
          Cause, per the model: list_plugins shows cache-enabler 1.8.17 and wp-super-cache 3.1.7
                                both active. An advanced-cache.php drop-in is present. find_in_code
                                found WP_CACHE handling in both plugins, so they compete for the
                                same cache hooks and files.
          Advice, per the model: Keep one cache plugin and deactivate and uninstall the other. Check
                                 that advanced-cache.php belongs to the one you keep, then clear the
                                 cache.

INFO      No page cache is visible from outside                [rule: page-cache-miss]
          The home page has no cache header that reports a hit or a miss. A cache that adds no
          header can't be seen from outside, so this may only mean that it doesn't say.
          Next: If a cache plugin is active, check in its settings that page caching is turned on,
          then test it with the plugin's own tools.
          Cause, per the model: The home page response had no cache header (http_check). Two cache
                                plugins are active, so the likely reasons are that neither adds a
                                header, or that the conflict stops caching. This is an inference.
                                Time to first byte was 1 ms.
          Advice, per the model: After you remove one cache plugin, check that page caching is
                                 enabled in the one you keep.

INFO      WooCommerce is not installed: 1 table left behind (32.8 kB)  [rule: leftover-tables]
          Tables that belong to WooCommerce: wp_woocommerce_sessions.
          Next: Make a backup first. Check that nothing else uses the data (another plugin, the
          theme or an integration) before removing it. If the plugin may come back, keep it.
          Cause, per the model: The table wp_woocommerce_sessions remains. list_plugins shows no
                                WooCommerce plugin. find_in_code for 'woocommerce' matched only
                                cache-enabler files, which probably are compatibility code.
          Advice, per the model: Back up, then drop the table if you do not plan to reinstall
                                 WooCommerce.

INFO      WooCommerce is not installed: 1 autoloaded option left behind (5 B)
          [rule: leftover-options]
          Autoloaded options that belong to WooCommerce: woocommerce_db_version.
          Next: Make a backup first. Check that nothing else uses the data (another plugin, the
          theme or an integration) before removing it. If the plugin may come back, keep it.
          Cause, per the model: The autoloaded option woocommerce_db_version remains although
                                WooCommerce is not installed (list_plugins). It is only 5 B.
          Advice, per the model: Remove it after a backup if WooCommerce will not return.

INFO      WooCommerce is not installed: 1 cron hook left scheduled  [rule: orphaned-cron]
          Scheduled hooks that belong to WooCommerce: woocommerce_cleanup_sessions. Nothing runs
          them, and WP-Cron keeps them in the queue.
          Next: Make a backup first. Check that nothing else uses the data (another plugin, the
          theme or an integration) before removing it. If the plugin may come back, keep it.
          Cause, per the model: list_cron_events shows woocommerce_cleanup_sessions scheduled
                                hourly. WooCommerce is not installed, so nothing runs it.
          Advice, per the model: Unschedule the hook after a backup if WooCommerce will not return.

INFO      2 plugins installed but inactive                     [rule: inactive-plugins]
          Inactive plugins: akismet, hello.
          Next: Delete the ones you don't need: their files stay on the server, and a vulnerable
          plugin can be attacked even when it is inactive. Back up the site first.
          Cause, per the model: list_plugins shows akismet and hello installed but inactive.
          Advice, per the model: Delete both if not needed. Hello is not useful on a production
                                 site.

INFO      3 security headers missing                           [rule: security-headers]
          The home page response does not send: X-Content-Type-Options, X-Frame-Options,
          Referrer-Policy.
          Next: Add them in the web server's configuration or with a plugin.
          Cause, per the model: http_check shows Apache/2.4.72 sending no X-Content-Type-Options,
                                X-Frame-Options or Referrer-Policy. The server configuration does
                                not set them.
          Advice, per the model: Add them with mod_headers in the Apache configuration or .htaccess,
                                 or use a plugin.

Model summary (doesn't affect severity or exit code)
  The most urgent problem is a fatal error in acme-forms. The debug log is also publicly readable.
  Two page-cache plugins are active together. Autoloaded options are bloated by 19 "acme_cache_"
  options that no installed code uses. The WooCommerce leftovers, inactive plugins and missing
  headers are housekeeping. Some causes rest on inference, and the report says where.

Model observations (don't affect severity or exit code)
  • Recurring warnings from acme-gallery and the inactive acme-theme
    The warnings are in plugin and theme code and fill the log. The acme-theme deprecation is in an
    inactive theme, so it comes from code that is no longer used, or the log is old.
    Evidence: read_error_log: 'Undefined array key "width"' in acme-gallery/includes/render.php line
              38, 13 times, last 2026-12-22 18:19. A strpos() null deprecation in
              themes/acme-theme/functions.php line 37, 12 times. list_themes shows acme-theme
              inactive.
  • Core and bundled themes report 'version higher than expected'
    The updater does not recognise the installed versions of the three default themes. This may
    point to a non-standard or pre-release install. It does not look harmful.
    Evidence: list_themes: twentytwentythree, twentytwentyfour and twentytwentyfive show update
              status 'version higher than expected'. There are also 4 inactive themes.

Investigation by the model
  Complete. claude-sonnet-5-5 took 3 turns and 13,420 tokens, plus 17,301 read from the cache.
```

## What it cost

The run took 3 model turns: 8 input tokens, 2,756 output tokens and 10,656 written to the prompt cache, which make the 13,420 billable tokens in the last line, plus 17,301 read from the cache. At December 2026 prices, that is about $0.056. See [Safety](safety.md#cost) for how the limits count tokens.
