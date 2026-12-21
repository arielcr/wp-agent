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
}

func TestProgressColorDoesNotChangeTheText(t *testing.T) {
	for _, e := range []agent.ToolEvent{
		{Name: "site_info", Summary: "WordPress 7.2"},
		{Name: "site_info", Err: errors.New("too slow")},
	} {
		colored := Check(e, true)
		assert.Contains(t, colored, "\x1b[")
		assert.Equal(t, Check(e, false), escapes.ReplaceAllString(colored, ""))
	}
}
