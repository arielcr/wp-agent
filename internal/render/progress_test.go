package render

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
)

func TestCheck(t *testing.T) {
	ok := agent.ToolEvent{Name: "site_info", Summary: "WordPress 7.2,\nPHP 8.4.1"}
	failed := agent.ToolEvent{Name: "check_core_updates", Err: &domain.ToolError{Message: "The command did not finish\nwithin 30s."}}

	assert.Equal(t, "  ✓ site_info           WordPress 7.2, PHP 8.4.1", Check(ok, false))
	assert.Equal(t, "  ✗ check_core_updates  The command did not finish within 30s.", Check(failed, false))
	assert.Equal(t, "  ✓ site_info", Check(agent.ToolEvent{Name: "site_info"}, false), "no trailing spaces")
}

func TestCheckKeepsTheHostOfALostConnection(t *testing.T) {
	lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: `The SSH connection to "deploy@example.com" was lost.`}
	other := &domain.ToolError{Kind: domain.KindFailed, Message: `failed for "jane@example.com"`}

	assert.Equal(t, `  ✗ site_info           The SSH connection to "deploy@example.com" was lost.`, Check(agent.ToolEvent{Name: "site_info", Err: lost}, false))
	assert.Equal(t, `  ✗ site_info           failed for "[email]"`, Check(agent.ToolEvent{Name: "site_info", Err: other}, false))
}

func TestCheckWarns(t *testing.T) {
	e := agent.ToolEvent{Name: "http_check", Summary: "503, first byte in 30 ms", Warn: true}

	assert.Equal(t, "  ! http_check          503, first byte in 30 ms", Check(e, false))
	assert.Equal(t, "  \x1b[33m!\x1b[0m http_check          503, first byte in 30 ms", Check(e, true))
}

func TestCheckMarksACheckThatDidNotRun(t *testing.T) {
	e := agent.ToolEvent{Name: "check_core_updates", Summary: "turned off by --strict-read-only", NotRun: true}

	assert.Equal(t, "  ○ check_core_updates  turned off by --strict-read-only", Check(e, false))
	assert.Equal(t, "  \x1b[2m○\x1b[0m check_core_updates  turned off by --strict-read-only", Check(e, true))
}

func TestCheckIsOneShortLine(t *testing.T) {
	line := Check(agent.ToolEvent{Name: "site_info", Err: errors.New(strings.Repeat("größer ", 60))}, false)

	assert.Equal(t, 100, utf8.RuneCountInString(line))
	assert.True(t, strings.HasSuffix(line, "…"))
}

func TestBaseline(t *testing.T) {
	r := baseReport()
	assert.Equal(t, "Baseline   8 checks, 0 findings", Baseline(r, false))
	r.Findings = make([]domain.Finding, 1)
	assert.Equal(t, "Baseline   8 checks, 1 finding", Baseline(r, false))
	r.Checks = 2
	assert.Equal(t, "Baseline   2 of 8 checks ran, 1 finding", Baseline(r, false))
}

func TestProgressColorDoesNotChangeTheText(t *testing.T) {
	for _, e := range []agent.ToolEvent{
		{Name: "site_info", Summary: "WordPress 7.2"},
		{Name: "site_info", Err: errors.New("too slow")},
		{Name: "http_check", Summary: "503", Warn: true},
		{Name: "check_core_updates", Summary: "turned off", NotRun: true},
	} {
		colored := Check(e, true)
		assert.Contains(t, colored, "\x1b[")
		assert.Equal(t, Check(e, false), escapes.ReplaceAllString(colored, ""))
	}
}

func TestInvestigating(t *testing.T) {
	assert.Equal(t, "Investigating", Investigating(false))
	assert.Equal(t, "\x1b[1mInvestigating\x1b[0m", Investigating(true))
}

func TestCall(t *testing.T) {
	tests := []struct {
		name string
		e    agent.ToolEvent
		want string
	}{
		{
			"one text parameter",
			agent.ToolEvent{Name: "find_in_code", Params: json.RawMessage(`{"text":"acme_cache_"}`), Summary: "no matches in installed code"},
			`  → find_in_code("acme_cache_")      no matches in installed code`,
		},
		{
			"named parameters, in the model's order",
			agent.ToolEvent{Name: "list_autoloaded_options", Params: json.RawMessage(`{"prefix":"acme_","limit":10}`), Summary: "12 options, 1.9 MB"},
			`  → list_autoloaded_options(prefix="acme_", limit=10)  12 options, 1.9 MB`,
		},
		{"no parameters", agent.ToolEvent{Name: "http_check", Params: json.RawMessage(`{}`)}, "  → http_check()"},
		{
			"lists and objects",
			agent.ToolEvent{Name: "submit_report", Params: json.RawMessage(`{"summary":"Short.","explanations":[{},{}],"x":{"a":1}}`), Summary: "2 explanations, 0 observations"},
			`  → submit_report(summary="Short.", explanations=[2 items], x={…})  2 explanations, 0 observations`,
		},
		{
			"error",
			agent.ToolEvent{Name: "find_in_code", Params: json.RawMessage(`{"text":"ab"}`), Err: &domain.ToolError{Kind: domain.KindInvalidParams, Message: "parameter \"text\" must be\nfrom 3 to 200 characters"}},
			`  ✗ find_in_code("ab")               parameter "text" must be from 3 to 200 characters`,
		},
		{
			"warning",
			agent.ToolEvent{Name: "http_check", Params: json.RawMessage(`{"path":"/shop/"}`), Summary: "503", Warn: true},
			`  ! http_check("/shop/")             503`,
		},
		{"not JSON", agent.ToolEvent{Name: "http_check", Params: json.RawMessage(`{"path":`)}, "  → http_check(…)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Call(tt.e, false)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, escapes.ReplaceAllString(Call(tt.e, true), ""), "color must not change the text")
		})
	}
}

// TestCallIsSanitized checks the parts of a line that come from the model:
// the name of a tool that doesn't exist, and the parameters.
func TestCallIsSanitized(t *testing.T) {
	e := agent.ToolEvent{
		Name:   "\x1b[2Jrun_shell",
		Params: json.RawMessage(`{"text":"password=hunter2-secret \u001b[31m","limit":5}`),
		Err:    &domain.ToolError{Kind: domain.KindUnknownTool, Message: "unknown tool \"\x1b[2Jrun_shell\""},
	}

	got := Call(e, false)

	assert.NotContains(t, got, "\x1b")
	assert.NotContains(t, got, "hunter2")
	assert.Contains(t, got, "password=[redacted]")
	assert.Contains(t, got, "run_shell")
}

func TestCallIsOneShortLine(t *testing.T) {
	long := strings.Repeat("größer ", 60)
	e := agent.ToolEvent{Name: "find_in_code", Params: json.RawMessage(`{"text":"` + long + `","limit":5}`), Summary: long}

	got := Call(e, false)

	assert.LessOrEqual(t, utf8.RuneCountInString(got), 100)
	assert.NotContains(t, got, "\n")
	assert.True(t, strings.HasSuffix(got, "…"))
}
