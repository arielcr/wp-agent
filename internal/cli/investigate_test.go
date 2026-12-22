package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// The stub site has the autoload-size finding, among others.
const stubReport = `{"summary":"The options of a removed cache plugin fill the autoload.",` +
	`"explanations":[{"finding_id":"autoload-size","cause":"acme_cache_ options make up most of it.",` +
	`"recommendation":"Back up the database, then delete the acme_cache_ options."}],` +
	`"observations":[{"title":"The cache plugin is gone","detail":"No plugin with that prefix is installed.",` +
	`"evidence":"list_plugins lists no acme cache plugin."}]}`

var ruleLine = regexp.MustCompile(`(?m)^(?:CRITICAL|WARNING|INFO) .*$|^ +\[rule: .*$`)

// findingLines are the first line of every finding of a report.
func findingLines(report string) []string { return ruleLine.FindAllString(report, -1) }

func TestAuditInvestigates(t *testing.T) {
	s := newStubSite(t)
	_, plain, _ := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config)
	require.NoError(t, os.Remove(filepath.Join(s.dir, "calls")), "start the log of connections again")
	api := newFakeClaude(t,
		toolUse(1, "list_autoloaded_options", `{"prefix":"acme_cache_","limit":3}`),
		toolUse(2, "submit_report", stubReport),
	)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--config", s.config)
	t.Logf("stderr:\n%s\nstdout:\n%s", stderr, stdout)

	assert.Equal(t, 1, code, "the exit code of the rules")
	s.requireClosed()
	require.Equal(t, 2, api.count())
	assert.Equal(t, findingLines(plain), findingLines(stdout), "the same findings as without a model")
	assert.Contains(t, stdout, "\n          Cause, per the model: acme_cache_ options make up most of it.\n")
	assert.Contains(t, stdout, "\nModel summary (doesn't affect severity or exit code)\n  The options of a removed cache plugin")
	assert.Contains(t, stdout, "\nModel observations (don't affect severity or exit code)\n  • The cache plugin is gone\n")
	assert.Contains(t, stdout, "\nInvestigation by the model\n  Complete. claude-sonnet-5-5 took 2 turns and 8,300 tokens.\n")
	assert.Regexp(t, `\nBaseline   8 checks, \d+ findings\nInvestigating\n`+
		`  → list_autoloaded_options\(prefix="acme_cache_", limit=3\)  \d+ options, [\d.]+ [kM]B\n`+
		`  → submit_report\(summary="The options of a removed .*  1 explanation, 1 observation\n\n$`, stderr)

	first := api.request(0)
	require.Len(t, first.Messages, 1)
	var text struct {
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal(first.Messages[0].Content[0], &text))
	assert.Contains(t, text.Text, "Finding autoload-size (warning)")
	second := api.request(1)
	require.Len(t, second.Messages, 3, "the question, the call and its result")
	assert.Contains(t, string(second.Messages[2].Content[0]), "acme_cache_01")
}

// TestToolSchemasPassStrictToolUse sends the real tools of an audit through
// the adapter, which refuses a schema that strict tool use doesn't accept or
// a request over its limits, before anything is sent.
func TestToolSchemasPassStrictToolUse(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Nothing to add."}`))

	code, _, stderr := runCLI(t.Context(), "audit", "--config", s.config)

	require.Equal(t, 1, code, stderr)
	req := api.request(0)
	var names []string
	var optional, unions int
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
		assert.True(t, tool.Strict, tool.Name)
		o, u := countParams(tool.InputSchema)
		optional += o
		unions += u
	}
	assert.Equal(t, []string{
		"check_core_updates", "db_overview", "find_in_code", "http_check", "list_autoloaded_options",
		"list_cron_events", "list_plugins", "list_themes", "read_error_log", "site_info", "submit_report",
	}, names)
	// The strict limits are 20 tools, 24 optional parameters and 16 with union
	// types. These counts show how much room is left.
	assert.Equal(t, 8, optional, "6 of the site tools, and submit_report's explanations and observations")
	assert.Zero(t, unions)
}

// countParams counts the parameters of a schema that their object doesn't
// require, and those with union types, at any depth.
func countParams(schema map[string]any) (optional, unions int) {
	props, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]any)
	for name, p := range props {
		child, _ := p.(map[string]any)
		if !contains(required, name) {
			optional++
		}
		if _, ok := child["anyOf"]; ok {
			unions++
		} else if _, ok := child["type"].([]any); ok {
			unions++
		}
		o, u := countParams(child)
		optional, unions = optional+o, unions+u
		if items, ok := child["items"].(map[string]any); ok {
			o, u := countParams(items)
			optional, unions = optional+o, unions+u
		}
	}
	return optional, unions
}

func contains(list []any, name string) bool {
	for _, v := range list {
		if v == name {
			return true
		}
	}
	return false
}

func TestAuditModelFlags(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t, toolUse(1, "list_plugins", `{}`), toolUse(2, "list_themes", `{}`))

	code, stdout, stderr := runCLI(t.Context(), "audit", "--config", s.config, "--model", "claude-opus-5-5", "--max-iterations", "2")

	assert.Equal(t, 1, code, stderr)
	require.Equal(t, 2, api.count())
	assert.Equal(t, "claude-opus-5-5", api.request(0).Model)
	assert.Contains(t, stdout, "\n  Incomplete: iteration limit. The findings and the exit code don't depend on it.\n")
}

// TestAuditTokenBudgetIsFirm runs an audit whose model uses every output token
// it may: each request asks for what is left of the budget, and none is sent
// once the budget is used up.
func TestAuditTokenBudgetIsFirm(t *testing.T) {
	s := newStubSite(t)
	config, err := os.ReadFile(s.config)
	require.NoError(t, err)
	budget := s.write("budget.yaml", "limits:\n  max_tokens: 100000\n"+string(config))
	api := newFakeClaude(t,
		spending(1, 8_000, 32_000),
		spending(2, 4_000, 32_000),
		spending(3, 4_000, 23_980),
	)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--config", budget)

	assert.Equal(t, 1, code, stderr)
	require.Equal(t, 3, api.count(), "no request once the budget is used up")
	for i, want := range []int64{32_000, 32_000, 23_980} {
		assert.Equal(t, want, api.request(i).MaxTokens, "request %d", i)
	}
	// 40,010 and 36,010 billable, then the last answer may write the 23,980
	// that are left: only its new input, 4,010, passes the budget.
	assert.Contains(t, stdout, "\n  Incomplete: token budget. The findings and the exit code don't depend on it.\n"+
		"  claude-sonnet-5-5 took 3 turns and 104,010 tokens, plus 24,000 read from the cache.\n")
}

// TestTestsCantFindTheMachinesCredentials runs an audit with a model, without a
// fake and without isolating itself. TestMain has hidden the machine's own
// credentials, such as an `ant auth login` profile, so it stops with the
// no-credentials error. In case that ever breaks, the default transport, which
// the SDK's client copies, dials nothing but loopback addresses, so the test
// can't reach the real API.
func TestTestsCantFindTheMachinesCredentials(t *testing.T) {
	s := newStubSite(t)
	dialed := loopbackOnly(t)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--config", s.config)

	assert.Equal(t, 2, code, stderr)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "no Claude API credentials were found")
	assert.Empty(t, s.calls(), "it stops before connecting")
	assert.Empty(t, *dialed, "nothing was dialed")
}

// loopbackOnly replaces http.DefaultTransport for the rest of the test with a
// copy that uses no proxy and refuses to dial anything but a loopback address.
// It returns the addresses it was asked to dial.
func loopbackOnly(t *testing.T) *[]string {
	t.Helper()
	var dialed []string
	saved := http.DefaultTransport
	transport, ok := saved.(*http.Transport)
	require.True(t, ok, "http.DefaultTransport is a %T", saved)
	guard := transport.Clone()
	guard.Proxy = nil
	dialer := &net.Dialer{}
	guard.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		if host, _, err := net.SplitHostPort(addr); err != nil || !net.ParseIP(host).IsLoopback() {
			return nil, fmt.Errorf("test: refused to dial %q", addr)
		}
		return dialer.DialContext(ctx, network, addr)
	}
	http.DefaultTransport = guard
	t.Cleanup(func() { http.DefaultTransport = saved })
	return &dialed
}

func TestAuditNeedsCredentials(t *testing.T) {
	s := newStubSite(t)
	dir := testenv.IsolateAnthropic(t)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--config", s.config)

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "wp-agent: no Claude API credentials were found. Set ANTHROPIC_API_KEY, or sign in with `ant auth login`. "+
		"To audit without a model, add --no-llm\n", stderr)
	assert.NotContains(t, stderr, dir, "no local paths")
	assert.Empty(t, s.calls(), "it stops before connecting")

	code, _, stderr = runCLI(t.Context(), "audit", "--no-llm", "--config", s.config)
	assert.Equal(t, 1, code, "--no-llm needs no credentials: %s", stderr)
}

func TestAuditReadsTheNotes(t *testing.T) {
	s := newStubSite(t)
	s.write("notes.md", "The acme cache plugin was removed in March.\n")
	config, err := os.ReadFile(s.config)
	require.NoError(t, err)
	notes := s.write("notes.yaml", strings.Replace(string(config), "    path: /var/www/html\n", "    path: /var/www/html\n    notes: notes.md\n", 1))
	api := newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Seen."}`))

	code, _, stderr := runCLI(t.Context(), "audit", "--config", notes)

	require.Equal(t, 1, code, stderr)
	assert.Contains(t, string(api.request(0).Messages[0].Content[0]), "The acme cache plugin was removed in March.")
}

func TestAuditTimeoutLeavesNoTimeForTheModel(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t)

	code, stdout, stderr := runCLI(t.Context(), "audit", "--config", s.config, "--timeout", "30s")

	assert.Equal(t, 1, code, stderr)
	assert.Zero(t, api.count(), "the model was never called")
	assert.Contains(t, stdout, "\n  Incomplete: less than 1 minute was left after the checks (timeout). "+
		"The findings and the exit code\n  don't depend on it.\n")
	assert.NotContains(t, stderr, "Investigating")
	s.requireClosed()
}

// TestAuditAnnouncesTheInvestigation checks that "Investigating" comes before
// the first model call, so stderr says what is going on while the model
// thinks, even when no tool is ever called.
func TestAuditAnnouncesTheInvestigation(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t, refusal(1))

	code, stdout, stderr := runCLI(t.Context(), "audit", "--config", s.config)

	assert.Equal(t, 1, code, stderr)
	assert.Regexp(t, `\nBaseline   8 checks, \d+ findings\nInvestigating\n\n$`, stderr)
	assert.Contains(t, stdout, "\n  Incomplete: model refused. ")
}

// TestAuditVerboseMasksModelParameters checks the log of --verbose, where the
// loop writes the parameters the model sent as they are.
func TestAuditVerboseMasksModelParameters(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t,
		toolUse(1, "list_autoloaded_options", `{"prefix":"password=hunter2-secret jane@example.com"}`),
		toolUse(2, "submit_report", `{"summary":"Done."}`),
	)

	code, _, stderr := runCLI(t.Context(), "audit", "--verbose", "--config", s.config)

	assert.Equal(t, 1, code, stderr)
	assert.Contains(t, stderr, "tool=list_autoloaded_options")
	assert.Contains(t, stderr, "password=[redacted]")
	assert.Contains(t, stderr, "[email]")
	assert.NotContains(t, stderr, "hunter2")
	assert.NotContains(t, stderr, "jane@example.com")
}
