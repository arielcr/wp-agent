# Changelog

All notable changes to this project are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.3.0] - 2026-12-23

### Added

- Approval modes for tools that change the site, with `--approval read-only|confirm|auto` on `ask` and `audit`. `read-only`, the default, offers the model no such tool. `confirm` offers them and asks on the terminal before each call: the question goes to standard error and shows the site (with its host or container, WordPress path and URL), the tool, what the call would do, as the tool describes it, and its parameters, each cleaned and capped. Only `y` or `yes`, in any case, runs the call; an empty answer, anything else, a line over 64 bytes, the end of the input, a read error and Ctrl-C deny it. What was typed before a question is dropped first, so a `y` typed while an earlier change ran never answers the next question; if the terminal's pending input can't be dropped, the call is denied. `auto` runs them without asking, and standard error says so once at the start. Anything else after `--approval` is a usage error.
- Only the flag sets the approval mode. `approval:` in any config file, global or project, and `WP_AGENT_APPROVAL` set to any value are config errors (exit code 2, kind `config`).
- `ask --approval auto` with a site that the project file adds is a config error too, before anything connects: it says to use `--approval confirm` for a site from `./.wp-agent.yaml`, because a cloned repository plus no confirmation could have a site changed without anyone asking.
- After Ctrl-C or the timeout, every call of a tool that can change the site is denied, in every mode, `auto` included: no question is asked then, and a yes given as the run ends still denies. So is a call on the last turn, after the model was told to submit its report ("the run is ending"). The time spent waiting for an answer counts towards `--timeout`, and its help says so.
- `--approval confirm` asks only when standard input and standard error are both terminals. With `--non-interactive`, or when standard input isn't a terminal, the tools are still offered and every call is denied with the reason "cannot ask for approval in a non-interactive run"; when standard error isn't one, with "can't show the question: standard error isn't a terminal". Standard error says so once at the start.
- `audit` never offers a tool that changes the site, in any mode, and never runs one among its checks. It accepts `--approval`, so a command line can be shared with `ask`, and says once on standard error that the flag changes nothing there.
- The `ask` report lists every call of a tool that can change the site in a "Changes" section, when one was offered: performed, failed or denied, with the reason, and the tool's one-line result for a performed call. It says "No changes were made" when none ran. A call whose parameters the tool refused is denied, with the reason "invalid parameters", and reaches the model as `invalid_params`, so it can correct it. The JSON report has the same calls in a new `actions` list (`tool`, `description`, `params`, `outcome`, `reason`, `summary`), always `[]` in an audit, and a new `mutating_offered` boolean, under the compatibility promise of schema version 1: see [docs/json-output.md](docs/json-output.md#actions). Both come from what the tools did, never from the model's text, and each parameter is cleaned after it is decoded.
- A tool can say what a call would do, with an optional `Describe` method that the question and the report show. A description that fails, panics or says nothing denies the call.
- When tools that change the site are offered, the `ask` system prompt says to call one only when the question asks for that change. With `confirm`, it says that the user approves each call; with `auto`, that the user allowed changes without asking for this run, and that the model should make only the changes the question asks for.
- `update_plugin`, the first tool that changes the site, offered only by `ask` with `--approval confirm` or `auto`. It updates one installed plugin to the version its update offers, with `wp plugin update <plugin> --format=json`, never `--version`. A plugin that isn't installed, has no update or has a blocked one is refused as invalid parameters, and nothing runs. The update data is read again right before the question, which names the plugin and both versions, says that no backup is made and gives the command to go back, `wp plugin install <plugin> --version=<old> --force`, to run on the server in the site's directory or with `--path`, and warns that for a plugin that doesn't come from WordPress.org it can install a different plugin that WordPress.org has under the same name. With WP-CLI before 2.12, the question says the update may not be installable. The update runs only if the versions are still those that were confirmed, and once it starts it runs to its end, or to its own limit of 5 minutes, whatever Ctrl-C or the timeout do: its `ssh` or `docker` runs in a process group of its own, out of the terminal's Ctrl-C, and so does that of the version check after it, while every other command stays in wp-agent's group, as before. Afterwards it reads the installed version and requests the home page. A failed update, or a home page that answered 200 before and no longer does, is a failed call that gives the command to go back. A connection lost while the update runs is a failed call whose outcome is unknown: it says that the update may have finished on the server, and to check the installed version with `wp plugin get <plugin> --field=version` before going back. What fails before the update starts ran nothing, and is recorded as denied. Must-use plugins, drop-ins and names that the sanitizer would mask are refused. At the first Ctrl-C, an `ask` that offers changes says on standard error that an update runs to its end, and that a second Ctrl-C quits without the report.
- The "Changes" section says, when a change ran, that the findings below come from what each tool read the first time it ran, which may be before the changes.

### Changed

- The SSH master connection starts in a process group of its own. ssh starts a `ProxyCommand`, or the ssh of a `ProxyJump`, before the master goes to the background, and that proxy used to stay in wp-agent's group, where a Ctrl-C or a closed terminal killed it, and with it the connection. A run that ends while the master connects now kills the master's group, proxy included, and a panic while the connection opens closes it too. A jump host that asks on the terminal, for a password, can't: use keys or an agent for it.
- `--strict-read-only` can't be combined with `--approval confirm` or `auto` on `ask`: a run that promises not to write can't offer a tool that changes the site. It is a usage error (exit code 2), before anything connects.
- Tool parameters must use each name exactly as the tool's schema has it, once: a key in another case, such as `PLUGIN` for `plugin`, or a key given twice, is an `invalid_params` error for the model to correct. They used to be taken, and the last of two keys won.
- A run is interactive only when standard input is a terminal, as `golang.org/x/term` tells it: a character device such as `/dev/zero` no longer counts as one.

## [0.2.0] - 2026-12-22

### Added

- `--output json` on `audit` and `ask` writes the report as one JSON document, for scripts and CI. The schema is versioned (`"schema_version": 1`) and documented, with its compatibility promise, in [docs/json-output.md](docs/json-output.md). Severities are text, times are RFC 3339 in UTC, lists are `[]` and never `null`, and the model's text keeps to its own fields. When a run fails without a report, standard output holds a JSON error document with a stable `error.kind` (`usage`, `config`, `connection`, `interrupted` or `internal`) and the `exit_code`. Progress stays on standard error as text, and exit codes don't change. `--output` takes `text` (the default, unchanged) or `json`; anything else is a usage error.
- `--non-interactive` on the root command, taken by every command. A run is interactive only when the flag is absent and standard input is a terminal (`/dev/null`, a pipe or a file is not). `init` uses it, and so will confirmations.
- `wp-agent init` sets up a site by asking for its name, the transport (`ssh` or `docker`), the SSH host or container, the WordPress path and the URL. Each answer is checked with the functions the config loader uses, and asked again with the reason when it is wrong. It tests the connection with one read-only command, `wp core version`, and on failure offers to save anyway (the default is no). It writes the global config file, or the one of `--config`: a new file with mode 0600 in a directory with mode 0700, or, in an existing file, the new site under `sites:` with its comments and order kept, asking before it replaces a site of the same name (only `y` or `yes` is a yes). The write is atomic, and if the config loader then refuses the result the original file is restored. It never calls a model and never asks for or stores a secret. Without a terminal, or with `--non-interactive`, it exits with code 2 and names the file to edit (with `--output json`, as the JSON error document). A config it can't change is found right after the name is asked, and a directory it created for a file it then removed is removed too. End of input exits 2, and Ctrl-C exits 3 (with `--output json`, kind `interrupted`).
- A project file, `.wp-agent.yaml` in the working directory (never its parents), and the variables `WP_AGENT_MODEL`, `WP_AGENT_EFFORT`, `WP_AGENT_SITE`, `WP_AGENT_MAX_ITERATIONS` and `WP_AGENT_TIMEOUT`. Flags come first, then the variables, the project file, the global file and the defaults. Sites merge by name. `--config` replaces both files. An invalid variable stops the run with exit code 2 and names it.
- The project file is treated as untrusted, because it can come from a cloned repository. It can't set `wp_path`, `error_log` or `http_auth`. It can add sites but not replace yours: defining a site that the global file already has is a config error (exit code 2, kind `config`), even an identical one. It can lower `limits` but not raise them above the global file's values, or the defaults. When it adds the site in use, or names the model of a run that uses one, standard error says so in one line before anything connects.
- On Unix, the global and project files, and a symlink to either, must belong to you or root, so another user can't plant one, as in a shared directory like `/tmp`. The file of `--config` is exempt.
- Guides to [adding a tool](docs/adding-a-tool.md) and [adding a rule](docs/adding-a-rule.md), each followed literally on a scratch branch before it was published, and linked from `CONTRIBUTING.md`. A cron example in the README: a nightly `audit --no-llm --output json` that mails on exit code 1.
- Releases are built by GoReleaser when a `v*.*.*` tag is pushed: archives for macOS, Linux and Windows on amd64 and arm64, a `checksums.txt` of SHA-256 sums, release notes taken from this changelog, and a Homebrew cask in `arielcr/homebrew-tap`. `wp-agent version` prints the release tag, such as `v0.2.0`. `make release-check` and `make snapshot` try the configuration without publishing anything, and CI checks it on pushes to `main` and on pull requests.

### Changed

- `wp-agent --help` opens with the tagline, "An AI agent for WordPress sites, written in Go.", and says what `audit` and `ask` do.
- `slow-ttfb` and `security-headers` say when the home page was requested with the site's `http_auth`: caches usually skip authenticated requests, so a slow first byte may not be what visitors get. Both stay at info.
- `model.name` in a config file must look like a model ID, as `--model` already did.
- On WP-CLI 3.x, `list_plugins` asks WP-CLI why an update is unavailable. When the update comes with no file to install it from ("Update file not provided"), the blocked-update finding says so as a fact, with the usual cause, a premium license that isn't active on the site, instead of naming it only as a likely cause. WP-CLI 2.12 and 2.10 work as before.

### Fixed

- An investigation whose last answer was cut at the output cap that the token budget had shrunk ends with "token budget", not "output limit".
- The config refuses `limits.max_tokens` under 1024, which would let the investigation make no model call at all.
- `limits.max_iterations` and `limits.max_tokens` must be whole numbers. `2.5` used to be read as 2, and a quoted `'3'` as 3.
- A config file with a second YAML document that has content is refused, with the line where the first one ends. Empty documents, such as a trailing `---`, are fine, and a file whose first document is empty, as after two `---` lines, is read whole: it used to load as empty, and the rest was ignored.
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

- Approval modes and `update_plugin`.

[Unreleased]: https://github.com/arielcr/wp-agent/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/arielcr/wp-agent/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/arielcr/wp-agent/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/arielcr/wp-agent/releases/tag/v0.1.0
