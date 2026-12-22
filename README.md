# wp-agent

wp-agent is a Go command-line tool that audits WordPress sites over SSH. Fixed rules produce the findings first. Then a Claude model investigates their causes with read-only tools and explains them. Everything the model writes is labeled as the model's, and it can't change a finding's severity or the exit code.

It is a young project. This is v0.1.0: `audit` and `ask` work, but a lot is not built yet (see [What isn't built](#what-isnt-built)).

```
wp-agent audit --site staging
wp-agent ask --site staging "Why is the site slow?"
```

- **Repeatable.** Two runs on an unchanged site give the same findings, severities and exit code. Only the rules decide those.
- **Honest about gaps.** A rule that lacks its facts is reported as not evaluated, with the reason. Nothing is skipped silently.
- **Read-only by design,** with two documented exceptions (see [What "read-only" means](#what-read-only-means)).
- **No model-chosen commands.** The model calls fixed tools with validated parameters. No tool runs a command the model wrote.

## What the output looks like

<!-- TODO(v0.1.0): replace this sample and the measured run in "Cost" with real runs of the current demo at effort high. The sample below predates the demo's consistent seeded problems: its log named code that wasn't installed, and the blocked update asked for PHP 99.0. -->

This is real output from the demo site in this repository, a fictional site with planted problems (`acme` plugins, `example.com`-style data). It was produced with `claude-sonnet-5-5`. To keep the README short, the sample shows 4 of the 12 findings and cuts 8: whole findings only, nothing else was edited. Each cut is marked in the output, and the header still counts all twelve.

Progress goes to standard error:

```
  ✓ site_info           WordPress 7.2, PHP 8.3.38, WP-CLI 3.0.1
  ✓ check_core_updates  up to date
  ✓ list_plugins        5 plugins, 1 update, 1 blocked
  ✓ list_themes         4 themes
  ✓ db_overview         13 tables, 2.5 MB autoloaded
  ✓ list_cron_events    15 events, 15 hooks
  ✓ read_error_log      26 entries in 3 groups, last fatal 2026-12-19
  ✓ http_check          200, first byte in 1 ms
Baseline   8 checks, 12 findings
Investigating
  → find_in_code("acme_forms_render_field")  no matches in installed code
  → find_in_code("acme_cache_")      no matches in installed code
  → list_autoloaded_options(limit=5)  144 options, 2.5 MB
  → submit_report(summary="The site has a fatal error in a…", …)  4 explanations, 1 observation
```

The report goes to standard output:

```
Audit of demo (http://localhost:8080)
2026-12-22 03:05 UTC. 8 checks, 12 findings: 1 critical, 5 warnings, 6 info.

CRITICAL  Fatal error last seen 2 days ago                     [rule: recent-fatal-errors]
          The log holds 1 fatal error (1 different). Latest of each:
          - 2026-12-19 21:58 UTC, 1 time: PHP Fatal error: Uncaught Error: Call to undefined
            function acme_forms_render_field() in
            /var/www/html/wp-content/plugins/acme-forms/includes/render.php:42
          Next: The file named in the message belongs to a plugin or theme. Fix the cause first:
          update or replace that plugin or theme, and deactivate it meanwhile if it breaks the site.
          Cause, per the model: The log shows a call to acme_forms_render_field(), which is
                                undefined. find_in_code found no definition of that function in any
                                installed code, even though the call is in
                                acme-forms/includes/render.php. The likely reason is an incomplete
                                or mismatched plugin file set, since the plugin is stuck at 1.4.0
                                and the 2.0.0 update is blocked. This is an inference.
          Advice, per the model: Reinstall a complete copy of acme-forms, or replace the plugin.
                                 Deactivate it until then.

[2 more findings omitted]

WARNING   The error log can be read over HTTP                  [rule: public-error-log]
          Anyone can fetch the error log at http://localhost:8080/wp-content/debug.log (the file
          /var/www/html/wp-content/debug.log). It shows file paths, plugin names and error details.
          Next: Block web access to the file in the web server's configuration, or move the log
          outside the web root (point WP_DEBUG_LOG to a path there). Don't just delete it: it is the
          record of the site's errors.
          Cause, per the model: The log is at wp-content/debug.log and Apache serves it.
                                WP_DEBUG_LOG is reported off, so the file is probably left over from
                                earlier debugging.
          Advice, per the model: Deny access to the file in the Apache configuration, or move the
                                 log outside the web root.

WARNING   Autoloaded options are 2.5 MB                        [rule: autoload-size]
          WordPress loads autoloaded options on every request. They add up to 2.5 MB, over the 800
          kB that Site Health warns about. The largest: acme_cache_01 (100 kB), acme_cache_02 (100
          kB), acme_cache_03 (100 kB).
          Next: Find which plugin owns the largest options (the name usually starts with its prefix)
          and clean them up or set them not to autoload. Back up the database first.
          Cause, per the model: The options acme_cache_01 and following are 100 kB each and
                                autoloaded. find_in_code found no installed plugin or theme using
                                the prefix acme_cache_, so they appear to be orphaned data from
                                something removed.
          Advice, per the model: Back up the database, then delete these options or set them not to
                                 autoload.

WARNING   2 page-cache plugins are active                      [rule: cache-overlap]
          These page-cache plugins are all active: cache-enabler, wp-super-cache. They write to the
          same files and filters, so they can serve stale or broken pages.
          Next: Keep one and deactivate the others, then clear the cache and test the site.
          Cause, per the model: cache-enabler and wp-super-cache are both active. An
                                advanced-cache.php drop-in exists, and both plugins want to own it.
          Advice, per the model: Keep one of the two plugins and deactivate the other. Then clear
                                 the cache.

[6 more findings omitted]

Model summary (doesn't affect severity or exit code)
  The site has a fatal error in acme-forms, a public debug log, 2.5 MB of autoloaded options and two
  active page-cache plugins. The rest are minor leftovers. Most causes are partly inferred, since
  the tools show names but not code.

Model observations (don't affect severity or exit code)
  • Log errors from plugins and themes that are not installed
    The warnings and deprecations point to code that is not in the installed list. The log may come
    from another environment or from removed code.
    Evidence: read_error_log shows acme-gallery and themes/acme-theme errors. list_plugins and
              list_themes show neither (the active theme is ipsum).

Investigation by the model
  Complete. claude-sonnet-5-5 took 2 turns and 8,877 tokens, plus 7,539 read from the cache.
```

Without the investigation (`--no-llm`), the report has only the rules' findings and needs no API key.

## Install

You need Go 1.26 or later.

```
go install github.com/arielcr/wp-agent/cmd/wp-agent@latest
wp-agent version
```

wp-agent uses the system `ssh` program to reach a site, or `docker exec` for a local container. The demo below needs Docker with Compose.

## Quick start: the demo site, no API key

The demo is a local WordPress site in Docker with known problems planted in it. Everything in it is fictional and every credential is a throwaway value. Run these from a clone of this repository:

```
git clone https://github.com/arielcr/wp-agent
cd wp-agent
chmod go-w config.example.yaml
make demo-up
go build -o bin/wp-agent ./cmd/wp-agent
bin/wp-agent audit --no-llm --site demo --config config.example.yaml
```

The `chmod` is there because wp-agent refuses a config file that its group or others can write to (see [Configuration](#configuration)), and with some umask settings the clone creates the file that way.

`make demo-up` starts WordPress, MariaDB and WP-CLI, then plants the problems. The first run takes a minute or two. The images and the cache plugins are pinned, so you should see the same kinds of findings as in the sample above. The akismet update (5.7.2) comes from wordpress.org at run time, so that line can differ. The demo listens on `127.0.0.1:8080` only.

The audit exits with code 1, because the demo has a critical finding. That is expected: see [Exit codes](#exit-codes). Add `--fail-on none` to get 0. Other things to try:

```
bin/wp-agent audit --no-llm --site demo --config config.example.yaml --strict-read-only
bin/wp-agent audit --no-llm --site demo --config config.example.yaml --verbose
make demo-down
```

`make demo-ssh-up` also starts an SSH server next to the demo, which the integration tests use. The quick start doesn't need it.

## Audit your own site

1. Copy `config.example.yaml` to `~/.config/wp-agent/config.yaml` (or `$XDG_CONFIG_HOME/wp-agent/config.yaml`) and edit it, or pass a file with `--config`.
2. Add a site. The `ssh.host` is an alias from your `~/.ssh/config`, or `user@host`.
3. Run `wp-agent audit --site <name>`.

Without `--no-llm`, `audit` and `ask` need Claude credentials and make real, billed API calls (see [Credentials](#credentials) and [Cost](#cost)).

```
wp-agent audit --site staging                 # checks, then the investigation
wp-agent audit --site staging --no-llm        # checks only, no API key
wp-agent ask --site staging "Why is the site slow?"
```

`--site` can be left out when the config has only one site. Both commands take `--config`, `--model`, `--max-iterations`, `--timeout`, `--strict-read-only` and `--verbose`. `audit` also takes `--fail-on` and `--no-llm`. `ask` accepts `--fail-on` and ignores it, so a command line can be shared with `audit`. A question is up to 4,000 characters. Run `wp-agent audit --help` or `wp-agent ask --help` for the full list.

## Configuration

The config file chooses programs and files on your servers, so on Unix wp-agent refuses one that its group or others can write to, and a directory that others can write to without the sticky bit. A symlinked config is followed. [`config.example.yaml`](config.example.yaml) is commented line by line. In short:

| Key | Meaning |
|---|---|
| `model.name`, `model.effort` | The Claude model (default `claude-sonnet-5-5`) and its effort: `low`, `medium`, `high` (default), `xhigh` or `max`. The default is `high` because at `medium` the model tended to submit its report after one round of tools |
| `limits.max_iterations` | Most model turns, at least 2 (default 20) |
| `limits.max_tokens` | Tokens the model may use, not counting input read from the prompt cache (default 200,000). See [Cost](#cost) for how it is checked |
| `limits.timeout` | Total time, counted from when the connection is open, baseline included (default 10m). The investigation needs at least 1 minute of it after the checks, or it is skipped |
| `sites.<name>.url` | The site's address. HTTP checks always go to this host |
| `sites.<name>.transport` | `ssh` (with `ssh.host`) or `docker` (with `docker.container`) |
| `sites.<name>.path` | The WordPress directory on the server |
| `sites.<name>.notes` | Optional: a file of context for the model, inside the config file's directory, up to 16 KB |
| `sites.<name>.wp_path`, `error_log` | Optional: where WP-CLI is installed, and the PHP error log |
| `sites.<name>.http_auth` | Optional: names of environment variables with the basic-auth user and password |

`max_iterations` must be at least 2, and the other limits greater than 0. The flags `--model`, `--max-iterations` and `--timeout` override the file.

## Credentials

- **Claude:** set `ANTHROPIC_API_KEY`, or sign in with `ant auth login`. wp-agent uses the Anthropic Go SDK's own credential resolution. When both exist, `ANTHROPIC_API_KEY` wins. Without credentials, `audit` and `ask` stop with exit code 2 before they connect (`audit` can still run with `--no-llm`).
- **A site behind HTTP basic auth:** put the names of two environment variables in `http_auth` in the config, and set those variables. The values never go in a file. ssh and docker don't get those variables, or any `ANTHROPIC_*` or `WP_AGENT_*` variable.
- **The config file never holds a secret.**

## What "read-only" means

wp-agent doesn't change content, configuration or code. There are two exceptions, and `--strict-read-only` turns both off:

1. **Update data.** Listing plugins, themes and core updates refreshes the update data that WordPress caches in its database, as the dashboard does.
2. **Site code runs.** WP-CLI loads WordPress, and listing plugins and themes also loads the plugins and the theme (WP-CLI is asked to skip them for every other call). That code does whatever it does on any page load, which can include writing its own options.

With `--strict-read-only` there is no update refresh, plugins and the theme aren't loaded, and the core update check is skipped, because WP-CLI can't run it without refreshing. The report says that update data may be stale and lists what wasn't evaluated. Must-use plugins still load, because WP-CLI can't skip them.

The HTTP checks are ordinary page views. They run the site's code, and that can include WP-Cron on a site where it isn't disabled. `--strict-read-only` doesn't change that.

## What is sent to the LLM provider

With `--no-llm`, nothing is sent to anyone.

Otherwise the provider (Anthropic) receives:

- the site's name and URL, from your config;
- the output of the checks, after sanitizing: credentials, tokens and email addresses are masked, control characters are removed and sizes are limited;
- the rules' findings;
- your site notes, if the site has any, and your question in `ask`;
- the sanitized output of every tool the model calls during the investigation.

`find_in_code` returns the plugin or theme, the file and the line number, never the line's content, and `list_autoloaded_options` returns names and sizes, never values. Sanitizing is pattern-based, so it can't catch what it doesn't recognize. If a site's logs hold something you can't send to a third party, use `--no-llm`.

## Cost

A real audit of the demo site with `claude-sonnet-5-5` took 2 turns and 8,877 billable tokens, plus 7,539 read from the cache. At today's prices ($2 per million input tokens, $10 per million output, $2.50 per million cache writes and $0.10 per million cache reads) that is about $0.03. That was measured on the demo. A real site has more to read, so its cost will vary.

Three limits bound a run: `max_iterations`, `max_tokens` and `timeout`, in the config's `limits` section or with `--max-iterations` and `--timeout`. When a limit is close, the model is told to submit its report. If a run still ends early, the report keeps every rule finding and says the investigation is incomplete.

`max_tokens` counts input, output and cache writes, but not cache reads. It is checked before each call: once it is used up, or less than 1,024 tokens of it are left, no call is made. A call may write only what is left of it, and at most 32,000 tokens. A call's new input, the tool results and history written to the cache, is known only after the call, so a run can still pass `max_tokens` by that much.

When a safety filter declines a request, another Claude model may answer it inside the same call, and it is billed at its own price. Both attempts count towards `max_tokens`, and each may write what was left of it, so such a call can pass it by more. If that one declines too, the investigation is marked incomplete.

## SSH notes

- wp-agent uses the system `ssh` program, so your `~/.ssh/config`, agent and `known_hosts` apply. It never prompts for a password (`BatchMode`).
- It opens one shared connection per run and reuses it for every command. It closes it at the end.
- A run that is killed can leave that connection open for up to 15 minutes.
- A host reached through `ProxyJump` may prompt when the connection opens.
- `--timeout` counts from when the connection is open, so it doesn't include connecting.
- The account's login shell must be a POSIX one. wp-agent tests it when it connects and refuses to go on otherwise (fish and csh fail).

## Exit codes

`audit`:

| Code | Meaning |
|---|---|
| 0 | Completed, no finding at or above `--fail-on` |
| 1 | At least one finding at or above `--fail-on` (`info`, `warning`, `critical` or `none`; default `critical`) |
| 2 | Usage or configuration error, such as no Claude credentials without `--no-llm` |
| 3 | Could not complete: no connection, or some checks failed and nothing reached the threshold |

Only the rules' findings count. A failed or incomplete investigation never changes the exit code.

`ask`:

| Code | Meaning |
|---|---|
| 0 | The model answered, whatever the findings (`--fail-on` is ignored) |
| 2 | Usage or configuration error |
| 3 | No answer: no connection, or the model ended without one |

## What isn't built

The design is in [`docs/specs/2026-12-21-wp-agent-design.md`](docs/specs/2026-12-21-wp-agent-design.md). These parts of it don't exist yet, so don't look for them:

- `wp-agent init` and `--output json`.
- A project config (`./.wp-agent.yaml`) and `WP_AGENT_*` settings. Today there is one config file: the global one, or the one you pass with `--config`.
- `--approval`, `--non-interactive` and the mutating `update_plugin` tool. Every tool is read-only.
- Release binaries and a Homebrew tap. Install with `go install`.

## Roadmap

The design's roadmap line lists what comes after these: MCP server mode, Gemini and OpenAI adapters, multisite networks, file integrity checks, and moving the default model to `claude-sonnet-5-6`. v0.1.0 stays on `claude-sonnet-5-5`. See section 10 of the design.

## Known limitations

- **Windows is untested.** Windows OpenSSH has no connection sharing, so wp-agent opens one connection per command there. That path is covered only by tests that pretend to be Windows. It has never run on a real Windows machine.
- **OpenSSH 7.x is untested.** wp-agent is written for OpenSSH 7.6 or later and has been tried only with newer versions. It doesn't check the version: it only adds a hint when ssh refuses an option.
- **The model's text can contain mistakes.** It can mistype a name, such as a function or an option it searched for, or take an inference further than its evidence goes. That is why everything the model writes is labeled as the model's, and why it never affects a finding's severity or the exit code: only the rules decide those.
- **Only `claude-sonnet-5-5` has been run.** It made the sample above: one real audit, of the demo site. `--model` and `model.name` accept other model IDs, but those are untested. Whatever the model, the adapter always asks for server-side fallbacks and checks the tool schemas against Claude 5.5's limits for strict tool use.

## Development

```
make build              # bin/wp-agent
make lint test          # golangci-lint, then go test -race ./...
make demo-up            # the demo site
make integration        # needs the demo up; adds the integration tests
make demo-down
```

`go test ./...` needs no network, Docker or API key. The Docker tests use the `integration` build tag, and CI runs them against the demo site. [`CLAUDE.md`](CLAUDE.md) lists the rules the code follows.

## License

MIT
