package audit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/tools"
)

// recorder collects the facts of the tools it wraps. It is the one place where
// a tool's output is sanitized, so the model, the logs and the progress output
// never see the original. Facts are kept as they are, because the rules need
// them: the report sanitizes what the rules make of them. Only the reasons of
// missing facts are sanitized here.
type recorder struct {
	log   *slog.Logger
	facts domain.Facts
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

// markFailed records that a tool failed. The kinds of facts it gathers are
// marked as failed, except those already gathered or explained.
func (r *recorder) markFailed(tool, reason string) {
	var missing []domain.MissingFact
	for _, k := range tools.Provides(tool) {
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
		err = cleanError(ctx, err)
		t.rec.markFailed(t.Name(), err.Error())
		return agent.Result{}, err
	}
	facts := res.Facts
	facts.Missing = make([]domain.MissingFact, len(res.Facts.Missing))
	for i, m := range res.Facts.Missing {
		m.Reason = sanitize.Text(m.Reason)
		facts.Missing[i] = m
	}
	t.rec.facts.Merge(facts)
	res.Content = sanitize.Text(res.Content)
	res.Summary = sanitize.Text(res.Summary)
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
		return "", cleanError(ctx, err)
	}
	return sanitize.Text(text), nil
}

// cleanError returns err with a sanitized message and the same kind. It doesn't
// wrap err, which would keep the original text within reach.
//
// Once ctx has ended, that is the reason: the error itself would only say
// "context canceled", or that a command died from the same Ctrl-C.
//
// A lost connection keeps user@host readable, although it looks like an email
// address: the runners write that host from the configuration, and the user has
// to check it.
func cleanError(ctx context.Context, err error) error {
	kind, msg := domain.KindOf(err), err.Error()
	if end := ending(ctx); end != "" {
		msg = "stopped: " + end
	}
	if kind == domain.KindConnectionLost {
		return &domain.ToolError{Kind: kind, Message: sanitize.KeepHosts(msg)}
	}
	return &domain.ToolError{Kind: kind, Message: sanitize.Text(msg)}
}

// ending says why ctx has ended, or "" while it is live.
func ending(ctx context.Context) string {
	switch err := ctx.Err(); {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "the audit ran out of time"
	default:
		return "the audit was interrupted"
	}
}
