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
| `make capture-fixtures` | Captures WP-CLI output from the demo as test fixtures. It updates the demo's akismet once, for `update_plugin`'s fixtures, then installs akismet 5.0 again |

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

The packages run at the same time against the one demo, so every test only reads from it, but one, below. A test that refreshes update data, as an audit does, calls `testenv.ChangesDemo` first. The end-to-end audit test holds the audit to that: every table but `wp_options`, where WordPress caches update data, keeps its rows, its next ID and its checksum. So even a row that is added and deleted again fails it, on a fresh demo or one audited a hundred times. A strict audit, run after the update data is deleted, must keep every table as it was, `wp_options` included. That subtest calls `testenv.HoldDemoStill`, which waits until no other test changes the demo. So does the one test that changes what other tests read, `TestE2EUpdatePluginDemo`: it updates akismet with `update_plugin`, then installs akismet 5.0 again with the command the result gives, and puts back every row the update wrote, so every file and every table is as before. A test in another package that reads the demo's files calls `testenv.ReadsDemo`, so it waits meanwhile. Tests in one package run one at a time.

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

Only the owner releases. The tap repository `arielcr/homebrew-tap` and the secret below must exist first. The workflow checks that the secret is set and that its token can reach the tap, but that proves access, not write scope: confirm that the token has Contents set to read and write before you tag.

The `HOMEBREW_TAP_GITHUB_TOKEN` repository secret is a fine-grained personal access token limited to the `arielcr/homebrew-tap` repository, with Contents set to read and write. The workflow's own `GITHUB_TOKEN` can't write to another repository. Fine-grained tokens expire, and the workflow fails its check when one has: note the expiry date when you create the token, and renew it before the next release.

A tag is never moved or deleted. The Go module proxy and sum.golang.org remember the first commit a tag pointed to, and `go install ...@latest` is in the README, so a moved tag serves stale code or fails the checksum.

### Steps

Use the new version in place of `0.2.0` below.

1. In `CHANGELOG.md`, rename `[Unreleased]` to `[0.2.0] - <date>`, with the date as `YYYY-MM-DD`, and add a fresh empty `[Unreleased]` above it. Drop from "Not yet built" what now exists. Fix the links at the bottom: `[Unreleased]` compares `v0.2.0...HEAD`, and `[0.2.0]` compares `v0.1.0...v0.2.0`. The release notes on GitHub are this section, so the workflow fails if it is missing or empty.
2. Remove what says the features are unreleased:
   - the "(next release)" tags in `README.md`, and in `docs/` if there are any;
   - the `#init-next-release` links in `README.md`, which break when the `init` heading loses its tag: change them to `#init`;
   - the sentence that says the `WP_AGENT_*` variables and `./.wp-agent.yaml` are (next release), as a whole;
   - "which is new in the next release" in the cron example's text;
   - the paragraph in Installation that says the latest release predates the features and that the cask and the archives don't exist yet.
3. Check that nothing is left. This command must print nothing:

   ```sh
   grep -rn -e 'next release' -e 'init-next-release' -e '#unreleased' README.md docs/*.md
   ```

   If another sentence names a version and the release makes it false, fix it so it stays true.
4. Run `make lint test release-check snapshot` and commit. A snapshot builds with your local Go, as the release does.
5. Push `main`, and wait until CI is green on that commit: `git push origin main`, then `gh run watch --repo arielcr/wp-agent`. CI doesn't run on tags.
6. Tag that commit with an annotated tag, and push the tag: `git tag -a v0.2.0 -m "v0.2.0" <sha> && git push origin v0.2.0`.

The Release workflow ([`release.yml`](.github/workflows/release.yml)) runs the tests in a job without secrets. The release job then checks the tap token, takes the notes from the changelog, and runs GoReleaser, which builds the six binaries, packs the archives with `checksums.txt`, creates the GitHub release, and commits the cask to the tap. A prerelease tag such as `v0.3.0-rc1` is released on GitHub but leaves the tap alone, and it needs its own changelog section, `## [0.3.0-rc1] - <date>`, or the job stops before GoReleaser runs. The archives are reproducible: file modes, owners and times are fixed in `.goreleaser.yaml`, so the same commit, GoReleaser and Go give the same bytes. When you raise the GoReleaser version, change it in the Makefile and in both workflows.

### When a release fails

Find where the run stopped. In every case the tag stays on the same commit.

- **It failed before the GitHub release existed** (the token check, the tests or the build): fix the cause, such as the secret, and re-run the job from the Actions tab. Nothing is public yet.
- **The release is published but the cask push failed.** GoReleaser writes the cask before it publishes anything, and the workflow uploads it as the `wp-agent-cask` artifact when the job fails. It points at the published archives and their checksums, so nothing is rebuilt. Commit it to the tap. Take the run ID from the URL of the failed run, or from `gh run list --repo arielcr/wp-agent --workflow Release`:

  ```sh
  gh run download <run-id> --repo arielcr/wp-agent --name wp-agent-cask --dir cask
  gh repo clone arielcr/homebrew-tap
  mkdir -p homebrew-tap/Casks
  cp cask/wp-agent.rb homebrew-tap/Casks/wp-agent.rb
  git -C homebrew-tap add Casks/wp-agent.rb
  git -C homebrew-tap commit -m "wp-agent 0.2.0"
  git -C homebrew-tap push
  ```

- **The release is broken or half-uploaded:** delete the GitHub release only, keeping the tag, then re-run the job. A re-run builds the same commit. Don't pass `--cleanup-tag`.

  ```sh
  gh release delete v0.2.0 --repo arielcr/wp-agent --yes
  ```

A fix that needs a new commit is a new patch version, such as v0.2.1: the proxy remembers the first commit v0.2.0 pointed to.
