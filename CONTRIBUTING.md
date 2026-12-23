# Contributing to wp-agent

Thanks for helping. Bug reports, fixes and new rules are all welcome. For a larger change, open an issue first, so we can agree on the approach before you write it.

## What you need

- Go 1.26 or later
- [golangci-lint](https://golangci-lint.run) v2. CI uses v2.14.0
- Docker with Compose, for the demo site and the integration tests
- `make`

No API key is needed: no test calls Claude.

## Make targets

| Target | What it does |
|---|---|
| `make build` | Builds `bin/wp-agent` |
| `make lint` | Runs golangci-lint with [`.golangci.yml`](.golangci.yml) |
| `make test` | Runs the unit tests with the race detector |
| `make integration` | Runs the unit and integration tests. Needs the demo |
| `make demo-up` | Starts the demo site and plants its problems |
| `make demo-ssh-up` | Also starts an SSH server next to the demo, for the SSH integration tests |
| `make demo-down` | Removes the demo, its volumes included |
| `make demo-gif` | Records [`docs/demo.gif`](docs/demo.gif) from [`docs/demo.tape`](docs/demo.tape) with [VHS](https://github.com/charmbracelet/vhs). Needs a running demo |
| `make release-check` | Checks [`.goreleaser.yaml`](.goreleaser.yaml) with the GoReleaser version pinned in the Makefile |
| `make snapshot` | Builds a release into `dist/` without publishing anything |
| `make capture-fixtures` | Captures WP-CLI output from the demo as test fixtures |

Run `make lint test` before every commit.

## Adding a tool or a rule

Two guides walk through a complete change, with the files to touch, the code, the tests to write first and what else breaks for a good reason. Each was followed literally on a scratch branch before it was written down here.

- [Adding a tool](docs/adding-a-tool.md): a tool for the model, how the recorder, the sanitizer and `tools.Provides` fit in, and when a tool gathers facts.
- [Adding a rule](docs/adding-a-rule.md): a rule that declares the facts it needs, and the design table that a test checks it against.

Neither needs a change in `internal/agent`. If yours does, raise it in the issue first.

## The demo site

[`demo/`](demo) is a WordPress site in Docker with problems that happen on real sites planted in it: a plugin with a missing file, a public debug log, a blocked update, overlapping cache plugins and a removed plugin's leftovers. [`demo/seed.sh`](demo/seed.sh) explains each one. Everything in it is fictional, and every credential is a throwaway value. It listens on `127.0.0.1` only.

- `make demo-up` starts WordPress, MariaDB and WP-CLI on `127.0.0.1:8080`, then seeds the site. Running the seed again changes only the error log's dates.
- `make demo-ssh-up` creates throwaway keys in `demo/.ssh`, which git ignores, and starts an SSH server on `127.0.0.1:2222`. Your own `~/.ssh` is never read or changed.
- The images are pinned by digest, so the fixtures, the tests and the README's output stay reproducible. Update data from wordpress.org still comes live.
- A demo seeded by an older version of `seed.sh` is detected. Recreate it with `make demo-down && make demo-up`.

## Tests

There are two tiers.

**Unit tests**, with `make test` or `go test ./...`, need no network, Docker or API key. They are table-driven and use [testify](https://github.com/stretchr/testify):

- the loop runs with a scripted fake model;
- tools run with a fake runner and WP-CLI output captured from the demo, for WP-CLI 2.10, 2.12 and 3.0, in `internal/tools/testdata`;
- rules take facts and return findings;
- the Anthropic adapter talks to a local HTTP server;
- the SSH adapter uses a stub `ssh`, and the quoting function has a fuzz test.

**Integration tests** carry the `integration` build tag and run against the demo, over `docker exec` and over SSH, up to whole `audit --no-llm` runs through the CLI:

```sh
make demo-up demo-ssh-up
make integration
```

The packages run at the same time against the one demo, so every test only reads from it. A test that refreshes update data, as an audit does, calls `testenv.ChangesDemo` first. The end-to-end audit test holds the audit to that: every table but `wp_options`, where WordPress caches update data, keeps its rows, its next ID and its checksum. So even a row that is added and deleted again fails it, on a fresh demo or one audited a hundred times. A strict audit, run after the update data is deleted, must keep every table as it was, `wp_options` included. That subtest calls `testenv.HoldDemoStill`, which waits until no other test changes the demo.

Without the demo, these tests skip with a hint. CI sets `WP_AGENT_REQUIRE_DEMO=1`, which turns every such skip into a failure, so a job whose demo never came up can't pass. Set it yourself to be sure your run tested everything:

```sh
WP_AGENT_REQUIRE_DEMO=1 make integration
```

## Conventions

[`CLAUDE.md`](CLAUDE.md) has the full list, and the [design](docs/specs/2026-12-21-wp-agent-design.md) is the source of truth for behavior. If the code and the design disagree, raise it in the issue or pull request instead of picking one. In short:

**Rules that never break**

- The model can't set or change a severity or the `audit` exit code. Only rules do.
- No value from the model reaches a command unless its tool validated it, and no tool runs a command chosen by the model.
- Shell quoting lives in one function, in `internal/adapter/sshexec/quote.go`.
- The HTTP host always comes from the site config. The model supplies only a path.
- Nothing is skipped silently: a rule without its facts is reported as not evaluated, with the reason.
- WP-CLI calls use `--format=json`, except `wp core version`. Never `wp eval` or `--allow-root`, and never parse table output.
- All tool output goes through `internal/sanitize` before the model, the logs or the report.

**Architecture**

- Ports and adapters. Interfaces are declared in the package that uses them, and there is no `ports` package.
- `domain` imports nothing from the project, `agent` imports only `domain`, and adapters are imported only by `internal/cli`.
- Adding a tool or a rule never touches `internal/agent`. Rules are plain functions that declare the facts they need.
- The message history is append-only.

**Go style**

- Idiomatic Go: accept interfaces, return structs. No interface with one implementation unless a test needs it.
- Wrap errors with context. Use `domain.ToolError` when the model has to react to the kind of failure.
- Pass `context.Context` first, and give every external call a timeout.
- Log with `log/slog` to standard error. Only the report goes to standard output.
- Write the failing test first.

**Commits and data**

- English everywhere: code, docs and commits.
- [Conventional commits](https://www.conventionalcommits.org), one logical step each, such as `fix(rules): …` or `docs: …`.
- Examples use `example.com` and the fictional `acme` plugins. Never add data from a real site: no domains, paths, usernames, hostnames, credentials or client names, in code, fixtures, tests or commit messages.
- Never commit credentials. API keys come from environment variables.

## Releasing

Only the owner releases. The tap repository `arielcr/homebrew-tap` and the secret below must exist first. The workflow fails at its first step if the secret is empty, but it can't tell whether the tap repository exists or the token can write to it: check both before you tag.

1. In `CHANGELOG.md`, rename `[Unreleased]` to the new version with its date, and add a fresh empty `[Unreleased]` above it.
2. In `README.md`, remove the "(next release)" tags and the note in Installation that says the latest release predates them.
3. Run `make lint test release-check snapshot`, commit, then tag and push the tag: `git tag v0.2.0 && git push origin v0.2.0`.

The `HOMEBREW_TAP_GITHUB_TOKEN` repository secret is a fine-grained personal access token limited to the `arielcr/homebrew-tap` repository, with Contents set to read and write. The workflow's own `GITHUB_TOKEN` can't write to another repository.

If the cask push fails, the GitHub release already exists, because GoReleaser publishes it first. Fix the tap or the secret, then re-run the failed job from the Actions tab. The config sets `release.replace_existing_artifacts`, so GoReleaser reuses the release and replaces its assets, and it keeps the release notes. The build is reproducible, so a re-run soon after the failure replaces the files with identical ones. That holds only while the runner's Go version is the one that built the release, and `setup-go` takes the latest patch release of the Go in `go.mod`. If a Go patch release came out in between, which you see when `go version -m wp-agent` on a downloaded binary differs from the Go version in the re-run's log, don't re-run: delete the release and the tag, and tag again. If the re-run still errors because of the release, delete the release and the tag, and tag again:

```sh
gh release delete v0.2.0 --repo arielcr/wp-agent --cleanup-tag --yes
git tag -d v0.2.0
git tag v0.2.0 && git push origin v0.2.0
```

The Release workflow ([`release.yml`](.github/workflows/release.yml)) runs the tests, then GoReleaser. GoReleaser builds the six binaries, packs the archives with `checksums.txt`, creates the GitHub release with a changelog grouped from the commit types, and commits the cask to the tap. A prerelease tag such as `v0.3.0-rc1` is released on GitHub but leaves the tap alone. When you raise the GoReleaser version, change it in the Makefile and in both workflows.
