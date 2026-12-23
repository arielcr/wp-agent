# JSON output

`wp-agent audit --output json` and `wp-agent ask --output json` write the report to standard output as one JSON document, for scripts and CI. This page describes **schema version 1**.

```sh
wp-agent audit --site staging --no-llm --output json | jq '.findings[] | select(.severity == "critical") | .title'
```

## What goes where

- Standard output holds exactly one JSON document and a final newline, and nothing else. That holds when the run fails: you then get the [error document](#error-document) instead of a report.
- Progress and logs go to standard error as text, with or without `--output json`.
- The exit code is the one of the text report. See [exit codes](../README.md#exit-codes). The JSON never changes it. A script that wants the verdict can read `$?`, or the document.
- Every text in the document went through the same masking as the text report: secrets, tokens and email addresses are `[redacted]` or `[email]`.
- If standard output closes early, such as `wp-agent audit --output json | head -1`, the run still closes its connection and ends with exit code 3.

## Compatibility promise

Within `"schema_version": 1`:

- New fields may be added to any object, so parse leniently and ignore the keys you don't know.
- A field with a closed set of values (`mode`, `severity`, `investigation.status`) keeps its set. `error.kind` and `missing[].kind` can gain values, so don't fail on one you don't know.
- A field is never removed or renamed, its type never changes, and its meaning never changes.
- Lists are always lists, never `null`. Text fields are always strings, `""` when empty.

Removing or renaming a field, or changing a type or meaning, raises `schema_version`.

## Report document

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
| `findings` | list | What the rules found, in the order of the text report. Always from rules: see below. |
| `explanations` | list | The model's account of the cause of a finding. **Written by the model.** |
| `observations` | list | Things the model noticed that no rule covers. They never affect severity or the exit code. **Written by the model.** |
| `not_evaluated` | list | Rules that were not evaluated, with why. A rule is never skipped silently. |
| `notices` | list of strings | Things about the run that the reader should know, such as a multisite network where only the main site was audited. |
| `investigation` | object | How the model's investigation went. |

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
| `internal` | 3 | A bug: the program panicked. Standard error has the stack. Please report it. |

A run that has a report always writes the report, even when it ends with exit code 1 or 3: an interrupted audit, a model that failed, a check that failed. An error document and a report never appear together. To tell them apart, look for the `error` key.
