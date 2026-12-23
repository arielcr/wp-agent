# wp-agent: design

Status: approved
Date: 2026-12-21

Items marked **(call)** are choices made while writing this document rather than original requirements. They were reviewed and approved with the rest.

## 1. Intent

wp-agent is an open-source CLI, written in Go, that audits WordPress sites. It connects over SSH, uses WP-CLI and a few HTTP checks as tools, and runs an agent loop in which an LLM investigates what the checks found.

```
wp-agent audit --site staging
wp-agent ask --site staging "why is the site slow?"
```

It is a public portfolio project. Someone reading the repository should see senior-level, idiomatic Go, and someone running it should get an audit they would act on. Code quality, structure and documentation count as much as features.

### Goals

- A repeatable audit: two runs on an unchanged site give the same findings, severities and exit code. The one exception is response time, which depends on the network, so it is only ever an `info` finding.
- A real investigation: after the checks, the model decides what to look into and explains causes.
- Safe by default: nothing changes on the site, and no model output reaches a shell.
- Easy to extend: a new tool or rule never touches the loop.

### Non-goals

- Fixing sites. One mutating tool is added at the end to prove the permission system.
- Generic SSH automation, or any tool that runs a command chosen by the model.
- Auditing every site of a multisite network. The MVP reports that a site is multisite and audits the main site.
- A rule engine, a DSL or user-defined rules.

### Anti-goals

The project has failed, even if it works, if:

- the audit is a fixed script with an LLM summary at the end;
- a model can change a severity or an exit code;
- a check is skipped without the report saying so;
- the code reads like Java: layers, factories and interfaces that have one implementation and no test that needs them.

## 2. Approaches considered

Where should the rules that produce findings live?

1. **Inside each tool.** Fewest parts. But some findings need facts from two tools (a blocked update needs the plugin list and the PHP version), so tools would call each other.
2. **A separate rule set over collected facts. Chosen.** Tools return typed facts. Rules are small functions over those facts. `audit` and `ask` share one path, the loop knows nothing about rules, and each rule is trivial to table-test. The cost is one more concept, and in `ask` some rules stay unevaluated.
3. **Checks exposed as tools.** Each check gathers its own data and judges it. Cross-tool findings are easy, but commands are repeated over SSH and the model sees two overlapping kinds of tool.

## 3. Behavior

### 3.1 `audit`

1. Open the connection. If that fails, stop with exit code 3.
2. Run the **baseline**: eight tools, always the same, always in the same order. No model is involved.
3. Evaluate the rules on the collected facts. **Findings and exit code are final here.** Nothing the model does later changes them, not even a successful retry of a tool that failed.
4. Start the agent loop. The first message carries the baseline output, the findings with their IDs, the tools that failed, and the site notes if there are any.
5. The model investigates with any read-only tool until it calls `submit_report`, or a limit is reached.
6. Assemble and print the report.

```
Baseline   8 checks, 3 findings
Investigating
  → list_autoloaded_options(limit=10)
  → find_in_code("acme_cache_")      no matches in installed code

WARNING   Autoloaded options are 2.4 MB               [rule: autoload-size]
          Next: Find which plugin owns the largest options and clean them up.
          Cause, per the model: list_autoloaded_options shows 19 options with the prefix
                                acme_cache_, 1.9 MB in total. find_in_code finds no use of it in
                                any installed code, so the owner is unknown. They are probably
                                left behind by a removed plugin. This is an inference.
          Advice, per the model: Back up the database, then delete those options.

Model summary (doesn't affect severity or exit code)
  Most of the autoloaded data belongs to a cache plugin that is gone.

Model observations (don't affect severity or exit code)
  • The log errors stop on the date of the last plugin update
    Evidence: read_error_log: the last entry is from the day of the update.

Investigation by the model
  Complete. claude-sonnet-5-5 took 3 turns and 9,800 tokens, plus 7,500 read from the cache.
```

This is the agreed format, and the README uses it. Progress goes to stderr and the report to stdout. Everything the model wrote is labeled as the model's: text under a finding starts with "Cause, per the model:" or "Advice, per the model:", and every later line is indented under the label. The summary, the observations and the investigation's status and usage have sections of their own, after the rules' findings. A report without an investigation, such as one from `--no-llm`, has none of it.

`audit --no-llm` stops after step 3. It needs no API key, so it suits cron, CI and anyone trying the repo. Without that flag, missing model credentials are a configuration error reported before connecting, with a hint about `--no-llm`. **(call)**

### 3.2 `ask`

The loop starts with the question and no facts. The model picks its tools. After each call, rules whose facts are complete run, and new findings are appended to that tool's result, with their rule-defined severity. A fact is written once per run, so repeating a call can't make a finding disappear.

The report has the answer, the findings that came up, the model's observations, and a **Not evaluated** section. The rules that lacked facts because no call gathered them are grouped by the tool that would provide them, one line per tool, and a last line points to `audit` for a full check. After a run that called every tool but `list_plugins` and `db_overview`:

```
Not evaluated in this run
  needs list_plugins  code-load-failure, plugin-updates, blocked-update, cache-overlap,
                      leftover-tables, leftover-options, orphaned-cron, inactive-plugins
  needs db_overview   autoload-size, leftover-tables, leftover-options, many-transients
  For a full check, run wp-agent audit: it runs the tools that every rule needs.
```

The report of `ask` has the answer first, then the findings, in the style of `audit`'s report. Everything the model wrote is labeled as its own, and the answer says that it doesn't change any finding's severity. Its header counts the tool calls, since there is no baseline. `--fail-on` is accepted and ignored, so a command line can be shared with `audit`. A question is up to 4,000 characters:

```
Question about demo (http://localhost:8080)
2026-12-21 18:40 UTC. 2 tool calls, 1 finding: 1 warning.

  Why is the database so heavy?

Answer from the model (doesn't change any finding's severity)
  The database is small (4.3 MB), mostly wp_options at 3.7 MB. The main cost I found is on the
  server: 2.5 MB of autoloaded options that WordPress loads on every uncached request.
  list_autoloaded_options shows 19 options named acme_cache_* (01 to 19), about 100 kB each and 1.9
  MB in total. find_in_code found no installed plugin, theme or mu-plugin that uses the prefix
  "acme_cache_", so I can't say what owns them. They look like orphaned or leftover data, which is
  an inference from the name.

Findings from the rules

WARNING   Autoloaded options are 2.5 MB                        [rule: autoload-size]
          WordPress loads autoloaded options on every request. They add up to 2.5 MB, over the 800
          kB that Site Health warns about.
          Next: Find which plugin owns the largest options.
          Cause, per the model: 19 autoloaded options named acme_cache_01 to acme_cache_19 hold
                                about 1.9 MB of the 2.5 MB total (list_autoloaded_options with that
                                prefix). find_in_code found no installed code using the prefix, so
                                they appear orphaned. That owner is an inference from the name.

Not evaluated in this run
  needs http_check          home-page-error, page-cache-miss, slow-ttfb, php-version-mismatch,
                            security-headers
  needs list_plugins        code-load-failure, plugin-updates, blocked-update, cache-overlap,
                            leftover-tables, leftover-options, orphaned-cron, inactive-plugins
  needs read_error_log      recent-fatal-errors, public-error-log
  needs site_info           php-end-of-life, debug-display, php-version-mismatch
  needs check_core_updates  core-update
  needs list_themes         theme-updates, blocked-update
  needs list_cron_events    orphaned-cron
  For a full check, run wp-agent audit: it runs the tools that every rule needs.

Investigation by the model
  Complete. claude-sonnet-5-5 took 3 turns and 9,800 tokens, plus 7,500 read from the cache.
```

A finding is announced once, at the end of the result of the tool call that completed its facts, under a line that starts with "wp-agent's rules found". Site text can't forge that line: it is removed from tool output, as the last-step notice is. A finding is real only if `submit_report` accepts its ID, and the ID the model reads is the one it accepts. The rules' clock is read once per run, so a severity that depends on the date never changes after it was announced. Without an answer, the section says "The model gave no answer." and the exit code is 3.

`audit` shows the same section, without the last line. Failures come first, each reason once with the rules it affects, so one problem, such as a wrong `path`, reads as one. The rules with other reasons follow, one line each, then the rules grouped by tool. There are three kinds of reason:

- **Failed:** the data exists but couldn't be read, for example after a timeout. This counts towards exit code 3.
- **Not applicable:** there is nothing to judge, for example no error log was found or a check was turned off by a flag. This doesn't affect the exit code.
- **Not gathered:** no call gathered the facts, as in `ask` when the model didn't call the tool. This doesn't affect the exit code.

### 3.3 The model's report

The model finishes by calling `submit_report`:

| Field | Meaning |
|---|---|
| `summary` | Short overall reading. In `ask`, the answer |
| `explanations[]` | `finding_id`, `cause`, `recommendation` |
| `observations[]` | `title`, `detail`, `evidence` (what it saw and with which tool) |

There is no severity field. An unknown `finding_id` returns an error the model can correct. If the model ends its turn without calling the tool, it is asked once to do so. If it still doesn't, the text it ended its turn with before it was asked becomes the summary, or its reply when that text was empty. The provider's "force this tool" option isn't used, because current Claude models reject it.

If the API fails, refuses or runs out of budget, the report still has every rule finding and says the investigation is incomplete and why.

### 3.4 Exit codes **(call)**

| Code | Meaning |
|---|---|
| 0 | Completed, no finding at or above `--fail-on` |
| 1 | At least one finding at or above `--fail-on` (`info`, `warning`, `critical`, `none`; default `critical`) |
| 2 | Usage or configuration error |
| 3 | Could not complete: no connection, or some facts failed and nothing reached the threshold |

Only rule findings count. A failed or incomplete investigation never changes the exit code of `audit`. `ask` returns 0 when there is an answer, 3 when there isn't, 2 for usage errors, and ignores `--fail-on`.

### 3.5 Commands and flags

- `audit`, `ask`, `init`, `version`.
- `--site` (optional when only one site is configured), `--output text|json`, `--fail-on`, `--no-llm`, `--strict-read-only`, `--approval`, `--non-interactive`, `--model`, `--max-iterations`, `--timeout`, `--config`, `--verbose`.
- `--verbose` logs every loop iteration with `log/slog`: tool, parameters, duration, result size, and input, output and cache tokens.
- JSON output carries `schema_version`, findings, observations, unevaluated rules, investigation status and token usage.
- `init` asks for the first site interactively, tests the connection and writes the global config. It never asks for or stores a secret.

## 4. Architecture

Ports and adapters, with each interface declared in the package that uses it. There is no `ports` package.

```
cmd/wp-agent/          main: wiring only
internal/
  domain/              Finding, Severity, Report, Observation, Facts, Permission,
                       header lists, ValidSSHHost
  agent/               the loop; declares Model, Tool, Confirmer
  tools/               one file per tool; declares Runner, Prober
  wpcli/               builds WP-CLI argument lists, decodes JSON into facts
  rules/               the list of rules
  audit/               use cases Audit and Ask: baseline, rule evaluation, report
  sanitize/            truncation, secret masking, control characters
  format/              counts, sizes and lines of text
  adapter/
    anthropic/         Model
    process/           runs a local program, for both runners
    sshexec/           Runner over the system ssh binary
    dockerexec/        Runner over docker exec
    httpprobe/         Prober
    terminal/          Confirmer
  config/              loading, precedence, validation
  render/              text and JSON
  cli/                 cobra commands
```

Dependencies point inward: `domain` imports nothing from the project, `agent` imports only `domain`, and adapters are imported only by the wiring.

### 4.1 Core types

Signatures are indicative.

```go
// package agent
type Model interface {
    Next(ctx context.Context, req Request) (Response, error)
}

type Tool interface {
    Name() string
    Description() string
    Schema() json.RawMessage
    Permission() domain.Permission
    Execute(ctx context.Context, params json.RawMessage) (Result, error)
}

type Result struct {
    Content string       // what the model reads
    Facts   domain.Facts // what the rules read; zero when there are none
    Done    bool         // ends the loop (submit_report)
}

type Confirmer interface {
    Confirm(ctx context.Context, action Action) (bool, error)
}

// package tools
type Runner interface {
    Run(ctx context.Context, argv []string) (Output, error)
}

// package rules
type Rule struct {
    ID    string
    Needs []domain.FactKind
    Check func(domain.Facts) []domain.Finding
}
```

- `domain.Facts` is a struct with one pointer per kind. `nil` means not gathered, and a reason is kept next to it (failed or not applicable).
- When a call fails, the kinds it would have gathered are marked as failed. `tools.Provides` gives them from the tool's name and parameters, so `http_check` on any page but the home page marks none. A call with invalid parameters, an unknown tool or a denied call marks nothing, because it read nothing.
- Kinds are small, so one failed command doesn't discard the rest of a tool's data: site, core updates, plugins, plugin blocks, code load, themes, theme blocks, tables, options, cron, error log, home response, home page. *Plugin blocks* and *theme blocks*, the updates that can't be installed, exist only when WP-CLI can report them. *Home response* is the outcome of the request. *Home page* (timing and headers) exists only when the configured host answered 200, so no rule judges the wrong page.
- Rules are one slice, in report order. Evaluation is a loop over it: missing facts put the rule under "not evaluated", otherwise `Check` runs. That is the whole mechanism.
- Stored facts are deep copies, so nothing a tool does afterwards can change them.
- Findings are always recomputed from all the facts, so there is no incremental state to get wrong.
- Finding IDs are stable: the rule ID, plus a subject when a rule can fire more than once (`blocked-update/acme-forms`). Findings are sanitized as soon as the rules make them, IDs included. If masking makes two IDs equal, the later one gets a numbered suffix (`#2`).
- In `ask`, rule evaluation is attached to tools as a wrapper in the `audit` package. The loop never learns that rules exist.

### 4.2 The loop

- Runs until a result has `Done`, or it reaches the iteration limit (default 20), the token budget (default 200,000, not counting input read from the prompt cache) or the total timeout (default 10 minutes, counted from when the connection is open, baseline included). All are configurable. The config refuses a token budget under 1,024, since it would allow no call. **(call)**
- When a limit is close, the tool result itself tells the model to submit now, so its explanations aren't lost: with one turn left, 90% of the token budget used or 10% of the time left. The iteration limit and the timeout always keep room for that last turn. The token budget keeps it only when at least 1,024 tokens of it are left, because one turn can use the rest at once.
- The token budget is firm. It is checked before each call: once billable usage reaches it, or less than 1,024 tokens of it are left, no call is made and the investigation is incomplete with the reason "token budget". A call may write only what is left of the budget, and at most 32,000 tokens. An answer cut at that reduced cap ends with "token budget" too, since the budget cut it; one cut at 32,000 ends with "output limit". Its new input, the tool results and history written to the cache, is known only after the call, so the last call can still take the run past the budget by that much. A request that a safety filter declines and another model answers is billed for both attempts, each with that output cap, and the second attempt reads the whole conversation as new input, so that call can take the run past the budget by up to the whole conversation.
- Tool calls run one at a time. Shared hosts limit processes, and ordered logs are easier to follow. **(call)**
- Tool failures go back to the model as structured errors with a `kind`: `invalid_params`, `unknown_tool`, `timeout`, `killed_by_host`, `connection_lost`, `site_fatal` (PHP fatal error), `denied`, `failed`. They never crash the loop. A panic inside a tool is contained the same way: the tool fails with kind `failed` and a message that asks to report the bug, its facts are marked failed, the panic's type and the stack trace go to the verbose log (never its value, which can hold site data) and the run continues. In the baseline that counts towards exit code 3. During the investigation it shows in the report, but the exit code is already final. `connection_lost` ends the investigation, because every later call would fail too. Once the run's time is up or it is interrupted, only the errors that this caused say so. The others, such as invalid parameters, keep their message.
- Cancelling the context (Ctrl-C) stops the running tool, closes the connection and prints what is known so far. The rest of the turn still runs with the ended context, as it does when the time runs out: site tools stop at once, so every call gets a result, and a `submit_report` in it still counts. The one exception is a plugin update that has started (8): it runs to its end, and so do its checks, on a context of their own and out of the terminal's Ctrl-C, and the run reports afterwards.
- History is append-only. Claude models tie their thinking blocks to the exact conversation, and append-only history keeps the prompt cache valid.
- An assistant turn carries the provider's original content as an opaque value that only its adapter reads. This keeps the loop provider-neutral without losing what a provider needs back.

### 4.3 Anthropic adapter

- Official Go SDK (`anthropic-sdk-go/v2`), Messages API, with streaming accumulated inside the adapter.
- Default model `claude-sonnet-5-5` at `high` effort. An audit can use up to 20 iterations and 200,000 tokens, so the default has to be affordable to try. The effort is `high` because at `medium` the model tended to submit its report after one round of tools. `claude-opus-5-5` is available through the config or `--model`.
- Prompt caching on the system prompt, the tools and the conversation tail.
- **Refusals:** safety classifiers can decline security-related content, and an audit full of error logs is exactly that. The adapter turns on server-side fallback (beta), so another model answers inside the same call. That model is billed at its own price, and the README says so. If that is refused too, the loop gets a typed refusal and the investigation is marked incomplete. **(call)**
- Retries are the SDK's. Credentials use the SDK's own resolution, so `ANTHROPIC_API_KEY` and an `ant auth login` session both work.

## 5. Tools

| Tool | Baseline | Parameters | Source |
|---|---|---|---|
| `site_info` | yes | none | `core version`, `cli info`, `config list` for named constants, active theme |
| `check_core_updates` | yes | none | `core check-update` |
| `list_plugins` | yes | none | `plugin list`, and `core version` when a blocked update names a WordPress version |
| `list_themes` | yes | none | `theme list`, and `core version` when a blocked update names a WordPress version |
| `db_overview` | yes | none | `db size --tables --all-tables-with-prefix`, `option list` and `option list --transients` (names, sizes and autoload flags) |
| `list_cron_events` | yes | none | `cron event list` |
| `read_error_log` | yes | `contains`, `limit` | log discovery, then the end of the file |
| `http_check` | yes, on `/` | `path` | HTTP GET from the user's machine |
| `list_autoloaded_options` | no | `prefix`, `limit` | `option list`: names and sizes, never values |
| `find_in_code` | no | `text`, `limit` | fixed-string search in `wp-content` |
| `submit_report` | no | see 3.3 | none |
| `update_plugin` | no, and only in `ask` with `--approval confirm` or `auto` | `plugin` | `plugin list`, `plugin update`, `plugin get`, and the home page over HTTP: see 8 |

Parameter names must match the schema exactly, once: a key in another case, or one given twice, is `invalid_params`, so the parameters a tool shows for approval are the ones it runs.

A narrowing parameter changes only what the model reads, never the facts. Otherwise a filtered log could hide a finding. For `http_check`, only the home page produces facts.

### 5.1 WP-CLI

- Every call uses `--format=json` and is decoded into typed facts. Table output is never parsed. **One exception:** `wp core version` has no JSON output. It prints a single value, which is validated against a version pattern.
- `wp eval` is never used, not even with constant code.
- `wp config list` is always called with `--strict` and a fixed list of harmless constants. Database credentials, keys and salts are never requested.
- **WP-CLI older than 2.12 still works, with one check less.** Many shared hosts ship their own version and users can't upgrade it. Those versions can't tell a blocked update from an installable one, so:
  - the run continues and prints a warning with an upgrade hint;
  - `blocked-update` is not evaluated, with the reason "WP-CLI version too old". This doesn't affect the exit code;
  - `plugin-updates` and `theme-updates` say that some updates may not be installable;
  - output differences are handled, such as empty output instead of an empty list when core is up to date.
- A blocked update names only the requirements the site doesn't meet. WP-CLI prints the requirements of the update, or of the installed version when the update has none, whether the site meets them or not. It blocks a plugin update from WordPress's update list for its PHP version only, and themes, and plugin updates that the update check held back, for the WordPress version too. The requirements are compared with the PHP version WP-CLI runs with and with `wp core version`, which is read only when a block names a WordPress version, and only once per run. As in WP-CLI's comparison, a WordPress pre-release such as 7.3-RC1 doesn't meet 7.3. A version that can't be read keeps the requirement as printed.
- A blocked update with no unmet requirement left says what WP-CLI's source shows and what its list can't. WP-CLI 2.12 and 3.0 mark a plugin update `unavailable` in two cases: the update needs a newer PHP than WP-CLI runs with, or the update check holds the update back (the plugin is in WordPress's `no_update` list with a newer version than the installed one), either because of the WordPress version or, as WP-CLI's own comment says, because it is "a paid plugin that has an update which the user does not qualify for". A theme is marked `unavailable` only for a PHP or WordPress requirement. The list's default columns don't give the reason. WP-CLI 3.x reports it in an `update_unavailable_reason` field, so on 3.x the plugin list names its columns: those wp-agent reads, and that one. 2.12 has the field too, but it is wrong for the held-back case (it always names a WordPress version, and it can carry over from the row before), so 2.12 and older keep the default columns. The theme list never asks, since a theme's reason can only be a requirement, which the list already shows. For a held-back plugin update, WP-CLI 3.0 gives the WordPress requirement when the site doesn't meet it, then "Update file not provided. Contact author for more details" when the update check offers no download package, and "Update not available" otherwise. It doesn't check a held-back update's PHP requirement. With "Update file not provided", the finding states that the update comes with no file to install it from, which usually means a premium plugin whose license isn't active on the site, and the advice is to activate the license or download the update from the vendor's site. With an unmet requirement, it adds that to the requirement, and the license to the steps. Otherwise, when the requirements are met, the finding says that WP-CLI's list doesn't say why and names a likely cause that WP-CLI's source gives, a paid plugin whose update the license doesn't cover, and the advice is to check the license, update from the vendor's site, or read the changelog. For a theme it says that the check can't tell what blocks it. WP-CLI 2.10 has no such state: the list shows no update, and the notice above applies.
- Calls use `--skip-plugins --skip-themes`, so an audit runs as little site code as possible. The exception is `list_plugins` and `list_themes`, because commercial plugins only report updates when loaded. If `list_plugins` hits a PHP fatal error, it retries with both flags and records a code load failure, which is itself a finding. Timeouts and kills are tool failures, not findings.
- **Commands that load WordPress pass `--context=cli`,** so WordPress loads as for any command-line run, with no user logged in. WP-CLI 3.0's default context, `auto`, runs `plugin` and `theme` commands as the first administrator instead: it logs that user in, which writes a session to `wp_usermeta` and deletes it when the command ends, and it loads `wp-admin`, whose `admin_init` hooks refresh update data older than 12 hours, even with `--skip-update-check`. Two such commands at once can leave the session behind. A `wp-cli.yml` can choose that context for every command, and the flag overrides it. WP-CLI added the flag in 2.6. With older versions, commands such as `db size` fail with "unknown --context parameter", so the flag is passed only when `wp cli info` reports 2.6 or later. Nightly versions such as `3.1.0-alpha-1a2b3c4` count as their release. A version that can't be read gets no flag, except under `--strict-read-only`: there, every tool that loads WordPress fails instead, and says that wp-agent can't tell whether WP-CLI supports `--context=cli`. When `wp cli info` fails, so does every tool that loads WordPress, with its error: it runs once per run, and so does a failure, except a timeout, which the next tool tries again, and a failure that came from the run's time running out or an interruption. `cli info`, `core version` and `config list` run before WordPress loads and get no flag. The cost: a commercial plugin whose updater runs only in `wp-admin`, or only for a logged-in administrator, reports no update, as with WP-CLI before 3.0.
- `wp` is found through the remote `PATH`. Non-interactive SSH sessions often have a reduced one, so `wp_path` can give an absolute path.
- `--allow-root` is never passed, because it would run site code as root. The error tells the user to connect as the site's owner.
- Autoloaded options are filtered in Go. WP-CLI's own `--autoload=on` filter misses the `auto` and `auto-on` values that WordPress has used since 6.6. `option list` also leaves transients out by default, although they can be autoloaded too, so they are read with a second call.
- Tested against WP-CLI 3.0, 2.12 and 2.10, with output captured from the demo site.
- PHP notices can be printed before the JSON. The decoder skips leading lines until the JSON starts and fails clearly if there is none.
- WP-CLI reports the PHP version of the command line, which can differ from the web server's. PHP rules use that version and say so. If a response header exposes a different one, a separate finding points it out.

### 5.2 `read_error_log`

- **Discovery**, in this order: `error_log` in the site config, a path in `WP_DEBUG_LOG`, `wp-content/debug.log`, then `php_errorlog` and `error_log` in the web root. The first log with content wins, otherwise the first empty one. A log that exists but can't be read is a failure, unless another log is read. If nothing is found, the result lists the paths that were tried and the log rules are not applicable.
- Fetches at most the last 2 MB. The `contains` filter is a fixed string applied in Go, so it never reaches the server. `wc` and `tail` run under `env LC_ALL=C`, because ssh can pass the user's language and their messages are read.
- Groups repeated entries after removing timestamps and variable numbers. Each group has a level, count, first seen and last seen.
- If the log is under the web root, an HTTP request checks whether it is publicly readable: the site answers 200 at that URL itself, not after a redirect, with something other than an HTML page. When it is, the facts keep the URL the site answered at, the path of a site in a subdirectory included, and the finding names that URL before the file on the server.

### 5.3 `http_check`

- The scheme and host always come from the site config. The model supplies only a path, which must start with a single `/`. The final URL is parsed again and rejected if its host changed. Query strings and `/wp-cron.php` are rejected, because on WordPress a plain GET can add to a cart or run scheduled jobs.
- Redirects are followed only within the site. One that goes to another host or port, from https to http, outside the site's path or to `/wp-cron.php` is reported with the reason, not followed.
- Records status, total time, TTFB, cache and security headers, and whether the last request carried HTTP Basic Auth (`http_auth`), which the cache rule needs. The home page is requested three times in a row: the last response shows whether a cache is working, and TTFB is the median.
- Timing is measured from the user's machine, and the report says so.

### 5.4 `find_in_code`

- `grep` with fixed strings only, limited to PHP files in `plugins`, `themes` and `mu-plugins`.
- 3 to 200 characters, no line breaks, at most 50 results, 20-second timeout.
- Returns the plugin or theme, file and line number, but not the line's content, since code can hold hardcoded keys. **(call)**
- At most 20 searches per run, because each answer says whether a text exists and enough calls could rebuild a secret one character at a time. Symlinked directories inside plugins and themes are not followed, and a binary `.php` file that contains the text is reported without a line number.
- A path that can't be read, or a missing `plugins` or `themes` directory, which suggests they were moved, is named as not searched. A missing `mu-plugins` directory, which most sites don't have, is stated as such: no code there was missed. It doesn't mean the site has no must-use plugins, since their directory can be moved.

## 6. Rules

| ID | Needs | Fires when | Severity |
|---|---|---|---|
| `home-page-error` | home response | Unreachable or 5xx (4xx or a redirect that leaves the site: warning) | critical |
| `code-load-failure` | code load | PHP fatal error when plugins and theme are loaded | critical |
| `recent-fatal-errors` | error log | Fatal error last seen within 7 days (without a date: warning, older: info) | critical |
| `php-end-of-life` | site | PHP version no longer gets security fixes (within 90 days: info) | warning |
| `core-update` | core updates | Newer core available (minor: warning, major: info) | warning |
| `plugin-updates` | plugins | Updates available and installable | warning |
| `theme-updates` | themes | Updates available and installable | warning |
| `blocked-update` | plugin blocks, theme blocks | An update exists but the site doesn't meet its requirements, such as the PHP version | warning |
| `public-error-log` | error log | The log is publicly readable | warning |
| `debug-display` | site | Errors are shown to visitors | warning |
| `autoload-size` | options | Autoloaded options over 800 KB | warning |
| `cache-overlap` | plugins | Two or more page-cache plugins active | warning |
| `page-cache-miss` | home page | A cache header is present and the last request still misses (no cache header at all: info; the last request carried Basic Auth from `http_auth`: info, because many caches skip authenticated requests and the miss may not happen for visitors) | warning |
| `leftover-tables` | tables, plugins | Tables of a known plugin that isn't installed | info |
| `leftover-options` | options, plugins | Autoloaded options of a known plugin that isn't installed | info |
| `orphaned-cron` | cron, plugins | Events of a known plugin that isn't installed | info |
| `inactive-plugins` | plugins | Installed but inactive | info |
| `slow-ttfb` | home page | Median TTFB over 800 ms (the requests carried Basic Auth from `http_auth`: the finding says so, because caches usually skip authenticated requests and visitors may get a faster page) | info |
| `php-version-mismatch` | site, home page | The web server exposes a PHP version other than WP-CLI's | info |
| `security-headers` | home response, home page | Common security headers missing (the request carried Basic Auth: the finding says so, with the same severity, since headers rarely depend on it) | info |
| `many-transients` | options | More than 1,000 transients | info |

- The three leftover rules share one small Go table that maps well-known prefixes to plugin slugs. They only state what the table knows. Unknown prefixes are left for the model to trace with `find_in_code`. This keeps rules certain and gives the model real work.
- Thresholds are Go constants. Rules that depend on the date receive the clock.
- A test checks that the baseline supplies the facts of every rule, so `audit` can always evaluate all of them.

## 7. Execution and security

### 7.1 SSH

- Uses the system `ssh` binary, so `~/.ssh/config`, agents, jump hosts and `known_hosts` work as usual. It never prompts (`BatchMode`).
- One master connection per run, opened explicitly at the start and reused by every call (`ControlMaster`). It is closed at the end. `ControlPersist` of 15 minutes cleans up if the process is killed, so a killed run leaves the master that long.
- Every call passes `ForwardAgent=no`, `ClearAllForwardings=yes` and `RemoteCommand=none`, so the audited host gets no access to the user's agent or ports and the user's configuration can't replace the command. Commands that use the master also pass `ProxyCommand=false`: one never opens a connection of its own, so it runs through the live master or not at all.
- ssh gets the user's environment without any `ANTHROPIC_*` or `WP_AGENT_*` variable and without the variables named in the site's `http_auth`, so a `SendEnv` in the user's configuration can't send them to the host. On Windows, names are compared without case, as Windows does.
- The host must pass an allowlist (`domain.ValidSSHHost`: ASCII letters and digits, with `. _ - :` in the host and `. _ - + @` in the user, neither part starting with `-`), because ssh expands it into `ProxyCommand` and `Match exec`. Other names need an alias in `~/.ssh/config`.
- The master's output must not share a pipe with the CLI, or waiting for it can hang.
- The socket lives in a private temp directory with a very short name, because socket paths are limited to about 104 characters and macOS temp paths already use half of that.
- Windows OpenSSH has no multiplexing. Windows builds open one connection per call. **(call)**
- **Quoting happens in one function.** Tools hand over an argument list. The SSH adapter quotes every argument for a POSIX shell and rejects NUL bytes. It is tested with a table of hostile inputs, a round trip through a real `sh`, and a fuzz test. `Open` sends a probe with every character that matters through the account's login shell and refuses to go on if it doesn't come back unchanged, as with fish or csh.
- Every command ends with the fixed suffix `; exit $?`. A login shell given one command replaces itself with it, so a command killed by a signal would make ssh exit with 255. With the suffix the shell reports 128 plus the signal: 137 for a kill, 143 for a timeout.
- Accounts on shared hosts often print a banner on every login, on stdout or stderr, before the command's own output. So every command first prints a marker on both streams, picked at random for each connection when it opens, and the runner reads each stream from after it. A stream without the marker is kept as it is: the command never started, so what is there comes from ssh or the login. The marker goes through the same quoting function, and the output limit leaves room for it. The demo has an account with such a banner, and the end-to-end test audits through it.
- Exit code 255 is ambiguous: a lost connection, a PHP fatal error and a killed process can all produce it. They are told apart in this order: whether the master connection is still alive, then a PHP fatal message in the output. WP-CLI usually catches a fatal error and exits with 1, so the message counts with any non-zero code. With no fatal message and a live master, or with exit code 137, the error is "killed by host", with a hint about hosting limits.
- Each tool has its own timeout, 30 seconds by default. Stopping the local client doesn't stop the remote command, so commands run under the server's `timeout` utility when it has one, in Docker too. That is checked once per run. Without it, only the local side stops, and the verbose log says so.
- The local `ssh` of each command, and `docker` in 7.2, stay in wp-agent's process group, so they die with it: a Ctrl-C at the terminal reaches them too, and wp-agent stops them when the run's context ends. The plugin update of 8 must not be cut off halfway, so its `ssh` or `docker`, and that of the version check after it, run in a process group of their own, so the terminal's Ctrl-C can't reach them, and they keep running if wp-agent is killed, bounded by the update's 5-minute remote `timeout` where the host has the utility and the check's minute. On Windows, `CREATE_NEW_PROCESS_GROUP` keeps out Ctrl+C but not Ctrl+Break.
- The master always starts in a process group of its own. ssh starts a `ProxyCommand`, or the `ssh` of a `ProxyJump`, before the master goes to the background, and that child keeps the group of the `ssh` that wp-agent started: in wp-agent's group, a Ctrl-C or a closed terminal would kill the proxy, and with it the master and the update that runs through it. The master is closed with `ssh -O exit` on every way out, a panic included, and a run that ends while the master connects kills its group, proxy included. A proxy out of the terminal's foreground group can't ask on the terminal: one that would, for a jump host's password, is stopped by the system, and the connection fails after its 15-second limit. An integration test updates the demo through a `ProxyCommand` and checks that the master and the proxy are out of the test's group.

### 7.2 Docker

`docker exec` with an argument list and a container name from the config. No shell is involved, and docker gets the same environment as ssh. It serves the demo site and local development.

### 7.3 What "read-only" means

No changes to content, configuration or code. Two documented exceptions:

1. **Update data.** Listing plugins, themes and core updates refreshes the update data that WordPress caches in its database, as the dashboard does.
2. **Site code runs.** WP-CLI loads WordPress, with no user logged in (5.1), and `list_plugins` and `list_themes` also load plugins and the theme. That code does whatever it does on any page load, which can include writing its own options. The HTTP requests are ordinary page views too: they run the site's code, WP-Cron included where it isn't disabled.

`--strict-read-only` reduces both to the minimum **(call)**: no update refresh, no plugins or theme loaded, and the core update check is skipped, because WP-CLI has no way to run it without refreshing. The report says that update data may be stale and lists what wasn't evaluated. Must-use plugins still load, because WP-CLI can't skip them.

### 7.4 Permissions

- Every tool declares `ReadOnly` or `Mutating`.
- `--approval read-only` (default): mutating tools aren't offered to the model.
- `--approval confirm`: they are offered, and each call needs a yes in the terminal. It asks only when standard input and standard error are both terminals; otherwise it denies each call with the reason. Only a line typed after the question answers it: what was typed before is dropped first.
- `--approval auto`: no confirmation. Only the flag can set it, never a config file. **(call)** It is a config error with a site that the project file adds, because an untrusted file plus no confirmation would let a cloned repository change a site unasked: the error says to use `--approval confirm` for a site from `./.wp-agent.yaml`.
- Non-interactive runs (the flag, or no terminal) can't confirm, so `confirm` means denied there.
- `WP_AGENT_APPROVAL`, set to any value, is a config error, and so is `approval:` in any config file: only the flag sets the mode.
- Once the run's context has ended, by Ctrl-C or the timeout, and on the final turn, after the last-step notice, every mutating call is denied, in every mode, `auto` included. The context is checked before the tool describes the call, before the question and after the answer, so a yes given as the run ends still denies.
- `audit` never offers mutating tools, in any mode. **(call)**

### 7.5 Data and prompt injection

- All tool output goes through one sanitizer before it reaches the model, the logs or the report. It limits size and says what was cut, masks credentials, tokens and email addresses, and removes control characters.
- Site content is untrusted: a log line can contain instructions. The system prompt says so, but the real protection is structural. There are no command-running tools, the host is fixed, mutating tools are off by default, and severities are out of the model's reach.
- The README states what is sent to the LLM provider.

### 7.6 Configuration

Precedence: flags, environment (`WP_AGENT_MODEL`, `WP_AGENT_EFFORT`, `WP_AGENT_SITE`, `WP_AGENT_MAX_ITERATIONS`, `WP_AGENT_TIMEOUT`), `./.wp-agent.yaml`, then `~/.config/wp-agent/config.yaml` (XDG), then the defaults. Sites merge by name, and a project file may not define a site the global file has (see the project-file rules below). The project file is looked up in the working directory only, never in its parents, and the global file is optional when a project file exists. `--config` replaces both files and counts as the global one. An invalid variable is a config error (kind `config`, exit 2) that names it. `WP_AGENT_APPROVAL` is a config error whatever its value, because only the flag sets the approval mode (7.4).

```yaml
model:
  name: claude-sonnet-5-5
sites:
  staging:
    url: https://staging.example.com
    transport: ssh
    ssh:
      host: example-staging        # alias from ~/.ssh/config, or user@host
    path: /var/www/html
    notes: notes/staging.md        # optional context for the model
    # Global config only:
    wp_path: /usr/local/bin/wp     # optional
    error_log: /var/log/php/staging.log   # optional
    http_auth:                     # optional, for protected staging sites
      username_env: STAGING_USER
      password_env: STAGING_PASSWORD
  demo:
    url: http://localhost:8080
    transport: docker
    docker:
      container: wp-agent-demo-cli
    path: /var/www/html
```

A project config can come from a cloned repository, so it is treated as untrusted **(call)**:

- `wp_path`, `error_log` and `http_auth` are accepted only in the global config. Otherwise a cloned repository could choose a program or file on a server you can reach, or send a password to a URL it controls. In a project config they are an error.
- A project file may add sites but may not define one that the global config already has, even an identical one: it is a config error that names the site. Otherwise a cloned repository could send an audit of one of your sites somewhere else, or pair its URL with your settings.
- It can lower `limits.max_iterations`, `max_tokens` and `timeout`, but not raise them above the global config's values, or the defaults where the global config doesn't set them **(call)**: a cloned repository must not make a run spend more of the user's money or time than the user's own config allows. A higher value is an error that names the key, both values and the global file. Flags and `WP_AGENT_*` variables are the user's own choice, and may raise them.
- When it adds the site in use, or names the model of a run that uses one, stderr says so in one line before anything connects, such as `Using site staging (ssh deploy@example.com, /var/www/html, https://example.com) and model claude-sonnet-5-5 from ./.wp-agent.yaml` **(call)**, with the transport and the SSH host or container, the WordPress path and the URL of the site in parentheses, so a cloned repository can't silently send an audit elsewhere. Nothing is printed when it chose neither.
- `notes` must be inside the directory of the config file that names it, and has a size limit.
- Host and container names are validated and can't start with `-`.
- No setting runs a command on the user's machine.
- A file holds one YAML document with content: empty documents are fine, a second one with content is an error. A limit that isn't a whole number is an error.
- On Unix, the global and project files, and a symlink to either, must belong to the user or root, so another user can't plant one, as in a sticky shared directory like `/tmp`. The file of `--config` is exempt, because the user named it.
- On Unix, a config file that its group or others can write to is refused, and so is a directory that others can write to without the sticky bit, because the file chooses programs and files on servers. A symlinked config is followed: the checks apply to the real file and to the directories of both, and notes are relative to the real file. Anything but a regular file, such as a named pipe, is refused before it is opened.

## 8. The mutating tool: `update_plugin`

Last milestone. It takes one plugin slug, which must be in the installed list and have an installable update. The confirmation shows the site, the plugin and both versions. Afterwards the tool checks the installed version and the home page, and gives the command that would restore the previous version. It makes no backup, and the prompt says so.

- The slug is letters, digits, dots, hyphens and underscores, at most 80 characters, and never starts with `-`. Both versions must be plain version numbers, because the old one goes into the restore command, `wp plugin install <slug> --version=<old> --force`. It is to be run on the server, in the site's directory or with `--path=<path>`, the path from the config, shown only when it is plain, so the line is safe to paste. It downloads the old version from WordPress.org, so for a plugin that doesn't come from there it can install a different plugin with the same slug: the question and the result say not to run it then. A slug that isn't installed, has no update or a blocked one is `invalid_params`. With WP-CLI before 2.12 the confirmation says the update may not be installable. On a site whose code crashes when WordPress loads, the tool updates nothing.
- The plugin list is read again in `Describe`, right before the prompt, and again in `Execute`, which runs nothing if either version differs from what the prompt showed. The update is `wp plugin update <slug>` with the site's code loaded, as `list_plugins` reads the list, and never `--version`.
- Once it starts, the update has 5 minutes of its own, detached from the run's deadline and from Ctrl-C, and its program runs in a process group of its own, so the terminal's Ctrl-C doesn't reach it (see 7.1). The checks afterwards are detached too, with a minute of their own, and the version check's program runs in a group of its own as well. At the first Ctrl-C, an ask that offers changes says on standard error that an update runs to its end and that a second Ctrl-C quits without the report.
- What fails before the update starts, such as Ctrl-C or a failed plugin list, ran nothing, so the call is denied, with the reason. A lost connection, in `Describe` as in `Execute`, keeps its kind, which ends the run, and is recorded as denied.
- The plugin name is `invalid_params` when the sanitizer would mask it, so the prompt never shows "[redacted]", and only active, inactive and network-active plugins are updated, never must-use plugins or drop-ins. When the versions changed after the prompt, the denial says so and lets the model call the tool again, which shows the new versions first.
- The home page is requested before and after the update. A failed update is a failed call whose message starts with "The update of <slug> from <old> to <new> failed", then gives the restore command, the installed version and the home page, and the cause last. A home page that answered 200 before and no longer does is a failed call too, with the restore command. A lost connection during the update is a failed call whose outcome is unknown: its message says that the update may have finished on the server and to check the installed version with `wp plugin get <slug> --field=version` before restoring, and it keeps `connection_lost`, which ends the run. A version other than the confirmed one, a version that can't be read, or a home page that didn't answer 200 before either, is a result that says so.
- `--strict-read-only` with `--approval confirm` or `auto` is a usage error in `ask`. The report's "Changes" section says, when a change ran, that the findings may predate it: a rule judges what its tools read the first time they ran.

The report lists every call of a mutating tool and its outcome, performed, failed or denied with the reason, as the tool layer recorded it, never from the model's text.

## 9. Quality

- **Tests:** table-driven with testify.
  - Loop: a scripted fake model, no API key.
  - Tools: a fake runner, with JSON captured from the demo site.
  - Rules: facts in, findings out.
  - Anthropic adapter: a local HTTP server.
  - SSH adapter: a stub `ssh` in unit tests, and a real SSH container behind an `integration` build tag.
- **End to end:** CI runs `audit --no-llm` against the demo site.
- **Demo site:** docker-compose with WordPress, a database and WP-CLI, plus a seed script that plants problems that happen on real sites, each with real files behind it: a fictional plugin with a file missing, so the one page that renders its form dies with a fatal error; another plugin's warning and a former theme's deprecation, in the log that WordPress writes with `WP_DEBUG_LOG` on and that the web server serves; a commercial plugin's own updater offering a release that needs a newer PHP; overlapping cache plugins; and a removed plugin's leftovers. The log's entries come from requests to the pages where that code runs, dated back over a week. The README output comes from it and anyone can reproduce it.
- **Tooling:** golangci-lint, Makefile, GitHub Actions for lint and tests.
- **Docs:** README in English with demo output, a Mermaid architecture diagram, how the loop works, quick start, how to add a tool, how to add a rule, roadmap. MIT license.
- **History:** conventional commits, one logical step each.
- **Privacy:** examples use `example.com` and fictional plugins. Nothing in the repository comes from a real site.

## 10. Order of work

1. Project skeleton, CI, domain types, and the loop with the fake model.
2. Docker and SSH runners, WP-CLI layer, baseline tools, rules, demo site: `audit --no-llm` works.
3. Anthropic adapter, investigation tools, `audit` and `ask` complete, README with a quick start. **Tag v0.1.0**, installable with `go install`, so there is a usable public version early.
4. Full config precedence, `init`, non-interactive mode, JSON output, complete README.
5. Release automation: GoReleaser binaries and a Homebrew tap.
6. `update_plugin` and the approval modes.

Roadmap, not in this design: MCP server mode, Gemini and OpenAI adapters, multisite networks, file integrity checks, moving the default model to `claude-sonnet-5-6` (same price; v0.1.0 stays on `claude-sonnet-5-5`). The move follows Anthropic's migration guide: on 5.6 strict tool schemas accept different keywords and have different complexity limits, and the checks in `internal/adapter/anthropic/schema.go` follow 5.5's, so `schema_enforcement_failed` can occur. Thinking can't be disabled, which wp-agent never does. Edits to earlier turns return errors, and the history is already append-only and tested.

## 11. Left to the builder

- Exact Go signatures, file names inside packages and the system prompt text.
- Which headers identify a cache hit, and which plugins count as page caches.
- The initial contents of the prefix table.
- Masking patterns, output limits per tool and the grouping algorithm for log entries.
- Remote utilities, as long as they work with both GNU and BusyBox versions.
- Libraries: cobra for commands and `goccy/go-yaml` for config are the starting point. The module path is `github.com/arielcr/wp-agent`.
