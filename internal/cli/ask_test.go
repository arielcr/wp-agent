package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/rules"
	"github.com/arielcr/wp-agent/internal/testenv"
)

const askAnswer = `{"summary":"The autoloaded options are 2.5 MB, mostly acme_cache_ ones.",` +
	`"explanations":[{"finding_id":"autoload-size","cause":"acme_cache_ options fill it.","recommendation":"Delete them."}],` +
	`"observations":[]}`

func TestAsk(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t,
		toolUse(1, "db_overview", `{}`),
		toolUse(2, "submit_report", askAnswer),
	)

	code, stdout, stderr := runCLI(t.Context(), "ask", "--config", s.config, "Why are the options so big?")
	t.Logf("stderr:\n%s\nstdout:\n%s", stderr, stdout)

	assert.Equal(t, 0, code, "an answer: findings never change the exit code")
	s.requireClosed()
	require.Equal(t, 2, api.count())
	assert.True(t, strings.HasPrefix(stdout, "Question about acme (http://127.0.0.1:"), stdout)
	assert.Contains(t, stdout, "\n  Why are the options so big?\n\nAnswer from the model (doesn't change any finding's severity)\n  The autoloaded options are 2.5 MB")
	assert.Contains(t, stdout, "\nFindings from the rules\n\nWARNING   Autoloaded options are ")
	assert.Contains(t, stdout, "\n          Cause, per the model: acme_cache_ options fill it.\n")
	assert.Contains(t, stdout, "\nNot evaluated in this run\n")
	assert.Contains(t, stdout, "needs http_check")
	assert.Contains(t, stdout, "\nInvestigation by the model\n  Complete. claude-sonnet-5-5 took 2 turns and 8,300 tokens.\n")
	assert.NotContains(t, stdout, "\x1b")
	assert.Regexp(t, `^Investigating\n  → db_overview\(\)  .*\n  → submit_report\(summary=.*  1 explanation, 0 observations\n\n$`, stderr)

	first := api.request(0)
	require.Len(t, first.Messages, 1)
	var text struct {
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal(first.Messages[0].Content[0], &text))
	assert.Contains(t, text.Text, "Question:\nWhy are the options so big?\n")
	var names []string
	for _, tool := range first.Tools {
		names = append(names, tool.Name)
		assert.True(t, tool.Strict, tool.Name)
	}
	assert.Len(t, names, 11, "every site tool, and submit_report")
	assert.Contains(t, string(api.request(1).Messages[2].Content[0]), "Finding autoload-size (warning), from rule autoload-size",
		"the finding is in the result of the tool that completed its facts")
}

func TestAskExitCodes(t *testing.T) {
	tests := []struct {
		name    string
		replies []string
		args    []string
		want    int
		stdout  string
	}{
		{"answer", []string{toolUse(1, "submit_report", `{"summary":"Fine."}`)}, nil, 0, "\n  Fine.\n"},
		{"critical finding, with an answer", []string{
			toolUse(1, "read_error_log", `{}`), toolUse(2, "submit_report", `{"summary":"A fatal error."}`),
		}, nil, 0, "\nCRITICAL  Fatal error last seen"},
		{"refusal", []string{refusal(1)}, nil, 3, "\n  The model gave no answer.\n"},
		{
			"iteration limit",
			[]string{toolUse(1, "list_plugins", `{}`), toolUse(2, "list_themes", `{}`)},
			[]string{"--max-iterations", "2"},
			3, "Incomplete: iteration limit.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStubSite(t)
			newFakeClaude(t, tt.replies...)

			code, stdout, stderr := runCLI(t.Context(), append([]string{"ask", "--config", s.config}, append(tt.args, "Anything wrong?")...)...)

			assert.Equal(t, tt.want, code, stderr)
			assert.Contains(t, stdout, tt.stdout)
			s.requireClosed()
		})
	}
}

func TestAskUsageErrors(t *testing.T) {
	s := newStubSite(t)
	testenv.IsolateAnthropic(t)
	tests := []struct {
		name string
		args []string
		want string
		help bool
	}{
		{"no question", []string{"ask", "--config", s.config}, "accepts 1 arg(s), received 0", true},
		{"two arguments", []string{"ask", "--config", s.config, "a", "b"}, "accepts 1 arg(s), received 2", true},
		{"empty question", []string{"ask", "--config", s.config, ""}, "the question is empty", false},
		{"blank question", []string{"ask", "--config", s.config, " \n\t "}, "the question is empty", false},
		{"no --no-llm", []string{"ask", "--no-llm", "--config", s.config, "q"}, "unknown flag: --no-llm", true},
		{
			"long question",
			[]string{"ask", "--config", s.config, strings.Repeat("ä", 4001)},
			"the question has 4001 characters, over the limit of 4000", false,
		},
		{"zero --timeout", []string{"ask", "--config", s.config, "--timeout", "0s", "q"}, "--timeout must be greater than 0", false},
		{"one --max-iterations", []string{"ask", "--config", s.config, "--max-iterations", "1", "q"}, "--max-iterations must be at least 2", false},
		{"empty --model", []string{"ask", "--config", s.config, "--model", " ", "q"}, "--model must name a model", false},
		{"unknown site", []string{"ask", "--config", s.config, "--site", "nope", "q"}, `there is no site "nope"`, false},
		{
			"no credentials",
			[]string{"ask", "--config", s.config, "q"},
			"no Claude API credentials were found. Set ANTHROPIC_API_KEY, or sign in with `ant auth login`.\n", false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t.Context(), tc.args...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.True(t, strings.HasPrefix(stderr, "wp-agent: "), stderr)
			assert.Contains(t, stderr, tc.want)
			assert.Equal(t, tc.help, strings.Contains(stderr, "--help"), stderr)
			assert.Equal(t, 1, strings.Count(strings.TrimSpace(stderr), "wp-agent: "), "one message")
			assert.NotContains(t, stderr, "To audit without a model", "ask has no such flag, so it doesn't suggest it")
		})
	}
	assert.Empty(t, s.calls(), "nothing may connect before the usage is right")
}

// TestAskInvisibleQuestionIsEmpty checks that a question is cleaned before it
// is checked: one made only of characters that cleaning removes is empty, and
// the run stops before it connects or calls the model.
func TestAskInvisibleQuestionIsEmpty(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t)

	code, stdout, stderr := runCLI(t.Context(), "ask", "--config", s.config, "\u200b\u200d\u2060\ufeff\x01 \u00a0")

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "the question is empty")
	assert.Empty(t, s.calls(), "nothing connected")
	assert.Zero(t, api.count(), "the model was never called")
}

func TestAskNoCredentialsIsOneLine(t *testing.T) {
	s := newStubSite(t)
	dir := testenv.IsolateAnthropic(t)

	code, stdout, stderr := runCLI(t.Context(), "ask", "--config", s.config, "q")

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "wp-agent: no Claude API credentials were found. Set ANTHROPIC_API_KEY, or sign in with `ant auth login`.\n", stderr)
	assert.NotContains(t, stderr, dir)
	assert.Empty(t, s.calls())
}

func TestAskModelFlag(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Ok."}`))

	code, _, stderr := runCLI(t.Context(), "ask", "--config", s.config, "--model", "claude-opus-5-5", "q")

	assert.Equal(t, 0, code, stderr)
	assert.Equal(t, "claude-opus-5-5", api.request(0).Model)
}

func TestAskCannotConnect(t *testing.T) {
	s := newStubSite(t)
	s.write("refuse", "ssh: connect to host example-host port 22: Connection refused\n")
	api := newFakeClaude(t)

	code, stdout, stderr := runCLI(t.Context(), "ask", "--config", s.config, "q")

	assert.Equal(t, 3, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "Connection refused")
	assert.Zero(t, api.count())
}

func TestAskReadsTheNotes(t *testing.T) {
	s := newStubSite(t)
	s.write("notes.md", "The acme cache plugin was removed in March.\n")
	config, err := os.ReadFile(s.config)
	require.NoError(t, err)
	notes := s.write("notes.yaml", strings.Replace(string(config), "    path: /var/www/html\n", "    path: /var/www/html\n    notes: notes.md\n", 1))
	api := newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Seen."}`))

	code, _, stderr := runCLI(t.Context(), "ask", "--config", notes, "q")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, string(api.request(0).Messages[0].Content[0]), "The acme cache plugin was removed in March.")
}

func TestAskVerboseMasksModelParameters(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t,
		toolUse(1, "list_autoloaded_options", `{"prefix":"password=hunter2-secret jane@example.com"}`),
		toolUse(2, "submit_report", `{"summary":"Done."}`),
	)

	code, _, stderr := runCLI(t.Context(), "ask", "--verbose", "--config", s.config, "q")

	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stderr, "password=[redacted]")
	assert.NotContains(t, stderr, "hunter2")
	assert.NotContains(t, stderr, "jane@example.com")
}

func TestAskTimeoutHelpSaysWhenItStarts(t *testing.T) {
	code, stdout, _ := runCLI(t.Context(), "ask", "--help")

	assert.Equal(t, 0, code)
	assert.Regexp(t, `--timeout duration +time limit, counted from when the connection is open`, stdout)
	assert.NotContains(t, stdout, "--no-llm")
}

func TestAskAnswerCodeIgnoresFindings(t *testing.T) {
	findings := []domain.Finding{{Severity: domain.SeverityCritical}}
	assert.Equal(t, exitOK, askExitCode(domain.Report{Summary: "Yes.", Findings: findings}))
	assert.Equal(t, exitIncomplete, askExitCode(domain.Report{Findings: findings}))
	assert.Equal(t, exitIncomplete, askExitCode(domain.Report{Summary: "  \n"}))
}

func TestAskAcceptsAndIgnoresFailOn(t *testing.T) {
	for _, level := range []string{"none", "info", "warning", "critical"} {
		s := newStubSite(t)
		newFakeClaude(t, toolUse(1, "read_error_log", `{}`), toolUse(2, "submit_report", `{"summary":"A fatal error."}`))

		code, stdout, stderr := runCLI(t.Context(), "ask", "--fail-on", level, "--config", s.config, "q")

		assert.Equal(t, 0, code, "--fail-on %s: %s", level, stderr)
		assert.Contains(t, stdout, "CRITICAL")
	}
	_, help, _ := runCLI(t.Context(), "ask", "--help")
	assert.Contains(t, help, "ask's exit code depends only on whether there is an answer")
	code, _, stderr := runCLI(t.Context(), "ask", "--fail-on", "high", "q")
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, "want info, warning, critical or none")
}

func TestAskQuestionLimitIsInCharacters(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Ok."}`))

	code, _, stderr := runCLI(t.Context(), "ask", "--config", s.config, strings.Repeat("ä", 4000))

	assert.Equal(t, 0, code, stderr)
}

func TestRulesClockIsFrozen(t *testing.T) {
	// A clock that advances a day at every reading.
	now := time.Date(2026, time.December, 21, 18, 40, 0, 0, time.UTC)
	advancing := func() time.Time { now = now.Add(24 * time.Hour); return now }
	facts := domain.Facts{ErrorLog: &domain.ErrorLogFacts{Groups: []domain.LogGroup{{
		Level: domain.LogLevelFatal, Message: "Uncaught Error", Count: 1,
		LastSeen: time.Date(2026, time.December, 21, 18, 40, 0, 0, time.UTC).Add(-6*24*time.Hour - 23*time.Hour),
	}}}}
	rs := frozenRules(advancing)

	first, _ := rules.Evaluate(rs, facts)
	second, _ := rules.Evaluate(rs, facts)
	third, _ := rules.Evaluate(rs, facts)

	require.NotEmpty(t, first)
	assert.Equal(t, first, second, "the severity announced stays the same")
	assert.Equal(t, first, third)
}

// TestStrictReadOnlyRefusesAnApprovalThatChanges: a run that promises no
// writes can't offer a tool that writes, so ask refuses the combination before
// anything connects. audit offers no such tool, so it takes both.
func TestStrictReadOnlyRefusesAnApprovalThatChanges(t *testing.T) {
	s := newStubSite(t)
	for _, approval := range []string{"confirm", "auto"} {
		t.Run("ask "+approval, func(t *testing.T) {
			code, stdout, stderr := runCLI(t.Context(), "ask", "--strict-read-only", "--approval", approval, "--config", s.config, "q")

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, "wp-agent: --strict-read-only can't be combined with --approval "+approval+
				": a run that promises not to write can't offer a tool that changes the site. Leave out one of them")
			assert.Empty(t, s.calls(), "nothing connected")
		})
	}
	t.Run("ask read-only", func(t *testing.T) {
		newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Fine."}`))

		code, _, stderr := runCLI(t.Context(), "ask", "--strict-read-only", "--approval", "read-only", "--config", s.config, "q")

		assert.Equal(t, 0, code, stderr)
	})
	t.Run("audit auto", func(t *testing.T) {
		code, _, stderr := runCLI(t.Context(), "audit", "--no-llm", "--strict-read-only", "--approval", "auto", "--config", s.config)

		assert.Equal(t, 1, code, stderr)
		assert.Contains(t, stderr, "--approval auto changes nothing in audit")
	})
}
