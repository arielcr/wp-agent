#!/usr/bin/env bash
# Installs the demo WordPress site and plants the problems wp-agent looks for.
# Each is something that happens on real sites, with real files behind it:
#
# - acme-forms lost includes/fields.php in a partial update. The form on the
#   Contact page calls a function from that file, so that page dies with a
#   fatal error. Every other page works.
# - acme-gallery reads a setting that its older versions never saved, so the
#   Gallery page logs a warning on every view.
# - The site used acme-theme until four days ago, then switched to ipsum.
#   acme-theme is still installed, and its PHP deprecation stops on that day.
# - WP_DEBUG and WP_DEBUG_LOG are on and WP_DEBUG_DISPLAY is off, so those
#   errors go to wp-content/debug.log, which the web server hands to anyone.
# - acme-forms' own updater offers a release that needs PHP 8.4, and the site
#   runs PHP 8.3, so the update is blocked.
# - Two page-cache plugins are active, akismet is old and inactive, and
#   removed plugins left options, a table and a cron event behind.
#
# The fictional plugins and theme are in demo/wp-content.
# Safe to run twice: the second run changes nothing but the error log's dates.
set -euo pipefail

cli=wp-agent-demo-cli
demo=$(cd "$(dirname "$0")" && pwd)
wp() { docker exec -i "$cli" wp --path=/var/www/html "$@"; }

echo "Waiting for WordPress files..."
for _ in $(seq 1 60); do
  docker exec "$cli" test -f /var/www/html/wp-config.php && break
  sleep 2
done
docker exec "$cli" test -f /var/www/html/wp-config.php || { echo "WordPress files never appeared" >&2; exit 1; }

# A static wp-config.php, like a real site has. The image's own version reads
# the container's environment, which SSH sessions don't get. WP-Cron and
# automatic updates are off so nothing changes between runs. Errors are logged
# to wp-content/debug.log and not shown, a common setting left on after
# debugging. The version in the marker changes when the seeded problems do: a
# demo seeded by an older version has to be created again.
config=/var/www/html/wp-config.php
if docker exec "$cli" grep -q 'wp-agent-demo static configuration, version 2\.' "$config"; then
  :
elif docker exec "$cli" grep -q 'wp-agent-demo static configuration' "$config"; then
  echo "This demo was seeded by an older demo/seed.sh. Create it again: make demo-down && make demo-up" >&2
  exit 1
else
  echo "Writing wp-config.php..."
  wp config create --force --skip-check \
    --dbhost=db --dbname=wordpress --dbuser=wp_demo --dbpass=demo-only-password --extra-php <<'PHP'
// wp-agent-demo static configuration, version 2.
define( 'WP_DEBUG', true );
define( 'WP_DEBUG_LOG', true );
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
  wp core install --url=http://localhost:8080 --title="Acme Woodworks" \
    --admin_user=admin --admin_password=demo-admin-password \
    --admin_email=admin@example.com --skip-email
fi

# Permalinks are plain, so WordPress has no rewrite rules, and saving them
# leaves .htaccess with an empty WordPress block. The image's own .htaccess
# sends every unknown path to WordPress, which then serves the home page, so
# /contact/ would answer 200 instead of the 404 of a real site.
docker exec -i "$cli" sh -c 'umask 022 && cat > /var/www/html/.htaccess' <<'HTACCESS'
# BEGIN WordPress
# END WordPress
HTACCESS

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

# The fictional plugins and theme, copied file by file as the web server's
# user, with the modes of a WP-CLI install: docker exec runs with umask 0000.
# acme-forms/includes/fields.php is missing on purpose.
while IFS= read -r file; do
  docker exec -i "$cli" sh -c 'umask 022 && mkdir -p "$(dirname "$1")" && cat > "$1" && chmod 644 "$1"' sh \
    "/var/www/html/wp-content/${file#"$demo/wp-content/"}" <"$file"
done < <(find "$demo/wp-content" -type f \( -name '*.php' -o -name '*.css' \) | sort)
# Activating acme-forms schedules its daily update check.
wp plugin activate acme-forms acme-gallery >/dev/null

# The contact form, and acme-gallery's settings as its 2.x versions saved
# them, without the width that 3.x reads.
wp option update acme_forms_forms --format=json >/dev/null <<'JSON'
{"1":{"id":1,"title":"Contact us","submit":"Send","fields":[{"type":"text","name":"name","label":"Name","required":true},{"type":"email","name":"email","label":"Email","required":true},{"type":"textarea","name":"message","label":"Message","required":true}]}}
JSON
wp option update acme_gallery_settings --format=json >/dev/null <<'JSON'
{"lightbox":true,"captions":true}
JSON
# The store's answer at acme-forms' last update check, which WP-Cron (off
# here) would refresh.
wp option update acme_forms_update_info --format=json --autoload=no >/dev/null <<'JSON'
{"version":"2.0.0","requires":"6.5","requires_php":"8.4","tested":"7.2","package":"https://updates.example.com/acme-forms/acme-forms-2.0.0.zip"}
JSON

# page <slug> <title> <content> prints the ID of a published page, which it
# creates if there is none.
page() {
  local id
  id=$(wp post list --post_type=page --name="$1" --field=ID)
  if [ -z "$id" ]; then
    id=$(wp post create --post_type=page --post_status=publish --post_name="$1" \
      --post_title="$2" --post_content="$3" --porcelain)
  fi
  echo "$id"
}
contact=$(page contact Contact '<!-- wp:paragraph --><p>Questions about an order? Write to us.</p><!-- /wp:paragraph -->
<!-- wp:shortcode -->[acme_form id="1"]<!-- /wp:shortcode -->')
gallery=$(page gallery Gallery '<!-- wp:paragraph --><p>Some of our recent work.</p><!-- /wp:paragraph -->
<!-- wp:shortcode -->[acme_gallery columns="3"]<!-- /wp:shortcode -->')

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

# The error log. WordPress writes every entry: each request below runs the code
# behind them, and what it logged is kept. The entries are then dated back as a
# week of visits would have left them: the Gallery page twice a day and the
# Contact page once, two days ago. acme-theme's deprecation is on every page it
# rendered, the Gallery page and others, until the switch to ipsum four days
# ago.
echo "Writing the error log..."
log=/var/www/html/wp-content/debug.log
# logged <name> <page ID> <status> <entries> requests a page, checks its status
# and how many entries it logged, and keeps them in the container's
# /tmp/seed-<name>.log.
logged() {
  local code count
  docker exec "$cli" sh -c "umask 022 && : > $log"
  code=$(curl -s -o /dev/null -w '%{http_code}' "http://localhost:8080/?page_id=$2")
  docker exec "$cli" cp "$log" "/tmp/seed-$1.log"
  count=$(docker exec "$cli" grep -c '^\[' "/tmp/seed-$1.log" || true)
  if [ "$code" != "$3" ] || [ "$count" != "$4" ]; then
    echo "page $2 answered $code with $count log entries, not $3 with $4:" >&2
    docker exec "$cli" cat "/tmp/seed-$1.log" >&2
    exit 1
  fi
}
sample=$(wp post list --post_type=page --name=sample-page --field=ID)
wp theme activate acme-theme >/dev/null
logged old-theme "$gallery" 200 2
logged old-theme-page "$sample" 200 1
wp theme activate ipsum >/dev/null
logged gallery "$gallery" 200 1
logged contact "$contact" 500 1

docker exec -i "$cli" sh -s <<'SH'
set -eu
log=/var/www/html/wp-content/debug.log
now=$(date +%s)
# at <name> <seconds ago> prints the entries of one request, dated then.
at() {
  stamp=$(date -u -d "@$(( now - $2 ))" '+%d-%b-%Y %H:%M:%S')
  sed "s/^\[[0-9][0-9]-[A-Za-z]*-[0-9]* [0-9:]* UTC\]/[$stamp UTC]/" "/tmp/seed-$1.log"
}
{
  for day in 7 6 5 4; do
    at old-theme $(( day * 86400 + 15 * 3600 ))
    at old-theme-page $(( day * 86400 + 9 * 3600 ))
    at old-theme $(( day * 86400 + 3 * 3600 ))
  done
  for hour in 15 3; do at gallery $(( 3 * 86400 + hour * 3600 )); done
  at contact $(( 2 * 86400 + 5400 ))
  for hour in 15 3; do at gallery $(( 86400 + hour * 3600 )); done
  at gallery 3600
} > "$log"
rm -f /tmp/seed-*.log
SH

echo "Checking the result..."
written=$(docker exec "$cli" md5sum "$log")
wp plugin list --fields=name,status,update --format=csv
wp theme list --fields=name,status --format=csv
home=$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8080/)
public=$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8080/wp-content/debug.log)
echo "home page: $home, debug.log: $public"
[ "$home" = 200 ] && [ "$public" = 200 ] || { echo "demo site is not serving as expected" >&2; exit 1; }
# Audits must find the log as it was written. Only the Contact and Gallery
# pages log anything.
[ "$(docker exec "$cli" md5sum "$log")" = "$written" ] || { echo "the site logged errors while it was checked" >&2; exit 1; }
echo "Demo site ready at http://localhost:8080"
