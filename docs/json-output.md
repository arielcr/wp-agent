# JSON output

`wp-agent audit --output json` and `wp-agent ask --output json` write the report to standard output as one JSON document, for scripts and CI. This page describes **schema version 1**.

```sh
wp-agent audit --site staging --no-llm --output json | jq '.findings[] | select(.severity == "critical") | .title'
```

## What goes where

- Standard output holds exactly one JSON document and a final newline, and nothing else. That holds when the run fails: you then get the [error document](#error-document) instead of a report. There are three exceptions:
  - `--help`, on any command, prints the help text on standard output and exits 0, with or without `--output json`.
  - A repeated `--output` uses the last value, so `--output json --output text` writes the text report when the run succeeds. When it fails, the error is still a JSON document, because wp-agent looks for `--output json` in the raw arguments.
  - `init` prints nothing on standard output when it succeeds, because it has no report. Its conversation goes to standard error. With `--output json`, a failure is an error document.
- Progress and logs go to standard error as text, with or without `--output json`.
- The exit code is the one of the text report. See [exit codes](../README.md#exit-codes). The JSON never changes it. A script that wants the verdict can read `$?`, or the document.
- Every text in the document went through the same masking as the text report: secrets, tokens and email addresses are `[redacted]` or `[email]`.
- If the write to standard output fails (a closed pipe, a full disk), the run still closes its connection and ends with exit code 3.
- A command line that doesn't parse, such as `wp-agent audit --bogus --output json`, also gets the error document, with kind `usage`, as long as `--output json` is there before a `--`. Only `json` counts: `--output xml` is a plain text error. wp-agent looks for `--output json` or `--output=json` in the raw arguments, before it knows which flag takes which value, so a value that is spelled `--output`, followed by `json`, counts too.

## Compatibility promise

Within `"schema_version": 1`:

- New fields may be added to any object, so parse leniently and ignore the keys you don't know.
- A field with a closed set of values (`mode`, `severity`, `investigation.status`, `actions[].outcome`) keeps its set. `error.kind` and `missing[].kind` can gain values, so don't fail on one you don't know.
- A field is never removed or renamed, its type never changes, and its meaning never changes.
- Lists are always lists, never `null`. Text fields are always strings, `""` when empty.

Removing or renaming a field, or changing a type or meaning, raises `schema_version`.

## Report document

This example is cut down: it leaves fields out. It shows the fields the model fills in (`summary`, `explanations`, `observations`), which a run with `--no-llm` leaves empty. The [real output of a run without a model](#a-real-example), below, has the same fields, with those empty.

```json
{
  "schema_version": 1,
  "mode": "audit",
  "site": { "name": "demo", "url": "http://localhost:8080" },
  "generated_at": "2026-12-21T18:40:12Z",
  "question": "",
  "checks": 8,
  "planned_checks": 8,
  "summary": "Most of the autoloaded data belongs to a cache plugin that is gone.",
  "mutating_offered": false,
  "actions": [],
  "findings": [
    {
      "id": "autoload-size",
      "rule_id": "autoload-size",
      "severity": "warning",
      "title": "Autoloaded options are 2.5 MB",
      "detail": "WordPress loads autoloaded options on every request. They add up to 2.5 MB, over the 800 kB that Site Health warns about.",
      "recommendation": "Find which plugin owns the largest options."
    }
  ],
  "explanations": [
    {
      "finding_id": "autoload-size",
      "cause": "1.9 MB of it is acme_cache_* options, and no installed code uses that prefix.",
      "recommendation": "Back up the database, then delete the acme_cache_ options."
    }
  ],
  "observations": [
    {
      "title": "wp-cron runs on page loads",
      "detail": "",
      "evidence": "site_info: DISABLE_WP_CRON is not set."
    }
  ],
  "not_evaluated": [
    {
      "rule_id": "blocked-update",
      "missing": [
        { "kind": "plugin_blocks", "failed": false, "reason": "WP-CLI version too old", "tool": "" }
      ]
    }
  ],
  "notices": [],
  "investigation": {
    "status": "complete",
    "reason": "",
    "iterations": 6,
    "models": ["claude-sonnet-5-5"],
    "usage": { "input": 38000, "output": 3200, "cache_read": 112000, "cache_write": 9000 }
  }
}
```

### A real example

The output of `wp-agent audit --no-llm --output json` against the [demo site](../README.md#quick-start), which has only fictional data. The Quick start has the setup. Without a model, `summary` is empty and `investigation.status` is `skipped`.

```json
{
  "schema_version": 1,
  "mode": "audit",
  "site": {
    "name": "demo",
    "url": "http://localhost:8080"
  },
  "generated_at": "2026-12-23T00:59:45Z",
  "question": "",
  "checks": 8,
  "planned_checks": 8,
  "summary": "",
  "mutating_offered": false,
  "actions": [],
  "findings": [
    {
      "id": "recent-fatal-errors",
      "rule_id": "recent-fatal-errors",
      "severity": "critical",
      "title": "Fatal error last seen 2 days ago",
      "detail": "The log holds 1 fatal error (1 different). Latest of each:\n- 2026-12-20 21:43 UTC, 1 time: PHP Fatal error:  Uncaught Error: Call to undefined function acme_forms_render_field() in /var/www/html/wp-content/plugins/acme-forms/includes/render.php:42",
      "recommendation": "The file named in the message belongs to a plugin or theme. Fix the cause first: update or replace that plugin or theme, and deactivate it meanwhile if it breaks the site."
    },
    {
      "id": "plugin-updates",
      "rule_id": "plugin-updates",
      "severity": "warning",
      "title": "1 plugin has an update available",
      "detail": "Current to new version: akismet 5.0 to 5.7.2.",
      "recommendation": "Back up the site, then update the plugins and check the site afterwards. Updates often carry security fixes."
    },
    {
      "id": "blocked-update/acme-forms",
      "rule_id": "blocked-update",
      "severity": "warning",
      "title": "Update for plugin acme-forms is blocked",
      "detail": "The plugin acme-forms has an update that needs PHP 8.4, which this site doesn't meet.",
      "recommendation": "Ask the host for PHP 8.4 or later, then update the plugin. Until then it stays on its current version and misses the fixes."
    },
    {
      "id": "public-error-log",
      "rule_id": "public-error-log",
      "severity": "warning",
      "title": "The error log can be read over HTTP",
      "detail": "Anyone can fetch the error log at http://localhost:8080/wp-content/debug.log (the file /var/www/html/wp-content/debug.log). It shows file paths, plugin names and error details.",
      "recommendation": "Block web access to the file in the web server's configuration, or move the log outside the web root (point WP_DEBUG_LOG to a path there). Don't just delete it: it is the record of the site's errors."
    },
    {
      "id": "autoload-size",
      "rule_id": "autoload-size",
      "severity": "warning",
      "title": "Autoloaded options are 2.5 MB",
      "detail": "WordPress loads autoloaded options on every request. They add up to 2.5 MB, over the 800 kB that Site Health warns about. The largest: acme_cache_01 (100 kB), acme_cache_02 (100 kB), acme_cache_03 (100 kB).",
      "recommendation": "Find which plugin owns the largest options (the name usually starts with its prefix) and clean them up or set them not to autoload. Back up the database first."
    },
    {
      "id": "cache-overlap",
      "rule_id": "cache-overlap",
      "severity": "warning",
      "title": "2 page-cache plugins are active",
      "detail": "These page-cache plugins are all active: cache-enabler, wp-super-cache. They write to the same files and filters, so they can serve stale or broken pages.",
      "recommendation": "Keep one and deactivate the others, then clear the cache and test the site."
    },
    {
      "id": "page-cache-miss",
      "rule_id": "page-cache-miss",
      "severity": "info",
      "title": "No page cache is visible from outside",
      "detail": "The home page has no cache header that reports a hit or a miss. A cache that adds no header can't be seen from outside, so this may only mean that it doesn't say.",
      "recommendation": "If a cache plugin is active, check in its settings that page caching is turned on, then test it with the plugin's own tools."
    },
    {
      "id": "leftover-tables/woocommerce",
      "rule_id": "leftover-tables",
      "severity": "info",
      "title": "WooCommerce is not installed: 1 table left behind (32.8 kB)",
      "detail": "Tables that belong to WooCommerce: wp_woocommerce_sessions.",
      "recommendation": "Make a backup first. Check that nothing else uses the data (another plugin, the theme or an integration) before removing it. If the plugin may come back, keep it."
    },
    {
      "id": "leftover-options/woocommerce",
      "rule_id": "leftover-options",
      "severity": "info",
      "title": "WooCommerce is not installed: 1 autoloaded option left behind (5 B)",
      "detail": "Autoloaded options that belong to WooCommerce: woocommerce_db_version.",
      "recommendation": "Make a backup first. Check that nothing else uses the data (another plugin, the theme or an integration) before removing it. If the plugin may come back, keep it."
    },
    {
      "id": "orphaned-cron/woocommerce",
      "rule_id": "orphaned-cron",
      "severity": "info",
      "title": "WooCommerce is not installed: 1 cron hook left scheduled",
      "detail": "Scheduled hooks that belong to WooCommerce: woocommerce_cleanup_sessions. Nothing runs them, and WP-Cron keeps them in the queue.",
      "recommendation": "Make a backup first. Check that nothing else uses the data (another plugin, the theme or an integration) before removing it. If the plugin may come back, keep it."
    },
    {
      "id": "inactive-plugins",
      "rule_id": "inactive-plugins",
      "severity": "info",
      "title": "2 plugins installed but inactive",
      "detail": "Inactive plugins: akismet, hello.",
      "recommendation": "Delete the ones you don't need: their files stay on the server, and a vulnerable plugin can be attacked even when it is inactive. Back up the site first."
    },
    {
      "id": "security-headers",
      "rule_id": "security-headers",
      "severity": "info",
      "title": "3 security headers missing",
      "detail": "The home page response does not send: X-Content-Type-Options, X-Frame-Options, Referrer-Policy.",
      "recommendation": "Add them in the web server's configuration or with a plugin."
    }
  ],
  "explanations": [],
  "observations": [],
  "not_evaluated": [],
  "notices": [],
  "investigation": {
    "status": "skipped",
    "reason": "no model was used",
    "iterations": 0,
    "models": [],
    "usage": {
      "input": 0,
      "output": 0,
      "cache_read": 0,
      "cache_write": 0
    }
  }
}
```

### Fields

| Field | Type | Meaning |
|---|---|---|
| `schema_version` | number | Always `1` in this version. |
| `mode` | string | `"audit"` or `"ask"`. |
| `site.name` | string | The site's name in the configuration. |
| `site.url` | string | The site's URL in the configuration. |
| `generated_at` | string | When the run started, RFC 3339 in UTC, such as `2026-12-21T18:40:12Z`. |
| `question` | string | The question of an `ask`, masked as the model reads it. `""` for an audit. |
| `checks` | number | How many checks ran. In an `ask` it is the number of tool calls. |
| `planned_checks` | number | How many checks the run planned. Less `checks` than `planned_checks` means it stopped early. |
| `summary` | string | The model's summary (audit) or answer (ask). `""` when there is no investigation, or the model gave none. **Written by the model.** |
| `mutating_offered` | boolean | `true` when the run offered the model a tool that can change the site: only an `ask` with `--approval confirm` or `auto` does. The text report has a "Changes" section then. Not in v0.2.0. |
| `actions` | list | Every call of a tool that can change the site, and what came of it, in order. Always `[]` in an `audit`, which never offers such a tool. Not in v0.2.0. |
| `findings` | list | What the rules found, in the order of the text report. Always from rules: see below. |
| `explanations` | list | The model's account of the cause of a finding. **Written by the model.** |
| `observations` | list | Things the model noticed that no rule covers. They never affect severity or the exit code. **Written by the model.** |
| `not_evaluated` | list | Rules that were not evaluated, with why. A rule is never skipped silently. |
| `notices` | list of strings | Things about the run that the reader should know, such as a multisite network where only the main site was audited. |
| `investigation` | object | How the model's investigation went. |

#### `actions[]`

An `ask` run with `--approval confirm` or `auto` (next release) offers the model tools that can change the site, and `mutating_offered` is `true`. Each call of one is listed here, whether it ran or not. wp-agent records it from what the tool did, never from the model's text. The text report lists the same calls under "Changes".

| Field | Type | Meaning |
|---|---|---|
| `tool` | string | The tool, such as `update_plugin`. |
| `description` | string | What the call would do, as the tool described it in the question you were asked, cleaned and capped at 1,000 characters, as the question caps it. `""` when the call was denied before the tool was asked, such as after Ctrl-C. |
| `params` | string | The parameters the model gave, as compact JSON text, in the model's order. Each key and string is decoded, cleaned and masked, and the text is capped at 500 characters. It is a string, not an object, because masking and the cap can change the text. |
| `outcome` | string | `"performed"`: the tool ran and succeeded. `"failed"`: the tool ran and returned an error, so the site may have changed partway. `"denied"`: it did nothing: it was not approved, or the tool refused its parameters or the call. |
| `reason` | string | Why it failed or was denied, such as `"the user declined it"`, `"cannot ask for approval in a non-interactive run"`, `"the run was interrupted"`, `"the run is ending"` or `"invalid parameters: ..."`, on one line and capped at 1,000 characters. `""` when it was performed. |
| `summary` | string | The tool's one-line result of a performed call, such as `"akismet 5.0 → 5.7.2; home page 200"` from `update_plugin`. `""` otherwise. |

The rules judge what each tool read the first time it ran, which may be before a change: the findings of a report with a performed or failed call can describe the site as it was. The text report says so at the end of "Changes".

This example is what `update_plugin` reports for akismet when the first call is declined and the second confirmed, on a stub site that answers with output captured from the demo. It is the output of the test `TestAskConfirmJSONOfARealUpdate`:

```json
"actions": [
  {
    "tool": "update_plugin",
    "description": "Update the plugin akismet from 5.0 to 5.7.2.\nNo backup is made. To go back, run this on the server, in the site's directory or with --path=/var/www/html: wp plugin install akismet --version=5.0 --force. For a plugin that doesn't come from WordPress.org, don't run it: it can install a different plugin that WordPress.org has under the same name.",
    "params": "{\"plugin\":\"akismet\"}",
    "outcome": "denied",
    "reason": "the user declined it",
    "summary": ""
  },
  {
    "tool": "update_plugin",
    "description": "Update the plugin akismet from 5.0 to 5.7.2.\nNo backup is made. To go back, run this on the server, in the site's directory or with --path=/var/www/html: wp plugin install akismet --version=5.0 --force. For a plugin that doesn't come from WordPress.org, don't run it: it can install a different plugin that WordPress.org has under the same name.",
    "params": "{\"plugin\":\"akismet\"}",
    "outcome": "performed",
    "reason": "",
    "summary": "akismet 5.0 → 5.7.2; home page 200"
  }
]
```

#### `findings[]`

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Identifies the finding in this report. A rule that finds one problem per plugin or table gives several, such as `leftover-options/acme`. |
| `rule_id` | string | The rule that found it. |
| `severity` | string | `"info"`, `"warning"` or `"critical"`. Only rules set it, and the model can't change it. |
| `title` | string | One line. |
| `detail` | string | What was found, possibly several lines. |
| `recommendation` | string | What to do. `""` when the rule has no advice. |

A finding holds only the rule's text. What the model says about it is in `explanations`, matched by `finding_id`.

#### `explanations[]`

| Field | Type | Meaning |
|---|---|---|
| `finding_id` | string | The `id` of the finding it explains. |
| `cause` | string | The model's account of the cause. |
| `recommendation` | string | The model's advice. `""` when it gave none. |

#### `observations[]`

| Field | Type | Meaning |
|---|---|---|
| `title` | string | One line. |
| `detail` | string | `""` when there is none. |
| `evidence` | string | Which tool output it rests on. |

#### `not_evaluated[]`

| Field | Type | Meaning |
|---|---|---|
| `rule_id` | string | The rule that was not evaluated. |
| `missing` | list | The facts it lacked. Never empty. |
| `missing[].kind` | string | The kind of fact, such as `plugins`, `error_log` or `home_page`. New kinds can appear. |
| `missing[].failed` | boolean | `true` when the data exists but could not be read: it counts toward exit code 3. `false` when there was nothing to judge, such as no error log, or no tool tried to gather it. |
| `missing[].reason` | string | Why. |
| `missing[].tool` | string | In an `ask`, the tool that would gather the fact, when none was tried. `""` otherwise. |

#### `investigation`

| Field | Type | Meaning |
|---|---|---|
| `status` | string | `"complete"`, `"incomplete"` or `"skipped"` (no model: `--no-llm`). |
| `reason` | string | Why it is incomplete or skipped. `""` when complete. |
| `iterations` | number | Model turns taken. |
| `models` | list of strings | The models that answered. `[]` when none did. |
| `usage.input` | number | Input tokens. |
| `usage.output` | number | Output tokens. |
| `usage.cache_read` | number | Tokens read from the prompt cache. |
| `usage.cache_write` | number | Tokens written to the prompt cache. |

An incomplete investigation never changes a finding or the exit code of `audit`. The `ask` exit code is 3 when `summary` is `""`.

## Error document

When a run ends without a report, standard output holds this instead, and standard error holds the same message as text:

```json
{
  "schema_version": 1,
  "error": {
    "kind": "config",
    "message": "there is no site \"nope\". Known sites: staging"
  },
  "exit_code": 2
}
```

| Field | Type | Meaning |
|---|---|---|
| `error.kind` | string | What failed, stable and meant for a machine. See below. |
| `error.message` | string | What happened, for a person. Its wording can change. |
| `exit_code` | number | The exit code of the program. |

| `kind` | Exit code | When |
|---|---|---|
| `usage` | 2 | A wrong flag, argument or question: an unknown flag, `--fail-on high`, an empty question. |
| `config` | 2 | The configuration, the site or the credentials: a missing or invalid file, an unknown site, a missing environment variable, no Claude credentials. |
| `connection` | 3 | No connection to the site, or the run was interrupted while connecting. |
| `interrupted` | 3 | `init` was stopped with Ctrl-C or SIGTERM, and wrote nothing. |
| `internal` | 3 | A bug: the program panicked. Standard error has the stack. Please report it. |

A run that has a report always writes the report, even when it ends with exit code 1 or 3: an interrupted audit, a model that failed, a check that failed. An error document and a report never appear together. To tell them apart, look for the `error` key.
