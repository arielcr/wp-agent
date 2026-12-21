// Package audit runs an audit: the baseline tools, then the rules over the
// facts they gathered, then the report.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/rules"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/tools"
)

// Config configures an Auditor.
type Config struct {
	Site domain.SiteRef
	// Baseline tools always run, all of them, in this order.
	Baseline []agent.Tool
	// Investigation tools are for the model. An audit without one only uses
	// their names, to say which tool a skipped rule needs.
	Investigation []agent.Tool
	Rules         []rules.Rule
	// Model investigates the findings. Nil means rules only, which is all that
	// Audit does for now: it doesn't use Model or Notes yet.
	Model agent.Model
	// Notes is what the user wrote about the site, for the model.
	Notes string
	// Limits bound the run. The timeout covers the baseline too.
	Limits agent.Limits
	// Logger receives debug logs. Nil discards them.
	Logger *slog.Logger
	// OnTool is called after every tool that ran. Baseline tools have
	// iteration 0. It may be nil.
	OnTool func(agent.ToolEvent)
	// Now is the clock of the report. Nil means time.Now.
	Now func() time.Time
}

// Auditor audits one site.
type Auditor struct {
	cfg Config
	log *slog.Logger
	now func() time.Time
}

// New returns an Auditor.
func New(cfg Config) *Auditor {
	a := &Auditor{cfg: cfg, log: cfg.Logger, now: cfg.Now}
	if a.log == nil {
		a.log = slog.New(slog.DiscardHandler)
	}
	if a.now == nil {
		a.now = time.Now
	}
	return a
}

// Audit runs the baseline and evaluates the rules once, on everything it
// gathered. It always returns a report: what could not be checked, because a
// tool failed or ctx ended, is listed there with the reason.
func (a *Auditor) Audit(ctx context.Context) domain.Report {
	if timeout := a.cfg.Limits.Timeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	rec := &recorder{log: a.log}
	ran := a.runBaseline(ctx, rec)

	findings, skipped := a.evaluate(rec.facts)
	report := domain.Report{
		Mode:          "audit",
		Site:          a.cfg.Site,
		GeneratedAt:   a.now().UTC(),
		Checks:        ran,
		PlannedChecks: len(a.cfg.Baseline),
		Findings:      findings,
		Explanations:  []domain.Explanation{},
		Observations:  []domain.Observation{},
		NotEvaluated:  skipped,
		Notices:       append([]string{}, rec.facts.Notices...),
		Investigation: domain.Investigation{Status: "skipped", Reason: "no model was used"},
	}
	cleanNotices(report.Notices)
	return report
}

// baselineParams are the parameters of every baseline call: none, so each tool
// uses its defaults and http_check requests the home page. A constant, so no
// call can change them for the next.
const baselineParams = `{}`

// runBaseline runs the baseline tools in order and returns how many ran. A
// failed tool doesn't stop the rest, unless the connection was lost or ctx
// ended: then no other tool can work, and their facts are marked as failed.
func (a *Auditor) runBaseline(ctx context.Context, rec *recorder) (ran int) {
	var stopped string
	for _, t := range a.cfg.Baseline {
		if stopped == "" {
			stopped = ending(ctx)
		}
		if stopped != "" {
			rec.markFailed(t.Name(), json.RawMessage(baselineParams), "not run: "+stopped)
			continue
		}
		ran++
		if err := a.runTool(ctx, rec.wrap(t)); domain.KindOf(err) == domain.KindConnectionLost {
			stopped = "the connection was lost"
		}
	}
	return ran
}

// runTool runs one wrapped baseline tool and reports it to the logger and
// OnTool. It returns the tool's error.
func (a *Auditor) runTool(ctx context.Context, t agent.Tool) error {
	params := json.RawMessage(baselineParams)
	start := time.Now()
	res, err := t.Execute(ctx, params)
	elapsed := time.Since(start)

	attrs := []any{"tool", t.Name(), "duration", elapsed, "result_bytes", len(res.Content)}
	if err != nil {
		attrs = append(attrs, "kind", domain.KindOf(err), "error", err)
	}
	a.log.Debug("baseline check", attrs...)
	if a.cfg.OnTool != nil {
		a.cfg.OnTool(agent.ToolEvent{
			Name: t.Name(), Params: params, Summary: res.Summary, Warn: res.Warn, NotRun: res.NotRun, Err: err, Duration: elapsed,
		})
	}
	return err
}

// evaluate runs the rules on the facts. The findings are made of site data,
// such as plugin, table and hook names, so they are sanitized here, as soon as
// they are made: everything after uses them as they are. Missing facts that
// nobody tried to gather get the tool that provides them as their reason.
func (a *Auditor) evaluate(facts domain.Facts) ([]domain.Finding, []domain.Skipped) {
	findings, skipped := rules.Evaluate(a.cfg.Rules, facts)
	a.explainUntried(skipped)
	return cleanFindings(findings), skipped
}

// explainUntried fills in the reason of facts that nobody tried to gather with
// the tool that provides them.
func (a *Auditor) explainUntried(skipped []domain.Skipped) {
	for _, s := range skipped {
		for i := range s.Missing {
			if s.Missing[i].Reason == "" {
				s.Missing[i].Reason = a.providerOf(s.Missing[i].Kind)
			}
		}
	}
}

func (a *Auditor) providerOf(k domain.FactKind) string {
	for _, t := range slices.Concat(a.cfg.Baseline, a.cfg.Investigation) {
		if slices.Contains(tools.Provides(t.Name(), nil), k) {
			return "needs " + t.Name()
		}
	}
	return "no tool provides it"
}

// cleanFindings returns the findings with every text sanitized, IDs included.
// Masking can make two IDs equal, and an ID has to name one finding, so a
// repeated one gets the first suffix from "#2" on that no other finding has.
// Findings come in a fixed order, so the suffixes are the same on every run.
func cleanFindings(findings []domain.Finding) []domain.Finding {
	out := make([]domain.Finding, len(findings))
	own := make(map[string]bool, len(findings))
	for i, f := range findings {
		f.ID = sanitize.Text(f.ID)
		f.Title = sanitize.Text(f.Title)
		f.Detail = sanitize.Text(f.Detail)
		f.Recommendation = sanitize.Text(f.Recommendation)
		out[i] = f
		own[f.ID] = true
	}
	taken := make(map[string]bool, len(out))
	for i := range out {
		base := out[i].ID
		id := base
		for n := 2; taken[id] || (id != base && own[id]); n++ {
			id = base + "#" + strconv.Itoa(n)
		}
		taken[id] = true
		out[i].ID = id
	}
	return out
}

// cleanNotices sanitizes the notices in place. Tools write them from site data,
// such as the paths of logs.
func cleanNotices(notices []string) {
	for i, n := range notices {
		notices[i] = sanitize.Text(n)
	}
}
