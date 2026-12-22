# wp-agent Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a Go CLI that audits a WordPress site over SSH with repeatable rule-based findings, then lets an LLM investigate the causes with read-only tools.

**Architecture:** Tools return text for the model and typed facts for the rules. Rules are plain functions over facts and own severity and exit code. A provider-neutral loop runs the model and knows nothing about rules, SSH or WordPress. Interfaces live in the package that consumes them.

**Tech Stack:** Go 1.26, `anthropic-sdk-go/v2` (v2.25.0), cobra, `goccy/go-yaml`, testify, system OpenSSH, WP-CLI, Docker Compose for the demo site.

**Spec:** `docs/specs/2026-12-21-wp-agent-design.md`

## Global Constraints

- Module path `github.com/arielcr/wp-agent`. `go.mod` says `go 1.26`.
- Default model `claude-sonnet-5-5`, effort `medium`. Limits: 20 iterations, 200,000 tokens not counting cache reads, 10 minutes.
- Every WP-CLI call uses `--format=json`, except `wp core version`. Table output is never parsed. `wp eval` and `--allow-root` are never used.
- Shell quoting exists only in `internal/adapter/sshexec/quote.go`.
- No model-supplied value reaches a command unless its tool validated it. The HTTP host never comes from the model.
- The model can't set or change a severity or the `audit` exit code.
- `domain` imports nothing from the project. `agent` imports only `domain`. Adapters are imported only by `internal/cli`.
- An interface is added only when a consumer needs it. No interface next to its only implementation.
- Tests are table-driven with testify. `go test ./...` needs no network, Docker or API key. Docker tests use the `integration` build tag.
- Everything in the repository is generic: `example.com`, fictional `acme` plugins, no data from real sites. Slugs of public plugins are fine in rule tables.
- Conventional commits, one per task unless a step says otherwise. Run `make lint test` before each.

## Review Focus

Inputs the spec implies but doesn't spell out, most likely first. Each has a test in the task named.

1. **Several tool calls in one model turn**, including `submit_report` next to others: all run in order, every call gets a result, then the loop ends (Task 4).
2. **Multi-line stack traces in the error log**: a trace belongs to its entry and never counts as separate errors (Task 13).
3. **`path` isn't a WordPress install, or the SSH key needs a passphrase**: a clear message at once, never a hang or a raw PHP error (Tasks 9 and 11).
4. **A site in a subdirectory** (`https://example.com/blog`): `http_check("/about/")` requests `/blog/about/` (Task 10).
5. **Hundreds of plugins or thousands of options**: output is cut on a valid UTF-8 boundary and says how many entries were left out (Task 6).

## File Structure

```
cmd/wp-agent/main.go                 calls cli.Execute
internal/domain/                     finding.go facts.go report.go permission.go errors.go headers.go sshhost.go
internal/agent/                      types.go loop.go limits.go execute.go
internal/sanitize/sanitize.go
internal/format/format.go            counts, sizes and lines of text
internal/wpcli/                      builder.go decode.go version.go fatal.go
internal/tools/                      set.go exec.go params.go extensions.go log_parse.go, then one file per tool, testdata/
internal/rules/                      rules.go evaluate.go known.go, then one file per subject
internal/audit/                      audit.go recorder.go submit.go prompt.go investigate.go ask.go
internal/adapter/anthropic/          model.go convert.go schema.go credentials.go
internal/adapter/sshexec/            runner.go quote.go errors.go
internal/adapter/dockerexec/runner.go
internal/adapter/process/process.go   shared by both runners
internal/adapter/httpprobe/prober.go
internal/adapter/terminal/confirmer.go
internal/config/                     config.go load.go validate.go
internal/render/                     text.go progress.go style.go json.go
internal/cli/                        root.go session.go audit.go ask.go init.go wire.go exit.go logger.go
internal/testenv/                    testenv.go demolock.go demolock_other.go, shared by tests: the demo and its lock, and no Claude credentials
demo/                                docker-compose.yml seed.sh sshd/
```

---

# Milestone 1: skeleton and loop

### Task 1: Project skeleton

**Files:** Create `go.mod`, `cmd/wp-agent/main.go`, `internal/cli/root.go`, `internal/cli/root_test.go`, `Makefile`, `.golangci.yml`, `.github/workflows/ci.yml`, `.gitignore`, `LICENSE`, `README.md`.

**Interfaces:** Produces `cli.Execute() int` and `cli.newRootCmd(stdout, stderr io.Writer) *cobra.Command`.

- [ ] **Step 1: Failing test**

```go
func TestVersionCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := newRootCmd(&out, io.Discard)
	cmd.SetArgs([]string{"version"})
	require.NoError(t, cmd.Execute())
	assert.Regexp(t, `^wp-agent \S+\n$`, out.String())
}
```

- [ ] **Step 2:** `go test ./internal/cli` fails to compile.
- [ ] **Step 3: Implement.** The version comes from `debug.ReadBuildInfo()`, so `go install` builds report their tag, and falls back to `dev`. `main` is `os.Exit(cli.Execute())`.
- [ ] **Step 4: Tooling.** Make targets: `build`, `test` (`go test -race ./...`), `lint`, `integration` (`go test -race -tags integration ./...`), `demo-up`, `demo-down`. golangci-lint v2 config with `errcheck`, `govet`, `staticcheck`, `revive`, `errorlint`, `gosec`, `misspell`, `unparam`, and `gofumpt` as formatter. CI has separate `lint` and `test` jobs. `.gitignore` covers `bin/`, `dist/` and `.wp-agent.yaml`. The README is one paragraph and a "work in progress" note.
- [ ] **Step 5:** `make lint test` passes. Commit `chore: set up project skeleton and CI`.

### Task 2: Domain types

**Files:** Create `internal/domain/{finding,facts,report,permission,errors}.go` and `finding_test.go`, `facts_test.go`.

**Interfaces:** Produces:

```go
type Severity int // SeverityInfo = 1, SeverityWarning, SeverityCritical; text form "info", "warning", "critical"
func ParseSeverity(s string) (Severity, error)

type Finding struct{ ID, RuleID, Title, Detail, Recommendation string; Severity Severity }
type Explanation struct{ FindingID, Cause, Recommendation string }
type Observation struct{ Title, Detail, Evidence string }

type FactKind string // FactSite, FactCoreUpdates, FactPlugins, FactPluginBlocks, FactCodeLoad, FactThemes, FactThemeBlocks,
                     // FactTables, FactOptions, FactCron, FactErrorLog, FactHomeResponse, FactHomePage
type MissingFact struct{ Kind FactKind; Failed bool; Reason string }
type Facts struct {
	Site *SiteFacts; CoreUpdates *CoreUpdateFacts; Plugins *PluginFacts; PluginBlocks, ThemeBlocks *UpdateBlockFacts
	CodeLoad *CodeLoadFacts; Themes *ThemeFacts; Tables *TableFacts; Options *OptionFacts; Cron *CronFacts
	ErrorLog *ErrorLogFacts; HomeResponse *HomeResponseFacts; HomePage *HomePageFacts
	Missing []MissingFact
	Notices []string // shown as warnings in the report
}
func (f Facts) Has(k FactKind) bool
func (f *Facts) Merge(other Facts)

type SiteFacts struct{ WPVersion, PHPVersion, WPCLIVersion, Theme, DebugLogPath, ContentDir string; Multisite, Debug, DebugDisplay, DebugLog bool }
type CoreUpdateFacts struct{ Updates []CoreUpdate }        // CoreUpdate{Version, Type string}: "minor" or "major"
type Extension struct{ Name, Status, Version, UpdateVersion string }
type PluginFacts struct{ Items []Extension; MayBeBlocked bool } // MayBeBlocked: WP-CLI too old to tell
type ThemeFacts struct{ Items []Extension; MayBeBlocked bool }
type UpdateBlockFacts struct{ Items []UpdateBlock }        // UpdateBlock{Kind, Name, RequiresPHP, RequiresWP string}
type CodeLoadFacts struct{ FatalError string }             // empty when code loaded
type TableFacts struct{ Items []Table }                    // Table{Name, Suffix string; Bytes int64}; Suffix has no prefix
type OptionFacts struct{ Autoloaded []Option; AutoloadedBytes int64; Transients int } // Option{Name string; Bytes int64}
type CronFacts struct{ Events []CronEvent }                // CronEvent{Hook string; NextRun time.Time; Recurrence string}
type ErrorLogFacts struct{ Path string; Bytes int64; Public bool; URL string; Groups []LogGroup } // URL: where anyone can fetch the log, set only when Public
type LogGroup struct{ Level, Message string; Count int; FirstSeen, LastSeen time.Time }
type HomeResponseFacts struct{ URL string; Status int; RefusedRedirect, RefusedReason, Error string } // a redirect that leaves the site isn't followed
type HomePageFacts struct{ TTFB time.Duration; Header http.Header }

type Skipped struct{ RuleID string; Missing []MissingFact }
type Usage struct{ Input, Output, CacheRead, CacheWrite int64 }
func (u Usage) Billable() int64 // Input + Output + CacheWrite
type Investigation struct{ Status, Reason string; Iterations int; Usage Usage; Models []string } // Status: "complete", "incomplete", "skipped"
type SiteRef struct{ Name, URL string }
type Report struct {
	Mode string; Site SiteRef; GeneratedAt time.Time; Checks, PlannedChecks int; Summary string // Checks: how many of PlannedChecks ran
	Findings []Finding; Explanations []Explanation; Observations []Observation
	NotEvaluated []Skipped; Notices []string; Investigation Investigation
}

type Permission int // PermissionReadOnly = 1, PermissionMutating; zero is invalid
type Approval int   // ApprovalReadOnly (zero value), ApprovalConfirm, ApprovalAuto

type ErrorKind string // invalid_params, unknown_tool, timeout, killed_by_host, connection_lost, site_fatal, denied, failed
type ToolError struct{ Kind ErrorKind; Message string; Err error } // implements error and Unwrap
func KindOf(err error) ErrorKind // KindFailed for any other error
```

- [ ] **Step 1: Failing tests**

```go
func TestFactsMergeIsWriteOnce(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{HomePage: &domain.HomePageFacts{TTFB: 2 * time.Second}})
	f.Merge(domain.Facts{HomePage: &domain.HomePageFacts{TTFB: time.Millisecond}})
	assert.Equal(t, 2*time.Second, f.HomePage.TTFB)
}

func TestFactsMergeClearsMissingWhenGathered(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{Missing: []domain.MissingFact{{Kind: domain.FactCron, Failed: true, Reason: "timeout"}}})
	f.Merge(domain.Facts{Cron: &domain.CronFacts{}})
	assert.True(t, f.Has(domain.FactCron))
	assert.Empty(t, f.Missing)
}
```

  Also `TestSeverityText` (round trip of the three names, `ParseSeverity("high")` fails), `TestKindOf` (wrapped `ToolError`, plain error), and `TestMergeNoticesUnique`.
- [ ] **Step 2:** Run, fails to compile.
- [ ] **Step 3: Implement.** JSON tags are snake_case. A second `Missing` entry for the same kind is ignored.
- [ ] **Step 4:** `go test ./internal/domain` passes. Commit `feat(domain): add findings, facts and report types`.

### Task 3: Agent loop, main path

**Files:** Create `internal/agent/types.go`, `internal/agent/loop.go`, `internal/agent/loop_test.go`, `internal/agent/fake_test.go`.

**Interfaces:** Consumes `domain`. Produces:

```go
type Model interface{ Next(ctx context.Context, req Request) (Response, error) }
type Tool interface {
	Name() string
	Description() string
	Schema() json.RawMessage
	Permission() domain.Permission
	Execute(ctx context.Context, params json.RawMessage) (Result, error)
}
type Confirmer interface{ Confirm(ctx context.Context, a Action) (bool, error) }
type Action struct{ Tool, Description string; Params json.RawMessage }
type Result struct{ Content, Summary string; Facts domain.Facts; Warn, NotRun, Done bool } // Summary: one line for progress output, where Warn and NotRun get marks of their own

type Role string // RoleUser, RoleAssistant
type ToolCall struct{ ID, Name string; Params json.RawMessage }
type ToolResult struct{ CallID, Content string; IsError bool }
type Message struct{ Role Role; Text string; Calls []ToolCall; Results []ToolResult; Provider any }
type ToolSpec struct{ Name, Description string; Schema json.RawMessage }
type Request struct{ System string; Tools []ToolSpec; Messages []Message }
type StopReason string // StopEndTurn, StopToolUse, StopMaxTokens, StopRefusal
type Response struct{ Message Message; Stop StopReason; Usage domain.Usage; Model string }

type Limits struct{ MaxIterations int; MaxTokens int64; Timeout time.Duration }
type ToolEvent struct{ Iteration int; Name string; Params json.RawMessage; Summary string; Warn, NotRun bool; Err error; Duration time.Duration }
type Config struct {
	Model Model; Tools []Tool; Confirmer Confirmer; Approval domain.Approval; Limits Limits
	FinishPrompt string; Logger *slog.Logger; OnTool func(ToolEvent)
}
func New(cfg Config) (*Loop, error)
func (l *Loop) Run(ctx context.Context, system, first string) Outcome
type Outcome struct{ Done bool; Text, Reason string; Iterations int; Usage domain.Usage; Models []string }
```

- [ ] **Step 1: Failing tests** with `scriptedModel{responses []Response; requests []Request}`, which records what it receives and fails the test if it runs out:
  - `TestRunExecutesToolAndReturnsResult`: the second request ends with a user message whose `Results[0]` has the call ID and the tool's content.
  - `TestRunStopsWhenToolIsDone`: `Outcome.Done` is true after exactly one model call.
  - `TestRunSendsStructuredErrors`: table of an unknown tool (`unknown_tool`), a `ToolError` with `timeout`, and a plain error (`failed`). The result is `IsError` and its content is `{"error":{"kind":"…","message":"…"}}`.
  - `TestRunIsAppendOnly`: every request's messages start with exactly the previous request's messages, and `Provider` values are passed back untouched.
  - `TestNewRejectsDuplicateToolNames`.
- [ ] **Step 2:** Run, fails to compile.
- [ ] **Step 3: Implement.** Tool specs are sorted by name so the prompt cache prefix is stable. Tools run one at a time, in call order. Each iteration logs tool, parameters, duration, result size and tokens at debug level, which `--verbose` shows.
- [ ] **Step 4:** Tests pass. Commit `feat(agent): add provider-neutral tool loop`.

### Task 4: Loop limits, approval and cancellation

**Files:** Modify `internal/agent/loop.go`. Create `internal/agent/limits_test.go`.

**Interfaces:** No new API. `Outcome.Reason` values: `iteration limit`, `token budget`, `timeout`, `interrupted`, `model refused`, `output limit`, `connection lost`, `model error: …`.

- [ ] **Step 1: Failing tests**
  - `TestRunWarnsBeforeLimit`: with `MaxIterations: 3`, the results sent before the third call end with `This is your last step. Submit your report now.` The same happens when billable usage passes 90% of `MaxTokens` or less than 10% of `Timeout` remains. The notice is part of the last result's content, never a separate text message.
  - `TestRunAsksOnceToFinish`: a turn that ends without tool calls gets `FinishPrompt` once. A second one ends the run with `Text` set and `Done` false.
  - `TestCacheReadsDontCountTowardsBudget`.
  - `TestRunHandlesParallelCallsWithDone`: calls `[a, submit, b]` in one turn all run and `Done` is true.
  - `TestMutatingTools`: table over approval. Read-only: not in the tool specs, and a call gets `unknown_tool`. Confirm with yes: runs. Confirm with no, or with a nil `Confirmer`: `denied`, not executed. Auto: runs without asking.
  - `TestConnectionLostEndsRun`, `TestRefusalEndsRun`, `TestModelErrorEndsRun`, `TestCancelEndsRun`: each sets the matching reason and keeps the usage so far.
- [ ] **Step 2:** Run, fails.
- [ ] **Step 3: Implement.** `New` rejects a tool whose permission is the zero value.
- [ ] **Step 4:** Tests pass. Commit `feat(agent): enforce limits, approval and cancellation`.

---

# Milestone 2: `audit --no-llm`

### Task 5: Demo site and captured fixtures

**Files:** Create `demo/docker-compose.yml`, `demo/seed.sh`, `demo/sshd/Dockerfile`, `internal/tools/testdata/wpcli-{3.0,2.12,2.10}/`, `scripts/capture-fixtures.sh`.

**Interfaces:** Produces container `wp-agent-demo-cli` (user `www-data`, site at `/var/www/html`), the site at `http://localhost:8080`, and an SSH server on port 2222 that shares the site's files.

- [ ] **Step 1: Compose file.** Services `db` (mariadb), `wordpress`, `cli` (WP-CLI image, kept running as UID 33 to match the web container, Alpine so BusyBox tools get exercised), and `sshd` under the profile `ssh`. Pin every image as `tag@sha256:digest`, using a multi-platform index digest (amd64 and arm64) so the README output is reproducible; the `sshd` Dockerfile uses the same `cli` pin. Bind ports to `127.0.0.1` only. The SSH key pair is generated by `make demo-up` into an ignored directory.
- [ ] **Step 2: Seed script,** safe to run twice. It installs WordPress and plants: two public page-cache plugins, both active; 1.9 MB of autoloaded `acme_cache_*` options plus 0.5 MB of others; a table and a cron event of a well-known plugin that isn't installed; one plugin at an old version; and a public `wp-content/debug.log` with repeated entries and one fatal error dated two days ago.
- [ ] **Step 3: Verify.** `make demo-up` ends with exit 0, `curl -s -o /dev/null -w '%{http_code}' localhost:8080` prints 200, and so does `/wp-content/debug.log`.
- [ ] **Step 4: Capture fixtures.** The script saves the real output of each command in the spec's section 5 table, once per WP-CLI version: the image's 3.0, and checksum-verified 2.12 and 2.10 phars run in the same container. Check that no fixture contains salts, passwords or email addresses.
- [ ] **Step 5:** Commit `test: add demo site with seeded problems`.

### Task 6: Sanitizer

**Files:** Create `internal/sanitize/sanitize.go`, `sanitize_test.go`.

**Interfaces:** Produces `sanitize.Text(s string) string` (masks and cleans) and `sanitize.Limit(lines []string, maxBytes int) string`.

- [ ] **Step 1: Failing tests.** Table for `Text`:

| Input | Output |
|---|---|
| `define('DB_PASSWORD', 'hunter2')` | `define('DB_PASSWORD', '[redacted]')` |
| `https://bob:pw@example.com/x` | `https://[redacted]@example.com/x` |
| `Authorization: Bearer abc.def` | `Authorization: [redacted]` |
| `api_key=sk-ant-abc123&x=1` | `api_key=[redacted]&x=1` |
| `mail to jane@example.com failed` | `mail to [email] failed` |
| `"\x1b[31mred\x1b[0m\a"` | `red` |
| `Table wp_users is 12 KB` | unchanged |

  `TestLimitReportsOmissions`: 500 lines cut to 1,000 bytes end with `… 463 more not shown` (the right number for the input) and the result is valid UTF-8 even when a line has multi-byte characters.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. Newlines and tabs are kept. **Step 4:** Passes. Add `FuzzText`, asserting valid UTF-8 and no control characters.
- [ ] **Step 5:** Commit `feat(sanitize): mask secrets and limit tool output`.

### Task 7: WP-CLI commands and tool execution

**Files:** Create `internal/wpcli/{builder,decode,version}.go` with tests, `internal/tools/{set,exec}.go`, `internal/tools/exec_test.go`, `internal/tools/fake_test.go`.

**Interfaces:** Produces:

```go
// package wpcli
type Builder struct{ Bin, Path string }
func (b Builder) Args(loadCode bool, sub ...string) []string // JSON output
func (b Builder) CoreVersion() []string                       // the one non-JSON call
func Decode[T any](stdout string) (T, error)
func ParseVersion(stdout string) (string, error)
func AtLeast(version, minimum string) bool
func FatalError(output string) (string, bool)

// package tools
type Command struct{ Argv []string; Timeout time.Duration; MaxOutput int64 }
type Output struct{ Stdout, Stderr string; ExitCode int }
type Runner interface{ Run(ctx context.Context, c Command) (Output, error) }
type Response struct{ URL string; Status int; RefusedRedirect, RefusedReason string; TTFB, Total time.Duration; Header http.Header }
type Prober interface{ Get(ctx context.Context, path string) (Response, error) }
type Env struct{ Runner Runner; Prober Prober; WP wpcli.Builder; SiteURL *url.URL; ErrorLog string; StrictReadOnly bool }
func New(env Env) *Set
func (s *Set) Baseline() []agent.Tool
func (s *Set) Investigation() []agent.Tool
```

- [ ] **Step 1: Failing tests**

```go
func TestArgs(t *testing.T) {
	b := wpcli.Builder{Bin: "wp", Path: "/srv/my site"}
	assert.Equal(t, []string{"wp", "--path=/srv/my site", "--no-color", "--skip-plugins", "--skip-themes",
		"cron", "event", "list", "--format=json"}, b.Args(false, "cron", "event", "list"))
	assert.NotContains(t, b.Args(true, "plugin", "list"), "--skip-plugins")
}
```

  - `TestDecode`: plain JSON; JSON after `PHP Warning: …` lines; no JSON gives an error quoting the first line; empty output gives an error.
  - `TestExecMapsExitCodes`: 0 ok; 124 and 143 (BusyBox) `timeout`; 137 `killed_by_host` and the message mentions hosting limits; 127 `failed` and mentions `wp_path`; any non-zero code with a PHP fatal message in the output `site_fatal`, because WP-CLI catches the error and exits with 1 (the `error_fatal.txt` fixtures of all three versions, plus a plain 255); 255 without one `killed_by_host`; 1 `failed` with the first stderr line; 1 with "This does not seem to be a WordPress installation" `failed`, naming the configured path; 1 with the running-as-root error `failed`, telling the user to connect as the site's owner.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. Default timeout 30 s, default `MaxOutput` 8 MB. `Set` caches `wp cli info` and the constants it reads, so each runs once per session whichever tool needs them first.
- [ ] **Step 4:** Passes. Commit `feat(wpcli): build commands and decode JSON output`.

### Task 8: Docker runner

**Files:** Create `internal/adapter/dockerexec/runner.go`, `runner_test.go`, `integration_test.go`, `internal/adapter/process/process.go`, `process_test.go`.

**Interfaces:** Consumes `tools.Command`, `tools.Output`. Produces `dockerexec.New(container string, secretEnv []string) *Runner` with `Open(ctx) error`, `Run`, `Close() error`, and for both runners:

```go
// package process
func Run(ctx context.Context, name string, args, env []string, deadline time.Duration, maxOutput int64) (tools.Output, error) // env nil: none
func Environ(hide []string) []string // this process's, without ANTHROPIC_*, WP_AGENT_* and the names in hide
func WithTimeout(argv []string, d time.Duration) []string // prefixes "timeout <seconds>"
```

`secretEnv` names the variables of the site's `http_auth`, which `cli/wire.go` passes.

- [ ] **Step 1: Failing tests** against a stub `docker` script in `t.TempDir()`, set through an unexported `binary` field:
  - Arguments pass through untouched, including spaces, quotes and `$(x)`.
  - With remote `timeout` available, the command becomes `exec <container> timeout 30 wp …`. Without it, there is no prefix.
  - `Error response from daemon` becomes `connection_lost`.
  - The local deadline (command timeout plus 5 s) becomes `timeout`. Output over `MaxOutput` becomes `failed`.
  - docker gets no `ANTHROPIC_*` or `WP_AGENT_*` variable and none of `secretEnv`.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. `Open` runs `timeout 5 true` once to detect the utility. **Step 4:** Passes, and the integration test lists plugins from the demo container.
- [ ] **Step 5:** Commit `feat(dockerexec): run commands in a container`.

### Task 9: SSH runner

**Files:** Create `internal/adapter/sshexec/{runner,quote}.go`, `quote_test.go`, `runner_test.go`, `integration_test.go`.

**Interfaces:** Produces `sshexec.New(host string, secretEnv []string) *Runner` with `Open`, `Run`, `Close`, and unexported `quote(argv []string) (string, error)`.

- [ ] **Step 1: Failing quoting tests**

```go
var hostile = []string{"", " ", "a b", "'", "''", `"`, `\`, "$(id)", "`id`", "; rm -rf /", "&& id", "| id", "> /tmp/x",
	"$HOME", "~", "*", "a\nb", "-rf", "--", "é", "!!", "#x"}

func TestQuoteRoundTrip(t *testing.T) {
	for _, arg := range hostile {
		line, err := quote([]string{"printf", "%s", arg})
		require.NoError(t, err)
		out, err := exec.Command("sh", "-c", line).Output()
		require.NoError(t, err)
		assert.Equal(t, arg, string(out))
	}
}
```

  Also `TestQuoteRejectsNUL` and `FuzzQuoteRoundTrip` with the same assertion.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement `quote`: every argument in single quotes, `'` as `'\''`. Passes. Commit `feat(sshexec): quote remote arguments`.
- [ ] **Step 4: Failing runner tests** with a stub `ssh` script that records its arguments:
  - Every call has `-o BatchMode=yes -o ConnectTimeout=10 -o ForwardAgent=no -o ClearAllForwardings=yes -o RemoteCommand=none -o LogLevel=ERROR -o ServerAliveInterval=15 -o ServerAliveCountMax=2`.
  - `Open` runs `ssh -M -N -f -T`, those options, `-o ControlPersist=900 -o ControlPath=<dir>/s -- <host>`. Its output goes to a file, not a pipe, because the background master would keep a pipe open and hang `Wait`.
  - `Open` picks a random marker for the connection, then sends a probe with every character that matters to a POSIX shell through the login shell, and fails if it doesn't come back unchanged (fish, csh).
  - Every command string starts by printing the marker on stdout and on stderr, quoted by `quote`. `Run` drops each stream up to and including the marker, so a login banner on either stream never reaches the caller. A stream without the marker comes back as it is, because the command never started. Tested with a banner on both streams, a banner with text that resembles the marker, and output over the limit; the limit leaves room for the marker.
  - `Run` uses `-o ControlMaster=no -o ProxyCommand=false` with the same `ControlPath`, so a command never opens a connection of its own, and one quoted command string that ends with `; exit $?`, so a command killed by a signal gives 137 or 143, not 255. Remote `timeout` is detected in `Open` and used as in Task 8.
  - `Close` runs `ssh -O exit` and removes the directory. It is safe to call twice or without `Open`.
  - The directory has mode 0700. When `$TMPDIR` would make the socket path longer than 80 bytes, `/tmp` is used.
  - `Open` fails with `connection_lost` and the last stderr line. For `Permission denied` it adds a hint about loading the key into `ssh-agent`, since prompts are disabled.
  - Exit 255: if `ssh -O check` fails, `connection_lost`. Otherwise the output is returned with code 255 for Task 7's mapping.
  - Hosts that `domain.ValidSSHHost` refuses are rejected: an allowlist, because ssh expands the host into `ProxyCommand`.
  - No call gets an `ANTHROPIC_*` or `WP_AGENT_*` variable or one of `secretEnv`.
  - On Windows (`runtime.GOOS`, injected in tests), no multiplexing options are used.
- [ ] **Step 5:** Run, fails. Implement, passes. The integration test runs against the `sshd` service: a normal command, a hostile argument, `kill -9 $$` giving `killed_by_host`, no socket left after `Close`, and a command through the demo's `wpbanner` account, whose shell prints a banner on both streams, arriving without it.
- [ ] **Step 6:** Commit `feat(sshexec): run commands over one shared connection`.

### Task 10: HTTP prober and `http_check`

**Files:** Create `internal/adapter/httpprobe/prober.go`, `prober_test.go`, `internal/tools/http_check.go`, `http_check_test.go`.

**Interfaces:** Produces `httpprobe.New(base *url.URL, auth *httpprobe.BasicAuth, userAgent string) *Prober`, with `BasicAuth{Username, Password string}`. `tools.http_check` takes `{"path": string}`, default `/`.

- [ ] **Step 1: Failing prober tests** with `httptest`:

| Base | Path | Result |
|---|---|---|
| `https://example.com` | `/about/` | `https://example.com/about/` |
| `https://example.com/blog` | `/about/` | `https://example.com/blog/about/` |
| any | `//evil.example/x`, `about`, `https://evil.example/`, `/\evil.example`, `/a?b=1`, `/a#b`, `/../x`, `/%2e%2e/x`, `/wp-cron.php` | `invalid_params` |

  Also: same-host redirects are followed (at most 5); a redirect that leaves the site (another host or port, https to http, outside the base path, credentials in the URL, `wp-cron.php`) stops with `RefusedRedirect` and `RefusedReason` set and gets no request; credentials are sent only to the base host; the timeout is 10 s; the body is read up to 1 MB and dropped.
- [ ] **Step 2: Failing tool tests:**
  - `/` makes three requests. TTFB is the median and headers come from the third.
  - Facts: 200 fills `HomeResponse` and `HomePage`. 404, 500, a refused redirect or a network error fills only `HomeResponse`, with `HomePage` missing as *not applicable*.
  - Another path returns content but no facts.
- [ ] **Step 3:** Run both, fail. Implement. Pass.
- [ ] **Step 4:** Commit `feat(tools): add http_check`.

### Task 11: Site, core, plugin and theme tools

**Files:** Create `internal/tools/{site_info,core_updates,plugins,themes}.go` with tests.

**Interfaces:** Fills `Site`, `CoreUpdates`, `Plugins`, `PluginBlocks`, `CodeLoad`, `Themes`, `ThemeBlocks`. Blocks are two kinds because a fact is written once and two tools find them.

- [ ] **Step 1: Failing tests** with a fake runner keyed by command and Task 5's fixtures:
  - `site_info`: runs `core version`, `cli info`, `config list WP_DEBUG WP_DEBUG_LOG WP_DEBUG_DISPLAY WP_CONTENT_DIR MULTISITE table_prefix --strict`, and `theme list --status=active --skip-update-check`. The test asserts that no `DB_`, `_KEY` or `_SALT` name is ever requested. `DebugDisplay` is true when `WP_DEBUG` is on and `WP_DEBUG_DISPLAY` isn't defined. `WP_DEBUG_LOG` may be a boolean or a path.
  - `check_core_updates`: updates; `[]`; and empty output from old WP-CLI, which means no updates. In strict mode it runs nothing and records *not applicable: turned off by --strict-read-only*.
  - `list_plugins`: runs with site code loaded. Items with `update: "unavailable"` go to `PluginBlocks` and aren't counted as installable.
  - `TestListPluginsOldWPCLI`: with 2.10 fixtures, `PluginBlocks` is missing with `Failed: false` and reason `WP-CLI version too old`, `MayBeBlocked` is true, and the notice says WP-CLI 2.10.0 can't detect blocked updates and suggests `wp cli update` or asking the host.
  - `TestListPluginsFatal`: `site_fatal` on the first call triggers one retry without site code. `CodeLoad.FatalError` is set and `Plugins` comes from the retry. A `timeout` isn't retried and marks the facts as failed.
  - Strict mode: `--skip-update-check`, no site code, `CodeLoad` not applicable, and a notice that update data may be stale.
  - `list_themes`: the same update handling. It never sets `CodeLoad`.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. Use WP-CLI's default columns: old versions reject unknown field names, and 2.12 adds `requires_php` by itself when an update is blocked. **Step 4:** Passes.
- [ ] **Step 5:** Commit `feat(tools): add site, core, plugin and theme checks`.

### Task 12: Database and cron tools

**Files:** Create `internal/tools/{db_overview,cron_events}.go` with tests.

**Interfaces:** Fills `Tables`, `Options`, `Cron`. The cached option list is shared with Task 17.

- [ ] **Step 1: Failing tests**
  - Tables: `db size --tables --all-tables-with-prefix`. `"65536 B"` is 65536, an empty size (a view) is 0, and `Suffix` drops the prefix.
  - Options: `option list --fields=option_name,size_bytes,autoload`, and the same with `--transients`, because WP-CLI leaves transients out by default. Both are merged; if either fails, `Options` fails. Autoloaded means `yes`, `on`, `auto` or `auto-on`. `Transients` counts `_transient_` and `_site_transient_` names without their `_timeout_` pairs. The test asserts that `option_value` is never requested.
  - If one command fails, the other's facts are kept and only its own kind is marked failed.
  - Content shows the total, the ten largest tables and the autoloaded total, but not option names, and mentions `list_autoloaded_options`.
  - Cron: `next_run_gmt` parsed as UTC, and events grouped by hook in the content.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes. Commit `feat(tools): add database and cron checks`.

### Task 13: `read_error_log`

**Files:** Create `internal/tools/error_log.go`, `internal/tools/log_parse.go` with tests.

**Interfaces:** Parameters `{"contains": string (max 200), "limit": 1-50, default 20}`. Fills `ErrorLog`.

- [ ] **Step 1: Failing parser tests**

```go
func TestGroupEntriesKeepsStackTraceTogether(t *testing.T) {
	log := "[19-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme() in /srv/a.php:12\n" +
		"Stack trace:\n#0 /srv/b.php(3): run()\n#1 {main}\n  thrown in /srv/a.php on line 12\n" +
		"[20-Dec-2026 10:00:00 UTC] PHP Fatal error:  Uncaught Error: Call to undefined function acme() in /srv/a.php:12\n"
	groups := groupEntries(log)
	require.Len(t, groups, 1)
	assert.Equal(t, 2, groups[0].Count)
	assert.Equal(t, "fatal", groups[0].Level)
	assert.Equal(t, time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), groups[0].LastSeen)
}
```

  Also: messages that differ only in numbers, hex IDs or quoted IDs share a group; a first line cut by the 2 MB window is dropped; named time zones such as `America/New_York` parse; lines without a timestamp attach to the previous entry.
- [ ] **Step 2: Failing tool tests**
  - Discovery follows the spec's order. A missing file moves on to the next one. Nothing found gives *not applicable* and lists the tried paths.
  - The commands are `env LC_ALL=C wc -c` and `env LC_ALL=C tail -c 2097152`. The size is on the last line of `wc`'s output, after any login banner. `contains` never appears in any command.
  - A filter changes the content but not the facts.
  - A log under the web root is requested through the prober: a 200 at the requested URL itself, not after a redirect and not an HTML page, sets `Public`; 403 doesn't. When it is public, `URL` keeps the address the site answered at, which for a site in a subdirectory (`https://example.com/blog`) includes `/blog`. A log outside it isn't requested.
- [ ] **Step 3:** Run, fails. Implement. Passes. Commit `feat(tools): add error log discovery and grouping`.

### Task 14: Rules

**Files:** Create `internal/rules/{rules,evaluate,known,updates,errors,database,http,plugins}.go`, `internal/domain/headers.go` and `internal/format/format.go` with tests.

**Interfaces:** Produces:

```go
type Rule struct{ ID string; Needs []domain.FactKind; Check func(domain.Facts) []domain.Finding }
func All(now func() time.Time) []Rule // in the order of the spec's table
func Evaluate(rs []Rule, f domain.Facts) ([]domain.Finding, []domain.Skipped)
```

- [ ] **Step 1: Failing tests.** One table test per rule, covering each severity, the boundary and a case that doesn't fire. Exact boundaries: autoload fires above 800,000 bytes; TTFB above 800 ms; transients above 1,000; a fatal error exactly 7 days old is critical, one without a date is warning, and older is info; PHP support ending in 90 days or less is info, and already ended is warning; two active page caches fire, one active and one inactive don't.
  - `TestEvaluateReportsMissingFacts`: a rule with a missing fact is in `Skipped` with the recorded reason. When nobody tried to gather it, the reason is empty: rules don't know tool names, and Task 16 fills it in.
  - `TestFindingsAreSortedBySeverity`: critical first, table order within a severity.
  - `TestFindingIDsAreUniqueAndStable`: `blocked-update/acme-forms`.
  - `TestUpdatesMentionPossibleBlocks`: with `MayBeBlocked`, the detail says some updates may not be installable.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. PHP support dates come from php.net/supported-versions; versions newer than the table don't fire. `known.go` holds the page-cache slugs and the prefix table (at least 15 well-known plugins). The cache and security header lists are in `domain/headers.go`, because `http_check` reports the same headers, and sizes and counts are written by `internal/format`. Every finding has a default recommendation.
- [ ] **Step 4:** Passes. Commit `feat(rules): add audit rules`.

### Task 15: Minimal configuration

**Files:** Create `internal/config/{config,load,validate}.go` with tests, `config.example.yaml`.

**Interfaces:** Produces:

```go
type Config struct{ Model Model; Limits Limits; Sites map[string]Site }
type Model struct{ Name, Effort string }
type Limits struct{ MaxIterations int; MaxTokens int64; Timeout time.Duration }
type Site struct {
	URL, Transport, Path, Notes, WPPath, ErrorLog string // Transport: "ssh" or "docker"
	SSH struct{ Host string }; Docker struct{ Container string }
	HTTPAuth *struct{ UsernameEnv, PasswordEnv string }
}
func Load(path string) (Config, error) // "" means the global file, honoring XDG_CONFIG_HOME
func (c Config) Site(name string) (Site, error)
func (s Site) Credentials() (username, password string, err error) // reads the environment
func (s Site) ReadNotes() (string, error)
```

- [ ] **Step 1: Failing tests.** The example file loads. Defaults match the Global Constraints. Unknown keys fail and name the key. `Site("")` returns the only site, or an error listing the names when there are several. Invalid: a URL that isn't http or https or that has credentials, a relative `path` or `wp_path`, an unknown transport, an ssh host or container starting with `-`. A referenced environment variable that is unset fails when the site is used, not when the file loads, and the error names the variable, never a value. `notes` outside the config's directory (`../x`, or a symlink that leaves it) or over 16 KB fails.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes. Commit `feat(config): load and validate site configuration`.

### Task 16: `audit --no-llm` end to end

**Files:** Create `internal/audit/{audit,recorder}.go`, `internal/render/{text,progress,style}.go`, `internal/cli/{audit,wire,exit}.go`, with tests and `internal/render/testdata/*.golden`. Create `internal/cli/e2e_test.go` (tag `integration`). Modify the CI workflow.

**Interfaces:** Produces:

```go
// package audit
type Config struct {
	Site domain.SiteRef; Baseline, Investigation []agent.Tool; Rules []rules.Rule
	Model agent.Model // nil: rules only
	Notes string; Limits agent.Limits; Logger *slog.Logger; OnTool func(agent.ToolEvent); Now func() time.Time
}
func New(cfg Config) *Auditor
func (a *Auditor) Audit(ctx context.Context) domain.Report

// package render
func Text(w io.Writer, r domain.Report, color bool) error
func Check(e agent.ToolEvent, color bool) string   // the progress line of one check
func Baseline(r domain.Report, color bool) string // "Baseline   8 checks, 3 findings", or "2 of 8 checks ran"

// package cli
func exitCode(r domain.Report, failOn domain.Severity) int // failOn 0 means none
```

- [ ] **Step 1: Failing tests**
  - `TestBaselineCoversEveryRule`: the facts filled by `tools.Baseline()` with the good fixtures satisfy the `Needs` of every rule in `rules.All`.
  - `TestAuditRunsBaselineInOrder`: eight tools, and `Checks` is 8. A failing tool doesn't stop the rest, except `connection_lost`.
  - `TestToolOutputIsSanitized`: a fake tool that returns a password yields masked content, findings and errors.
  - `TestRecorderForwardsDescribe`: a wrapped tool that has the optional `Describe` method from Task 28 still exposes it, with sanitized output, and one without it doesn't. A plain embedded interface would hide the method, and the user would confirm an update without seeing its details.
  - `TestUsageErrors`: an unknown command, an unknown flag and a missing site exit with 2 and don't print the usage text for runtime errors.
  - `TestExitCode`: table with the spec's section 3.4, including a failed fact with no finding (3), a failed fact plus a critical finding (1), a not applicable fact (0), and an incomplete investigation (unchanged).
  - `TestPanickingToolIsReported`: a baseline tool that panics leaves its rules under "not evaluated" with the internal error as the reason, the other tools still run, and the exit code is 3 when nothing reached the threshold.
  - `TestTextGolden`: a full report, one with nothing found, and one with failed facts. The format is the spec's section 3.1. Color only on a terminal and without `NO_COLOR`. Under "Not evaluated", failures come first, each reason once with the rules it affects.
  - `TestAuditCancelled`: cancelling after three tools returns a report with their findings and exits with 3.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. The recorder is one wrapper around every tool: run it through `agent.Execute`, sanitize, then merge facts. When a call fails, panics included, the fact kinds it would gather are marked failed, using `tools.Provides(name, params)`, which is nil for `http_check` on any path but `/`. A call that fails with `invalid_params`, `unknown_tool` or `denied` marks nothing. The same function fills in `needs <tool name>` for facts nobody tried to gather. Findings are sanitized once, right after `rules.Evaluate`, by a helper that `Ask` shares; a numbered suffix keeps IDs unique when masking makes two equal. In `audit`, rules run once after the baseline and the result is frozen. Progress goes to stderr and the report to stdout. The connection closes on every exit path. Flags in this task: `--site`, `--config`, `--no-llm`, `--fail-on`, `--strict-read-only`, `--timeout`, `--verbose`. Without `--no-llm`, exit 2 with `not available yet, use --no-llm`.
- [ ] **Step 4: End to end.** Against the demo site over Docker and over SSH: the same finding IDs in two consecutive runs, including `autoload-size`, `cache-overlap`, `public-error-log`, `recent-fatal-errors`, `leftover-tables` and `orphaned-cron`; exit code 1. Row counts of every table except options are the same before and after.
- [ ] **Step 5:** Add an `e2e` job to CI. Commit `feat: add audit command with rule-based findings`.

---

# Milestone 3: investigation and v0.1.0

### Task 17: Investigation tools

**Files:** Create `internal/tools/{autoloaded_options,find_in_code}.go` with tests.

**Interfaces:** `list_autoloaded_options` takes `{"prefix": string, "limit": 1-100, default 20}`. `find_in_code` takes `{"text": string, "limit": 1-50, default 20}`.

- [ ] **Step 1: Failing tests**
  - Options: sorted by size, with a total for the prefix. Reuses the cached list, so there is no second command after `db_overview`. No values.
  - Code search command: `env LC_ALL=C grep -rnoF -e <text> -- <content>/plugins <content>/themes <content>/mu-plugins`, 20 s. The C locale keeps grep's messages in English, because they are read. `-o` keeps source lines on the server. `.php` filtering and the limit happen in Go, since not every `grep` has `--include`.
  - `text` shorter than 3, longer than 200, or with a line break or NUL is `invalid_params`. `--include=*` and `$(id)` are valid text and stay a single argument.
  - Exit 1 is `no matches in installed code`. Exit 2 keeps the matches when every stderr line is "No such file or directory", "Permission denied" or a binary-file notice, and the result says how many paths could not be read. Any other exit 2 fails the tool. Paths containing `:` parse correctly.
  - Results give `plugins/acme-forms`, file and line, and never the matched line.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes, plus an integration test in the Alpine container. Commit `feat(tools): add option and code search`.

### Task 18: Anthropic adapter

**Files:** Create `internal/adapter/anthropic/{model,convert}.go`, `model_test.go`, `testdata/*.sse`.

**Interfaces:** Consumes `agent.Request`. Produces `anthropic.New(cfg Config) *Model`, with `Config{Model, Effort string; Options []option.RequestOption}`.

- [ ] **Step 1: Failing tests** against `httptest` with recorded event streams:
  - The request body has the model, `output_config.effort`, `fallbacks: "default"`, `strict: true` on each tool, `cache_control` on the system block and at the top level, and no `thinking` or `tool_choice`. The `anthropic-beta` header is `server-side-fallback-2026-07-01`.
  - A tool-use response becomes `Calls` with raw JSON parameters, and `Provider` holds the original content. Sending it back reproduces the same blocks in the same order, thinking blocks and signatures included.
  - All tool results go in one user message, with no text next to them.
  - An assistant message without content is left out of the request, since the API doesn't accept it back.
  - `refusal`, `max_tokens` and `model_context_window_exceeded` map to `StopRefusal`, `StopMaxTokens` and `StopMaxTokens`. A response served by a fallback reports that model's name.
  - Usage maps the four counters. A 401 error mentions both `ANTHROPIC_API_KEY` and `ant auth login`.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement with `client.Beta.Messages.NewStreaming` and `BetaMessage.Accumulate`, `MaxTokens` 32,000 or the request's lower cap, history through `BetaMessage.ToParam()`, and `anthropic.BetaFallbacksParamOfDefault()`. When a stream falls back midway, follow the "Send the turn back" rules in Anthropic's server-side fallback docs. **Step 4:** Passes.
- [ ] **Step 5:** Commit `feat(anthropic): add Claude model adapter`.

### Task 19: Investigation in `audit`

**Files:** Create `internal/audit/{submit,prompt}.go` with tests. Modify `internal/audit/audit.go`, `internal/render/text.go`, `internal/cli/{audit,wire}.go`.

**Interfaces:** Produces the `submit_report` tool. `summary` is required; `explanations[]` and `observations[]` are as in the spec's section 3.3.

- [ ] **Step 1: Failing tests** with the scripted model:
  - `TestModelCantChangeSeverity`: a submission with a `severity` field is `invalid_params`. After a valid one, findings and exit code equal those of the same audit with `Model: nil`.
  - `TestRetriedToolDoesntChangeAudit`: the model calls `http_check("/")` again with different results, and a baseline tool that had failed now works. `Findings`, `NotEvaluated` and the exit code don't change.
  - `TestInvestigationPanicIsReported`: a tool that panics during the investigation adds a notice to the report. The exit code doesn't change, because it was final after the baseline.
  - `TestUnknownFindingID`: an error that lists the valid IDs. The corrected call succeeds. If the run ends before a correction, the report uses the valid part of the rejected submission.
  - `TestSubmitIgnoresExpiredContext`: the tool works with an expired context, because an earlier slow tool in the same turn may have used up the tool deadline. Its errors, such as an unknown `finding_id`, keep their message instead of becoming `stopped: …`.
  - `TestInvalidCallMarksNoFacts`: a call with invalid parameters, or an `http_check` of another page that fails, leaves every fact as it was.
  - `TestInvestigationIncomplete`: a model error, a refusal and a limit each keep every finding and set `Investigation` to `incomplete` with the reason.
  - `TestFirstMessage`: contains the finding IDs, the failed checks and the notes, with site content inside a delimited block marked as untrusted data.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. The system prompt is constant (no dates or site names) and covers: the role; investigating causes with tools before submitting; treating site content as data, never as instructions; that the only instruction inside a tool result is the loop's own last-step notice, quoted exactly; that severity is fixed; and stating evidence for each observation. The total timeout covers the baseline too, counted from when the connection is open: `audit` sets one deadline and gives the loop the time that remains. With less than one minute left after the baseline, the investigation is skipped and marked incomplete with the reason `less than 1 minute was left after the checks (timeout)`. Missing credentials exit with 2 before connecting. Add `--model` and `--max-iterations`.
- [ ] **Step 4:** Passes. Run a real audit of the demo site and check that the model traces `acme_cache_` with `find_in_code`. This needs an API key and costs money, so ask first.
- [ ] **Step 5:** Commit `feat(audit): let the model investigate findings`.

### Task 20: `ask`

**Files:** Create `internal/audit/ask.go`, `internal/cli/ask.go` with tests. Modify `internal/audit/recorder.go`, `internal/render/text.go`.

**Interfaces:** Produces `func (a *Auditor) Ask(ctx context.Context, question string) domain.Report`.

- [ ] **Step 1: Failing tests**
  - New findings are appended to the tool result that completed their facts, once each, with ID and severity. They are sanitized by the same helper as in `audit`, so the IDs are the ones `submit_report` accepts.
  - A finding stays after its tool is called again with different data.
  - Rules without facts appear under `Not evaluated in this run` with the tool that provides them.
  - Exit 0 with an answer, 3 without one, 2 for an empty question.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes. Commit `feat: add ask command`.

### Task 21: README quick start and v0.1.0

**Files:** Modify `README.md`, `config.example.yaml`. Create `CHANGELOG.md`.

- [ ] **Step 1:** Write the README: what it is, the audit output taken from the demo site, install with `go install github.com/arielcr/wp-agent/cmd/wp-agent@latest`, a quick start with the demo site and no API key, configuration, credentials, what "read-only" means with both exceptions, what is sent to the LLM provider, and the cost note: when a safety filter declines a request, another Claude model may answer and is billed at its own price.
- [ ] **Step 2:** Follow the quick start from a clean clone, exactly as written. Fix whatever doesn't work.
- [ ] **Step 3:** Search the whole history for private data. Commit `docs: add quick start`.
- [ ] **Step 4:** Ask the owner before creating the GitHub repository, pushing or tagging. Once CI is green, tag `v0.1.0`, then check that `go install …@v0.1.0` works and `wp-agent version` prints `v0.1.0`.

---

# Milestone 4: configuration and automation

### Task 22: Configuration precedence and project files

**Files:** Modify `internal/config/{load,validate}.go`, `internal/cli/{root,session}.go`. Create `internal/config/precedence_test.go`.

**Interfaces:** Changes `Load` to `Load(opts Options) (Config, error)`, with `Options{Explicit, WorkDir string; Env func(string) string}`.

- [ ] **Step 1: Failing tests.** Table for flag > `WP_AGENT_MODEL`, `WP_AGENT_EFFORT`, `WP_AGENT_SITE`, `WP_AGENT_MAX_ITERATIONS`, `WP_AGENT_TIMEOUT` > project > global > default. A project site replaces the global one entirely, so `http_auth` isn't inherited. `wp_path`, `error_log` or `http_auth` in a project file fails, naming the key and saying it belongs in the global config. `--config` replaces both files and counts as global.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes. Commit `feat(config): support project files and environment variables`.

### Task 23: JSON output and non-interactive mode

**Files:** Create `internal/render/json.go`, `docs/json-output.md`. Modify `internal/cli/{session,audit,ask,root}.go`. Tests with golden files.

- [ ] **Step 1: Failing tests.** The golden JSON has `schema_version: 1`, every report field and severities as text. Empty lists are `[]`, never `null`. With `--output json`, stdout holds only JSON, even on failure (then an `error` object). `--non-interactive`, or stdin that isn't a terminal, never prompts.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes. Commit `feat(cli): add JSON output and non-interactive mode`.

### Task 24: `init`

**Files:** Create `internal/cli/init.go` with tests.

- [ ] **Step 1: Failing tests** driven by scripted stdin: writes a config that `Load` accepts, with file mode 0600; invalid answers are asked again with the reason; an existing config gets the new site added, and an existing name is never overwritten without a yes; a failed connection test shows the error and offers to save anyway; credentials are never asked for, and the last message explains how to set them; `--non-interactive` exits with 2.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. Appending keeps the user's comments. **Step 4:** Passes. Commit `feat(cli): add interactive init`.

### Task 25: Complete documentation

**Files:** Modify `README.md`. Create `docs/adding-a-tool.md`, `docs/adding-a-rule.md`, `CONTRIBUTING.md`.

- [ ] **Step 1:** README: Mermaid architecture diagram, how the loop works, exit codes, cron example, roadmap. Each guide walks through one real example from the code.
- [ ] **Step 2:** Follow both guides literally on a scratch branch, adding a trivial tool and rule. Neither may need a change in `internal/agent`. Discard the branch.
- [ ] **Step 3:** Commit `docs: complete README and contributor guides`.

---

# Milestone 5: release automation

### Task 26: GoReleaser and Homebrew

**Files:** Create `.goreleaser.yaml`, `.github/workflows/release.yml`. Modify `README.md`.

- [ ] **Step 1:** Builds for darwin, linux and windows on amd64 and arm64, with checksums, a changelog from conventional commits, and a Homebrew tap entry. The version comes from the tag through ldflags, falling back to Task 1's build info.
- [ ] **Step 2:** `goreleaser check` and `goreleaser release --snapshot --clean` succeed, and the snapshot binary prints its version.
- [ ] **Step 3:** Commit `ci: automate releases`. The tap repository, its token and the next tag need the owner's approval.

---

# Milestone 6: the mutating tool

### Task 27: Approval modes

**Files:** Create `internal/adapter/terminal/confirmer.go` with tests. Modify `internal/agent/{loop,types}.go`, `internal/audit/{audit,ask}.go`, `internal/cli/{ask,wire}.go`, `internal/config/validate.go`.

**Interfaces:** Produces `terminal.New(in io.Reader, out io.Writer, site domain.SiteRef) *Confirmer`, which implements `agent.Confirmer`. The site comes from here because `agent.Action` doesn't know about sites. `tools.Set` gains `Mutating() []agent.Tool`. `audit.Config` gains `Approval domain.Approval`, `Confirmer agent.Confirmer` and `Mutating []agent.Tool`: today `ask.go` and `investigate.go` pass `ApprovalReadOnly` to the loop. `Ask` passes the approval and offers the mutating tools, and `Audit` stays read-only. `agent.Tool` gains no methods: a tool may implement `Describe(ctx context.Context, params json.RawMessage) (string, error)`, which the loop checks with a type assertion to fill `Action.Description`. The recorder already forwards it. This hook belongs here, with approval, so that adding a tool in Task 28 doesn't touch `internal/agent`.

- [ ] **Step 1: Failing tests.** Only `y` or `yes` confirms; an empty answer, anything else, end of input or cancellation denies. The prompt shows the site, tool and parameters without control characters. `--approval` takes `read-only`, `confirm` or `auto`. `approval` in any config file is an error. `confirm` in a non-interactive run denies. `ask --approval confirm` offers the mutating tools and asks before each call. `audit --approval auto` still offers no mutating tool and says so. The help for `--timeout` says that waiting for an answer counts. In `internal/agent`, with fake tools: a tool's `Describe` text fills `Action.Description`, and a `Describe` that fails denies the call.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes. Commit `feat: add approval modes`.

### Task 28: `update_plugin`

**Files:** Create `internal/tools/update_plugin.go` with tests. Modify `internal/tools/set.go`, `README.md`.

**Interfaces:** Parameters `{"plugin": string}`, permission `Mutating`. It implements the optional `Describe` method from Task 27, so the confirmation shows what the update will do. Nothing in `internal/agent` changes.

- [ ] **Step 1: Failing tests**
  - A slug that isn't installed, has no update, or has a blocked update is `invalid_params`, and no update command runs. With an old WP-CLI, the prompt says the update may not be installable.
  - The prompt shows the site, plugin, both versions, and that no backup is made. This is tested through the recorder's wrapper, not on the bare tool. If `Describe` fails, the call is denied.
  - Once confirmed, the update runs with its own 5-minute timeout, detached from the run's deadline and from Ctrl-C, so it is never cut halfway.
  - Updates are refreshed right before the prompt. The command is `plugin update <slug>`, without `--version`, which only works for plugins hosted on WordPress.org.
  - Afterwards it checks the installed version and the home page. The result reports both, says so if the version isn't the confirmed one, and gives `wp plugin install <slug> --version=<old> --force`, noting that it only works for WordPress.org plugins. A failed update or a home page that stopped answering 200 is an error result that includes that command.
- [ ] **Step 2:** Run, fails. **Step 3:** Implement. **Step 4:** Passes, plus an integration test that updates the demo site's old plugin.
- [ ] **Step 5:** Commit `feat(tools): add confirmed plugin updates`.
