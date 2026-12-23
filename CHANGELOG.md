# Changelog

All notable changes to this project are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Changed

- `wp-agent --help` opens with the tagline, "An AI agent for WordPress sites, written in Go.", and says what `audit` and `ask` do.
- `slow-ttfb` and `security-headers` say when the home page was requested with the site's `http_auth`: caches usually skip authenticated requests, so a slow first byte may not be what visitors get. Both stay at info.
- On WP-CLI 3.x, `list_plugins` asks WP-CLI why an update is unavailable. When the update comes with no file to install it from ("Update file not provided"), the blocked-update finding says so as a fact, with the usual cause, a premium license that isn't active on the site, instead of naming it only as a likely cause. WP-CLI 2.12 and 2.10 work as before.

### Fixed

- An investigation whose last answer was cut at the output cap that the token budget had shrunk ends with "token budget", not "output limit".
- The config refuses `limits.max_tokens` under 1024, which would let the investigation make no model call at all.
- `limits.max_iterations` and `limits.max_tokens` must be whole numbers. `2.5` used to be read as 2, and a quoted `'3'` as 3.
- A config file with more than one YAML document is refused, with the line where the second one starts. When the first document was empty, as after two `---` lines, the file used to load as empty and the rest was ignored.
- A failed `wp cli info` runs once per run. Every check that loads WordPress used to run it again over SSH before failing the same way. A timeout is still tried again by the next check.

## [0.1.0] - 2026-12-22

First public version.

### Added

- `wp-agent audit`: eight read-only checks, 21 rules that decide every finding and the exit code, then an investigation by a Claude model that explains the causes with read-only tools. `--no-llm` runs only the checks and needs no API key.
- `wp-agent ask`: a question answered by the model with read-only tools. Rules judge what the tools read, and rules without facts are listed as not evaluated, one line per tool that would provide them.
- `wp-agent version`.
- Connections over the system `ssh` (one shared connection per run) and over `docker exec`.
- Tools: `site_info`, `check_core_updates`, `list_plugins`, `list_themes`, `db_overview`, `list_cron_events`, `read_error_log`, `http_check`, `list_autoloaded_options`, `find_in_code` and `submit_report`.
- `--strict-read-only`, which skips the update refresh and the loading of plugins and the theme.
- The model and its effort in the config: `claude-sonnet-5-5` at effort `high` by default, because at `medium` it tended to submit its report after one round of tools.
- Limits on iterations, tokens and time, in the config. Iterations and time also have flags.
- A "Known limitations" section in the README: Windows and OpenSSH 7.x are untested, and the model's text can contain mistakes, which is why it never affects severity or exit codes.
- Output sanitizing: secrets masked, control characters removed, sizes limited.
- A Docker demo site with planted problems that happen on real sites, each with real files behind it. The README's sample output comes from it.
- GitHub Actions for lint, tests and an end-to-end audit of the demo.
- Documentation: a README with a terminal recording of the demo audit, made with VHS from `docs/demo.tape` (`make demo-gif`), guides in `docs/` to configuration, safety and how it works, and `CONTRIBUTING.md`.

### Not yet built

- `init`, JSON output, a project config and `WP_AGENT_*` settings, approval modes, `update_plugin` and release binaries.

[Unreleased]: https://github.com/arielcr/wp-agent/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/arielcr/wp-agent/releases/tag/v0.1.0
