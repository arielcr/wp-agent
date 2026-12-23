package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/testenv"
	"github.com/arielcr/wp-agent/internal/tools"
)

// runCLI runs a command line in this process.
func runCLI(ctx context.Context, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(ctx, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestAudit(t *testing.T) {
	s := newStubSite(t)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--site", "acme")

	assert.Equal(t, 1, code, stderr)
	s.requireClosed()
	assert.True(t, strings.HasPrefix(stdout, "Audit of acme (http://127.0.0.1:"), stdout)
	assert.Contains(t, stdout, "CRITICAL  Fatal error last seen 2 days ago")
	assert.NotContains(t, stdout, "Not evaluated", "every rule has its facts")
	assert.NotContains(t, stdout+stderr, "\x1b", "a buffer is not a terminal")

	lines := strings.Split(stderr, "\n")
	require.GreaterOrEqual(t, len(lines), 9, stderr)
	for i, name := range []string{
		"site_info", "check_core_updates", "list_plugins", "list_themes",
		"db_overview", "list_cron_events", "read_error_log", "http_check",
	} {
		assert.True(t, strings.HasPrefix(lines[i], "  ✓ "+name), lines[i])
	}
	assert.Regexp(t, `^Baseline   8 checks, \d+ findings$`, lines[8])
	require.NotEmpty(t, s.requests)
	for len(s.requests) > 0 {
		assert.Equal(t, "wp-agent/"+version(), (<-s.requests).UserAgent())
	}
}

func TestAuditFailOn(t *testing.T) {
	s := newStubSite(t)
	for args, want := range map[string]int{
		"":                   1,
		"--fail-on none":     0,
		"--fail-on warning":  1,
		"--fail-on critical": 1,
		"--fail-on info":     1,
	} {
		code, _, stderr := runCLI(t.Context(), append([]string{"audit", "--no-llm", "--config", s.config}, strings.Fields(args)...)...)
		assert.Equal(t, want, code, "%q: %s", args, stderr)
	}
	// Without the fatal error, warnings are the worst there is.
	s.write("error.log", "")
	code, _, _ := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config)
	assert.Equal(t, 0, code)
	code, _, _ = runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--fail-on", "warning")
	assert.Equal(t, 1, code)
}

func TestUsageErrors(t *testing.T) {
	s := newStubSite(t)
	two := s.write("two.yaml", `sites:
  one: {url: "https://one.example.com", transport: ssh, ssh: {host: one}, path: /srv/one}
  two: {url: "https://two.example.com", transport: ssh, ssh: {host: two}, path: /srv/two}
`)
	protected := s.write("protected.yaml", `sites:
  one:
    url: https://one.example.com
    transport: ssh
    ssh: {host: one}
    path: /srv/one
    http_auth: {username_env: WP_AGENT_TEST_UNSET_USER, password_env: WP_AGENT_TEST_UNSET_PASSWORD}
`)
	broken := s.write("broken.yaml", "sites: [")
	notes := s.write("notes.yaml", `sites:
  one: {url: "https://one.example.com", transport: ssh, ssh: {host: one}, path: /srv/one, notes: none.md}
`)
	// No model credential, whatever the machine has.
	testenv.IsolateAnthropic(t)
	tests := []struct {
		name string
		args []string
		want string
		// help is true when the message points to --help.
		help bool
	}{
		{"unknown command", []string{"adit"}, `unknown command "adit"`, true},
		{"unknown flag", []string{"audit", "--nope"}, "unknown flag: --nope", true},
		{"extra argument", []string{"audit", "--no-llm", "staging"}, `"staging"`, true},
		{"bad --fail-on", []string{"audit", "--no-llm", "--fail-on", "high"}, "want info, warning, critical or none", true},
		{"bad --timeout", []string{"audit", "--no-llm", "--timeout", "soon"}, "--timeout", true},
		{"zero --timeout", []string{"audit", "--no-llm", "--config", s.config, "--timeout", "0s"}, "--timeout must be greater than 0", false},
		{"zero --max-iterations", []string{"audit", "--no-llm", "--config", s.config, "--max-iterations", "0"}, "--max-iterations must be at least 2", false},
		{"one --max-iterations", []string{"audit", "--config", s.config, "--max-iterations", "1"}, "--max-iterations must be at least 2, so the model has a turn to submit its report", false},
		{"bad --max-iterations", []string{"audit", "--no-llm", "--max-iterations", "many"}, "--max-iterations", true},
		{"empty --model", []string{"audit", "--config", s.config, "--model", " "}, "--model must name a model", false},
		{"no credentials", []string{"audit", "--config", s.config}, "no Claude API credentials were found", false},
		{"missing notes", []string{"audit", "--config", notes}, `can't read notes file "none.md"`, false},
		{"missing config", []string{"audit", "--no-llm", "--config", filepath.Join(s.dir, "none.yaml")}, "there is no config file", false},
		{"broken config", []string{"audit", "--no-llm", "--config", broken}, "broken.yaml", false},
		{"unknown site", []string{"audit", "--no-llm", "--config", s.config, "--site", "nope"}, `there is no site "nope"`, false},
		{"several sites", []string{"audit", "--no-llm", "--config", two}, "Known sites: one, two", false},
		{"missing credentials", []string{"audit", "--no-llm", "--config", protected}, "WP_AGENT_TEST_UNSET_USER", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t.Context(), tc.args...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.True(t, strings.HasPrefix(stderr, "wp-agent: "), stderr)
			assert.Contains(t, stderr, tc.want)
			assert.Equal(t, 1, strings.Count(stderr, tc.want), "the message is printed once")
			assert.Equal(t, tc.help, strings.Contains(stderr, "--help"), stderr)
			assert.NotContains(t, stderr, "Usage:")
			assert.NotContains(t, stderr, "Flags:")
		})
	}
	assert.Empty(t, s.calls(), "nothing may connect before the usage is right")
}

func TestAuditCannotConnect(t *testing.T) {
	s := newStubSite(t)
	s.write("refuse", "ssh: connect to host example-host port 22: Connection refused\n")

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config)

	assert.Equal(t, 3, code)
	assert.Empty(t, stdout, "no report without a connection")
	assert.True(t, strings.HasPrefix(stderr, `wp-agent: Could not connect to "example-host" over SSH.`), stderr)
	assert.Contains(t, stderr, "Connection refused")
	assert.NotContains(t, stderr, "Usage:")
	s.requireClosed()
}

func TestAuditInterrupted(t *testing.T) {
	s := newStubSite(t)
	s.write("hang", "")
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		s.waitFor("hanging")
		cancel()
	}()

	code, stdout, stderr := runCLI(ctx, "audit", "--no-llm", "--config", s.config)

	assert.Equal(t, 3, code)
	s.requireClosed()
	assert.Contains(t, stdout, "Audit of acme", "what is known so far is still reported")
	assert.Contains(t, stdout, "FAILED  stopped: the audit was interrupted")
	assert.Contains(t, stdout, "FAILED  not run: the audit was interrupted")
	assert.Contains(t, stderr, "✗ list_plugins        stopped: the audit was interrupted\nBaseline")
	assert.Contains(t, stderr, "\nBaseline   3 of 8 checks ran, ", "the checks after the third didn't run")
	assert.Regexp(t, `UTC\. 3 of 8 checks ran, \d+ findings?`, stdout)
}

func TestAuditInterruptedWhileConnecting(t *testing.T) {
	s := newStubSite(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	code, stdout, stderr := runCLI(ctx, "audit", "--no-llm", "--config", s.config)

	assert.Equal(t, 3, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "wp-agent: interrupted while connecting to the site\n", stderr)
}

func TestAuditTimeoutFlag(t *testing.T) {
	s := newStubSite(t)

	code, stdout, _ := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--timeout", "1ns")

	assert.Equal(t, 3, code)
	assert.Contains(t, stdout, "not run: the audit ran out of time")
	s.requireClosed()
}

func TestAuditStrictReadOnly(t *testing.T) {
	s := newStubSite(t)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--strict-read-only", "--fail-on", "none")

	assert.Equal(t, 0, code, "a check that is turned off is not a failure")
	assert.Contains(t, stdout, "turned off by --strict-read-only")
	assert.Contains(t, stdout, "Update data may be stale")
	assert.Contains(t, stderr, "  ○ check_core_updates  turned off by --strict-read-only\n", "it didn't run")
	assert.Contains(t, stderr, "  ✓ list_plugins")
}

// TestAuditStrictReadOnlyRefusesAnUnknownWPCLI checks that --strict-read-only
// loads no WordPress when the WP-CLI version can't be read, since it can't
// tell whether WP-CLI takes --context=cli, and that each check that would
// have loaded it is a failed check, not one that wasn't tried.
func TestAuditStrictReadOnlyRefusesAnUnknownWPCLI(t *testing.T) {
	s := newStubSite(t)
	s.write("cli-info", `{"wp_cli_version":"custom-build","php_version":"8.3.38"}`)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--strict-read-only", "--fail-on", "none")
	t.Logf("%s\n%s", stderr, stdout)

	assert.Equal(t, 3, code, "a check that failed makes the audit incomplete")
	b, err := os.ReadFile(filepath.Join(s.dir, "wp-calls"))
	require.NoError(t, err)
	for _, sub := range []string{"cli info", "core version", "config list"} {
		assert.Contains(t, string(b), sub, "what runs before WordPress loads still runs")
	}
	for _, sub := range []string{"theme list", "plugin list", "option list", "db size", "cron event list"} {
		assert.NotContains(t, string(b), sub, "nothing that loads WordPress runs")
	}
	const reason = "can't tell whether it supports --context=cli, and --strict-read-only doesn't load WordPress without it"
	report := strings.Join(strings.Fields(stdout), " ")
	assert.Contains(t, report, "Not evaluated in this run")
	assert.Contains(t, report, "FAILED")
	assert.Contains(t, report, reason)
	for _, tool := range []string{"site_info", "list_plugins", "list_themes", "db_overview", "list_cron_events"} {
		assert.Contains(t, stderr, "  ✗ "+tool, "the check failed")
		assert.NotContains(t, stdout, "needs "+tool, "the check was tried, so its facts failed")
	}
	assert.Contains(t, stderr, "  ○ check_core_updates  turned off by --strict-read-only\n", "it is off, not failed")
}

func TestAuditVerbose(t *testing.T) {
	s := newStubSite(t)
	s.write("fail-core", "Error: \x1b[31mpassword=hunter2-secret was refused\n")
	s.script("timeout", "#!/bin/sh\nexit 127\n")

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--verbose", "--config", s.config, "--fail-on", "none")

	assert.Equal(t, 3, code)
	assert.Contains(t, stderr, "level=DEBUG")
	assert.Contains(t, stderr, "site=acme transport=ssh")
	assert.Contains(t, stderr, "no timeout utility")
	assert.Contains(t, stderr, "tool=check_core_updates")
	for name, out := range map[string]string{"stdout": stdout, "stderr": stderr} {
		assert.Contains(t, out, "password=[redacted]", name)
		assert.NotContains(t, out, "hunter2", name)
		assert.NotContains(t, out, "\x1b", name)
	}
}

func TestAuditSendsCredentials(t *testing.T) {
	s := newStubSite(t)
	b, err := os.ReadFile(s.config)
	require.NoError(t, err)
	config := s.write("auth.yaml", string(b)+"    http_auth: {username_env: ACME_USER, password_env: ACME_PASSWORD}\n")
	t.Setenv("ACME_USER", "editor")
	t.Setenv("ACME_PASSWORD", "example-password")

	_, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--verbose", "--config", config)

	require.NotEmpty(t, s.requests)
	user, password, ok := (<-s.requests).BasicAuth()
	assert.True(t, ok)
	assert.Equal(t, "editor", user)
	assert.Equal(t, "example-password", password)
	assert.NotContains(t, stdout+stderr, "example-password")
}

// TestAuditKeepsSecretsFromTheConnection checks that ssh never gets the
// variables of wp-agent's own secrets: an ssh configuration with SendEnv would
// send them to the audited host.
func TestAuditKeepsSecretsFromTheConnection(t *testing.T) {
	s := newStubSite(t)
	b, err := os.ReadFile(s.config)
	require.NoError(t, err)
	config := s.write("auth.yaml", string(b)+"    http_auth: {username_env: ACME_LOGIN, password_env: ACME_PASSWORD}\n")
	t.Setenv("ACME_LOGIN", "editor-login-name")
	t.Setenv("ACME_PASSWORD", "example-password")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-example-key")
	t.Setenv("WP_AGENT_TEST_VALUE", "wp-agent-own-value")
	t.Setenv("ACME_UNRELATED", "kept-as-it-is")

	code, _, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", config)

	assert.Equal(t, 1, code, stderr)
	env, err := os.ReadFile(filepath.Join(s.dir, "env"))
	require.NoError(t, err)
	// Only names go into a failure message: the environment is the user's.
	seen := map[string]bool{}
	var leaked []string
	for line := range strings.Lines(string(env)) {
		name, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		seen[name] = true
		for _, secret := range []string{"editor-login-name", "example-password", "sk-ant-example-key", "wp-agent-own-value"} {
			if strings.Contains(value, secret) && !slices.Contains(leaked, name) {
				leaked = append(leaked, name)
			}
		}
	}
	assert.Empty(t, leaked, "these variables took a secret to ssh")
	assert.True(t, seen["ACME_UNRELATED"], "other variables reach ssh")
	assert.True(t, seen["PATH"])
}

func TestTimeoutHelpSaysWhenItStarts(t *testing.T) {
	code, stdout, _ := runCLI(t.Context(), "audit", "--help")

	assert.Equal(t, 0, code)
	assert.Regexp(t, `--timeout duration +time limit, counted from when the connection is open`, stdout)
}

func TestUseColor(t *testing.T) {
	// The null device stands for a terminal: both are character devices.
	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)
	defer device.Close() //nolint:errcheck // Nothing was written.
	file, err := os.Create(filepath.Join(t.TempDir(), "report"))
	require.NoError(t, err)
	defer file.Close() //nolint:errcheck // Nothing was written.

	t.Setenv("NO_COLOR", "")
	assert.True(t, useColor(device), "an empty NO_COLOR doesn't count")
	assert.False(t, useColor(file))
	assert.False(t, useColor(&bytes.Buffer{}))
	t.Setenv("NO_COLOR", "1")
	assert.False(t, useColor(device))
}

// fakeConnection is a connection that records Close. Every command fails.
// With openPanic, Open panics with it, as a bug could halfway through Open,
// once the SSH master is up.
type fakeConnection struct {
	openErr   error
	openPanic any
	closed    int
}

func (c *fakeConnection) Open(context.Context) error {
	if c.openPanic != nil {
		panic(c.openPanic)
	}
	return c.openErr
}
func (c *fakeConnection) Close() error     { c.closed++; return nil }
func (c *fakeConnection) HasTimeout() bool { return true }
func (c *fakeConnection) Run(context.Context, tools.Command) (tools.Output, error) {
	return tools.Output{ExitCode: 1, Stderr: "Error: nope"}, nil
}

type downProber struct{}

func (downProber) Get(context.Context, string) (tools.Response, error) {
	return tools.Response{}, &domain.ToolError{Kind: domain.KindFailed, Message: "The connection was refused."}
}

func TestAuditClosesTheConnection(t *testing.T) {
	s := newStubSite(t)
	for name, openErr := range map[string]error{"open fails": errors.New("no way in"), "open works": nil} {
		t.Run(name, func(t *testing.T) {
			conn := &fakeConnection{openErr: openErr}
			fake := func(config.Site, bool) (connection, *tools.Set, error) {
				return conn, tools.New(tools.Env{Runner: conn, Prober: downProber{}}), nil
			}
			opts := auditOptions{config: s.config, noLLM: true, failOn: failOnFlag(domain.SeverityCritical)}

			err := runAudit(t.Context(), opts, fake, io.Discard, io.Discard)

			require.Error(t, err)
			assert.Equal(t, 1, conn.closed)
		})
	}
}

// TestAPanicClosesTheConnection: the connection is closed on every way out,
// a panic included, in Open or after it, so no SSH master is left running.
func TestAPanicClosesTheConnection(t *testing.T) {
	s := newStubSite(t)
	t.Run("in Open", func(t *testing.T) {
		conn := &fakeConnection{openPanic: "a bug"}
		var fake wireFunc = func(config.Site, bool) (connection, *tools.Set, error) {
			return conn, tools.New(tools.Env{Runner: conn, Prober: downProber{}}), nil
		}
		opts := auditOptions{config: s.config, noLLM: true, failOn: failOnFlag(domain.SeverityCritical)}

		assert.PanicsWithValue(t, "a bug", func() { _ = runAudit(t.Context(), opts, fake, io.Discard, io.Discard) })
		assert.Equal(t, 1, conn.closed)
	})
	t.Run("after Open", func(t *testing.T) {
		newFakeClaude(t)
		conn := &fakeConnection{}
		deps := askDeps{
			wire: func(config.Site, bool) (connection, *tools.Set, error) {
				return conn, tools.New(tools.Env{Runner: conn, Prober: downProber{}}), nil
			},
			mutating: func(*tools.Set) []agent.Tool { panic("a bug") },
		}
		opts := askOptions{config: s.config, approval: approvalFlag(domain.ApprovalAuto)}

		assert.PanicsWithValue(t, "a bug", func() { _ = runAsk(t.Context(), opts, "q", deps, io.Discard, io.Discard) })
		assert.Equal(t, 1, conn.closed)
	})
}

// TestProgressColorComesFromStderr checks each stream against its own
// terminal. The null device stands for a terminal.
func TestProgressColorComesFromStderr(t *testing.T) {
	s := newStubSite(t)
	t.Setenv("NO_COLOR", "")
	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)
	defer device.Close() //nolint:errcheck // Nothing to flush.
	args := []string{"audit", "--no-llm", "--config", s.config}

	var stderr bytes.Buffer
	run(t.Context(), args, device, &stderr)
	assert.Contains(t, stderr.String(), "Baseline")
	assert.NotContains(t, stderr.String(), "\x1b", "stdout is the terminal, not stderr")

	var stdout bytes.Buffer
	run(t.Context(), args, &stdout, device)
	assert.Contains(t, stdout.String(), "Audit of acme")
	assert.NotContains(t, stdout.String(), "\x1b", "stderr is the terminal, not stdout")
}
