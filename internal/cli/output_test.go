package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// parseJSONOnly decodes stdout, which must be exactly one JSON document.
func parseJSONOnly(t *testing.T, stdout string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(stdout))
	var doc map[string]any
	require.NoError(t, dec.Decode(&doc), "stdout must be JSON: %q", stdout)
	_, err := dec.Token()
	require.ErrorIs(t, err, io.EOF, "stdout holds more than one document: %q", stdout)
	require.True(t, strings.HasSuffix(stdout, "}\n"), "the document ends with a newline: %q", stdout)
	return doc
}

func requireErrorDoc(t *testing.T, stdout, kind string, exit int) map[string]any {
	t.Helper()
	doc := parseJSONOnly(t, stdout)
	assert.Len(t, doc, 3, "schema_version, error, exit_code")
	assert.EqualValues(t, 1, doc["schema_version"])
	assert.EqualValues(t, exit, doc["exit_code"])
	e, ok := doc["error"].(map[string]any)
	require.True(t, ok, stdout)
	assert.Equal(t, kind, e["kind"])
	assert.NotEmpty(t, e["message"])
	return doc
}

func TestAuditOutputJSON(t *testing.T) {
	s := newStubSite(t)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--output", "json")

	assert.Equal(t, 1, code, stderr)
	doc := parseJSONOnly(t, stdout)
	assert.EqualValues(t, 1, doc["schema_version"])
	assert.Equal(t, "audit", doc["mode"])
	assert.Equal(t, "", doc["question"])
	findings, ok := doc["findings"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, findings)
	assert.Contains(t, []any{"critical", "warning", "info"}, findings[0].(map[string]any)["severity"])
	assert.Equal(t, "skipped", doc["investigation"].(map[string]any)["status"])
	assert.Equal(t, []any{}, doc["not_evaluated"])
	assert.Contains(t, stderr, "✓ site_info", "progress stays text on standard error")
	assert.True(t, strings.HasPrefix(stderr, "  ✓"), stderr)
	s.requireClosed()
}

// --output text is the default, and its report is the report that was always
// there.
func TestAuditOutputTextIsTheDefault(t *testing.T) {
	s := newStubSite(t)
	stamp := regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d UTC`)

	_, plain, _ := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config)
	_, explicit, _ := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--output", "text")

	assert.Equal(t, stamp.ReplaceAllString(plain, "T"), stamp.ReplaceAllString(explicit, "T"))
	assert.True(t, strings.HasPrefix(plain, "Audit of acme"), plain)
}

func TestOutputFlagIsValidated(t *testing.T) {
	s := newStubSite(t)
	for _, args := range [][]string{
		{"audit", "--no-llm", "--config", s.config, "--output", "xml"},
		{"audit", "--no-llm", "--config", s.config, "--output", "JSON"},
		{"audit", "--no-llm", "--config", s.config, "--output", ""},
		{"ask", "--config", s.config, "--output", "yaml", "q"},
	} {
		code, stdout, stderr := runCLI(t.Context(), args...)

		assert.Equal(t, 2, code, "%v: %s", args, stderr)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "want text or json")
	}
	assert.Empty(t, s.calls(), "nothing connects before the usage is right")
}

func TestJSONFailuresKeepStdoutPureJSON(t *testing.T) {
	s := newStubSite(t)
	missing := filepath.Join(s.dir, "none.yaml")
	testenv.IsolateAnthropic(t)

	tests := []struct {
		name string
		args []string
		kind string
		exit int
	}{
		{"unknown flag", []string{"audit", "--output", "json", "--nope"}, "usage", 2},
		{"extra argument", []string{"audit", "--output=json", "--no-llm", "staging"}, "usage", 2},
		{"bad --fail-on", []string{"audit", "--output", "json", "--no-llm", "--fail-on", "high"}, "usage", 2},
		{"bad --timeout", []string{"audit", "--output", "json", "--no-llm", "--config", s.config, "--timeout", "0s"}, "usage", 2},
		{"empty question", []string{"ask", "--output", "json", "--config", s.config, " "}, "usage", 2},
		{"missing config", []string{"audit", "--output", "json", "--no-llm", "--config", missing}, "config", 2},
		{"unknown site", []string{"audit", "--output", "json", "--no-llm", "--config", s.config, "--site", "nope"}, "config", 2},
		{"no credentials", []string{"audit", "--output", "json", "--config", s.config}, "config", 2},
		{"no credentials for ask", []string{"ask", "--output", "json", "--config", s.config, "q"}, "config", 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t.Context(), tc.args...)

			assert.Equal(t, tc.exit, code, stderr)
			doc := requireErrorDoc(t, stdout, tc.kind, tc.exit)
			msg := doc["error"].(map[string]any)["message"].(string)
			assert.Contains(t, stderr, strings.SplitN(msg, "\n", 2)[0], "standard error says the same, as text")
			assert.True(t, strings.HasPrefix(stderr, "wp-agent: "), stderr)
		})
	}
	assert.Empty(t, s.calls(), "nothing may connect before the usage is right")
}

func TestJSONConnectionFailure(t *testing.T) {
	s := newStubSite(t)
	s.write("refuse", "ssh: connect to host example-host port 22: Connection refused\n")

	code, stdout, stderr := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--output", "json")

	assert.Equal(t, 3, code)
	doc := requireErrorDoc(t, stdout, "connection", 3)
	assert.Contains(t, doc["error"].(map[string]any)["message"], "Connection refused")
	assert.Contains(t, stderr, "Connection refused")
	s.requireClosed()
}

func TestJSONInterruptedWhileConnecting(t *testing.T) {
	s := newStubSite(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	code, stdout, _ := runCLI(ctx, "audit", "--no-llm", "--config", s.config, "--output", "json")

	assert.Equal(t, 3, code)
	requireErrorDoc(t, stdout, "connection", 3)
}

// An interrupted run still has a report, so that is what stdout holds.
func TestJSONInterruptedRunStillReports(t *testing.T) {
	s := newStubSite(t)
	s.write("hang", "")
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		s.waitFor("hanging")
		cancel()
	}()

	code, stdout, _ := runCLI(ctx, "audit", "--no-llm", "--config", s.config, "--output", "json")

	assert.Equal(t, 3, code)
	doc := parseJSONOnly(t, stdout)
	assert.NotContains(t, doc, "error", "a report, not an error document")
	assert.Contains(t, stdout, "the audit was interrupted")
	assert.Less(t, doc["checks"], doc["planned_checks"])
	s.requireClosed()
}

func TestAskOutputJSON(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t,
		toolUse(1, "db_overview", `{}`),
		toolUse(2, "submit_report", askAnswer),
	)

	code, stdout, stderr := runCLI(t.Context(), "ask", "--config", s.config, "--output", "json", "Why are the options so big?")

	assert.Equal(t, 0, code, stderr)
	doc := parseJSONOnly(t, stdout)
	assert.Equal(t, "ask", doc["mode"])
	assert.Equal(t, "Why are the options so big?", doc["question"])
	assert.Equal(t, "The autoloaded options are 2.5 MB, mostly acme_cache_ ones.", doc["summary"])
	inv := doc["investigation"].(map[string]any)
	assert.Equal(t, "complete", inv["status"])
	assert.EqualValues(t, 2, inv["iterations"])
	assert.Equal(t, []any{"claude-sonnet-5-5"}, inv["models"])
	assert.Equal(t, map[string]any{"input": 8000.0, "output": 300.0, "cache_read": 0.0, "cache_write": 0.0}, inv["usage"])
	expl := doc["explanations"].([]any)
	require.Len(t, expl, 1)
	assert.Equal(t, "autoload-size", expl[0].(map[string]any)["finding_id"])
	assert.Contains(t, stderr, "→ db_overview()")
	s.requireClosed()
}

// The question reaches the report masked, as in the text report.
func TestAskJSONQuestionIsSanitized(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Fine."}`))

	_, stdout, _ := runCLI(t.Context(), "ask", "--config", s.config, "--output", "json",
		"Why? db_password=hunter2-secret mail jane@example.com")

	doc := parseJSONOnly(t, stdout)
	assert.NotContains(t, stdout, "hunter2-secret")
	assert.NotContains(t, stdout, "jane@example.com")
	assert.Contains(t, doc["question"], "db_password=[redacted]")
}

// A model that fails to answer still gives a report, and exit code 3.
func TestAskJSONWithoutAnAnswer(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t, refusal(1))

	code, stdout, _ := runCLI(t.Context(), "ask", "--config", s.config, "--output", "json", "Anything wrong?")

	assert.Equal(t, 3, code)
	doc := parseJSONOnly(t, stdout)
	assert.NotContains(t, doc, "error")
	assert.Equal(t, "", doc["summary"])
	assert.Equal(t, "incomplete", doc["investigation"].(map[string]any)["status"])
	assert.NotEmpty(t, doc["investigation"].(map[string]any)["reason"])
}

func TestJSONPanicStillGivesJSON(t *testing.T) {
	root := newRootCmd(io.Discard, io.Discard)
	var out, errOut bytes.Buffer
	boom := &cobra.Command{Use: "boom", RunE: func(*cobra.Command, []string) error { panic("tool exploded for token=abc123456789") }}
	boom.Flags().Var(new(outputFlag), "output", "")
	root.AddCommand(boom)

	code := runCommand(t.Context(), root, []string{"boom", "--output", "json"}, &out, &errOut)

	assert.Equal(t, 3, code)
	doc := requireErrorDoc(t, out.String(), "internal", 3)
	assert.NotContains(t, doc["error"].(map[string]any)["message"], "abc123456789")
	assert.Contains(t, errOut.String(), "goroutine", "the stack goes to standard error")
}

func TestPanicInTextModeIsNotHidden(t *testing.T) {
	root := newRootCmd(io.Discard, io.Discard)
	root.AddCommand(&cobra.Command{Use: "boom", RunE: func(*cobra.Command, []string) error { panic("boom") }})

	assert.PanicsWithValue(t, "boom", func() {
		runCommand(t.Context(), root, []string{"boom"}, io.Discard, io.Discard)
	})
}

// No error document follows a report that was already written.
func TestNoErrorDocumentAfterAReport(t *testing.T) {
	root := newRootCmd(io.Discard, io.Discard)
	boom := &cobra.Command{Use: "boom", RunE: func(cmd *cobra.Command, _ []string) error {
		_, _ = io.WriteString(cmd.OutOrStdout(), "{}\n")
		return connectionError(io.ErrUnexpectedEOF)
	}}
	boom.Flags().Var(new(outputFlag), "output", "")
	root.AddCommand(boom)
	var out bytes.Buffer

	code := runCommand(t.Context(), root, []string{"boom", "--output", "json"}, &out, io.Discard)

	assert.Equal(t, 3, code)
	assert.Equal(t, "{}\n", out.String())
}

func TestInteractive(t *testing.T) {
	yes := func(io.Reader) bool { return true }
	no := func(io.Reader) bool { return false }
	pipe, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pipe.Close(); _ = w.Close() })
	null, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { _ = null.Close() })

	tests := []struct {
		name           string
		nonInteractive bool
		stdin          io.Reader
		isTerminal     func(io.Reader) bool
		want           bool
	}{
		{"terminal, no flag", false, strings.NewReader(""), yes, true},
		{"terminal, flag", true, strings.NewReader(""), yes, false},
		{"not a terminal, no flag", false, strings.NewReader(""), no, false},
		{"not a terminal, flag", true, strings.NewReader(""), no, false},
		{"nil stdin", false, nil, yes, false},
		{"a pipe", false, pipe, isTerminal, false},
		{"a fake reader", false, strings.NewReader("y\n"), isTerminal, false},
		{"/dev/null, as cron gives", false, null, isTerminal, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, interactiveWith(tc.nonInteractive, tc.stdin, tc.isTerminal))
		})
	}
}

// --non-interactive belongs to the root command, so every command takes it.
func TestNonInteractiveFlagIsInherited(t *testing.T) {
	s := newStubSite(t)

	for _, args := range [][]string{
		{"--non-interactive", "version"},
		{"version", "--non-interactive"},
		{"audit", "--no-llm", "--non-interactive", "--config", s.config},
	} {
		code, _, stderr := runCLI(t.Context(), args...)
		assert.Contains(t, []int{0, 1}, code, "%v: %s", args, stderr)
	}

	root := newRootCmd(io.Discard, io.Discard)
	root.SetArgs([]string{"--non-interactive", "version"})
	var seen, interactiveSeen bool
	for _, c := range root.Commands() {
		if c.Name() == "version" {
			orig := c.RunE
			c.RunE = func(cmd *cobra.Command, a []string) error {
				seen = true
				cmd.SetIn(strings.NewReader(""))
				interactiveSeen = isInteractive(cmd)
				return orig(cmd, a)
			}
		}
	}
	require.NoError(t, root.Execute())
	assert.True(t, seen)
	assert.False(t, interactiveSeen)
}

// The same, as a process: a signal ends the run with a report, and a closed
// pipe leaves nothing but the connection to close.
func TestJSONSignalStillPrintsTheReport(t *testing.T) {
	s := newStubSite(t)
	s.write("hang", "")
	cmd := s.command("--output", "json")
	var out bytes.Buffer
	cmd.Stdout = &out
	require.NoError(t, cmd.Start())
	s.waitFor("hanging")

	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	_ = cmd.Wait()

	assert.Equal(t, 3, cmd.ProcessState.ExitCode())
	doc := parseJSONOnly(t, out.String())
	assert.Equal(t, "audit", doc["mode"])
	assert.Contains(t, out.String(), "the audit was interrupted")
	s.requireClosed()
}

func TestJSONClosedOutputStillCloses(t *testing.T) {
	s := newStubSite(t)
	cmd := s.command("--output", "json")
	r, w, err := os.Pipe()
	require.NoError(t, err)
	var errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = w, &errOut
	require.NoError(t, cmd.Start())
	require.NoError(t, w.Close())
	require.NoError(t, r.Close())

	_ = cmd.Wait()

	assert.Equal(t, 3, cmd.ProcessState.ExitCode(), errOut.String())
	s.requireClosed()
}

// A command line that doesn't parse still gets the JSON error document, when
// it asked for JSON before the problem.
func TestJSONErrorWhenTheArgumentsDontParse(t *testing.T) {
	s := newStubSite(t)
	for _, args := range [][]string{
		{"audit", "--bogus", "--output", "json"},
		{"audit", "--output=json", "--bogus"},
		{"audit", "--bogus", "--output=json"},
		{"ask", "--output", "json", "--config", s.config},
		{"--nope", "audit", "--output", "json"},
		{"adit", "--output", "json"},
	} {
		code, stdout, stderr := runCLI(t.Context(), args...)

		assert.Equal(t, 2, code, "%v: %s", args, stderr)
		requireErrorDoc(t, stdout, "usage", 2)
		assert.True(t, strings.HasPrefix(stderr, "wp-agent: "), stderr)
	}
}

// Only json asks for JSON, and only before a "--".
func TestJSONIsNotAssumedFromTheArguments(t *testing.T) {
	for _, args := range [][]string{
		{"audit", "--bogus", "--output", "xml"},
		{"audit", "--bogus", "--output=text"},
		{"audit", "--bogus", "--", "--output", "json"},
		{"audit", "--bogus", "--output"},
	} {
		code, stdout, stderr := runCLI(t.Context(), args...)

		assert.Equal(t, 2, code, "%v", args)
		assert.Empty(t, stdout, "%v", args)
		assert.NotEmpty(t, stderr)
	}
	assert.False(t, argsWantJSON([]string{"ask", "--", "--output=json"}))
	assert.True(t, argsWantJSON([]string{"ask", "--output", "json", "q"}))
}

// runCommand records the command in the root's PersistentPreRun, which a
// command with its own would shadow, and the panic recovery would stop
// working. Commands must not have one.
func TestNoCommandShadowsThePersistentPreRun(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		assert.Nil(t, c.PersistentPreRunE, c.CommandPath())
		if c != c.Root() {
			assert.Nil(t, c.PersistentPreRun, c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRootCmd(io.Discard, io.Discard))
}
