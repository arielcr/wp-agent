#!/usr/bin/env bash
# Captures real WP-CLI output from the running demo site (make demo-up) as test
# fixtures, once per WP-CLI version: the image's own and checksum-verified
# phars. Output is saved exactly as printed, except that the kernel string in
# "wp cli info" is blanked: it describes the machine that ran the capture.
# Safe to run again: the demo site is left as it was found. The demo logs PHP
# errors to wp-content/debug.log, and the fatal error below is one, so the log
# is saved first and put back, date included.
#
# Some files change between runs by nature: cron_event_list.json holds times
# relative to now. After the demo is recreated from fresh volumes, db_size.json,
# option_list.json and option_list_transients.json change too: table and option
# sizes differ, and so do the transients that plugins have set so far.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
out="$root/internal/tools/testdata"
cli="wp-agent-demo-cli"
site=/var/www/html
log="$site/wp-content/debug.log"
phar_versions=(2.12.0 2.10.0)

docker exec "$cli" test -f "$site/wp-config.php" || { echo "demo site not running: make demo-up" >&2; exit 1; }

tmp="$(mktemp -d)"
cleanup() {
  # Each step is independent: one failing must not stop the others.
  docker exec "$cli" sh -c "[ ! -f /tmp/debug.log.saved ] || { cp -p /tmp/debug.log.saved $log && rm /tmp/debug.log.saved; }" >/dev/null 2>&1 || true
  docker exec -u 0 "$cli" sh -c "rm -f /tmp/wp-cli-*.phar /tmp/acme-fatal-demo.php" >/dev/null 2>&1 || true
  rm -rf "$tmp" || true
}
trap cleanup EXIT
docker exec "$cli" sh -c "[ ! -f $log ] || cp -p $log /tmp/debug.log.saved"

# Downloads a phar, verifies its checksum, and copies it into the container.
fetch_phar() {
  local v=$1 base="https://github.com/wp-cli/wp-cli/releases/download/v$1"
  curl -fsSL -o "$tmp/wp-cli-$v.phar" "$base/wp-cli-$v.phar"
  curl -fsSL -o "$tmp/wp-cli-$v.phar.sha512" "$base/wp-cli-$v.phar.sha512"
  local want got
  want=$(awk '{print $1}' "$tmp/wp-cli-$v.phar.sha512")
  got=$(shasum -a 512 "$tmp/wp-cli-$v.phar" | awk '{print $1}')
  [ "$want" = "$got" ] || { echo "checksum mismatch for WP-CLI $v" >&2; exit 1; }
  docker cp "$tmp/wp-cli-$v.phar" "$cli:/tmp/wp-cli-$v.phar"
}

# run <user> <dir> <wp-cli command...> prints stdout and sets $status.
run_wp() {
  local user=$1 dir=$2
  shift 2
  docker exec -u "$user" -w "$dir" "$cli" "$@" </dev/null
}

# result writes stdout, stderr and the exit code, clearly separated.
result() {
  local so="$tmp/so" se="$tmp/se" code=0
  run_wp "$@" >"$so" 2>"$se" || code=$?
  printf -- '--- stdout ---\n'; cat "$so"
  printf -- '--- stderr ---\n'; cat "$se"
  printf -- '--- exit code ---\n%s\n' "$code"
}

for v in "${phar_versions[@]}"; do fetch_phar "$v"; done
docker exec -i "$cli" sh -c 'cat > /tmp/acme-fatal-demo.php' <<'PHP'
<?php
// Calls a function that doesn't exist once plugins are loaded.
WP_CLI::add_wp_hook( 'plugins_loaded', function () {
	acme_fatal_demo_missing_function();
} );
PHP

capture_version() {
  local dir=$1
  shift
  local wp=("$@")
  local d="$out/$dir"
  mkdir -p "$d"
  local common=(--path="$site" --no-color)
  local skip=(--skip-plugins --skip-themes)
  local json=(--format=json)
  # wp-agent runs every command that loads WordPress in WP-CLI's cli context,
  # which all the versions captured here take.
  local context=(--context=cli)

  run_wp 33 "$site" "${wp[@]}" core version "${common[@]}" "${skip[@]}" >"$d/core_version.txt"
  run_wp 33 "$site" "${wp[@]}" cli info "${json[@]}" "${common[@]}" |
    sed 's/"system_os":"[^"]*"/"system_os":""/' >"$d/cli_info.json"
  run_wp 33 "$site" "${wp[@]}" config list WP_DEBUG WP_DEBUG_LOG WP_DEBUG_DISPLAY WP_CONTENT_DIR MULTISITE table_prefix --strict "${json[@]}" "${common[@]}" "${skip[@]}" >"$d/config_list.json"
  run_wp 33 "$site" "${wp[@]}" theme list --status=active --skip-update-check "${json[@]}" "${context[@]}" "${common[@]}" "${skip[@]}" >"$d/theme_list_active.json"
  run_wp 33 "$site" "${wp[@]}" core check-update "${json[@]}" "${context[@]}" "${common[@]}" "${skip[@]}" >"$d/core_check_update.json"
  run_wp 33 "$site" "${wp[@]}" plugin list ${plugin_fields[@]+"${plugin_fields[@]}"} "${json[@]}" "${context[@]}" "${common[@]}" >"$d/plugin_list.json"
  run_wp 33 "$site" "${wp[@]}" theme list "${json[@]}" "${context[@]}" "${common[@]}" >"$d/theme_list.json"
  run_wp 33 "$site" "${wp[@]}" db size --tables --all-tables-with-prefix "${json[@]}" "${context[@]}" "${common[@]}" "${skip[@]}" >"$d/db_size.json"
  run_wp 33 "$site" "${wp[@]}" option list --fields=option_name,size_bytes,autoload "${json[@]}" "${context[@]}" "${common[@]}" "${skip[@]}" >"$d/option_list.json"
  run_wp 33 "$site" "${wp[@]}" option list --transients --fields=option_name,size_bytes,autoload "${json[@]}" "${context[@]}" "${common[@]}" "${skip[@]}" >"$d/option_list_transients.json"
  run_wp 33 "$site" "${wp[@]}" cron event list "${json[@]}" "${context[@]}" "${common[@]}" "${skip[@]}" >"$d/cron_event_list.json"

  # Errors: no WordPress here, run as root, and a plugin with a PHP fatal error.
  result 33 /tmp "${wp[@]}" plugin list "${json[@]}" "${context[@]}" --no-color "${skip[@]}" >"$d/error_not_wordpress.txt"
  result 0 "$site" "${wp[@]}" plugin list --path="$site" "${json[@]}" "${context[@]}" --no-color "${skip[@]}" >"$d/error_root.txt"
  # A PHP fatal error, loaded only by this WP-CLI process through --require,
  # so the site itself is never touched.
  result 33 "$site" "${wp[@]}" --require=/tmp/acme-fatal-demo.php plugin list --path="$site" "${json[@]}" "${context[@]}" --no-color >"$d/error_fatal.txt"
}

# wp-agent asks WP-CLI 3.x why each plugin update is unavailable. Before 3.0
# that reason is wrong or missing, so the list keeps its default columns.
plugin_fields=("--fields=name,status,update,version,update_version,requires,requires_php,update_unavailable_reason")
capture_version wpcli-3.0 wp
plugin_fields=()
for v in "${phar_versions[@]}"; do
  capture_version "wpcli-${v%.*}" php "/tmp/wp-cli-$v.phar"
done

# update_plugin, with the image's WP-CLI: the update of akismet, the demo's old
# plugin, then what "plugin get" reads, then a failed update (acme-forms' is
# blocked, so WP-CLI refuses it). Akismet then goes back to the version the
# seed pins, with the command update_plugin gives for that, and what the update
# leaves behind is removed: the empty directory of WordPress's temporary
# backups and WP-CLI's download of the new version. Update data is refreshed,
# as by the lists above. The commands run as the site's user and group, as the
# demo's own commands do: "-u 33" alone would give the files it writes group 0.
capture_update() {
  local d="$out/wpcli-3.0" common=(--path="$site" --no-color --context=cli) json=(--format=json)
  local backups="$site/wp-content/upgrade-temp-backup" cache=/tmp/.wp-cli/cache/plugin had_backups cached
  had_backups=$(docker exec "$cli" sh -c "[ -e $backups ] && echo yes || echo no")
  cached=$(docker exec "$cli" sh -c "ls $cache 2>/dev/null || true")
  [ "$(run_wp 33:33 "$site" wp plugin get akismet --field=version "${common[@]}" --skip-plugins --skip-themes)" = 5.0 ] ||
    { echo "akismet isn't at 5.0, as the seed leaves it: run demo/seed.sh" >&2; exit 1; }
  restore() {
    run_wp 33:33 "$site" wp plugin install akismet --version=5.0 --force "${common[@]}" >/dev/null
    [ "$had_backups" = yes ] || docker exec "$cli" sh -c "rmdir $backups/plugins $backups 2>/dev/null || true"
    local f
    for f in $(docker exec "$cli" sh -c "ls $cache 2>/dev/null || true"); do
      grep -qxF "$f" <<<"$cached" || docker exec "$cli" rm -f "$cache/$f"
    done
  }
  trap 'restore; cleanup' EXIT
  run_wp 33:33 "$site" wp plugin update akismet "${json[@]}" "${common[@]}" >"$d/plugin_update.json"
  run_wp 33:33 "$site" wp plugin get akismet "${json[@]}" "${common[@]}" --skip-plugins --skip-themes >"$d/plugin_get.json"
  result 33:33 "$site" wp plugin update acme-forms "${json[@]}" "${common[@]}" >"$d/error_plugin_update.txt"
  restore
  trap cleanup EXIT
  [ "$(run_wp 33:33 "$site" wp plugin get akismet --field=version "${common[@]}" --skip-plugins --skip-themes)" = 5.0 ] ||
    { echo "akismet could not be put back at 5.0" >&2; exit 1; }
}
capture_update
echo "Fixtures written to ${out#"$root"/}"
