// Package audit runs an audit: the baseline tools, then the rules over the
// facts they gathered, then the model's investigation of the findings, then
// the report.
package audit

import (
	"context"
	"encoding/json"
	"fmt"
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
	// Baseline tools always run, all of them, in this order. The model can
	// call them again during the investigation.
	Baseline []agent.Tool
	// Investigation tools are for the model. An audit without one only uses
	// their names, to say which tool a skipped rule needs.
	Investigation []agent.Tool
	Rules         []rules.Rule
	// Mutating tools can change the site. Approval decides what an ask does
	// with them: it doesn't offer them (read-only), each call needs the
	// Confirmer's yes (confirm), or they run without asking (auto). Audit
	// ignores all three: it never offers a mutating tool, in any mode.
	Mutating  []agent.Tool
	Approval  domain.Approval
	Confirmer agent.Confirmer
	// Model investigates the findings. Nil means rules only.
	Model agent.Model
	// Notes is what the user wrote about the site, for the model.
	Notes string
	// Limits bound the run. The timeout covers the baseline too: the
	// investigation gets what is left of it.
	Limits agent.Limits
	// Logger receives debug logs. Nil discards them.
	Logger *slog.Logger
	// OnTool is called after every tool that ran. Baseline tools have
	// iteration 0, and the investigation's calls the model turn that asked for
	// them. It may be nil.
	OnTool func(agent.ToolEvent)
	// OnBaseline is called once, when the baseline is done and its findings
	// are final, before the investigation starts. It may be nil.
	OnBaseline func(domain.Report)
	// OnInvestigate is called once when the investigation starts, before the
	// first model call. It isn't called when the investigation doesn't start.
	// It may be nil.
	OnInvestigate func()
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
// gathered. Findings, their severities and every fact that failed are final
// then: the model investigates them, but nothing it does changes them. It
// always returns a report: what could not be checked, because a tool failed or
// ctx ended, is listed there with the reason, and so is why an investigation
// is incomplete.
//
// The timeout of the limits starts now and covers the whole audit.
func (a *Auditor) Audit(ctx context.Context) domain.Report {
	if timeout := a.cfg.Limits.Timeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return a.audit(ctx, &recorder{log: a.log})
}

// audit is Audit with the recorder that wraps every tool of the run.
func (a *Auditor) audit(ctx context.Context, rec *recorder) domain.Report {
	base := a.runBaseline(ctx, rec)

	findings, skipped := a.evaluate(rec.facts)
	report := domain.Report{
		Mode:          "audit",
		Site:          a.cfg.Site,
		GeneratedAt:   a.now().UTC(),
		Checks:        base.ran,
		PlannedChecks: len(a.cfg.Baseline),
		Findings:      findings,
		Explanations:  []domain.Explanation{},
		Observations:  []domain.Observation{},
		NotEvaluated:  skipped,
		Notices:       append([]string{}, rec.facts.Notices...),
		Investigation: domain.Investigation{Status: "skipped", Reason: "no model was used"},
		Actions:       []domain.Action{},
	}
	cleanNotices(report.Notices)
	if a.cfg.OnBaseline != nil {
		a.cfg.OnBaseline(report)
	}
	if a.cfg.Model != nil {
		a.investigate(ctx, rec, base, &report)
	}
	return report
}

// baselineParams are the parameters of every baseline call: none, so each tool
// uses its defaults and http_check requests the home page. A constant, so no
// call can change them for the next.
const baselineParams = `{}`

// baselineRun is what the baseline did.
type baselineRun struct {
	// ran counts the tools that ran.
	ran int
	// checks has every tool's output or failure, in order.
	checks []check
	// connLost is true when the connection was lost, so no later call can work.
	connLost bool
}

// runBaseline runs the baseline tools in order. A failed tool doesn't stop the
// rest, unless the connection was lost or ctx ended: then no other tool can
// work, and their facts are marked as failed. A tool that isn't read-only
// never runs.
func (a *Auditor) runBaseline(ctx context.Context, rec *recorder) baselineRun {
	var run baselineRun
	var stopped string
	for _, t := range a.cfg.Baseline {
		if stopped == "" {
			stopped = ending(ctx, "")
		}
		if stopped != "" {
			reason := "not run: " + stopped
			rec.markFailed(t.Name(), json.RawMessage(baselineParams), reason)
			run.checks = append(run.checks, check{name: t.Name(), failure: reason})
			continue
		}
		if t.Permission() != domain.PermissionReadOnly {
			// An audit only reads, so a tool that can change the site never
			// runs in it. One in the baseline is a bug, and the report says so.
			reason := "not run: it can change the site, and an audit only reads"
			rec.facts.Merge(domain.Facts{Notices: []string{sanitize.Text(fmt.Sprintf(
				"The %s tool can change the site, so the audit didn't run it. Please report it as a bug.", t.Name()))}})
			run.checks = append(run.checks, check{name: t.Name(), failure: reason})
			continue
		}
		run.ran++
		res, err := a.runTool(ctx, rec.wrap(t))
		c := check{name: t.Name(), content: res.Content}
		if err != nil {
			c.failure = err.Error()
		}
		run.checks = append(run.checks, c)
		if domain.KindOf(err) == domain.KindConnectionLost {
			stopped = "the connection was lost"
			run.connLost = true
		}
	}
	return run
}

// runTool runs one wrapped baseline tool and reports it to the logger and
// OnTool. It returns what the tool returned.
func (a *Auditor) runTool(ctx context.Context, t agent.Tool) (agent.Result, error) {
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
	return res, err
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

// explainUntried fills in the tool that provides each fact that nobody tried
// to gather, and the reason that names it.
func (a *Auditor) explainUntried(skipped []domain.Skipped) {
	for _, s := range skipped {
		for i := range s.Missing {
			if s.Missing[i].Reason != "" {
				continue
			}
			s.Missing[i].Tool = a.providerOf(s.Missing[i].Kind)
			s.Missing[i].Reason = "no tool provides it"
			if s.Missing[i].Tool != "" {
				s.Missing[i].Reason = "needs " + s.Missing[i].Tool
			}
		}
	}
}

// providerOf returns the name of the first tool that provides k, or "" when
// none does.
func (a *Auditor) providerOf(k domain.FactKind) string {
	for _, t := range slices.Concat(a.cfg.Baseline, a.cfg.Investigation) {
		if slices.Contains(tools.Provides(t.Name(), nil), k) {
			return t.Name()
		}
	}
	return ""
}

// cleanFindings returns the findings with every text sanitized, IDs included.
// Masking can make two IDs equal, and an ID has to name one finding, so a
// repeated one gets the first suffix from "#2" on that no other finding has.
// Findings come in a fixed order, so the suffixes are the same on every run.
func cleanFindings(findings []domain.Finding) []domain.Finding {
	return cleanFindingsKeeping(findings, map[string]string{})
}

// cleanFindingsKeeping is cleanFindings for a run that evaluates the rules
// again as facts arrive, such as ask. kept holds the ID of every finding that
// was given one, by the finding's rule and its ID before cleaning. Those keep
// their IDs, so the one the model was shown always stays valid, and the others
// avoid them. kept is updated with the IDs of the new findings.
func cleanFindingsKeeping(findings []domain.Finding, kept map[string]string) []domain.Finding {
	out := make([]domain.Finding, len(findings))
	keys := make([]string, len(findings))
	own := make(map[string]bool, len(findings))
	seen := make(map[string]int, len(findings))
	for i, f := range findings {
		// A rule can repeat an ID, so the count of earlier copies is part of the key.
		base := f.RuleID + "\x00" + f.ID
		keys[i] = base + "\x00" + strconv.Itoa(seen[base])
		seen[base]++
		// The ID is shown to the model and accepted by submit_report, so it is
		// cleaned like what the model reads: the two can't differ.
		f.ID = removeMarkers(scrub(sanitize.Text(f.ID)))
		f.Title = sanitize.Text(f.Title)
		f.Detail = sanitize.Text(f.Detail)
		f.Recommendation = sanitize.Text(f.Recommendation)
		out[i] = f
		own[f.ID] = true
	}
	taken := make(map[string]bool, len(out)+len(kept))
	for _, id := range kept {
		taken[id] = true
	}
	for i := range out {
		if id, ok := kept[keys[i]]; ok {
			out[i].ID = id
			continue
		}
		base := out[i].ID
		id := base
		for n := 2; taken[id] || (id != base && own[id]); n++ {
			id = base + "#" + strconv.Itoa(n)
		}
		taken[id] = true
		out[i].ID = id
		kept[keys[i]] = id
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
