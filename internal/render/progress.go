package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

const (
	// toolWidth fits the longest name of a baseline tool.
	toolWidth = 20
	// callWidth is where the summary of an investigation call starts, unless
	// the call is longer.
	callWidth = 33
	// maxCallRunes and maxValueRunes bound a call and one text in it, so the
	// summary keeps some room.
	maxCallRunes  = 64
	maxValueRunes = 32
)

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
	text = format.OneLine(text)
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

// Investigating returns the progress line that starts the investigation.
func Investigating(color bool) string { return paint(color, bold, "Investigating") }

// Call returns the progress line of one tool call of the investigation: the
// call, as a person would write it, then its summary or a short form of its
// error. The tool's name and parameters come from the model, so the whole line
// is sanitized.
func Call(e agent.ToolEvent, color bool) string {
	mark, text := paint(color, cyan, "→"), e.Summary
	switch {
	case e.Err != nil:
		mark, text = paint(color, red, "✗"), e.Err.Error()
	case e.Warn:
		mark = paint(color, yellow, "!")
	}
	name := format.OneLine(e.Name)
	params := arguments(e.Params, maxCallRunes-utf8.RuneCountInString(name)-len("()"))
	call := sanitize.Cut(format.OneLine(name+"("+params+")"), maxCallRunes)
	text = format.OneLine(text)
	if text == "" {
		return "  " + mark + " " + call
	}
	left := call + pad(call, callWidth)
	room := maxWidth - len("  x ") - utf8.RuneCountInString(left)
	if domain.KindOf(e.Err) == domain.KindConnectionLost {
		text = sanitize.CutKeepHosts(text, room)
	} else {
		text = sanitize.Cut(text, room)
	}
	return "  " + mark + " " + left + text
}

// arguments renders the parameters of a call: one text alone as a quoted
// string, anything else as name=value, in the model's order, as many as fit in
// room runes. Long texts are cut, and lists and objects show only their size.
// What isn't a JSON object is an ellipsis.
func arguments(raw json.RawMessage, room int) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "…"
	}
	var names, values []string
	var lone string // the value when it is a text, for a call with one parameter
	for dec.More() {
		tok, err := dec.Token()
		name, ok := tok.(string)
		var value json.RawMessage
		if err != nil || !ok || dec.Decode(&value) != nil {
			return "…"
		}
		text, isText := argument(value)
		names, values = append(names, name), append(values, text)
		if isText {
			lone = text
		}
	}
	switch {
	case len(names) == 1 && lone != "":
		return lone
	case len(names) == 0:
		return ""
	}
	out := names[0] + "=" + values[0]
	for i := 1; i < len(names); i++ {
		next := out + ", " + names[i] + "=" + values[i]
		if utf8.RuneCountInString(next) > room {
			return out + ", …"
		}
		out = next
	}
	return out
}

// argument renders one parameter's value, and whether it is a text.
func argument(value json.RawMessage) (string, bool) {
	var text string
	var list []json.RawMessage
	switch {
	case json.Unmarshal(value, &text) == nil:
		return strconv.Quote(sanitize.Cut(text, maxValueRunes)), true
	case json.Unmarshal(value, &list) == nil:
		return "[" + format.Count(len(list), "item") + "]", false
	case bytes.HasPrefix(bytes.TrimSpace(value), []byte("{")):
		return "{…}", false
	}
	return string(bytes.TrimSpace(value)), false
}
