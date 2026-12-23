# How it works

An audit has two halves. First, fixed checks and rules produce the findings, and with them the exit code. Then a model investigates those findings with read-only tools and explains them. The first half never depends on the second: `--no-llm` stops after it, and nothing the model does changes a finding.

The [design](specs/2026-12-21-wp-agent-design.md) is the full specification. This page explains what runs, in order.

## 1. Connect

The site's `transport` decides how commands run. Over SSH, wp-agent opens one shared connection, checks that the account's login shell passes a quoting probe, and reuses the connection for every command. With Docker, each command is a `docker exec` with an argument list. Either way, wp-agent checks once whether the host has the `timeout` utility, so that a command that runs too long stops on the server too. Each command has its own time limit: 30 seconds, unless the tool sets another.

## 2. Baseline

Eight tools run in the same order every time, with no model involved:

| Tool | What it reads |
|---|---|
| `site_info` | `wp core version`, `wp cli info`, a fixed list of harmless constants from `wp config list --strict`, and the active theme |
| `check_core_updates` | `wp core check-update` |
| `list_plugins` | `wp plugin list`, with the plugins loaded so that commercial ones report their updates. If that hits a PHP fatal error, it is retried without them, and the failure becomes a finding |
| `list_themes` | `wp theme list` |
| `db_overview` | `wp db size`, and `wp option list` for options and transients: names, sizes and autoload flags |
| `list_cron_events` | `wp cron event list` |
| `read_error_log` | The end of the PHP error log, up to 2 MB, with repeated entries grouped. If the log is under the web root, one request checks whether anyone can read it over HTTP |
| `http_check` | The home page, requested three times from your machine: status, time to first byte, cache and security headers |

Every WP-CLI call uses `--format=json`, except `wp core version`, which prints one value. Table output is never parsed.

## 3. Recorder and sanitizer

Every tool, in the baseline and in the investigation, runs through one wrapper, the recorder. It does three things:

- It runs the tool so that a failure, or even a panic, becomes a failed call with a kind, such as `timeout`, `site_fatal` or `connection_lost`. The run goes on, and the facts that call would have gathered are marked as failed.
- It sanitizes the output before the model, the `--verbose` log or the report sees it: secrets, tokens and email addresses are masked, control characters removed, and long output cut with a note of what was left out.
- It keeps the typed facts the tool gathered, such as the plugin list or the home page's headers, for the rules.

## 4. Rules

21 rules, each a plain Go function, turn the facts into findings. A rule declares the facts it needs. If one is missing, the rule is listed under "Not evaluated" with the reason: the check failed, it was turned off by a flag, or there was nothing to judge, such as no error log.

| Rule | Severity | Fires when |
|---|---|---|
| `home-page-error` | critical | The home page is unreachable or answers 5xx. A 4xx, or a redirect that leaves the site, is a warning |
| `code-load-failure` | critical | Loading the plugins and the theme ends in a PHP fatal error |
| `recent-fatal-errors` | critical | The log has a fatal error from the last 7 days. Without a date: warning. Older: info |
| `php-end-of-life` | warning | The PHP version no longer gets security fixes. Within 90 days of that: info |
| `core-update` | warning | A minor WordPress update is available. Only a major one: info |
| `plugin-updates` | warning | Plugin updates are available and installable |
| `theme-updates` | warning | Theme updates are available and installable |
| `blocked-update` | warning | An update exists, but the site doesn't meet its requirements, such as the PHP version |
| `public-error-log` | warning | Anyone can read the error log over HTTP |
| `debug-display` | warning | PHP errors are shown to visitors |
| `autoload-size` | warning | Autoloaded options add up to more than 800 KB |
| `cache-overlap` | warning | Two or more page-cache plugins are active |
| `page-cache-miss` | warning | A cache header is present and the last request still missed. No cache header, or a request that carried basic auth: info |
| `leftover-tables` | info | Tables of a known plugin that isn't installed |
| `leftover-options` | info | Autoloaded options of a known plugin that isn't installed |
| `orphaned-cron` | info | Scheduled events of a known plugin that isn't installed |
| `inactive-plugins` | info | Plugins are installed but inactive |
| `slow-ttfb` | info | The median time to first byte is over 800 ms. Behind basic auth, the finding says that visitors may get a faster page |
| `php-version-mismatch` | info | The web server reports a PHP version other than WP-CLI's |
| `security-headers` | info | Common security headers are missing. Behind basic auth, the finding says where the response came from |
| `many-transients` | info | There are more than 1,000 transients |

The three leftover rules only name plugins from a small table of well-known prefixes. Anything else, such as the demo's `acme_cache_` options, is left for the model to trace. **At this point the findings, their severities and the exit code of `audit` are final.**

## 5. The agent loop

Unless `--no-llm` is given, the model gets one message: the site, the findings with their IDs, the rules that weren't evaluated, the output of every check, and the site's notes. Everything that came from the site is inside a block marked as untrusted data. Then the loop runs:

```mermaid
sequenceDiagram
    participant L as Loop
    participant M as Claude
    participant R as Recorder
    participant S as Site
    L->>M: findings, checks' output, notes
    loop until submit_report or a limit
        M->>L: tool calls
        L->>R: one call at a time
        R->>S: fixed command or HTTP GET
        S-->>R: output
        R-->>L: sanitized result, or a failure with its kind
        L->>M: results
    end
    M->>L: submit_report
```

- **Tools.** The model can call any baseline tool again, `read_error_log` and `http_check` with parameters that narrow them, plus two tools only it uses: `list_autoloaded_options`, for option names and sizes, and `find_in_code`, a fixed-string search of the installed PHP code that returns files and line numbers. Calls run one at a time, in order. An investigation never gets `update_plugin`, the one tool that changes the site: only `ask` offers it, with `--approval confirm` or `auto` (next release).
- **Failures.** A failed call goes back to the model as an error with a kind it can react to, such as `invalid_params` for a value to correct. A lost connection ends the investigation, because every later call would fail too.
- **Limits.** The loop stops at the iteration limit, the token budget or the timeout. When one is close, the last tool result tells the model to submit its report now, so what it learned isn't lost.
- **Interruptions.** Ctrl-C stops the running tool, closes the connection and prints what is known so far. A second Ctrl-C ends the program. A plugin update in `ask` (next release) is the exception: once it starts, it runs to its end, up to 5 minutes, and so do the version and home page checks after it. Standard error says so at the first Ctrl-C, and the report then lists the update. A second Ctrl-C ends wp-agent without the report, but not the update on the server.
- **History.** The conversation is only ever appended to. That keeps Claude's thinking blocks valid and lets the prompt cache serve each turn's earlier part.
- **Claude.** The Anthropic adapter uses the official Go SDK with streaming, prompt caching, strict tool schemas and server-side fallback for declined requests. It is the only package that knows about Claude: the loop works with any model behind a small interface.

## 6. `submit_report`

The model ends by calling `submit_report` with a summary, an explanation for each finding it can explain, by finding ID, and observations, each with its evidence. There is no severity field. An unknown finding ID comes back as an error for the model to correct. If the model ends its turn without calling the tool, it is asked once to do so. If it still doesn't, the text it ended its turn with becomes the summary.

## 7. The report

The report goes to standard output, and progress to standard error. It has:

1. a header with the site, the time, and the count of checks and findings;
2. the findings, most severe first. Under each, the model's text starts with "Cause, per the model:" or "Advice, per the model:";
3. "Not evaluated in this run", when a rule lacked its facts. Failures come first, each reason once with the rules it affects;
4. notices, such as stale update data under `--strict-read-only`;
5. "Model summary" and "Model observations", which say that they don't affect severity or exit code;
6. "Investigation by the model": complete or incomplete and why, the turns, and the token usage.

A report from `--no-llm` has only the first four. Colors are used only on a terminal, and never when `NO_COLOR` is set.

## `ask`

`ask` uses the same parts in another order. There is no baseline: the loop starts with the question, and the model picks its tools. After each call, the rules whose facts are now complete run, and any new finding is announced at the end of that call's result, with the severity its rule gave it. A fact is recorded once per run, so calling a tool again can't make a finding disappear.

The report has the model's answer first, then the findings, then the rules that no call gave facts for, grouped by the tool that would provide them, and a pointer to `audit` for a full check. `ask` exits with 0 when there is an answer and 3 when there isn't, whatever the findings.

## Code layout

Ports and adapters: each interface is declared in the package that uses it.

| Package | Role |
|---|---|
| `cmd/wp-agent` | `main`: calls `cli.Execute` |
| `internal/cli` | The cobra commands and the wiring: the only package that imports the adapters |
| `internal/audit` | The `audit` and `ask` use cases: baseline, recorder, rules, investigation, `submit_report` |
| `internal/agent` | The loop. It imports only `domain`, and knows nothing about WordPress, rules or SSH |
| `internal/tools` | One file per tool |
| `internal/wpcli` | WP-CLI argument lists and JSON decoding |
| `internal/rules` | The list of rules |
| `internal/domain` | Findings, facts, reports and errors. It imports nothing from the project |
| `internal/sanitize` | Masking, control characters and size limits |
| `internal/format`, `internal/render` | Counts and sizes, and the text report and progress lines |
| `internal/config` | Loading, validating and merging the config files and the `WP_AGENT_*` variables |
| `internal/adapter/anthropic` | Claude, behind the loop's model interface |
| `internal/adapter/sshexec`, `dockerexec`, `process` | Running commands over `ssh` or `docker exec` |
| `internal/adapter/httpprobe` | The HTTP requests of `http_check` and `read_error_log` |

Adding a tool or a rule never touches `internal/agent`: see [Adding a tool](adding-a-tool.md) and [Adding a rule](adding-a-rule.md).
