package render

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// toolWidth fits the longest name of a baseline tool.
const toolWidth = 20

// Check returns the progress line of a finished baseline check: its name and
// its summary, or a short form of its error. A result that warns, such as a
// home page that doesn't answer, and a check that a flag turned off have marks
// of their own.
func Check(e agent.ToolEvent, color bool) string {
	mark, text := paint(color, green, "✓"), e.Summary
	switch {
	case e.Err != nil:
		mark, text = paint(color, red, "✗"), e.Err.Error()
	case e.NotRun:
		mark = paint(color, dim, "○")
	case e.Warn:
		mark = paint(color, yellow, "!")
	}
	left := e.Name + pad(e.Name, toolWidth)
	room := maxWidth - len("  x ") - utf8.RuneCountInString(left)
	text = oneLine(text)
	// The host of a lost connection comes from the configuration, and the user
	// has to see it, although user@host looks like an email address.
	if domain.KindOf(e.Err) == domain.KindConnectionLost {
		text = sanitize.CutKeepHosts(text, room)
	} else {
		text = sanitize.Cut(text, room)
	}
	return strings.TrimRight("  "+mark+" "+left+text, " ")
}

// Baseline returns the progress line that ends the baseline.
func Baseline(r domain.Report, color bool) string {
	return paint(color, bold, "Baseline") + "   " + countChecks(r) + ", " + format.Count(len(r.Findings), "finding")
}

// countChecks is "8 checks", or "2 of 8 checks ran" when some didn't.
func countChecks(r domain.Report) string {
	if r.PlannedChecks > r.Checks {
		return fmt.Sprintf("%d of %s ran", r.Checks, format.Count(r.PlannedChecks, "check"))
	}
	return format.Count(r.Checks, "check")
}
