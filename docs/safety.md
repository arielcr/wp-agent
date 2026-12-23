# Safety

wp-agent connects to a live site and hands what it reads to a language model, so it is built to change nothing, to run nothing the model chose, and to keep the model away from what decides a finding.

## What the model can and can't do

The model can only call wp-agent's own tools, and each tool checks its parameters before anything runs. No tool runs a command that the model wrote, and the model can't set a severity or the exit code.

| Tool | What the model controls | Limits |
|---|---|---|
| `site_info`, `check_core_updates`, `list_plugins`, `list_themes`, `db_overview`, `list_cron_events` | Nothing: no parameters | Fixed WP-CLI commands with `--format=json` |
| `read_error_log` | `contains`, `limit` | Reads at most the last 2 MB of the log. The filter is applied on your machine and never reaches the server |
| `http_check` | `path` | The scheme and host come from the config. Query strings, fragments and `/wp-cron.php` are refused, and redirects are followed only within the site |
| `list_autoloaded_options` | `prefix`, `limit` | Option names and sizes, never their values |
| `find_in_code` | `text`, `limit` | A fixed-string search of the PHP files in `plugins`, `themes` and `mu-plugins`: 3 to 200 characters, at most 50 matches, 20 seconds, and 20 searches per run. It returns files and line numbers, never the code |
| `submit_report` | The summary, explanations and observations | No severity field. An unknown finding ID is returned as an error for the model to correct |
| `update_plugin` | `plugin` | (next release) Changes the site, so only `ask` offers it, and only with `--approval confirm` or `auto`: see [Updating a plugin](#updating-a-plugin) |

- **Findings are final before the model starts.** The rules evaluate the checks' facts first. Nothing the model does afterwards changes a finding, its severity or the exit code of `audit`.
- **Site content is untrusted.** Logs, option names and pages can contain text that reads like instructions. The model gets site data inside a block marked as untrusted, and the two lines wp-agent itself adds to tool results, the one that announces new findings and the last-step notice, are removed from site output so they can't be forged.
- **Arguments are quoted in one place.** Tools hand over argument lists. Over SSH, one function quotes every argument for a POSIX shell, and it is tested with hostile inputs, a round trip through a real `sh` and a fuzz test. Over Docker there is no shell at all.
- **One tool changes the site (next release).** `update_plugin` updates one plugin, only in `ask`, and only as the approval modes below allow.

## Tools that change the site

Every tool declares whether it only reads or can change the site. `--approval` (next release) decides what happens to the ones that can change it, as this section describes:

| Mode | What happens |
|---|---|
| `read-only` (default) | They aren't offered to the model at all. |
| `confirm` | They are offered, and each call waits for your answer on the terminal. Only `y` or `yes`, in any case, runs it. An empty answer, anything else, a line over 64 bytes, the end of the input, a read error and Ctrl-C deny it. |
| `auto` | They are offered and run without asking. Standard error says so once at the start. Nobody checks a call before it runs, so anything the model reads, site content included, could lead it to a change you didn't ask for: use `auto` only on a site and a question you trust. |

- **Only the flag sets the mode.** `approval:` in any config file, global or project, and `WP_AGENT_APPROVAL` set to any value, stop the run with exit code 2 (kind `config`), because a cloned repository or a shell profile must not be able to let the model change a site without asking.
- **`auto` is refused for a site from the project file.** `./.wp-agent.yaml` can come from a cloned repository, and the model also reads its notes: with no confirmation, that file could have a site changed without you being asked. So `ask --approval auto` with a site that the project file adds stops with exit code 2 (kind `config`), before anything connects, and says to use `--approval confirm` for it. To use `auto` on such a site, define it in your global config.
- **`audit` never offers them,** in any mode. It accepts `--approval`, so a command line can be shared with `ask`, and says once on standard error that it changes nothing there. Its checks never run a tool that can change the site either.
- **The question shows what you approve.** It goes to standard error, never to standard output, which holds the report. It names the site, with its host or container, WordPress path and URL, the tool, what the call would do, as the tool itself describes it, and the parameters. Every value is cleaned of control characters and escape sequences, masked like any other output and capped, so a long parameter can't push the question off the screen. A tool that can't describe the call, or says nothing, has the call denied. Parameters that the tool refuses go back to the model as invalid, so it can correct the call, and nothing is asked.
- **Only what you type after the question answers it.** Before each question, wp-agent drops what was typed and not read yet, such as a `y` typed while an earlier change ran. If the terminal's pending input can't be dropped, the call is denied with the reason.
- **Without terminals, `confirm` denies every call.** Asking needs standard input, for the answer, and standard error, for the question, to be terminals. With `--non-interactive`, or when standard input isn't a terminal, the tools are still offered and every call is denied with the reason "cannot ask for approval in a non-interactive run". When standard error isn't a terminal, the reason is "can't show the question: standard error isn't a terminal", because you would answer a question you can't see. Standard error says so once at the start. A device such as `/dev/zero` is not a terminal.
- **Nothing runs once the run has ended.** After Ctrl-C or the timeout, wp-agent finishes the turn the model was in, and every call in it that could change the site is denied, in every mode, `auto` included. No question appears then, and a yes given as the run ends still denies. A call on the last turn, after the model was told to submit its report, is denied too, with the reason "the run is ending". The time you take to answer counts towards `--timeout`.
- **The report lists every call.** In `ask`, a "Changes" section lists each call of a tool that can change the site: performed, failed or denied, with the reason, and the tool's own one-line result for one that ran. Failed means the tool ran and returned an error, so the site may have changed partway. A call whose parameters the tool refused is denied, with the reason "invalid parameters". Each parameter is cleaned and masked after it is decoded, so a JSON escape can't hide a control character or a secret. It says "No changes were made" when none ran. It comes from what the tools did, never from the model's text. In JSON it is the `actions` list: see [JSON output](json-output.md#actions).
- **The model is told to use them only when asked.** When they are offered, the system prompt says to call one only when your question asks for that change. With `confirm`, it says that you approve each call. With `auto`, it says that you allowed changes without asking for this run, so nobody confirms a call, and that it should make only the changes your question asks for. The read-only prompt is the same as when no such tool is offered.
- **`--strict-read-only` can't be combined with `confirm` or `auto`.** A run that promises not to write can't offer a tool that writes, so `ask` stops with exit code 2 (kind `usage`) before it connects. `audit` offers no such tool, so it accepts both.

## Updating a plugin

`update_plugin` (next release) is the one tool that changes the site. It runs `wp plugin update <plugin> --format=json`, as WordPress's own updater would, with the site's code loaded as `list_plugins` loads it, so it installs the update that the list offers, a commercial plugin's included.

What it can do:

- **Update one installed plugin to the version its update offers.** The model gives only the plugin's name, which must look like one (letters, digits, dots, hyphens and underscores, at most 80 characters, never starting with `-`, and nothing the sanitizer would mask, so the question shows it as it is) and be in the installed list, exactly, as an active or inactive plugin: must-use plugins and drop-ins are refused. It can't choose a version, a file or a package: `--version` is never passed.
- **Only an installable update.** A plugin that isn't installed, has no update, or has an update that is blocked, such as one that needs a newer PHP, is refused as invalid parameters, with the reason, and nothing runs. The versions must be plain version numbers, such as 5.0 and 5.7.2, because the old one goes into the command to go back. With WP-CLI older than 2.12, which can't tell a blocked update from an installable one, the question says that the update may not be installable. On a site whose code crashes when WordPress loads, it updates nothing.
- **Only what you confirmed.** The update data is read again right before the question, which names the plugin and both versions, and again right before the update. If the installed version or the update's version changed in between, nothing runs, and the model is told that "the versions changed after they were shown for approval", and that it may call the tool again, which shows the new versions first. One yes is one update.
- **To its end.** Once it starts, an update runs to its end, or to its own limit of 5 minutes, whatever happens to the run: Ctrl-C and `--timeout` don't cut it off, because a plugin cut off halfway can be missing. Its `ssh` or `docker` runs in a process group of its own, so the terminal's Ctrl-C can't cut it off, and it keeps running if wp-agent is killed, up to that limit, which the host enforces with its `timeout` utility where it has one. So does the `ssh` or `docker` of the version check after it, which is read-only and has a minute. On Windows the group keeps out Ctrl+C, but not Ctrl+Break, and this has not been tried on a Windows machine yet. Every other command stays in wp-agent's process group and stops with it. A second Ctrl-C still ends wp-agent, but not the update. The SSH connection that the update runs through is out of the terminal's reach too: its master runs in a process group of its own, and so does a ProxyCommand or ProxyJump that it starts, so neither Ctrl-C nor a closed terminal can cut the update's connection. One consequence: a ProxyCommand or ProxyJump that asks something on the terminal, such as a password for the jump host, is stopped by the system as a background process, and the connection fails after its 15-second limit. Use keys or an agent for the jump host. While an active plugin updates, WordPress shows its maintenance page.

What it checks afterwards: the installed version, with `wp plugin get <plugin> --format=json`, and the home page, at the address in the config, once before the update and once after. The result says which version is installed, and says so when it isn't the one you confirmed. The one-line result in the report reads like `akismet 5.0 → 5.7.2; home page 200`. A failed update, or a home page that answered 200 before and no longer does, is a failed call, whose reason gives the command to go back first, then the installed version and the home page, and the cause last. A connection lost while the update runs leaves its outcome unknown, since the update may have finished on the server: the call is failed, with a reason that says so and tells you to check the installed version with `wp plugin get <plugin> --field=version` before you go back, and the run ends, as it does whenever the connection is lost. What fails before the update starts, such as Ctrl-C while the plugin list is read again, ran nothing, so the call is denied. At the first Ctrl-C, standard error says that an update runs to its end, with its checks, which can take a few minutes: up to 5 minutes for the update, and a minute more for the checks. A second Ctrl-C quits without the report.

What it can't do: **no backup is made**, of the plugin's files or of the database. The question says so. To go back, the question and the result give this command, to run on the server, in the site's directory or with `--path=<path>`, the path in the config (shown only when it is plain letters, digits, dots, hyphens, underscores and slashes, so the line is safe to paste):

```sh
wp plugin install <plugin> --version=<old> --force
```

WP-CLI downloads `<old>` from WordPress.org, which keeps every version of its plugins. **For a plugin that doesn't come from WordPress.org, don't run it:** WP-CLI installs whatever WordPress.org has under the same name, which can be a different plugin, over yours. A commercial plugin's old version has to come from its vendor. An update that changes the database, as some plugins do when they first run after an update, isn't undone by installing the old files again. Take a backup first when that matters.

## What "read-only" means

Unless you let `ask` update a plugin (next release), wp-agent doesn't change content, configuration or code. There are two exceptions:

1. **Update data.** Listing plugins, themes and core updates refreshes the update data that WordPress caches in its database, as the dashboard does.
2. **Site code runs.** WP-CLI loads WordPress, and listing plugins and themes also loads the plugins and the active theme, because commercial plugins only report their updates when loaded. Every other WP-CLI call skips them (`--skip-plugins --skip-themes`). Loaded code does whatever it does on any page load, which can include writing its own options. WordPress loads as for any command-line run, with no user logged in (`--context=cli`): by default, WP-CLI 3.0 runs plugin and theme commands as an administrator, which writes a login session to the database and loads `wp-admin`. So a commercial plugin whose updater runs only in `wp-admin`, or only for a logged-in administrator, reports no update. Under `--strict-read-only`, if the WP-CLI version can't be read, wp-agent can't tell whether WP-CLI supports `--context=cli`, so it loads no WordPress at all, and the checks that need it say so.

`--strict-read-only` keeps both to a minimum: there is no update refresh, plugins and the theme aren't loaded, and the core update check is skipped, because WP-CLI can't run it without refreshing. The report says that update data may be stale and lists what wasn't evaluated. WordPress itself and its must-use plugins still load, because WP-CLI can't skip them.

The HTTP checks are ordinary page views: the home page is requested three times, and the model can request other pages of the site. They run the site's code, and that can include WP-Cron on a site where it isn't disabled. `--strict-read-only` doesn't change that.

Some things wp-agent never does: it never uses `wp eval`, never passes `--allow-root`, and reads `wp-config.php` only through `wp config list --strict` with a fixed list of harmless constants. Database credentials, keys and salts are never requested.

## What is sent to the LLM provider

With `--no-llm`, nothing is sent to anyone.

Otherwise the provider, Anthropic, receives wp-agent's own instructions and tool definitions, and:

- the site's name and URL, from your config;
- the output of the checks, after sanitizing;
- the rules' findings, and the rules that weren't evaluated, with the reasons;
- your site notes, if the site has any, and your question in `ask`;
- the sanitized output of every tool the model calls during the investigation.

Sanitizing happens in one place, before anything reaches the model, the `--verbose` log or the report. It masks secret constants and array entries, `name=value` secrets, credentials in URLs, `Authorization` and cookie headers, common API key and token formats, and email addresses. It removes control characters, and it limits sizes and says what was cut.

Sanitizing is pattern-based, so it can't catch what it doesn't recognize. If a site's logs hold something you can't send to a third party, use `--no-llm`.

## What stays on your machine

- **The config files never hold a secret.** Basic-auth passwords come from environment variables that the global file names.
- **A project file is untrusted.** `.wp-agent.yaml` in the working directory can come from a cloned repository, so it can't set `wp_path`, `error_log` or `http_auth`, can't raise a limit, can't define a site that your global config already has (so it can't redirect an audit of one of your sites), and is refused when neither you nor root owns it. When it adds the site in use or chooses the model, standard error says so before anything connects. A project site still decides which WordPress install's PHP runs on the server (its `path`, and so which log `read_error_log` reads) and where the HTTP checks go (its `url`), which is why that line shows the transport, host or container, path and URL. See [The project file](configuration.md#the-project-file).
- **ssh and docker don't get your secrets.** They run without any `ANTHROPIC_*` or `WP_AGENT_*` variable and without the variables named in `http_auth`, so a `SendEnv` in your SSH configuration can't pass them to the host.
- **Basic-auth credentials go only to the site's own host.** A redirect that leaves the site is reported, not followed.
- **`audit` and `ask` write nothing on your machine,** except a private temporary directory for the SSH connection's socket, which they remove at the end of the run. The report goes to standard output. Only `init` writes a file: the config file you point it at (or the global one), never anything on the site.

## Cost

Measured on the demo site with `claude-sonnet-5-5` at the default effort `high`, at December 2026 prices: $2 per million input tokens, $10 per million output, $2.50 per million cache writes and $0.10 per million cache reads.

| Run | Turns | Billable tokens | Read from the cache | Cost |
|---|---|---|---|---|
| The audit in the [sample report](sample-report.md) | 3 | 13,420: input 8, output 2,756, cache writes 10,656 | 17,301 | about $0.056 |
| An earlier audit at the same effort | 3 | 6,571: input 8, output 3,613, cache writes 2,950 | 25,503 | about $0.046 |
| `ask "Why is the site slow?"` | 4 | 10,317: input 10, output 1,444, cache writes 8,863 | 21,345 | about $0.039 |
| `ask` about the error log | 5 | 7,754: input 12, output 2,847, cache writes 4,895 | 29,437 | about $0.044 |

The last three ran on an earlier version of the demo site, before its planted problems were tied to real files. So on the demo, an audit costs about $0.05 and a question about $0.04. A real site has more to read, so its cost will vary.

### Limits

Three limits bound a run: `max_iterations`, `max_tokens` and `timeout`, in the config's `limits` section. `WP_AGENT_MAX_ITERATIONS` and `WP_AGENT_TIMEOUT` override `max_iterations` and `timeout`, and `--max-iterations` and `--timeout` override the variables. A project file can lower the limits but not raise them. When a limit is close, with one turn left, 90% of the tokens used or 10% of the time left, the model is told to submit its report. If a run still ends early, the report keeps every rule finding and says the investigation is incomplete, and why.

`max_tokens` counts input, output and cache writes, but not cache reads. It is checked before each call: once it is used up, or less than 1,024 tokens of it are left, no call is made. A call may write only what is left of it, and at most 32,000 tokens. A call's new input, the tool results and history written to the cache, is known only after the call, so a run can still pass `max_tokens` by that much, or by more after a declined request: see below.

### Declined requests

Safety filters can decline security-related content, and an audit full of error logs is exactly that. When a filter declines a request, another Claude model may answer it inside the same call, and it is billed at its own price. Both attempts count towards `max_tokens`, and each may write what was left of it. The second attempt reads the whole conversation as new input, so such a call can pass `max_tokens` by up to the whole conversation, not just one call's new input. If that one declines too, the investigation is marked incomplete.
