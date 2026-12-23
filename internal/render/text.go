// Package render writes what users read: the report and the progress of a run.
package render

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

const (
	// textColumn is where the title and text of a finding start, after the
	// severity.
	textColumn = 10
	// tagColumn is where the rule of a finding goes, if its title is shorter.
	tagColumn = 63
	// ruleWidth is the least width of the first column under "Not evaluated":
	// a rule, or a tool that rules need.
	ruleWidth = 19
	// changeColumn is where the text of a change starts, after its outcome.
	changeColumn = 13
)

// Text writes the report for a person to read, wrapped at 100 columns. Color
// only repeats what the text says. The texts of the report must be sanitized.
//
// Everything the model wrote is labeled as the model's: its explanation of a
// finding goes under the finding, after the rule's own text, and the rest in
// sections of its own. A report without an investigation has none of it.
func Text(w io.Writer, r domain.Report, color bool) error {
	p := printer{color: color}
	if r.Mode == "ask" {
		p.askHeader(r)
	} else {
		p.header(r)
	}
	explained := make(map[string]domain.Explanation, len(r.Explanations))
	for _, e := range r.Explanations {
		explained[e.FindingID] = e
	}
	if r.Mode == "ask" {
		p.answer(r)
		if r.MutatingOffered {
			p.changes(r.Actions)
		}
		p.heading("Findings from the rules")
		if len(r.Findings) == 0 {
			p.line("  None: no rule found a problem in what the tools read.")
		}
	}
	for _, f := range r.Findings {
		p.finding(f)
		if e, ok := explained[f.ID]; ok {
			p.explanation(e)
		}
	}
	p.notEvaluated(r.NotEvaluated, r.Mode == "ask")
	if r.Mode == "ask" {
		p.askInvestigation(r)
	} else {
		p.investigation(r)
	}
	p.notices(r.Notices)
	if _, err := io.WriteString(w, p.out.String()); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	return nil
}

// printer lays out a report. Every section starts with a blank line, except
// the header.
type printer struct {
	out   strings.Builder
	color bool
}

func (p *printer) paint(st style, s string) string { return paint(p.color, st, s) }

// line writes a line from its parts.
func (p *printer) line(parts ...string) {
	p.out.WriteString(strings.Join(parts, "") + "\n")
}

// block writes text wrapped at column indent. What goes to the left of its
// first line is first, which must take up indent columns.
func (p *printer) block(first string, indent int, text string) {
	left := first
	for _, l := range wrap(text, maxWidth-indent) {
		p.line(left, l)
		left = strings.Repeat(" ", indent)
	}
}

// heading starts a section.
func (p *printer) heading(title string) {
	p.line()
	p.line(p.paint(bold, title))
}

func (p *printer) header(r domain.Report) {
	p.line(p.paint(bold, fmt.Sprintf("Audit of %s (%s)", r.Site.Name, r.Site.URL)))
	p.line(r.GeneratedAt.UTC().Format("2006-01-02 15:04 UTC"), ". ", countChecks(r), ", ", countFindings(r.Findings), ".")
	if len(r.Findings) > 0 {
		return
	}
	p.line()
	if len(r.NotEvaluated) > 0 {
		p.line("These checks found nothing to report, but some rules were not evaluated: see below.")
	} else {
		p.line("These checks found nothing to report. That doesn't mean that the site has no problems.")
	}
}

// askHeader is the header of an ask: what was asked, and what the run did.
func (p *printer) askHeader(r domain.Report) {
	p.line(p.paint(bold, fmt.Sprintf("Question about %s (%s)", r.Site.Name, r.Site.URL)))
	p.line(r.GeneratedAt.UTC().Format("2006-01-02 15:04 UTC"), ". ", format.Count(r.Checks, "tool call"), ", ", countFindings(r.Findings), ".")
	p.line()
	p.paragraphs(2, r.Question)
}

// answer writes the model's answer to the question, which comes before the
// findings. An ask that ended without one says so.
func (p *printer) answer(r domain.Report) {
	p.heading("Answer from the model (doesn't change any finding's severity)")
	if r.Summary == "" {
		p.line("  The model gave no answer.")
		return
	}
	p.paragraphs(2, r.Summary)
}

var outcomeStyles = map[string]style{
	domain.ActionPerformed: bold,
	domain.ActionFailed:    red,
	domain.ActionDenied:    dim,
}

// changesNote ends a Changes section with a call that ran. Facts are written
// once, so a rule judges what its tools read the first time they ran, which
// can be before a change.
const changesNote = "The findings below come from what each tool read the first time it ran, which may be before these changes."

// changes lists every call of a mutating tool and what came of it, as the tool
// layer recorded it: the tool and its parameters, what it would do, and its
// result or why it failed or was denied. Only an ask that offered a mutating
// tool has the section. It says so when nothing ran, and otherwise that the
// findings may predate the changes: a failed call may have changed the site
// partway. The texts can hold site data and the model's parameters, so every
// line stays indented under the outcome.
func (p *printer) changes(actions []domain.Action) {
	p.heading("Changes")
	ran := slices.ContainsFunc(actions, func(a domain.Action) bool { return a.Outcome != domain.ActionDenied })
	if !ran {
		p.line("  No changes were made.")
	}
	for _, a := range actions {
		label := strings.ToUpper(a.Outcome)
		left := "  " + p.paint(outcomeStyles[a.Outcome], label) + pad(label, changeColumn-2)
		p.block(left, changeColumn, format.OneLine(a.Tool+" "+a.Params))
		p.paragraphs(changeColumn, a.Description)
		if a.Summary != "" {
			p.labeled(changeColumn, "Result: ", a.Summary)
		}
		if a.Reason != "" {
			p.labeled(changeColumn, "Reason: ", a.Reason)
		}
	}
	if ran {
		p.block("  ", 2, changesNote)
	}
}

// countFindings is "12 findings: 1 critical, 4 warnings, 7 info".
func countFindings(findings []domain.Finding) string {
	total := format.Count(len(findings), "finding")
	if len(findings) == 0 {
		return total
	}
	n := map[domain.Severity]int{}
	for _, f := range findings {
		n[f.Severity]++
	}
	var parts []string
	if c := n[domain.SeverityCritical]; c > 0 {
		parts = append(parts, fmt.Sprintf("%d critical", c))
	}
	if c := n[domain.SeverityWarning]; c > 0 {
		parts = append(parts, format.Count(c, "warning"))
	}
	if c := n[domain.SeverityInfo]; c > 0 {
		parts = append(parts, fmt.Sprintf("%d info", c))
	}
	return total + ": " + strings.Join(parts, ", ")
}

var severityStyles = map[domain.Severity]style{
	domain.SeverityCritical: boldRed,
	domain.SeverityWarning:  yellow,
	domain.SeverityInfo:     cyan,
}

func (p *printer) finding(f domain.Finding) {
	label := strings.ToUpper(f.Severity.String())
	left := p.paint(severityStyles[f.Severity], label) + pad(label, textColumn)
	title := format.OneLine(f.Title)
	tag := "[rule: " + f.RuleID + "]"
	gap := pad(title, tagColumn-textColumn)

	p.line()
	if textColumn+utf8.RuneCountInString(title+gap+tag) <= maxWidth {
		p.line(left, title, gap, p.paint(dim, tag))
	} else {
		p.block(left, textColumn, title)
		p.line(strings.Repeat(" ", textColumn), p.paint(dim, tag))
	}
	p.paragraphs(textColumn, f.Detail)
	if f.Recommendation != "" {
		p.paragraphs(textColumn, "Next: "+f.Recommendation)
	}
}

// explanation writes the model's explanation of the finding above it.
func (p *printer) explanation(e domain.Explanation) {
	p.labeled(textColumn, "Cause, per the model: ", e.Cause)
	if e.Recommendation != "" {
		p.labeled(textColumn, "Advice, per the model: ", e.Recommendation)
	}
}

// labeled writes model text after its label at column indent. Every later
// line, of any paragraph, hangs under the text after the label, so a line
// break in the model's text can never start a line where the rules' text, a
// severity or a heading does.
func (p *printer) labeled(indent int, label, text string) {
	var paras []string
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); l != "" {
			paras = append(paras, l)
		}
	}
	if len(paras) == 0 {
		return
	}
	hang := indent + utf8.RuneCountInString(label)
	p.block(strings.Repeat(" ", indent)+label, hang, paras[0])
	p.paragraphs(hang, strings.Join(paras[1:], "\n"))
}

// paragraphs writes text at column indent. Its line breaks are kept, and the
// lines of a "- " list are indented past the bullet. Empty lines are left out,
// so the text can't open a section of its own.
func (p *printer) paragraphs(indent int, text string) {
	left := strings.Repeat(" ", indent)
	for l := range strings.Lines(text) {
		if item, ok := strings.CutPrefix(l, "- "); ok {
			p.block(left+"- ", indent+2, item)
			continue
		}
		p.block(left, indent, l)
	}
}

// investigation writes the model's summary and observations, and how its
// investigation went. A report without one, such as that of --no-llm, gets
// nothing.
func (p *printer) investigation(r domain.Report) {
	inv := r.Investigation
	if inv.Status == "" || inv.Status == "skipped" {
		return
	}
	// The model's text stays indented inside its sections, under headings
	// that name the model.
	if r.Summary != "" {
		p.heading("Model summary (doesn't affect severity or exit code)")
		p.paragraphs(2, r.Summary)
	}
	p.modelObservations(r.Observations)
	p.status(inv, "The findings and the exit code don't depend on it.")
}

// modelObservations writes the observations of the model, which the rules'
// findings don't cover.
func (p *printer) modelObservations(observations []domain.Observation) {
	if len(observations) == 0 {
		return
	}
	p.heading("Model observations (don't affect severity or exit code)")
	for _, o := range observations {
		p.block("  • ", 4, o.Title)
		p.paragraphs(4, o.Detail)
		p.labeled(4, "Evidence: ", o.Evidence)
	}
}

// status says how the model's investigation went. independent says what
// doesn't depend on it, when it is incomplete.
func (p *printer) status(inv domain.Investigation, independent string) {
	p.heading("Investigation by the model")
	if inv.Status == "complete" {
		p.block("  ", 2, "Complete. "+usage(inv))
		return
	}
	p.block("  ", 2, "Incomplete: "+format.Clause(format.OneLine(inv.Reason))+". "+independent)
	if inv.Iterations > 0 {
		p.block("  ", 2, usage(inv))
	}
}

// askInvestigation writes what the model added to an ask besides its answer:
// the observations, and how its run went. Findings are above, and the answer is
// the first section.
func (p *printer) askInvestigation(r domain.Report) {
	inv := r.Investigation
	if inv.Status == "" || inv.Status == "skipped" {
		return
	}
	p.modelObservations(r.Observations)
	// The exit code of an ask depends on whether there is an answer.
	p.status(inv, "The findings don't depend on it.")
}

// usage says which models answered and what they used, such as "claude-x took
// 6 turns and 50,200 tokens, plus 112,000 read from the cache."
func usage(inv domain.Investigation) string {
	who := "The model"
	if len(inv.Models) > 0 {
		who = strings.Join(inv.Models, " and ")
	}
	s := fmt.Sprintf("%s took %s and %s tokens", who, format.Count(inv.Iterations, "turn"), thousands(inv.Usage.Billable()))
	if read := inv.Usage.CacheRead; read > 0 {
		s += ", plus " + thousands(read) + " read from the cache"
	}
	return s + "."
}

// thousands writes n with a comma between groups of three digits.
func thousands(n int64) string {
	if n < 0 {
		return "-" + thousands(-n)
	}
	digits := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	return b.String()
}

// auditHint ends the list of an ask with rules whose facts no call gathered.
const auditHint = "For a full check, run wp-agent audit: it runs the tools that every rule needs."

// notEvaluated lists the rules that were not evaluated. Failures come first,
// one per reason with the rules it affects, because one problem, such as a
// wrong path, often stops many rules. Of a rule's failed facts, only the first
// is listed: one is enough to explain the failure. Its facts that didn't fail
// are listed too, below. Then come the rules with other reasons, such as a
// check turned off by a flag, one line each. Last come the facts that no call
// gathered, one line per tool that provides them, with the rules that need
// them, and in an ask a pointer to audit, whose checks gather them all.
func (p *printer) notEvaluated(skipped []domain.Skipped, ask bool) {
	if len(skipped) == 0 {
		return
	}
	p.heading("Not evaluated in this run")
	g := groupNotEvaluated(skipped)
	label, indent := "  "+p.paint(red, "FAILED")+"  ", len("  FAILED  ")
	for _, f := range g.failures {
		p.block(label, indent, f.reason)
		p.block(strings.Repeat(" ", indent), indent, "Rules: "+strings.Join(f.rules, ", "))
	}

	column := ruleWidth
	for _, o := range g.others {
		column = max(column, len(o.rule)+2)
	}
	for _, u := range g.untried {
		column = max(column, len(u.label())+2)
	}
	for _, o := range g.others {
		left := "  " + o.rule + pad(o.rule, column)
		for _, reason := range o.reasons {
			p.block(left, 2+column, reason)
			left = strings.Repeat(" ", 2+column)
		}
	}
	for _, u := range g.untried {
		p.block("  "+u.label()+pad(u.label(), column), 2+column, strings.Join(u.rules, ", "))
	}
	if ask && len(g.untried) > 0 {
		p.block("  ", 2, auditHint)
	}
}

// notEvaluatedGroups are the rules that were not evaluated, grouped the way
// the report lists them.
type notEvaluatedGroups struct {
	failures []failure
	others   []otherReasons
	untried  []untriedTool
}

// failure is a reason for failed facts and the rules it stopped.
type failure struct {
	reason string
	rules  []string
}

// otherReasons are the different reasons of a rule that are neither failures
// nor facts that no tool tried to gather.
type otherReasons struct {
	rule    string
	reasons []string
}

// untriedTool is a tool whose facts no call gathered, and the rules that need
// them.
type untriedTool struct {
	tool  string
	rules []string
}

func (u untriedTool) label() string { return "needs " + u.tool }

// groupNotEvaluated returns the failures in the order they first appear, each
// with the rules whose first failed fact has that reason; the rules that have
// other reasons, with those reasons; and the tools whose facts no tool tried to
// gather, in the order they first appear, each with the rules that need them.
func groupNotEvaluated(skipped []domain.Skipped) notEvaluatedGroups {
	var g notEvaluatedGroups
	for _, s := range skipped {
		var first string
		var rest []string
		for _, m := range s.Missing {
			reason := cmp.Or(m.Reason, "no reason was given")
			switch {
			case m.Failed:
				first = cmp.Or(first, reason)
			case m.Tool != "":
				g.addUntried(m.Tool, s.RuleID)
			case !slices.Contains(rest, reason):
				rest = append(rest, reason)
			}
		}
		if first != "" {
			i := slices.IndexFunc(g.failures, func(f failure) bool { return f.reason == first })
			if i < 0 {
				g.failures = append(g.failures, failure{reason: first})
				i = len(g.failures) - 1
			}
			g.failures[i].rules = append(g.failures[i].rules, s.RuleID)
		}
		if len(rest) > 0 {
			g.others = append(g.others, otherReasons{rule: s.RuleID, reasons: rest})
		}
	}
	return g
}

// addUntried lists rule under tool, once: a rule can need two facts of one
// tool.
func (g *notEvaluatedGroups) addUntried(tool, rule string) {
	i := slices.IndexFunc(g.untried, func(u untriedTool) bool { return u.tool == tool })
	if i < 0 {
		g.untried = append(g.untried, untriedTool{tool: tool})
		i = len(g.untried) - 1
	}
	if !slices.Contains(g.untried[i].rules, rule) {
		g.untried[i].rules = append(g.untried[i].rules, rule)
	}
}

func (p *printer) notices(notices []string) {
	if len(notices) == 0 {
		return
	}
	p.heading("Notices")
	for _, n := range notices {
		p.block("  • ", 4, n)
	}
}
