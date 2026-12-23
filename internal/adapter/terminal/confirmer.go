// Package terminal asks the user on a terminal to approve a tool call that
// changes a site.
package terminal

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// Caps on what the prompt shows, so that no value can push the question off
// the screen.
const (
	// maxValue caps the site line, the tool and each parameter's value, in
	// characters.
	maxValue = 200
	// maxName caps the name of a parameter.
	maxName = 50
	// maxDescription caps the description, in characters.
	maxDescription = 500
	// maxParams is the most parameters listed.
	maxParams = 10
)

// label is the width of the labels of the prompt, such as "Parameters  ".
const label = 12

// Confirmer asks on a terminal whether a mutating tool call may run. It writes
// the question to the writer it was given, which is standard error, because
// standard output holds the report, and reads one line of answer.
//
// Only "y" or "yes", in any case, runs the call. An empty answer, anything
// else, the end of the input, a read error and a context that ends deny it.
//
// It implements agent.Confirmer. It asks one question at a time.
type Confirmer struct {
	in   *bufio.Reader
	out  io.Writer
	site string

	mu sync.Mutex
	// abandoned is true once a read was left behind by a context that ended.
	// That read still takes the next line, so nothing more is asked.
	abandoned bool
}

// New returns a Confirmer that reads answers from in and writes its questions
// to out. site and where name the site in every question: where says how it
// is reached, such as "ssh deploy@example.com, /var/www/html".
func New(in io.Reader, out io.Writer, site domain.SiteRef, where string) *Confirmer {
	line := site.Name + " (" + where + ", " + site.URL + ")"
	return &Confirmer{
		in:  bufio.NewReader(in),
		out: out,
		// A host is what the user checks, so it isn't masked as an email
		// address.
		site: sanitize.CutKeepHosts(format.OneLine(sanitize.KeepHosts(line)), maxValue),
	}
}

// Errors of a question that got no answer.
var (
	errEndOfInput = errors.New("the input ended without an answer")
	errAbandoned  = errors.New("an earlier question was left without an answer, so nothing more is asked")
)

// Confirm asks whether the action may run. It returns true only for an answer
// of "y" or "yes", and an error when no answer came.
//
// It asks nothing once ctx has ended, and returns as soon as ctx ends while it
// waits. A read of a terminal can't be stopped portably, so the read goes on
// in the background until a line or the end of the input arrives, or the
// program exits. Its answer is dropped, and the Confirmer asks nothing more,
// because that read would take the answer to the next question.
func (c *Confirmer) Confirm(ctx context.Context, a agent.Action) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.abandoned {
		return false, errAbandoned
	}
	if _, err := io.WriteString(c.out, c.prompt(a)); err != nil {
		return false, fmt.Errorf("can't write the question: %w", err)
	}
	line, err := c.readLine(ctx)
	if err != nil {
		// End the line of the question, so the next output starts on its own.
		_, _ = io.WriteString(c.out, "\n")
		return false, err
	}
	return isYes(line), nil
}

// isYes reports whether an answer is "y" or "yes", in any case, with spaces
// around it. The comparison is ASCII only: Unicode case folding would take a
// long s (ſ) for an s.
func isYes(line string) bool {
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

type lineResult struct {
	line string
	err  error
}

// readLine reads one whole line. A line that the end of the input cut short
// is no answer: it was never sent with Enter.
func (c *Confirmer) readLine(ctx context.Context) (string, error) {
	ch := make(chan lineResult, 1)
	go func() {
		line, err := c.in.ReadString('\n')
		ch <- lineResult{line, err}
	}()
	select {
	case <-ctx.Done():
		c.abandoned = true
		return "", ctx.Err()
	case r := <-ch:
		switch {
		case errors.Is(r.err, io.EOF):
			return "", errEndOfInput
		case r.err != nil:
			return "", fmt.Errorf("can't read the answer: %w", r.err)
		}
		return r.line, nil
	}
}

// prompt is the question about a: the site, the tool, what the call would do
// and its parameters, each cleaned and capped, then the question itself.
func (c *Confirmer) prompt(a agent.Action) string {
	var b strings.Builder
	b.WriteString("\nwp-agent asks before a tool changes the site. Nothing has changed yet.\n")
	field(&b, "Site", []string{c.site})
	field(&b, "Tool", []string{value(a.Tool, maxValue)})
	if d := value(a.Description, maxDescription); d != "" {
		field(&b, "Action", []string{d})
	}
	field(&b, "Parameters", params(a.Params))
	b.WriteString("Run it? Only y or yes runs it [y/N]: ")
	return b.String()
}

// field writes a labeled field, one value per line.
func field(b *strings.Builder, name string, values []string) {
	left := "  " + name + strings.Repeat(" ", label-len(name))
	for _, v := range values {
		b.WriteString(left + v + "\n")
		left = strings.Repeat(" ", 2+label)
	}
}

// value is untrusted text as the prompt shows it: cleaned, masked, on one line
// and capped.
func value(s string, maxRunes int) string {
	return sanitize.Cut(format.OneLine(sanitize.Text(s)), maxRunes)
}

// params lists the parameters as "name: value", sorted by name. A string is
// shown without its quotes, and any other value as compact JSON. Parameters
// that are not a JSON object are shown as they are.
func params(raw json.RawMessage) []string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []string{"none"}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []string{value(string(raw), maxValue)}
	}
	if len(fields) == 0 {
		return []string{"none"}
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	slices.SortFunc(names, func(x, y string) int { return cmp.Compare(x, y) })

	var lines []string
	for i, name := range names {
		if i == maxParams {
			lines = append(lines, fmt.Sprintf("… %d more not shown", len(names)-maxParams))
			break
		}
		lines = append(lines, value(name, maxName)+": "+value(paramValue(fields[name]), maxValue))
	}
	return lines
}

// paramValue is one parameter's value: a string without its quotes, anything
// else as compact JSON.
func paramValue(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) == nil {
		return compact.String()
	}
	return string(raw)
}
