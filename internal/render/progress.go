package render

import (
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
// its summary, or a short form of its error.
func Check(e agent.ToolEvent, color bool) string {
	mark, text := paint(color, green, "✓"), e.Summary
	if e.Err != nil {
		mark, text = paint(color, red, "✗"), e.Err.Error()
	}
	left := e.Name + pad(e.Name, toolWidth)
	room := maxWidth - len("  x ") - utf8.RuneCountInString(left)
	return strings.TrimRight("  "+mark+" "+left+sanitize.Cut(oneLine(text), room), " ")
}

// Baseline returns the progress line that ends the baseline.
func Baseline(r domain.Report, color bool) string {
	return paint(color, bold, "Baseline") + "   " +
		format.Count(r.Checks, "check") + ", " + format.Count(len(r.Findings), "finding")
}
