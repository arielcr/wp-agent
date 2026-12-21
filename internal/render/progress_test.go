package render

import (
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
