package audit

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// minInvestigation is the least time the investigation needs. With less left
// after the baseline, it doesn't start.
const minInvestigation = time.Minute

// maxModelChars caps the name of a model that answered, which the API or a
// proxy in front of it sets.
const maxModelChars = 100

// Reasons an investigation doesn't start, in the loop's words for the same
// ends, and the reason of one that ends without a report. reasonNoTime goes
// with minInvestigation.
const (
	reasonTimeout     = "timeout"
	reasonNoTime      = "less than 1 minute was left after the checks (timeout)"
	reasonInterrupted = "interrupted"
	reasonConnLost    = "connection lost"
	reasonNoReport    = "no report submitted"
)

// investigate runs the model over the findings of the baseline and adds what
// it reports to r. Findings, NotEvaluated and Checks stay as they are: the
// model's calls go through rec like the baseline's, but the report was made
// before them.
func (a *Auditor) investigate(ctx context.Context, rec *recorder, base baselineRun, r *domain.Report) {
	timeout, reason := investigationTime(ctx)
	if base.connLost {
		reason = reasonConnLost
	}
	if reason != "" {
		a.log.Debug("investigation skipped", "reason", reason)
		r.Investigation = domain.Investigation{Status: "incomplete", Reason: reason}
		return
	}

	submit := newSubmitTool(r.Findings)
	all := slices.Concat(a.cfg.Baseline, a.cfg.Investigation, []agent.Tool{submit})
	wrapped := make([]agent.Tool, len(all))
	for i, t := range all {
		wrapped[i] = rec.wrap(t)
	}
	limits := a.cfg.Limits
	limits.Timeout = timeout
	loop, err := agent.New(agent.Config{
		Model: a.cfg.Model, Tools: wrapped, Limits: limits, FinishPrompt: finishPrompt,
		// audit never offers a mutating tool, whatever the approval mode.
		Approval: domain.ApprovalReadOnly,
		Logger:   a.log, OnTool: a.cfg.OnTool,
	})
	if err != nil {
		r.Investigation = domain.Investigation{Status: "incomplete", Reason: sanitize.Text(err.Error())}
		return
	}

	a.log.Debug("investigation", "tools", len(wrapped), "timeout", timeout, "max_iterations", limits.MaxIterations, "max_tokens", limits.MaxTokens)
	if a.cfg.OnInvestigate != nil {
		a.cfg.OnInvestigate()
	}
	panics := len(rec.panics)
	out := loop.Run(ctx, systemPrompt, firstMessage(a.cfg.Site, *r, base.checks, a.cfg.Notes))

	sub, _ := submit.result()
	finish(r, sub, out)
	addPanicNotices(r, rec.panics[panics:])
}

// finish puts the model's report and how its run went into r. The model's
// text stands in for a summary it didn't submit, with the same limit.
func finish(r *domain.Report, sub submission, out agent.Outcome) {
	r.Summary = cmp.Or(sub.Summary, sanitize.Cut(strings.TrimSpace(sanitize.Text(out.Text)), maxSummaryChars))
	r.Explanations = append(r.Explanations, sub.Explanations...)
	r.Observations = append(r.Observations, sub.Observations...)
	r.Investigation = domain.Investigation{
		Status: "complete", Iterations: out.Iterations, Usage: out.Usage, Models: cleanModels(out.Models),
	}
	if !out.Done {
		// A model error can quote what it was sent.
		r.Investigation.Status = "incomplete"
		r.Investigation.Reason = cmp.Or(sanitize.Text(out.Reason), reasonNoReport)
	}
}

// cleanModels returns the names of the models that answered as the report shows
// them: sanitized, on one line and capped, once each.
func cleanModels(names []string) []string {
	var clean []string
	for _, name := range names {
		name = sanitize.Cut(format.OneLine(sanitize.Text(name)), maxModelChars)
		if name != "" && !slices.Contains(clean, name) {
			clean = append(clean, name)
		}
	}
	return clean
}

// addPanicNotices tells the user about the tools that panicked during the
// run, once each.
func addPanicNotices(r *domain.Report, names []string) {
	for _, name := range names {
		notice := sanitize.Text(fmt.Sprintf("The %s tool had an internal error during the investigation, "+
			"and the model went on without it. Please report it as a bug.", name))
		if !slices.Contains(r.Notices, notice) {
			r.Notices = append(r.Notices, notice)
		}
	}
}

// investigationTime returns how long the investigation may take: what is left
// before ctx's deadline, or 0 for no limit. It returns a reason instead when
// the investigation can't start, because ctx has ended or less than
// minInvestigation is left.
func investigationTime(ctx context.Context) (time.Duration, string) {
	switch err := ctx.Err(); {
	case errors.Is(err, context.DeadlineExceeded):
		return 0, reasonTimeout
	case err != nil:
		return 0, reasonInterrupted
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0, ""
	}
	left := time.Until(deadline)
	if left < minInvestigation {
		return 0, reasonNoTime
	}
	return left, ""
}
