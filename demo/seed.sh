#!/usr/bin/env bash
# Installs the demo WordPress site and plants the problems wp-agent looks for.
# Safe to run twice: the second run changes nothing but the error log's dates.
set -euo pipefail

cli=wp-agent-demo-cli
wp() { docker exec -i "$cli" wp --path=/var/www/html "$@"; }
sh_in_cli() { docker exec -i "$cli" sh -s; }

echo "Waiting for WordPress files..."
for _ in $(seq 1 60); do
  docker exec "$cli" test -f /var/www/html/wp-config.php && break
  sleep 2
done
docker exec "$cli" test -f /var/www/html/wp-config.php || { echo "WordPress files never appeared" >&2; exit 1; }

# A static wp-config.php, like a real site has. The image's own version reads
# the container's environment, which SSH sessions don't get. WP-Cron and
# automatic updates are off so nothing changes between runs.
if ! docker exec "$cli" grep -q 'wp-agent-demo static configuration' /var/www/html/wp-config.php; then
  echo "Writing wp-config.php..."
  wp config create --force --skip-check \
    --dbhost=db --dbname=wordpress --dbuser=wp_demo --dbpass=demo-only-password --extra-php <<'PHP'
// wp-agent-demo static configuration.
define( 'WP_DEBUG', false );
define( 'WP_DEBUG_LOG', false );
define( 'WP_DEBUG_DISPLAY', false );
define( 'MULTISITE', false );
define( 'WP_CONTENT_DIR', '/var/www/html/wp-content' );
define( 'DISABLE_WP_CRON', true );
define( 'AUTOMATIC_UPDATER_DISABLED', true );
define( 'WP_AUTO_UPDATE_CORE', false );
PHP
fi

echo "Waiting for the database..."
for _ in $(seq 1 30); do
  wp db check >/dev/null 2>&1 && break
  sleep 2
done

if ! wp core is-installed 2>/dev/null; then
  echo "Installing WordPress..."
  wp core install --url=http://localhost:8080 --title="Acme Demo" \
    --admin_user=admin --admin_password=demo-admin-password \
    --admin_email=admin@example.com --skip-email
fi

echo "Planting the problems..."

# Two page-cache plugins, both active. Their versions are pinned so that the
# README's output can be reproduced. Once newer versions ship, the audit lists
# them as updates.
for plugin in wp-super-cache:3.1.7 cache-enabler:1.8.17; do
  slug=${plugin%%:*} version=${plugin#*:}
  if [ "$(wp plugin get "$slug" --field=version 2>/dev/null)" != "$version" ]; then
    wp plugin install "$slug" --version="$version" --force
  fi
  wp plugin activate "$slug" >/dev/null
done

# An old plugin with an installable update. The plugin ships with the image.
if [ "$(wp plugin get akismet --field=version)" != "5.0" ]; then
  wp plugin install akismet --version=5.0 --force
fi

# A fictional plugin with a blocked update. The must-use plugin below adds an
# update that needs a PHP version no server meets, so WP-CLI reports it as
# `unavailable`. This is staged: it stands in for a real plugin whose latest
# release has outgrown the host's PHP.
docker exec -i "$cli" sh -s <<'SH'
set -eu
cd /var/www/html/wp-content
mkdir -p plugins/acme-forms mu-plugins
cat > plugins/acme-forms/acme-forms.php <<'PHP'
<?php
/**
 * Plugin Name: Acme Forms
 * Description: Fictional form builder used by the wp-agent demo.
 * Version: 1.4.0
 * Requires PHP: 7.4
 */
PHP
cat > mu-plugins/acme-demo-blocked-update.php <<'PHP'
<?php
/**
 * Plugin Name: Acme Demo Blocked Update
 * Description: Staged for the wp-agent demo. Adds an update for acme-forms
 *              that requires PHP 99.0, so the update is listed but can never
 *              be installed. Not part of a real site.
 */
add_filter( 'site_transient_update_plugins', function ( $transient ) {
	if ( ! is_object( $transient ) ) {
		$transient = new stdClass();
	}
	if ( ! isset( $transient->response ) || ! is_array( $transient->response ) ) {
		$transient->response = array();
	}
	$transient->response['acme-forms/acme-forms.php'] = (object) array(
		'id'           => 'example.com/plugins/acme-forms',
		'slug'         => 'acme-forms',
		'plugin'       => 'acme-forms/acme-forms.php',
		'new_version'  => '2.0.0',
		'url'          => 'https://example.com/plugins/acme-forms',
		'package'      => 'https://example.com/downloads/acme-forms-2.0.0.zip',
		'requires_php' => '99.0',
	);
	return $transient;
} );
PHP
SH
wp plugin activate acme-forms >/dev/null

# Leftovers of a well-known plugin that isn't installed.
wp db query "CREATE TABLE IF NOT EXISTS wp_woocommerce_sessions (
  session_id bigint unsigned NOT NULL AUTO_INCREMENT,
  session_key char(32) NOT NULL,
  session_value longtext NOT NULL,
  session_expiry bigint unsigned NOT NULL,
  PRIMARY KEY (session_id),
  UNIQUE KEY session_key (session_key)
)"
wp option update woocommerce_db_version 9.0.0 >/dev/null
cron_hooks=$(wp cron event list --format=ids)
if ! grep -q woocommerce_cleanup_sessions <<<"$cron_hooks"; then
  wp cron event schedule woocommerce_cleanup_sessions now hourly
fi

# 1.9 MB of explicitly autoloaded options, each 100 KB, plus 0.5 MB of others.
# WordPress stops autoloading options this big on its own, hence "yes".
docker exec -i "$cli" sh -s <<'SH'
set -eu
fill() { yes "$1" | head -c 100000; }
for i in $(seq -w 1 19); do
  fill "acme-cache-entry" | wp --path=/var/www/html option update "acme_cache_$i" --autoload=yes >/dev/null
done
for i in $(seq -w 1 5); do
  fill "acme-sync-state" | wp --path=/var/www/html option update "acme_sync_state_$i" --autoload=yes >/dev/null
done
SH

# The error log: warnings over the last week and one fatal error two days ago.
# Dates are relative to now. Fictional acme files, PHP's usual format.
docker exec -i "$cli" sh -s <<'SH'
set -eu
log=/var/www/html/wp-content/debug.log
now=$(date +%s)
stamp() { date -u -d "@$(( now - $1 ))" '+%d-%b-%Y %H:%M:%S'; }
{
  for day in 7 6 5 4 3 1; do
    for hour in 3 15; do
      s=$(( day * 86400 + hour * 3600 ))
      echo "[$(stamp "$s") UTC] PHP Warning:  Undefined array key \"width\" in /var/www/html/wp-content/plugins/acme-gallery/includes/render.php on line 88"
      echo "[$(stamp $(( s - 40 ))) UTC] PHP Deprecated:  strpos(): Passing null to parameter #1 (\$haystack) of type string is deprecated in /var/www/html/wp-content/themes/acme-theme/functions.php on line 214"
    done
  done
  s=$(( 2 * 86400 + 5400 ))
  echo "[$(stamp "$s") UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme_forms_render_field() in /var/www/html/wp-content/plugins/acme-forms/includes/render.php:42"
  echo "Stack trace:"
  echo "#0 /var/www/html/wp-content/plugins/acme-forms/includes/shortcode.php(17): acme_forms_render()"
  echo "#1 /var/www/html/wp-includes/shortcodes.php(434): acme_forms_shortcode(Array, '', 'acme_form')"
  echo "#2 /var/www/html/wp-includes/class-wp-hook.php(324): do_shortcode_tag(Array)"
  echo "#3 {main}"
  echo "  thrown in /var/www/html/wp-content/plugins/acme-forms/includes/render.php on line 42"
  echo "[$(stamp 3600) UTC] PHP Warning:  Undefined array key \"width\" in /var/www/html/wp-content/plugins/acme-gallery/includes/render.php on line 88"
} > "$log"
SH

echo "Checking the result..."
wp plugin list --fields=name,status,update --format=csv
http=$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8080/)
log=$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8080/wp-content/debug.log)
echo "home page: $http, debug.log: $log"
[ "$http" = 200 ] && [ "$log" = 200 ] || { echo "demo site is not serving as expected" >&2; exit 1; }
echo "Demo site ready at http://localhost:8080"
