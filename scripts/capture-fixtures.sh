#!/usr/bin/env bash
# Captures real WP-CLI output from the running demo site (make demo-up) as test
# fixtures, once per WP-CLI version: the image's own and checksum-verified
# phars. Output is saved exactly as printed. Safe to run again: the demo site
# is left as it was found.
#
# Two kinds of file change between runs by nature: cron_event_list.json holds
# times relative to now, and error_fatal.txt holds PHP's log timestamp.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
out="$root/internal/tools/testdata"
cli="wp-agent-demo-cli"
site=/var/www/html
phar_versions=(2.12.0 2.10.0)

docker exec "$cli" test -f "$site/wp-config.php" || { echo "demo site not running: make demo-up" >&2; exit 1; }

tmp="$(mktemp -d)"
original_plugins=""
restore_plugins() {
  if [ -n "$original_plugins" ]; then
    printf '%s' "$original_plugins" | docker exec -i "$cli" wp --path="$site" option update active_plugins --format=json --skip-plugins >/dev/null 2>&1 || true
  fi
}
cleanup() {
  # Put the site back whatever happened.
  restore_plugins
  docker exec "$cli" rm -rf "$site/wp-content/plugins/acme-fatal-demo"
  docker exec -u 0 "$cli" sh -c "rm -rf $site/wp-content/plugins/acme-fatal-demo /tmp/wp-cli-*.phar" 2>/dev/null || true
  rm -rf "$tmp"
}
trap cleanup EXIT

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

capture_version() {
  local dir=$1
  shift
  local wp=("$@")
  local d="$out/$dir"
  mkdir -p "$d"
  local common=(--path="$site" --no-color)
  local skip=(--skip-plugins --skip-themes)
  local json=(--format=json)

  run_wp 33 "$site" "${wp[@]}" core version "${common[@]}" "${skip[@]}" >"$d/core_version.txt"
  run_wp 33 "$site" "${wp[@]}" cli info "${json[@]}" "${common[@]}" >"$d/cli_info.json"
  run_wp 33 "$site" "${wp[@]}" config list WP_DEBUG WP_DEBUG_LOG WP_DEBUG_DISPLAY WP_CONTENT_DIR MULTISITE table_prefix --strict "${json[@]}" "${common[@]}" "${skip[@]}" >"$d/config_list.json"
  run_wp 33 "$site" "${wp[@]}" theme list --status=active --skip-update-check "${json[@]}" "${common[@]}" "${skip[@]}" >"$d/theme_list_active.json"
  run_wp 33 "$site" "${wp[@]}" core check-update "${json[@]}" "${common[@]}" "${skip[@]}" >"$d/core_check_update.json"
  run_wp 33 "$site" "${wp[@]}" plugin list "${json[@]}" "${common[@]}" >"$d/plugin_list.json"
  run_wp 33 "$site" "${wp[@]}" theme list "${json[@]}" "${common[@]}" >"$d/theme_list.json"
  run_wp 33 "$site" "${wp[@]}" db size --tables --all-tables-with-prefix "${json[@]}" "${common[@]}" "${skip[@]}" >"$d/db_size.json"
  run_wp 33 "$site" "${wp[@]}" option list --fields=option_name,size_bytes,autoload "${json[@]}" "${common[@]}" "${skip[@]}" >"$d/option_list.json"
  run_wp 33 "$site" "${wp[@]}" cron event list "${json[@]}" "${common[@]}" "${skip[@]}" >"$d/cron_event_list.json"

  # Errors: no WordPress here, run as root, and a plugin with a PHP fatal error.
  result 33 /tmp "${wp[@]}" plugin list "${json[@]}" --no-color "${skip[@]}" >"$d/error_not_wordpress.txt"
  result 0 "$site" "${wp[@]}" plugin list --path="$site" "${json[@]}" --no-color "${skip[@]}" >"$d/error_root.txt"
  # A plugin that calls a missing function, active only for this capture.
  docker exec "$cli" sh -c "mkdir -p $site/wp-content/plugins/acme-fatal-demo && printf '%s\\n' '<?php' '/** Plugin Name: Acme Fatal Demo */' 'acme_fatal_demo_missing_function();' > $site/wp-content/plugins/acme-fatal-demo/acme-fatal-demo.php"
  original_plugins=$(docker exec "$cli" wp --path="$site" option get active_plugins --format=json)
  docker exec -i "$cli" wp --path="$site" option update active_plugins --format=json --skip-plugins >/dev/null <<<"$(printf '%s' "$original_plugins" | sed 's/\]$/,"acme-fatal-demo\/acme-fatal-demo.php"]/')"
  result 33 "$site" "${wp[@]}" plugin list --path="$site" "${json[@]}" --no-color >"$d/error_fatal.txt"
  restore_plugins
  docker exec "$cli" rm -rf "$site/wp-content/plugins/acme-fatal-demo"
}

capture_version wpcli-3.0 wp
for v in "${phar_versions[@]}"; do
  capture_version "wpcli-${v%.*}" php "/tmp/wp-cli-$v.phar"
done
echo "Fixtures written to ${out#"$root"/}"
