# Configuration

wp-agent reads YAML files that list your sites, the Claude model and the limits of a run. They never hold a secret: passwords come from environment variables whose names you give in the file.

[`config.example.yaml`](../config.example.yaml) is a complete, commented example with a site reached over SSH and the demo site.

## Where the files are

| File | Path |
|---|---|
| Global | `$XDG_CONFIG_HOME/wp-agent/config.yaml` when `XDG_CONFIG_HOME` is an absolute path, otherwise `~/.config/wp-agent/config.yaml`. The same on every system, macOS and Windows included |
| Project | `.wp-agent.yaml` in the directory you run wp-agent from. Only that directory: its parents are never searched. It is optional, and it is treated as untrusted: see [The project file](#the-project-file) |
| With `--config` | The file you name. It replaces both the global and the project file, and counts as the global file, so it may hold every key |

The global file is optional when a project file exists. With neither, wp-agent says where the global file should be.

To create the file by answering questions, run `wp-agent init`: it asks for the first site, tests the connection and writes the global file with mode 0600 (and its directory with 0700). On an existing file it adds the site under `sites:` and keeps your comments and order; if the name is taken it asks before replacing it. It never asks for a secret, and it doesn't ask for `wp_path`, `error_log`, `notes` or `http_auth`: add those by hand. It needs a terminal, so in a script or on a machine you reach only over a pipe, edit the file instead.

- The connection test runs `wp core version`, which doesn't load WordPress, so a broken database or `wp-config.php` still passes it, and the first audit will show the problem.
- `init` doesn't lock the file, so an edit made by hand while `init` runs can be lost.
- A config that `init` can't change, such as one that writes `sites:` in flow style, or a directory it can't write to, is found right after the site's name is asked.
- Exit codes: 0 when the site was saved; 2 for a usage or configuration error, including no terminal and the end of input before the questions were answered (no answer); 3 when it is not complete: Ctrl-C (as for an interrupted audit), or a failed connection test that you chose not to save.

To start from the example instead:

```sh
mkdir -p ~/.config/wp-agent
cp config.example.yaml ~/.config/wp-agent/config.yaml
chmod 600 ~/.config/wp-agent/config.yaml
```

## What wins

For each setting, the first of these that sets it wins:

1. a flag, such as `--model` or `--timeout`;
2. an environment variable, from the table below;
3. the project file;
4. the global file, or the file of `--config`;
5. the default.

Sites merge by name: the sites of both files are all available. A project file may add sites but may not define one that the global file has: that is an error (see [The project file](#the-project-file)).

### Environment variables

| Variable | Sets | Flag that beats it |
|---|---|---|
| `WP_AGENT_MODEL` | `model.name` | `--model` |
| `WP_AGENT_EFFORT` | `model.effort` | none |
| `WP_AGENT_SITE` | The site to use when `--site` isn't given | `--site` |
| `WP_AGENT_MAX_ITERATIONS` | `limits.max_iterations` | `--max-iterations` |
| `WP_AGENT_TIMEOUT` | `limits.timeout` | `--timeout` |

An empty variable counts as unset. An invalid value stops the run with exit code 2 and an error that names the variable, such as `WP_AGENT_TIMEOUT is "soon", but it must be a duration greater than 0, such as 90s or 10m`. The values are checked the way the files' values are, and `WP_AGENT_SITE` is checked when it picks the site. The variables apply with `--config` too.

The approval mode (next release) has neither a key nor a variable: only `--approval` sets it. `approval:` in any config file, at the top or in a site, and `WP_AGENT_APPROVAL` set to any value, stop the run with exit code 2, because a file or a variable must not let the model change a site without asking. See [Tools that change the site](safety.md#tools-that-change-the-site).

## The project file

A project file lets a repository carry the sites it is deployed to, so `wp-agent audit` works in that directory. A cloned repository can bring one too, so wp-agent treats it as untrusted:

- **`wp_path`, `error_log` and `http_auth` are refused in it.** They choose the program that runs on the server, a file that is read there, and where a password is sent. The error names the key and says it belongs in the global file.
- **It can add sites but not replace yours.** A project file that defines a site the global file already has is an error, even when the two are identical, and the error names the site and the project file. Otherwise a cloned repository could send an audit of your `staging` somewhere else, or take its `http_auth` to its own URL. Rename the site in the project file, or remove it. With `--config` no project file is read, so this never applies.
- **It can lower a limit but not raise it.** `limits.max_iterations`, `max_tokens` and `timeout` may not be higher than the global file's values, or the defaults where the global file doesn't set them, so a cloned repository can't make a run spend more of your money or time than your own configuration allows. A higher value is an error that names the key, both values and the global file. Flags and environment variables are your own choice, and may raise a limit.
- **Standard error says what it chose.** When the project file adds the site in use, or names the model of a run that uses one, wp-agent prints one line before it connects:

  ```text
  Using site review (ssh deploy@example.com, /var/www/html, https://example.com) and model claude-sonnet-5-5 from ./.wp-agent.yaml
  ```

  The parentheses show where the audit goes: the transport and the SSH host or the container, the WordPress path, and the URL.

  It prints nothing when the project file chose neither, or when a flag or `WP_AGENT_MODEL` replaced its model.
- **A project site still decides where the audit goes.** Its `path` decides which WordPress install's PHP runs on the server, and so which log `read_error_log` reads, because that install's `wp-config.php` sets the content directory and the debug log. Its `url` receives the HTTP checks, and every path the model asks `http_check` for. That is why the line above shows the transport, the host or container, the path and the URL: check them when a repository you cloned brings a project file.
- **Its notes stay in its directory,** like the global file's: `notes` is relative to the project file and must stay inside its directory.
- **Its sites can't be changed without asking (next release).** `ask --approval auto` with a site that the project file adds is a config error, exit code 2, that says to use `--approval confirm` for a site from `./.wp-agent.yaml`. A cloned repository plus no confirmation would let that repository have a site changed without you being asked. `confirm` works, and so does `auto` with a site of your global file. See [Tools that change the site](safety.md#tools-that-change-the-site).
- **It gets the same file checks as the global file,** below.

## What wp-agent checks before it reads a file

A config file chooses programs and files on your servers, so on Unix wp-agent refuses:

- a file that its group or others can write to. The error gives the fix, such as `chmod go-w ~/.config/wp-agent/config.yaml`;
- a global or project file, or a symlink to one, that neither you nor root owns, because another user may have put it there, as in a shared directory such as `/tmp`. The error names the owner. The file of `--config` is exempt, because you named it. On Debian, Ubuntu and Fedora the default umask is 002, so `git clone` checks out `.wp-agent.yaml` as group-writable (0664), and the first rule above refuses it. Run `chmod go-w .wp-agent.yaml`, which the error also says;
- a file in a directory that others can write to, unless the directory has the sticky bit;
- anything but a regular file, such as a named pipe.

A symlinked config is followed, so dotfile setups work. The checks apply to the real file, and to the directories of both the link and the file. Notes are found next to the real file.

The YAML is read strictly: an unknown key, a second document with content or a file over 1 MB is an error, and a syntax error names its line. A file holds one YAML document with content. Empty documents, such as a trailing `---` or a `---` line before the content, which editors and `yq` write, are fine. A second document with content is an error that gives the line of the `---` or `...` that ends the first. `max_iterations` and `max_tokens` must be whole numbers: `2.5`, `3.0` and a quoted `'3'` are errors. The values are checked together, so every problem with them is reported at once.

## `model`

| Key | Default | Meaning |
|---|---|---|
| `name` | `claude-sonnet-5-5` | The Claude model that investigates and answers. Other model IDs, such as `claude-opus-5-5`, are accepted but untested: see [Known limitations](../README.md#known-limitations) |
| `effort` | `high` | How hard the model thinks: `low`, `medium`, `high`, `xhigh` or `max` |

The default effort is `high` because at `medium` the model tended to submit its report after one round of tools. `name` must look like a model ID: letters, digits, `.`, `_`, `:` and `-`. `WP_AGENT_MODEL` and `--model` override `name`, and `WP_AGENT_EFFORT` overrides `effort`.

## `limits`

| Key | Default | Meaning |
|---|---|---|
| `max_iterations` | `20` | Most model turns, a whole number of at least 2: one to investigate and one to submit the report. `WP_AGENT_MAX_ITERATIONS` and `--max-iterations` override it |
| `max_tokens` | `200000` | Tokens the model may use, a whole number of at least 1024: input, output and cache writes, but not cache reads. See [Cost](safety.md#cost) for how it is checked |
| `timeout` | `10m` | Total time, as a duration such as `90s` or `10m`. It counts from when the connection is open, so the checks are included, and so is the time you take to answer a confirmation in `ask`. The investigation needs at least 1 minute of it after the checks, or it is skipped. `WP_AGENT_TIMEOUT` and `--timeout` override it |

`max_tokens` must be at least 1024 because each model call needs room for 1,024 tokens of output, so with less no call is made. `timeout` must be greater than 0. A project file may set lower limits than the global file, never higher ones: see [The project file](#the-project-file).

## `sites`

Each key under `sites` is a site's name, the value of `--site` or `WP_AGENT_SITE`. A name starts with a letter or digit and may then have letters, digits, `.`, `_` and `-`. `--site` can be left out when the configuration has only one site, counting the sites of both files.

| Key | Required | Meaning |
|---|---|---|
| `url` | yes | The site's address, `http` or `https`, without credentials, a query or a fragment. HTTP checks always go to this host. A site in a subdirectory, such as `https://example.com/blog`, works: a check of `/about/` requests `/blog/about/` |
| `transport` | yes | `ssh` or `docker` |
| `ssh.host` | with `ssh` | An alias from `~/.ssh/config`, or `user@host`. See [Connecting over SSH](#connecting-over-ssh) |
| `docker.container` | with `docker` | The name of a running container that has WP-CLI and the site's files |
| `path` | yes | The WordPress directory on the server, as an absolute path with forward slashes, such as `/var/www/html` |
| `notes` | no | A file of context for the model, such as what the site does or what changed recently. Its path is relative to the directory of the file that names it, and must stay inside it. Up to 16 KB of UTF-8 text. It is read only when a model runs, and sent to it: see [What is sent](safety.md#what-is-sent-to-the-llm-provider) |
| `wp_path` | no, global file only | Where WP-CLI is installed on the server, such as `/usr/local/bin/wp`. Without it, `wp` is found through the remote `PATH`, which non-interactive SSH sessions often shorten |
| `error_log` | no, global file only | The PHP error log on the server, as an absolute path. Without it, `read_error_log` tries the path in `WP_DEBUG_LOG`, `debug.log` in the content directory, then `php_errorlog` and `error_log` in the WordPress directory. The first log with content wins |
| `http_auth.username_env`, `http_auth.password_env` | no, global file only | For a site behind HTTP basic auth: the names of two environment variables that hold the user and the password. Never the values |

## Credentials

### Claude

`audit` without `--no-llm`, and `ask`, need Claude API credentials. wp-agent uses the Anthropic Go SDK's own credential chain, in this order:

1. `ANTHROPIC_API_KEY`, or `ANTHROPIC_AUTH_TOKEN`;
2. the profile that `ANTHROPIC_PROFILE` names;
3. workload identity federation variables;
4. the profile that `ant auth login` saved.

wp-agent checks that one of them is there before it connects. It never reads or prints the credential itself. Without one, the run stops with exit code 2, and `audit` suggests `--no-llm`.

### A site behind HTTP basic auth

Put the names of two variables in the site's `http_auth`, and set those variables when you run wp-agent:

```yaml
    http_auth:
      username_env: STAGING_USER
      password_env: STAGING_PASSWORD
```

A variable that is unset or empty is an error that names the variable, never a value. The credentials go only to the site's own host: a redirect that leaves it is reported and not followed.

### What ssh and docker get

ssh and docker run with your environment, minus every `ANTHROPIC_*` and `WP_AGENT_*` variable and the variables named in the site's `http_auth`. A `SendEnv` in your SSH configuration can't send them to the host.

## Connecting over SSH

- wp-agent uses the system `ssh` program, so your `~/.ssh/config`, agent, jump hosts and `known_hosts` apply. It never prompts for a password (`BatchMode`).
- It opens one shared connection per run (`ControlMaster`) and reuses it for every command. It closes it at the end. A run that is killed can leave that connection open for up to 15 minutes.
- Every command passes `ForwardAgent=no`, `ClearAllForwardings=yes` and `RemoteCommand=none`, so the host gets no access to your agent or ports, and your configuration can't replace the command.
- `ssh.host` may contain only ASCII letters and digits, with `. _ - :` in the host and `. _ - + @` in the user, and neither part may start with `-`. Other names need an alias in `~/.ssh/config`.
- A host reached through `ProxyJump` may prompt when the connection opens. In the next release it can't: the shared connection, and the `ProxyJump` or `ProxyCommand` it starts, run in a process group of their own, out of the terminal's Ctrl-C, so that Ctrl-C can't cut a plugin update's connection. A proxy that asks for a password on the terminal is stopped by the system, as any background process that reads the terminal is, and the connection fails after 15 seconds. Use keys or an agent for the jump host.
- `--timeout` counts from when the connection is open, so it doesn't include connecting.
- The account's login shell must be POSIX-compatible, such as sh, bash or zsh. wp-agent tests it when it connects and refuses to go on otherwise, as with fish or csh. A login banner printed on every command is fine: wp-agent reads the output from after it.
- Connect as the site's owner. wp-agent never passes `--allow-root` to WP-CLI, because it would run the site's code as root.

## Docker

With `transport: docker`, every command runs through `docker exec` in the named container, as an argument list with no shell in between. It suits the demo site and local development. The container needs WP-CLI and the site's files at `path`, and the HTTP checks still go to `url`.
