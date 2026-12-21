# wp-agent

Open-source Go CLI that audits WordPress sites over SSH: rule-based findings first, then an LLM investigates causes with read-only tools.

- Design: `docs/specs/2026-12-21-wp-agent-design.md`. It is the source of truth. If code and design disagree, raise it instead of picking one.
- Plan: `docs/plans/2026-12-21-wp-agent-plan.md`

## Rules that must never break

- The model can't set or change a severity or the `audit` exit code. Only rules do.
- No model-supplied value reaches a command unless its tool validated it. No tool runs a command chosen by the model.
- Shell quoting lives in one function, in `internal/adapter/sshexec/quote.go`.
- The HTTP host always comes from the site config. The model supplies only a path.
- Nothing is skipped silently: a rule without its facts is reported as not evaluated, with the reason.
- WP-CLI calls use `--format=json`, except `wp core version`. Never use `wp eval` or `--allow-root`, and never parse table output.
- All tool output goes through `internal/sanitize` before the model, the logs or the report.

## Architecture

- Ports and adapters. Interfaces are declared in the package that uses them. There is no `ports` package.
- `domain` imports nothing from the project, `agent` imports only `domain`, and adapters are imported only by `internal/cli`.
- Adding a tool or a rule never touches `internal/agent`.
- Rules are plain functions that declare the facts they need. No rule engine, no DSL.
- Message history is append-only. Editing earlier turns breaks prompt caching and Claude's thinking blocks.

## Go style

- Idiomatic Go, not Java-style. Accept interfaces, return structs.
- No interface with one implementation unless a test needs it. No abstraction without a second use.
- Wrap errors with context. Use `domain.ToolError` when the model has to react to the kind of failure.
- Tools run through `agent.Execute`, which turns a panic into a failed tool. Never call `Tool.Execute` directly outside tests.
- Pass `context.Context` first, and give every external call a timeout.
- Log with `log/slog` to stderr. Only the report goes to stdout.

## Testing

- Write the failing test first. Table-driven tests with testify.
- `go test ./...` needs no network, Docker or API key. Docker tests use the `integration` build tag.
- The loop is tested with a scripted fake model, and tools with a fake runner and JSON captured from the demo site.
- Run `make lint test` before every commit.

## Repository

- English everywhere: code, docs and commits.
- Conventional commits, one logical step each.
- Everything is generic: `example.com` and fictional `acme` plugins. Never add data from a real site: domains, paths, usernames, hostnames, credentials or client names.
- Never commit credentials. API keys come from environment variables.
