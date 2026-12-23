# Adding a tool

A tool is something the model can call, or that the audit runs itself. This guide adds one, step by step, to the code as it is today. Adding a tool never touches `internal/agent`: the loop knows only the `agent.Tool` interface.

The example is `list_user_roles`, a tool for the model that lists the roles WordPress defines. It runs one fixed WP-CLI command, `wp role list`, and takes no parameters. It is read-only and gathers no facts for the rules, which makes it the smallest kind of tool. Where a tool differs, the guide says so, and points to a tool in the code that does it:

| You want | Look at |
|---|---|
| a tool with no parameters, and facts for the rules | `check_core_updates` in [`internal/tools/core_updates.go`](../internal/tools/core_updates.go) |
| a tool with parameters the model chooses | `list_autoloaded_options` in [`internal/tools/autoloaded_options.go`](../internal/tools/autoloaded_options.go) |

Read [the rules that never break](../CONTRIBUTING.md#conventions) first. For a tool they mean:

- no value from the model reaches a command unless your tool validated it, and the model never chooses the command;
- WP-CLI calls use `--format=json`, which `wpcli.Builder.Args` adds, and never `wp eval` or `--allow-root`;
- a tool that only reads says so with `domain.PermissionReadOnly`.

## What you will touch

| File | Change |
|---|---|
| `internal/tools/user_roles_test.go` | New: the test, written first |
| `internal/tools/user_roles.go` | New: the tool |
| `internal/tools/set.go` | Register the tool in `Investigation()` (or `Baseline()`) |
| `internal/tools/autoloaded_options_test.go` | The list of investigation tools in `TestInvestigationToolsFillNoFacts` |
| `internal/cli/investigate_test.go` | The sorted list of tools sent to the model |
| `internal/cli/ask_test.go` | The number of tools of an `ask` request |
| `internal/tools/set_test.go` | An answer to your command in `anyWPRunner` |
| `docs/specs/2026-12-21-wp-agent-design.md` | A row in the tools table of section 5 |
| `docs/safety.md` | A row in the table of tools |

Nothing else. In particular, not `internal/agent` and not `internal/audit`.

## How a tool runs

You write the tool. Everything around it is already there:

1. The tool is listed in `Set.Baseline()` or `Set.Investigation()`. The audit passes both lists to the loop.
2. Before the loop sees a tool, `recorder.wrap` in [`internal/audit/recorder.go`](../internal/audit/recorder.go) wraps it. The recorder calls `agent.Execute`, which turns a panic into a failed tool, so never call `Tool.Execute` yourself outside tests. It then sanitizes the result with `internal/sanitize`, so the model, the logs and the report never see the original text, and it stores the facts the result carries. Your tool does not sanitize anything.
3. When a call fails, the recorder marks the facts that `tools.Provides(name, params)` lists for the tool as failed, so the rules that need them are reported as not evaluated, with the reason.

## Step 1: write the test first

Tools are tested with a fake runner that answers a command line from a table, and with JSON that WP-CLI printed. `wpRunner(t)` is a fake runner that already answers `wp cli info`, which every command that loads WordPress needs first, and `testSet(t, r)` builds a `Set` over it. `acmeCLI` is the `wpcli.Builder` the tests use.

Create `internal/tools/user_roles_test.go`:

```go
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

var rolesArgv = acmeCLI.Args(false, "role", "list", "--fields=role,name")

func TestListUserRoles(t *testing.T) {
	tests := []struct {
		name        string
		out         string
		wantContent []string
		wantSummary string
	}{
		{
			name:        "roles",
			out:         `[{"role":"administrator","name":"Administrator"},{"role":"editor","name":"Editor"}]`,
			wantContent: []string{"2 user roles defined", "- administrator: Administrator", "- editor: Editor"},
			wantSummary: "2 roles",
		},
		{name: "one role", out: `[{"role":"subscriber","name":"Subscriber"}]`, wantContent: []string{"1 user role defined"}, wantSummary: "1 role"},
		{name: "none", out: `[]`, wantContent: []string{"0 user roles defined"}, wantSummary: "0 roles"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := wpRunner(t).Answer(rolesArgv, Output{Stdout: tt.out})

			res, err := testSet(t, r).listUserRoles().Execute(context.Background(), nil)

			require.NoError(t, err)
			for _, want := range tt.wantContent {
				assert.Contains(t, res.Content, want)
			}
			assert.Equal(t, tt.wantSummary, res.Summary)
			assert.Equal(t, [][]string{cliInfoArgv, rolesArgv}, argvs(r))
		})
	}
}

func TestListUserRolesErrors(t *testing.T) {
	t.Run("parameters are refused", func(t *testing.T) {
		r := wpRunner(t)

		_, err := testSet(t, r).listUserRoles().Execute(context.Background(), []byte(`{"role":"admin"}`))

		require.Error(t, err)
		assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
		assert.Empty(t, r.Calls, "nothing runs for a call with bad parameters")
	})
	t.Run("command failure", func(t *testing.T) {
		r := wpRunner(t).Answer(rolesArgv, Output{ExitCode: 1, Stderr: "Error: no roles"})

		_, err := testSet(t, r).listUserRoles().Execute(context.Background(), nil)

		require.Error(t, err)
	})
	t.Run("not JSON", func(t *testing.T) {
		r := wpRunner(t).Answer(rolesArgv, Output{Stdout: "<html>maintenance</html>"})

		_, err := testSet(t, r).listUserRoles().Execute(context.Background(), nil)

		require.Error(t, err)
	})
}
```

This follows `TestCheckCoreUpdates` in [`core_updates_test.go`](../internal/tools/core_updates_test.go). A tool that reads real WP-CLI output should also have a test over captured fixtures for every WP-CLI version in `wpVersions`, as `TestCheckCoreUpdatesFixtures` does. `make capture-fixtures` records them from the demo. The example skips this, because its output has been the same on every version.

Run `go test ./internal/tools -run UserRoles`. It fails to compile, because `listUserRoles` doesn't exist: that is the failing test.

## Step 2: write the tool

The `agent.Tool` interface has five methods. Create `internal/tools/user_roles.go`:

```go
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// listUserRoles is the list_user_roles tool.
type listUserRoles struct{ set *Set }

func (s *Set) listUserRoles() *listUserRoles { return &listUserRoles{set: s} }

func (*listUserRoles) Name() string { return "list_user_roles" }

func (*listUserRoles) Description() string {
	return "List the user roles that WordPress defines, such as administrator and editor, with their display names. " +
		"Takes no parameters."
}

func (*listUserRoles) Schema() json.RawMessage { return emptySchema() }

func (*listUserRoles) Permission() domain.Permission { return domain.PermissionReadOnly }

// userRoleRow is a row of "wp role list".
type userRoleRow struct {
	Role string `json:"role"`
	Name string `json:"name"`
}

// Execute implements agent.Tool.
func (t *listUserRoles) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if err := noParams(raw); err != nil {
		return agent.Result{}, err
	}
	wp, err := t.set.wp(ctx)
	if err != nil {
		return agent.Result{}, err
	}
	out, err := t.set.run(ctx, Command{Argv: wp.Args(false, "role", "list", "--fields=role,name")})
	if err != nil {
		return agent.Result{}, err
	}
	rows, err := wpcli.Decode[[]userRoleRow](out.Stdout)
	if err != nil {
		return agent.Result{}, err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s defined.\n", format.Count(len(rows), "user role"))
	for _, r := range rows {
		fmt.Fprintf(&b, "- %s: %s\n", r.Role, r.Name)
	}
	return agent.Result{Content: b.String(), Summary: format.Count(len(rows), "role")}, nil
}
```

What each part is for:

- **`Name`** is what the model calls. It is also the key of `Provides`, the progress line and the logs.
- **`Description`** is the only thing that tells the model when to use the tool. Say what it returns and what it never returns, and end with "Takes no parameters." when that is true, as the other tools do.
- **`Schema`** is the JSON Schema of the parameters. `emptySchema()` is the schema of a tool without parameters. Together with `noParams(raw)`, which is `DecodeParams[struct{}]`, any parameter is an `invalid_params` error. The Anthropic adapter sends schemas as strict tool schemas, which don't allow `minimum`, `maximum`, `minLength` or `maxLength`, so a bound belongs in the description and in your code, as `list_autoloaded_options` does with `limit`.
- **`Permission`** is `PermissionReadOnly` for every tool that only reads. A tool that changes the site is `PermissionMutating` (next release), and needs more: see [When the tool changes the site](#when-the-tool-changes-the-site). Raise a new one first.
- **`Execute`** validates, runs, decodes and describes.
  - `t.set.wp(ctx)` returns the WP-CLI builder for commands that load WordPress. It reads `wp cli info` once per run and passes `--context=cli` when WP-CLI supports it, so WP-CLI 3.0 doesn't log in an administrator. Use `t.set.env.WP` only for `cli info`, `core version` and `config list`.
  - `wp.Args(loadCode, ...)` builds the command line and adds `--format=json`. Pass `false` unless the tool needs plugins and the theme loaded: that is what keeps code from the site out of the run.
  - `t.set.run` executes it and turns a non-zero exit code into a `*domain.ToolError` that says what to do next, with a PHP fatal error told apart. Return its errors unchanged, or wrap them with `withStep("read the roles", err)` for context.
  - `wpcli.Decode[T]` skips what WP-CLI prints before the JSON, such as a login banner, and returns `wpcli.ErrNoJSON` when there is none.
  - Return a `domain.ToolError` when the model has to react to the kind of failure: `invalidParams(...)` in `params.go` is the one for a parameter to correct.
- **`Result.Content`** goes to the model and the report, so keep it short and give it a fixed shape. **`Result.Summary`** is the one line the progress shows after the arrow.

If a tool takes parameters, decode them with `DecodeParams[T]`, which refuses unknown fields, wrong types, and (next release) keys that differ in case from a field's JSON name or appear twice, then check every value before it goes anywhere near a command. Prefer a fixed set of values or a number in a range. `find_in_code` passes the model's text to `grep -F` as the value of `-e`, before a `--`; the quoting of every argument happens in one place, `internal/adapter/sshexec/quote.go`, and you never quote anything yourself.

Run `go test ./internal/tools -run UserRoles`. It passes.

## Step 3: register it

In [`internal/tools/set.go`](../internal/tools/set.go), add the tool to the list the model gets:

```go
func (s *Set) Investigation() []agent.Tool {
	return []agent.Tool{s.listAutoloadedOptions(), s.findInCode(), s.listUserRoles()}
}
```

`Investigation()` holds the tools only the model calls. `Baseline()` holds the tools the audit runs first, in a fixed order, on every audit. Put a tool in `Baseline()` only when the rules need its facts.

The model doesn't see the order of the list: the loop sorts the tool specs by name, so the request is the same on every run, which the prompt cache needs.

Then fix the tests that list the tools. Each of them breaks for a good reason:

- `TestInvestigationToolsFillNoFacts` in [`internal/tools/autoloaded_options_test.go`](../internal/tools/autoloaded_options_test.go) checks that every investigation tool is read-only, gathers no facts, has a valid schema without the keywords strict schemas refuse, and then lists the tools by name. Add `"list_user_roles"` to the list at the end.
- `TestToolSchemasPassStrictToolUse` in `internal/cli/investigate_test.go` checks the tools of the first request to the model, which the loop sorts by name. Add `"list_user_roles"` after `"list_themes"` and before `"read_error_log"`. The same test counts optional parameters and union types against the strict-tool limits (20 tools, 24 optional parameters, 16 union types). A tool with no parameters costs none of them, but it is a tool: with `submit_report` the model has 12 now, and 20 is the most.
- `TestAsk` in `internal/cli/ask_test.go` counts the tools of an `ask` request: change `assert.Len(t, names, 11, ...)` to 12.
- `anyWPRunner` in [`internal/tools/set_test.go`](../internal/tools/set_test.go) answers the WP-CLI commands of every tool, so that the tests that run each tool of a `Set` (the CLI context, and "wp cli info" once per run) can run yours too. It fails with "unexpected command" for a command it doesn't know. In the `switch` at the end of its `Run` method, before the `case` for `theme list`, add:

  ```go
  	case sub == "role list":
  		return Output{Stdout: `[{"role":"administrator","name":"Administrator"}]`}, nil
  ```

  If your tool needs parameters, add them to `toolParams` in the same file, or those tests call it without any and fail.

## Step 4: tell the docs

- The tools table in section 5 of the [design](specs/2026-12-21-wp-agent-design.md), the source of truth:

  ```
  | `list_user_roles` | no | none | `role list` |
  ```

  Put the row after `find_in_code`.
- The table of tools in [`safety.md`](safety.md), with what the tool reads and what it never shows.
- The tools named in the README and in [how it works](how-it-works.md), where they say which tools only the model uses.
- A line in the `[Unreleased]` section of the [changelog](../CHANGELOG.md).

## Step 5: run everything

```sh
make lint test
```

No API key, network or Docker is needed. To see the tool against the demo, add a case to `internal/tools/integration_test.go`, which has the `integration` build tag, and run `make demo-up integration`.

Check that `git diff --stat` shows nothing under `internal/agent`.

## When the tool gathers facts

An investigation tool fills no facts. A tool whose output the rules judge is different, and needs more:

1. A field on a facts struct in [`internal/domain/facts.go`](../internal/domain/facts.go) and, for a new kind, a `FactKind` constant, a field of `Facts`, a case in `Facts.Has` and a line in `Facts.Merge` with the struct's `clone` method. `domain` imports nothing from the project.
2. The tool returns it in `Result.Facts`, as `check_core_updates` returns `domain.Facts{CoreUpdates: &facts}`. When it can't gather a fact on purpose, it returns a `domain.MissingFact` with `Failed: false` and the reason, as it does under `--strict-read-only`. Nothing is skipped silently.
3. An entry in the `provides` map in `set.go` with the kinds it gathers. `tools.Provides` is how the audit marks them as failed when the call fails, and how it tells a user which tool would give a rule its facts.
4. A place in `Baseline()` if the audit must always run it. `TestEveryBaselineToolProvidesFacts` in `set_test.go` runs each baseline tool and checks that the kinds it gathers are those of `Provides`.

Then write the rule: see [Adding a rule](adding-a-rule.md).

## When the tool changes the site

A tool with `domain.PermissionMutating` (next release) goes in `Set.Mutating()`, never in `Baseline()` or `Investigation()`: only `ask` offers it, and only with `--approval confirm` or `auto`. The loop approves every call before it runs, and the recorder records each one for the report's "Changes" section. `update_plugin` in [`internal/tools/update_plugin.go`](../internal/tools/update_plugin.go) is the example, and nothing in `internal/agent` knows it.

- **The `Describe` hook.** Give the tool the optional method

  ```go
  func (t *myTool) Describe(ctx context.Context, params json.RawMessage) (string, error)
  ```

  which the loop calls before it asks the user, in `confirm` and in `auto` alike. Its text is what the question shows next to "Action", and what the report records: say what the call would do, with the values from the site that the user approves, such as both versions, and whether there is a backup and how to go back. The recorder's wrapper forwards it and sanitizes the text. A `Describe` that fails, panics or returns blank text denies the call. One that loses the connection keeps `domain.KindConnectionLost`, which ends the run, and the call is recorded as denied. Return `invalid_params` for a call that can't be done, so the model can correct it and no question appears.
- **Validate twice, run what was shown.** Validate the parameters and read the site again in `Describe`, and again in `Execute`. Keep what `Describe` showed, and run nothing when the site changed in between: the user approved those values, not others.
- **Don't let the run cut it off halfway.** `Execute` gets the run's context, which ends with Ctrl-C or the timeout. Check `ctx.Err()` first. Once the change starts, give it a context of its own, `context.WithTimeout(context.WithoutCancel(ctx), ...)`, and a `Command.Timeout`, so it ends by its own limit.
- **Set `Detached: true` on the command that changes the site.** A context of its own isn't enough. Without `Detached`, the local `ssh` or `docker` that runs the command stays in wp-agent's process group, and a Ctrl-C at the terminal goes to every process of that group: it kills that program directly, whatever its context, and the change on the server is cut off with it. With `Detached`, the runner starts the program in a process group of its own, so only wp-agent gets the Ctrl-C, and the program keeps running if wp-agent is killed, up to its timeout, which the host enforces with its `timeout` utility where it has one. On Windows the group keeps out Ctrl+C, but not Ctrl+Break. Set it only on the command that makes the change, and on a read-only check right after it that has to report on it, such as `update_plugin`'s version check, each with a detached context and a bound. Every other command stays in wp-agent's group, so it stops with wp-agent (design §7.1). The runner already keeps the SSH connection itself out of that group, a ProxyCommand or ProxyJump included, so a Ctrl-C can't cut a detached command's connection either.
- **Check and say how to go back.** Afterwards, read what changed, say so when it isn't what the user approved, and give the command that undoes it, also in an error. A call that ran nothing, refused or stopped before the change started, is `domain.KindDenied`, which the report records as denied. A lost connection before the change keeps `domain.KindConnectionLost`, which ends the run, with `NothingRan` set on the `domain.ToolError`, so the report records it as denied too. Any other error is a failed call, which may have changed the site partway. A connection lost while the change runs leaves its outcome unknown: keep `domain.KindConnectionLost`, and say that the change may have finished on the server and how to check before going back, as `update_plugin` does.
- **Tests.** Test the question through the recorder's wrapper and the terminal confirmer, as `TestAskConfirmUpdatesAPlugin` in `internal/cli/update_test.go` does, not only on the bare tool. An integration test that changes the demo must hold it still with `testenv.HoldDemoStill` and put back everything it changed, as `TestE2EUpdatePluginDemo` does.
