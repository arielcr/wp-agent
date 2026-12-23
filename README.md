<p><a name="banner"><img alt="wp-agent: an AI agent for WordPress sites, written in Go. A terminal shows wp-agent ask investigating why a site is slow." src="docs/assets/banner.png" width="100%"></a></p>

<div align="center">

[![CI](https://github.com/arielcr/wp-agent/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/arielcr/wp-agent/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/arielcr/wp-agent)](https://github.com/arielcr/wp-agent/releases/latest)
[![Go version](https://img.shields.io/github/go-mod/go-version/arielcr/wp-agent)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/arielcr/wp-agent.svg)](https://pkg.go.dev/github.com/arielcr/wp-agent)
[![License: MIT](https://img.shields.io/github/license/arielcr/wp-agent)](LICENSE)

  <p>
    <a href="#installation">Install</a> ·
    <a href="#quick-start">Quick start</a> ·
    <a href="#usage">Usage</a> ·
    <a href="#how-it-works">How it works</a> ·
    <a href="#safety">Safety</a>
  </p>
</div>

wp-agent connects to your site over SSH and works with WP-CLI. Run a full audit, or ask it a question in plain English. Deterministic rules find the problems and decide their severity, then Claude investigates the causes with read-only tools.

```sh
wp-agent audit --site staging
wp-agent ask --site staging "Why is the site slow?"
```

![wp-agent audit --no-llm against the demo site: eight checks, then a report of twelve findings](docs/demo.gif)

<sub>`wp-agent audit --no-llm` against the [demo site](#quick-start), with no API key. Recorded with [VHS](https://github.com/charmbracelet/vhs) from [`docs/demo.tape`](docs/demo.tape).</sub>

## Why wp-agent

- **Findings you can rely on.** 21 rules, plain Go functions over the facts that the checks gather, decide every finding, its severity and the exit code. Two runs on an unchanged site give the same result, so `--no-llm` suits cron and CI.
- **An investigation, not a summary.** Claude gets the findings and read-only tools, and follows them up: is a missing function defined anywhere, does any installed code still use the biggest autoloaded options? Everything it writes is labeled as its own, and it never changes a severity or the exit code.
- **Safe by default.** The model calls fixed tools with validated parameters, and no tool runs a command it wrote. The HTTP host always comes from your config. Everything is read-only, with two documented exceptions that `--strict-read-only` keeps to a minimum, and tool output is sanitized before the model sees it.
- **Honest about gaps.** A rule that lacks its facts is reported as not evaluated, with the reason. Nothing is skipped silently.
- **Nothing to install on the server.** wp-agent uses your `ssh` and `~/.ssh/config`, and the WP-CLI already on the server. A local container works through `docker exec`.

## Installation

With Go 1.26 or later:

```sh
go install github.com/arielcr/wp-agent/cmd/wp-agent@latest
wp-agent version
```

With Homebrew:

```sh
brew install arielcr/tap/wp-agent
```

Or download the archive for your system from the [releases page](https://github.com/arielcr/wp-agent/releases), check it against `checksums.txt` and unpack it. The archives are named like `wp-agent_0.3.0_linux_amd64.tar.gz`, or `.zip` on Windows. The name has no `v`, while the tag and `wp-agent version` keep it (`v0.3.0`). Each archive holds the binary, `LICENSE`, `README.md` and `CHANGELOG.md`. The binary isn't signed. With the same GoReleaser and Go versions, the archives rebuild byte for byte from the tagged commit, and `go version -m wp-agent` shows the Go version a binary was built with. This checks and unpacks the Linux archive of version 0.3.0:

```sh
sha256sum --ignore-missing -c checksums.txt
tar -xzf wp-agent_0.3.0_linux_amd64.tar.gz
./wp-agent version
```

On macOS, `shasum -a 256 -c` has no `--ignore-missing`, so pick the line of your archive:

```sh
grep darwin_arm64 checksums.txt | shasum -a 256 -c
tar -xzf wp-agent_0.3.0_darwin_arm64.tar.gz
xattr -dr com.apple.quarantine wp-agent
```

The `xattr` line is needed because the binary is unsigned, and macOS blocks one that you downloaded by hand. The command also succeeds when the file isn't quarantined. Homebrew does it for you.

To audit a site, you also need:

- the system `ssh` client, OpenSSH 7.6 or later, or Docker for a site in a local container;
- WP-CLI on the server. Versions 2.10, 2.12 and 3.0 are tested. Before 2.12, the blocked-update rule isn't evaluated, and the report says why;
- an account on the server whose login shell is POSIX-compatible, such as sh, bash or zsh (not fish or csh);
- Claude API credentials for the investigation and for `ask`. `audit --no-llm` needs none.

## Quick start

The demo is a WordPress site in Docker with realistic problems planted in it: a plugin with a missing file, a public debug log, a blocked update, two page-cache plugins and a removed plugin's leftovers. Everything in it is fictional, and it needs no API key. You need Git, Go, `make` and Docker with Compose.

```sh
git clone https://github.com/arielcr/wp-agent
cd wp-agent
chmod go-w config.example.yaml
make demo-up
make build
bin/wp-agent audit --no-llm --site demo --config config.example.yaml
```

- `chmod` is there because wp-agent refuses a config file that others can write to, and with some umask settings a clone creates the file that way.
- `make demo-up` starts WordPress, MariaDB and WP-CLI, listening on `127.0.0.1:8080` only, then plants the problems. The first run takes a minute or two.
- The audit takes a few seconds and exits with code 1, because the demo has a critical finding. That is expected: see [Exit codes](#exit-codes).

The images and the cache plugins are pinned, so you should see the same kinds of findings as in the recording. Update data comes live from wordpress.org, so the versions that updates offer can differ. Then try `--strict-read-only`, `--verbose` or `--fail-on none`, and remove the demo with `make demo-down`.

To set up your own site, run `wp-agent init`. It asks for the site's name, how to reach it (SSH or docker), the WordPress path on the server and the site's URL. It tests the connection with one read-only command, writes the global config file and tells you what to run next. It never asks for a password, key or token. See [`init`](#init).

## Usage

`--site` can be left out when the config has only one site. Progress goes to standard error, and only the report goes to standard output. For scripts and CI, `--output json` writes the report as JSON: see [JSON output](docs/json-output.md).

### `init`

`wp-agent init` sets up your first site, or adds another, by asking five questions: the site's name, the transport (`ssh` or `docker`), the SSH host (an alias from `~/.ssh/config`, or `user@host`) or the container name, the WordPress path on the server and the site's URL.

```text
$ wp-agent init
Site name: staging
Transport, "ssh" or "docker" [ssh]: ssh
SSH host, an alias from ~/.ssh/config or user@host: example-staging
WordPress path on the server, such as /var/www/html: /var/www/html
Site URL, such as https://example.com: https://staging.example.com
Testing the connection to example-staging...
Connected. WordPress 6.8.1 is at /var/www/html.

Saved site "staging" to ~/.config/wp-agent/config.yaml.
```

- Each answer is checked with the same rules the config loader uses, and asked again with the reason when it is wrong. `init` also runs the loader's checks on the file it would write right after you name the site, before the other questions, and checks the result with the same loader.
- The connection test runs `wp core version` and nothing else. If it fails, `init` shows the error and asks whether to save anyway; the default is no.
- An existing file keeps its comments and order: the new site is added under `sites:`. If the name exists, `init` asks before replacing it, and only `y` or `yes` counts as a yes.
- A new file is created with mode 0600, and a new directory with 0700. The file is written atomically, then loaded again: if wp-agent would refuse it, the original comes back.
- The connection test runs `wp core version`, which doesn't load WordPress, so a broken database or `wp-config.php` still passes it, and the first audit will show the problem. `init` doesn't lock the file, so an edit made by hand while it runs can be lost.
- It never calls a model, and never asks for or stores a secret. `wp_path`, `error_log`, `notes` and `http_auth` are not asked: the last message says how to add them.
- It needs a terminal. With `--non-interactive`, or when standard input isn't a terminal, it exits with code 2 and names the file to edit instead.
- `--config file` writes that file instead of the global one. With `--output json`, a failure is a JSON error document on standard output.

### `audit`

```
wp-agent audit [flags]
```

Connects to a site, runs eight read-only checks and applies the rules. Then Claude investigates the findings with read-only tools, unless `--no-llm` is given.

| Example | What it does |
|---|---|
| `wp-agent audit --site staging` | The checks, then the investigation |
| `wp-agent audit --site staging --no-llm` | The checks only, without a model or an API key |
| `wp-agent audit --site staging --no-llm --fail-on warning` | For CI: exit code 1 on any warning or critical finding |
| `wp-agent audit --site staging --no-llm --output json` | The checks as JSON, for scripts: `... \| jq '.findings[].title'` |
| `wp-agent audit --site staging --strict-read-only` | No update refresh, and plugins and the theme aren't loaded |

Without `--no-llm`, the model investigates after the checks. In this real run on the demo, the progress shows its tool calls, two rounds of them before it submitted its report:

```
Investigating
  → find_in_code("acme_forms_render_field")  1 match
  → list_autoloaded_options(limit=10)  148 options, 2.5 MB
  → find_in_code("acme_cache_")      no matches in installed code
  → find_in_code("woocommerce")      9 matches
  → read_error_log("acme-forms")     26 entries in 3 groups, last fatal 2026-12-20
  → list_autoloaded_options(prefix="acme_cache_", limit=3)  19 options, 1.9 MB
  → find_in_code("acme_cache")       no matches in installed code
  → find_in_code("WP_CACHE")         37 matches
  → submit_report(summary="The most urgent problem is a fa…", …)  12 explanations, 2 observations
```

In the report, each finding gets the model's cause and advice, labeled as the model's. This is one of the twelve:

```
WARNING   Autoloaded options are 2.5 MB                        [rule: autoload-size]
          WordPress loads autoloaded options on every request. They add up to 2.5 MB, over the 800
          kB that Site Health warns about. The largest: acme_cache_01 (100 kB), acme_cache_02 (100
          kB), acme_cache_03 (100 kB).
          Next: Find which plugin owns the largest options (the name usually starts with its prefix)
          and clean them up or set them not to autoload. Back up the database first.
          Cause, per the model: list_autoloaded_options shows 19 autoloaded options with the prefix
                                acme_cache_, 1.9 MB in total. Each of the largest is 100 kB. That is
                                most of the 2.5 MB. find_in_code finds no use of acme_cache in any
                                installed plugin, theme or mu-plugin, so the owner is unknown. They
                                are probably leftovers from a removed plugin or custom code. This is
                                an inference.
          Advice, per the model: After a database backup, confirm the owner. If nothing uses them,
                                 delete them, or set autoload to no.
```

The report ends with the model's summary, its observations and how the investigation went: "Complete. claude-sonnet-5-5 took 3 turns and 13,420 tokens, plus 17,301 read from the cache." The whole run is in [docs/sample-report.md](docs/sample-report.md).

### `ask`

```
wp-agent ask [flags] question
```

Claude answers a question about the site by calling the read-only tools it chooses. The rules judge what those tools read, so the findings that come up keep the severity the rules gave them. The report has the answer first, then the findings, then the rules that no call gave facts for, grouped by the tool that would. A question is up to 4,000 characters. With `--approval confirm` or `auto`, the model can also update a plugin, as [Safety](#safety) describes.

| Example | What it does |
|---|---|
| `wp-agent ask --site staging "Why is the site slow?"` | Answers from what the tools read |
| `wp-agent ask --site staging "What do the errors in the error log mean, and which should I fix first?"` | The model picks its tools, such as the error log and a code search |
| `wp-agent ask --site staging --approval confirm "Update akismet."` | The model may call `update_plugin`, and you confirm each update on the terminal |

![wp-agent ask "Why is the site slow?" against the demo site: nine tool calls appear one by one, then the answer, which traces 2.5 MB of autoloaded options to 1.9 MB of acme_cache_ options that no installed code uses](docs/ask.gif)

<sub>`wp-agent ask` against the [demo site](#quick-start): one real run of the default model. Recorded with [VHS](https://github.com/charmbracelet/vhs) from [`docs/ask.tape`](docs/ask.tape).</sub>

With `--approval confirm`, each update waits for your answer on the terminal. These lines come from two real runs against the demo site. In the first, the answer was `y`:

```
wp-agent asks before a tool changes the site. This call hasn't run yet.
  Site        demo (docker wp-agent-demo-cli, /var/www/html, http://localhost:8080)
  Tool        update_plugin
  Action      Update the plugin akismet from 5.0 to 5.7.2. No backup is made. To go back, run this on the server, in the site's directory or with --path=/var/www/html: wp plugin install akismet --version=5.0 --force. For a plugin that doesn't come from WordPress.org, don't run it: it can install a different plugin that WordPress.org has under the same name.
  Parameters  plugin: akismet
Run it? Only y or yes runs it [y/N]: y
  → update_plugin("akismet")         akismet 5.0 → 5.7.2; home page 200
```

In the second, the answer was an empty line, which denies:

```
Run it? Only y or yes runs it [y/N]: 
  ✗ update_plugin("akismet")         this action was not run: the user declined it
```

Each report lists what came of every call under "Changes". From the two reports, with the restore lines cut:

```
Changes
  PERFORMED  update_plugin {"plugin":"akismet"}
             Update the plugin akismet from 5.0 to 5.7.2.
             …
             Result: akismet 5.0 → 5.7.2; home page 200
```

```
Changes
  No changes were made.
  DENIED     update_plugin {"plugin":"akismet"}
             Update the plugin akismet from 5.0 to 5.7.2.
             …
             Reason: the user declined it
```

![wp-agent ask --approval confirm "Update akismet to its latest version." against the demo site: the question shows the site, the plugin, both versions and that no backup is made; the answer is y, the update reports akismet 5.0 to 5.7.2 and home page 200, and the report lists it under Changes as performed](docs/approval.gif)

<sub>The same flow, recorded: one real run that really updates the demo's akismet. `make approval-gif` records it from [`docs/approval.tape`](docs/approval.tape) and restores the demo afterwards.</sub>

### Flags

`audit` and `ask` share these flags.

| Flag | Description |
|---|---|
| `--approval mode` | what the model may do with tools that change the site: `read-only` (default) offers none, `confirm` asks you before each call, `auto` runs them without asking. Only this flag sets it, never a config file or an environment variable. `audit` accepts it and never offers such a tool. See [Safety](#safety) |
| `--config string` | configuration file, read instead of ~/.config/wp-agent/config.yaml and ./.wp-agent.yaml |
| `-h, --help` | help for audit or ask |
| `--max-iterations int` | most model turns, at least 2 (default: WP_AGENT_MAX_ITERATIONS, then limits.max_iterations in the configuration) |
| `--model string` | Claude model that investigates or answers (default: WP_AGENT_MODEL, then model.name in the configuration) |
| `--non-interactive` | never ask anything, whatever standard input is (this flag is global, and every command accepts it) |
| `--output format` | report format on standard output: `text` (default), or `json` for scripts and CI. See [JSON output](docs/json-output.md). Progress always goes to standard error as text |
| `--site string` | site to audit or ask about (default: WP_AGENT_SITE); not needed when the configuration has only one |
| `--strict-read-only` | don't refresh update data and don't load plugins or the theme |
| `--timeout duration` | time limit, counted from when the connection is open, including the time you take to answer a confirmation, such as 90s or 10m (default: WP_AGENT_TIMEOUT, then limits.timeout in the configuration) |
| `--verbose` | log what happens to standard error |

Only `audit` uses these two:

- `--no-llm`: only run the checks, without a model or an API key.
- `--fail-on severity`: lowest severity that makes the exit code 1: info, warning, critical or none (default critical). `ask` accepts and ignores it, so a command line can be shared with `audit`: the exit code of `ask` depends only on whether there is an answer.

### Other commands

- `wp-agent version` prints the version.
- `wp-agent init` sets up a site: see [`init`](#init).
- `wp-agent completion bash|zsh|fish|powershell` prints a shell completion script.

### Scheduled audits

`audit --no-llm` needs no API key and gives the same result for an unchanged site, so it suits a nightly job. With the default `--fail-on critical`, exit code 1 means at least one critical finding: that is the one to alert on. Use `--fail-on warning` to alert on warnings too, or `--fail-on none` to never alert on findings. Codes 2 and 3 mean the audit itself didn't run or didn't complete: see [Exit codes](#exit-codes).

A crontab line, with a full path because cron's `PATH` is short:

```crontab
0 3 * * * /usr/local/bin/nightly-audit.sh
```

And a wrapper, `nightly-audit.sh`, that needs `jq` and a `mail` command. It mails every finding, info and warning included, whenever the exit code is 1:

```sh
#!/bin/sh
# Audit a site every night and send mail when something needs attention.
# cron's PATH is short. It must cover both wp-agent and jq. `go install` puts wp-agent in
# $HOME/go/bin, or in $(go env GOPATH)/bin when GOPATH is set, and Homebrew's jq is in
# /opt/homebrew/bin on Apple silicon.
PATH=$HOME/go/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin
site=staging
to=ops@example.com
report=$(mktemp) || exit 1
trap 'rm -f "$report"' EXIT

wp-agent audit --site "$site" --no-llm --output json --fail-on critical >"$report" 2>/dev/null
code=$?

case $code in
0) ;;
1) if list=$(jq -r '.findings[] | "\(.severity | ascii_upcase)  \(.title)"' "$report"); then
     printf '%s\n' "$list" | mail -s "wp-agent: findings on $site" "$to"
   else
     mail -s "wp-agent: findings on $site, but the report could not be read" "$to" <"$report"
   fi ;;
*) mail -s "wp-agent: the audit of $site did not complete (exit $code)" "$to" <"$report" ;;
esac
exit "$code"
```

Standard output holds the JSON report, or, for a run that ends without one, an error document with the same exit code: see [JSON output](docs/json-output.md). wp-agent never prompts, because it uses `ssh` in batch mode, so from cron the SSH key must work without a prompt: an unencrypted key made for this job, or an agent that cron can reach.

## Configuration

wp-agent reads the global file, `~/.config/wp-agent/config.yaml` (`$XDG_CONFIG_HOME/wp-agent/config.yaml` when `XDG_CONFIG_HOME` is set), and a project file, `.wp-agent.yaml` in the directory you run it from, when there is one. `--config` names a file that replaces both. The files hold no secrets, and wp-agent refuses one that its group or others can write to, or, unless you named it with `--config`, that neither you nor root owns. A site reached over SSH needs four keys:

```yaml
sites:
  staging:
    url: https://staging.example.com
    transport: ssh
    ssh:
      host: example-staging   # an alias from ~/.ssh/config, or user@host
    path: /var/www/html       # the WordPress directory on the server
```

| Key | Meaning |
|---|---|
| `model.name`, `model.effort` | The Claude model (default `claude-sonnet-5-5`) and its effort: `low`, `medium`, `high` (default), `xhigh` or `max` |
| `limits.max_iterations`, `max_tokens`, `timeout` | Bounds for one run: 20 model turns, 200,000 tokens and 10 minutes by default |
| `sites.<name>.url`, `transport`, `path` | The site's address, `ssh` (with `ssh.host`) or `docker` (with `docker.container`), and the WordPress directory |
| `sites.<name>.notes` | Optional: a file of context for the model, inside the directory of the file that names it, up to 16 KB |
| `sites.<name>.wp_path`, `error_log` | Optional, global file only: where WP-CLI is installed, and the PHP error log |
| `sites.<name>.http_auth` | Optional, global file only: the names of two environment variables that hold the basic-auth user and password |

[`config.example.yaml`](config.example.yaml) is commented line by line and includes the demo site.

Flags come first, then the environment variables `WP_AGENT_MODEL`, `WP_AGENT_EFFORT`, `WP_AGENT_SITE`, `WP_AGENT_MAX_ITERATIONS` and `WP_AGENT_TIMEOUT`, then the project file, then the global file, then the defaults. Sites merge by name. wp-agent looks for `.wp-agent.yaml` in the working directory only, never in its parents.

The project file can come from a cloned repository, so wp-agent treats it as untrusted:

- It can't set `wp_path`, `error_log` or `http_auth`. Those stay in the global file.
- It can add sites but not replace yours: defining a site that the global file already has is an error, so a cloned repository can't send an audit of one of your sites elsewhere.
- It can lower the `limits` but not raise them above the global file's values, or the defaults. Flags and environment variables can.
- When it adds the site in use, or names the model of a run that uses one, standard error says so before anything connects: `Using site review (ssh deploy@example.com, /var/www/html, https://example.com) and model claude-sonnet-5-5 from ./.wp-agent.yaml`. The parentheses hold where the audit goes: the transport and the host or container, the WordPress path and the URL.

For the investigation and `ask`, set `ANTHROPIC_API_KEY`, or sign in with `ant auth login`. Without credentials, both stop with exit code 2 before they connect, and `audit` suggests `--no-llm`.

The full reference, with the project file and the SSH details, is in [docs/configuration.md](docs/configuration.md).

## How it works

```mermaid
flowchart TD
    site[("WordPress site")]
    baseline["Baseline<br/>8 checks in a fixed order, no model"]
    tools["Tools<br/>fixed commands, validated parameters"]
    recorder["Recorder and sanitizer<br/>masks secrets, keeps typed facts"]
    rules["Rules<br/>21 plain Go functions"]
    findings["Findings<br/>severity and exit code are final"]
    loop["Agent loop<br/>Claude picks the next tool"]
    submit["submit_report<br/>causes, advice, observations"]
    report["Report<br/>on standard output"]

    baseline --> tools
    loop -->|tool call| tools
    tools <-->|"WP-CLI over ssh or docker exec, HTTP GET"| site
    tools --> recorder
    recorder -->|facts| rules
    rules --> findings
    recorder -->|sanitized output| loop
    findings -->|"unless --no-llm"| loop
    loop --> submit
    findings --> report
    submit -->|"explanations by finding ID"| report
```

1. **Baseline.** Eight checks run in the same order every time: `site_info`, `check_core_updates`, `list_plugins`, `list_themes`, `db_overview`, `list_cron_events`, `read_error_log` and `http_check`. No model is involved.
2. **Recorder and sanitizer.** Every tool call goes through one wrapper. It sanitizes the output before the model, the logs or the report see it, and keeps the typed facts for the rules. A tool that fails or panics becomes a failed call, never a crash.
3. **Rules.** 21 rules turn the facts into findings. A rule whose facts are missing is listed as not evaluated, with the reason. **Findings, severities and the exit code are final here.**
4. **Agent loop.** The model reads the findings and the checks' output, then calls tools one at a time: any baseline tool, `read_error_log` and `http_check` with parameters that narrow them, plus `list_autoloaded_options` and `find_in_code`. In `ask` with `--approval confirm` or `auto`, it can also call `update_plugin`, the one tool that changes the site. The loop runs until the model calls `submit_report`, or a limit on turns, tokens or time is reached. Near a limit, the model is told to submit.
5. **`submit_report`.** The model's report has a summary, an explanation for each finding ID, and observations with their evidence. It has no severity field, and an unknown finding ID is returned to the model as an error to correct.
6. **Report.** The rules' findings come first. The model's text is added under each one and in sections of its own, each labeled as the model's, with the investigation's status and token usage.

`ask` uses the same parts without the baseline: the rules run after each tool call, and new findings are added to that call's result. More in [docs/how-it-works.md](docs/how-it-works.md).

## Safety

**Read-only.** Unless you let `ask` update a plugin, as described below, wp-agent doesn't change content, configuration or code, with two exceptions:

1. Listing plugins, themes and core updates refreshes the update data that WordPress caches in its database, as the dashboard does.
2. WP-CLI loads WordPress, and listing plugins and themes also loads the plugins and the active theme. That code does whatever it does on any page load, which can include writing its own options.

`--strict-read-only` keeps both to a minimum: no update refresh, no plugins or theme loaded, and no core update check, because WP-CLI can't run it without a refresh. The report says what that left out. WordPress and its must-use plugins still load, and the HTTP checks are ordinary page views.

**Changes need your approval.** One tool changes the site: `update_plugin`, which updates one plugin to the version its update offers. Only `ask` offers it, and only with `--approval confirm`, which asks on the terminal before each call and shows the site, the tool, what the call would do and its parameters, or `--approval auto`, which runs it without asking. The question names the plugin and both versions, and says that no backup is made and how to go back: `wp plugin install <plugin> --version=<old> --force`, run on the server in the site's directory or with `--path`. That command takes the old version from WordPress.org, so for a plugin from anywhere else it can install a different plugin that has the same name there: don't run it then. The update data is read again right before the question, and the update runs only if the versions are still the ones you confirmed. Once it starts, an update runs to its end, or to its own limit of 5 minutes, even after Ctrl-C or the timeout, and standard error says so at the first Ctrl-C. Afterwards the tool reads the installed version and requests the home page. `--strict-read-only` can't be combined with `confirm` or `auto`. Only `y` or `yes` confirms, and only when typed after the question. Unless standard input and standard error are both terminals, `confirm` denies every call. `auto` says once at the start that changes will run without asking, and is refused for a site that `./.wp-agent.yaml` adds, which needs `confirm`. Only the flag sets the mode: `approval:` in a config file and `WP_AGENT_APPROVAL` are errors. `audit` never offers these tools. After Ctrl-C or the timeout, and on the last turn, every such call is denied, even one you said yes to as the run ended. The report lists every call and what came of it, under "Changes".

**What is sent to the LLM provider.** With `--no-llm`, nothing is sent to anyone. Otherwise Anthropic receives the site's name and URL, the sanitized output of the checks and of every tool the model calls, the findings, your site notes and your question. Secrets, tokens and email addresses are masked first, `find_in_code` returns file names and line numbers but never code, and `list_autoloaded_options` returns names and sizes but never values. Sanitizing is pattern-based: if a site's logs hold something that can't go to a third party, use `--no-llm`.

**Cost.** On the demo site, with `claude-sonnet-5-5` at effort `high` and December 2026 prices, an audit cost about $0.05 and a question about $0.04. The sample run above used 13,420 billable tokens plus 17,301 read from the cache: about $0.056. A real site has more to read, so its cost will vary. The `limits` in the config bound every run.

The details, including how the token limit is counted and what a declined request costs, are in [docs/safety.md](docs/safety.md).

## Exit codes

| Code | `audit` | `ask` |
|---|---|---|
| 0 | No finding at or above `--fail-on` | The model answered, whatever the findings |
| 1 | At least one finding at or above `--fail-on` (default `critical`) | Not used |
| 2 | Usage or configuration error, such as no Claude credentials without `--no-llm` | Usage or configuration error |
| 3 | Not complete: no connection, or a check failed and nothing reached `--fail-on` | No answer: no connection, or the model ended without one |

Only the rules' findings count. A failed or incomplete investigation never changes the exit code of `audit`, and `ask` ignores `--fail-on`. `--output json` doesn't change the codes. When a run ends without a report, standard output holds a JSON error document with the same code: see [JSON output](docs/json-output.md#error-document).

## Known limitations

- **Windows is untested.** Windows OpenSSH has no connection sharing, so wp-agent opens one connection per command there. That path is covered only by tests that pretend to be Windows. It has never run on a real Windows machine.
- **OpenSSH 7.x is untested.** wp-agent is written for OpenSSH 7.6 or later and has been tried only with newer versions. It doesn't check the version: it only adds a hint when ssh refuses an option.
- **The model's text can contain mistakes.** It can mistype a name, such as a function or an option it searched for, or take an inference further than its evidence goes. That is why everything the model writes is labeled as the model's, and why it never affects a finding's severity or the exit code: only the rules decide those.
- **Only `claude-sonnet-5-5` has been run.** It made the sample above. Every real run so far was an audit or a question about the demo site. `--model`, `WP_AGENT_MODEL` and `model.name` accept other model IDs, but those are untested. Whatever the model, the adapter always asks for server-side fallbacks and checks the tool schemas against Claude 5.5's limits for strict tool use.
- **On a multisite network, only the main site is audited.** The report says so.
- **Some commercial plugin updates can be missed.** WP-CLI loads WordPress as a command-line run with no user logged in, so a plugin whose updater runs only in wp-admin, or only for a logged-in administrator, reports no update.
- **`update_plugin` has run only on the demo site.** Its tests update the demo's akismet over `docker exec` and over SSH, through a ProxyCommand too, and put the demo back byte for byte. It has never run on a real site, and it hasn't been tried on Windows.
- **On a multisite network, `update_plugin` updates the plugin for every site of the network.** WordPress keeps one copy of a plugin's files for the whole network, and the question doesn't say so.

## Roadmap

None of this exists yet. Planned next:

- **macOS code signing and notarization** of the release binaries.

Later, outside the current design: an MCP server mode, Gemini and OpenAI adapters, multisite networks, file integrity checks, and moving the default model to `claude-sonnet-5-6`. Until then the default stays `claude-sonnet-5-5`.

## Contributing

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) covers the make targets, the demo site, the test tiers and the project's conventions. Two guides walk through a change step by step: [Adding a tool](docs/adding-a-tool.md) and [Adding a rule](docs/adding-a-rule.md). Neither needs a change in the agent loop. The design in [docs/specs](docs/specs/2026-12-21-wp-agent-design.md) is the source of truth for how wp-agent behaves.

## License

[MIT](LICENSE)
