package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/tools"
)

// recorder collects the facts of the tools it wraps. It is the one place where
// a tool's output is sanitized, so the model, the logs and the progress output
// never see the original. Facts are kept as they are, because the rules need
// them: the audit sanitizes the findings the rules make of them as soon as they
// are made. Only the reasons of missing facts are sanitized here.
type recorder struct {
	log   *slog.Logger
	facts domain.Facts
	// panics names the tools that panicked, in order, once per call.
	panics []string
	// announce, when set, is called after every tool that succeeded and has
	// recorded its facts. What it returns is appended to the tool's result.
	// It must be sanitized: it is not cleaned again.
	announce func() string
	// what names the run in the reasons that say why it ended: "the audit", or
	// "the run" for an ask. Empty means "the audit".
	what string
	// actions are the calls of mutating tools, in order.
	actions []domain.Action
}

// Caps on the texts of an action in the report, in characters. The
// description and the reason have the question's cap, so the report keeps
// what the user saw, and a reason keeps the command to go back.
const (
	maxActionText   = domain.MaxActionText // the description and the reason
	maxActionParams = 500
	maxActionLine   = 300 // the summary, on one line
	maxActionTool   = 100
)

// recordAction records a call of a mutating tool and what came of it, for the
// report. It takes them from the loop's event, which the tool layer filled,
// never from the model's text: the description comes from the tool's Describe,
// cleaned by the wrapper, the summary and the error of a failed call from the
// wrapper too, and the reason of a denial from the approval. Each text is
// cleaned again here and capped, the model's parameters included.
func (r *recorder) recordAction(e agent.ToolEvent) {
	a := domain.Action{
		Tool:        sanitize.Cut(format.OneLine(e.Name), maxActionTool),
		Description: sanitize.Cut(strings.TrimSpace(sanitize.Text(e.Description)), maxActionText),
		Params:      sanitize.Cut(cleanParams(e.Params), maxActionParams),
	}
	switch {
	case e.Denied != "":
		a.Outcome, a.Reason = domain.ActionDenied, oneLine(e.Denied, maxActionText)
	case nothingRan(e.Err):
		a.Outcome, a.Reason = domain.ActionDenied, oneLine(e.Err.Error(), maxActionText)
	case e.Err != nil:
		a.Outcome, a.Reason = domain.ActionFailed, oneLine(e.Err.Error(), maxActionText)
	default:
		a.Outcome, a.Summary = domain.ActionPerformed, oneLine(e.Summary, maxActionLine)
	}
	r.actions = append(r.actions, a)
}

// nothingRan reports whether err says that its call changed nothing, whatever
// its kind.
func nothingRan(err error) bool {
	var te *domain.ToolError
	return errors.As(err, &te) && te.NothingRan
}

// oneLine is text of an action cleaned, on one line and capped at maxRunes.
func oneLine(s string, maxRunes int) string {
	return sanitize.Cut(format.OneLine(sanitize.Text(s)), maxRunes)
}

// cleanParams is the parameters of a call as compact JSON text, each key and
// string cleaned as it decodes, so that an escape such as \u001b, or a secret
// spelled with escapes, doesn't get past the sanitizer. Keys keep their order
// and duplicates stay, so the record shows everything the model sent. Text
// that isn't one JSON value is cleaned as it is.
func cleanParams(raw json.RawMessage) string {
	if clean, ok := cleanJSON(raw); ok {
		return clean
	}
	return sanitize.Text(string(raw))
}

// cleanJSON re-encodes one JSON value token by token, with every string
// cleaned. It reports false when raw isn't one JSON value.
func cleanJSON(raw json.RawMessage) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	type frame struct {
		object bool
		n      int // keys and values written so far
	}
	var (
		b     strings.Builder
		stack []frame
		done  bool
	)
	write := func(s string) {
		if n := len(stack); n > 0 {
			top := &stack[n-1]
			switch {
			case top.object && top.n%2 == 1:
				b.WriteString(":")
			case top.n > 0:
				b.WriteString(",")
			}
			top.n++
		}
		b.WriteString(s)
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return b.String(), done
		}
		if err != nil || done {
			return "", false
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				write(string(t))
				stack = append(stack, frame{object: t == '{'})
			default:
				stack = stack[:len(stack)-1]
				b.WriteString(string(t))
			}
		case string:
			write(quoteJSON(sanitize.Text(t)))
		case json.Number:
			write(t.String())
		case bool:
			write(strconv.FormatBool(t))
		case nil:
			write("null")
		}
		done = len(stack) == 0
	}
}

// quoteJSON is s as a JSON string, without HTML escapes.
func quoteJSON(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // A string always encodes.
	return strings.TrimSuffix(b.String(), "\n")
}

// describer is an optional method of a tool: it says what a call would do, for
// the prompt that asks the user to confirm it.
type describer interface {
	Describe(ctx context.Context, params json.RawMessage) (string, error)
}

// wrap returns t with its output sanitized and its facts recorded. The result
// has a Describe method only if t has one.
func (r *recorder) wrap(t agent.Tool) agent.Tool {
	recorded := recordedTool{Tool: t, rec: r}
	if d, ok := t.(describer); ok {
		return &describedTool{recordedTool: recorded, inner: d}
	}
	return &recorded
}

// markFailed records that a call of a tool failed. The kinds of facts the call
// gathers are marked as failed, except those already gathered or explained.
func (r *recorder) markFailed(tool string, params json.RawMessage, reason string) {
	var missing []domain.MissingFact
	for _, k := range tools.Provides(tool, params) {
		missing = append(missing, domain.MissingFact{Kind: k, Failed: true, Reason: reason})
	}
	r.facts.Merge(domain.Facts{Missing: missing})
}

type recordedTool struct {
	agent.Tool
	rec *recorder
}

// Execute implements agent.Tool.
func (t *recordedTool) Execute(ctx context.Context, params json.RawMessage) (agent.Result, error) {
	res, err := agent.Execute(ctx, t.rec.log, t.Tool, params)
	if err != nil {
		if agent.Panicked(err) {
			t.rec.panics = append(t.rec.panics, t.Name())
		}
		err = cleanError(ctx, t.rec.what, err)
		if readsFacts(err) {
			t.rec.markFailed(t.Name(), params, err.Error())
		}
		return agent.Result{}, err
	}
	facts := res.Facts
	facts.Missing = make([]domain.MissingFact, len(res.Facts.Missing))
	for i, m := range res.Facts.Missing {
		m.Reason = sanitize.Text(m.Reason)
		// Only the audit names the tool that a fact nobody gathered needs.
		m.Tool = ""
		facts.Missing[i] = m
	}
	t.rec.facts.Merge(facts)
	res.Content = scrub(sanitize.Text(res.Content))
	res.Summary = sanitize.Text(res.Summary)
	if t.rec.announce != nil {
		res.Content += t.rec.announce()
	}
	return res, nil
}

// describedTool is a recordedTool whose inner tool can describe a call. It is
// a type of its own because embedding agent.Tool hides the inner method.
type describedTool struct {
	recordedTool
	inner describer
}

// Describe forwards to the inner tool.
func (t *describedTool) Describe(ctx context.Context, params json.RawMessage) (string, error) {
	text, err := t.inner.Describe(ctx, params)
	if err != nil {
		return "", cleanError(ctx, t.rec.what, err)
	}
	return sanitize.Text(text), nil
}

// readsFacts reports whether a failed call got as far as reading the site.
// Wrong parameters, an unknown tool and a call the user denied read nothing, so
// no fact failed: the same tool can still gather them.
func readsFacts(err error) bool {
	switch domain.KindOf(err) {
	case domain.KindInvalidParams, domain.KindUnknownTool, domain.KindDenied:
		return false
	}
	return true
}

// cleanError returns err with a sanitized message and the same kind, and keeps
// whether nothing ran. It doesn't wrap err, which would keep the original text
// within reach.
//
// An error that the end of ctx caused says why ctx ended: the error itself would
// only say "context canceled", or that a command ran out of time. Any other
// error keeps its message, such as invalid parameters the model can correct.
//
// A lost connection keeps user@host readable, although it looks like an email
// address: the runners write that host from the configuration, and the user has
// to check it.
//
// The message is cleaned before wp-agent's own lines are removed from it, as a
// result's content is, so a character that cleaning removes can't hide them.
func cleanError(ctx context.Context, what string, err error) error {
	kind, msg, none := domain.KindOf(err), err.Error(), nothingRan(err)
	if end := ending(ctx, what); end != "" && stoppedByEnd(err) {
		msg = "stopped: " + end
	}
	if kind == domain.KindConnectionLost {
		return &domain.ToolError{Kind: kind, Message: scrub(sanitize.KeepHosts(msg)), NothingRan: none}
	}
	return &domain.ToolError{Kind: kind, Message: scrub(sanitize.Text(msg)), NothingRan: none}
}

// stoppedByEnd reports whether err can come from a context that ended: a
// timeout, or a cancellation or deadline in its chain.
func stoppedByEnd(err error) bool {
	return domain.KindOf(err) == domain.KindTimeout ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// ending says why ctx has ended, or "" while it is live.
func ending(ctx context.Context, what string) string {
	if what == "" {
		what = "the audit"
	}
	switch err := ctx.Err(); {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return what + " ran out of time"
	default:
		return what + " was interrupted"
	}
}

// lastStepNotice finds the loop's last-step notice, in any case or spacing, in
// text that fold has turned into plain ASCII forms. Its words may run
// together, as they do once cleaning removes an invisible character between
// them. Removing it from site text, such as a log line that quotes it, keeps
// the loop's own notice the only one the model ever reads.
var lastStepNotice = regexp.MustCompile(`(?i)` + strings.Join(func() []string {
	words := strings.Fields(agent.LastStepNotice)
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	return words
}(), `\s*`))

// scrub removes from site text what only wp-agent may say to the model: the
// loop's last-step notice and the line that announces findings. The text must
// be sanitized already, so no character that sanitizing removes can split them.
func scrub(text string) string { return removeAnnouncement(removeNotice(text)) }

// removeNotice replaces every form of the loop's last-step notice in text,
// lookalikes included, as removeAnnouncement does for its line.
func removeNotice(text string) string {
	return removeMatches(text, lastStepNotice, "[notice text removed]")
}
