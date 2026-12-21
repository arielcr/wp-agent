// Package render writes what users read: the report and the progress of a run.
package render

import (
	"cmp"
	"fmt"
	"io"
	"slices"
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
	// ruleWidth is the least width of the rule names under "Not evaluated".
	ruleWidth = 19
)

// Text writes the report for a person to read, wrapped at 100 columns. Color
// only repeats what the text says. The texts of the report must be sanitized.
func Text(w io.Writer, r domain.Report, color bool) error {
	p := printer{color: color}
	p.header(r)
	for _, f := range r.Findings {
		p.finding(f)
	}
	p.notEvaluated(r.NotEvaluated)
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
	title := oneLine(f.Title)
	tag := "[rule: " + f.RuleID + "]"
	gap := pad(title, tagColumn-textColumn)

	p.line()
	if textColumn+utf8.RuneCountInString(title+gap+tag) <= maxWidth {
		p.line(left, title, gap, p.paint(dim, tag))
	} else {
		p.block(left, textColumn, title)
		p.line(strings.Repeat(" ", textColumn), p.paint(dim, tag))
	}
	p.paragraphs(f.Detail)
	if f.Recommendation != "" {
		p.paragraphs("Next: " + f.Recommendation)
	}
}

// paragraphs writes the text of a finding. Its line breaks are kept, and the
// lines of a "- " list are indented past the bullet.
func (p *printer) paragraphs(text string) {
	left := strings.Repeat(" ", textColumn)
	for l := range strings.Lines(text) {
		if item, ok := strings.CutPrefix(l, "- "); ok {
			p.block(left+"- ", textColumn+2, item)
			continue
		}
		p.block(left, textColumn, l)
	}
}

// notEvaluated lists the rules that were not evaluated. Failures come first,
// one per reason with the rules it affects, because one problem, such as a
// wrong path, often stops many rules. A rule is listed under its first failure
// only: one is enough to explain why it was not evaluated. Then come the rules
// with other reasons, such as a fact that no tool tried to gather.
func (p *printer) notEvaluated(skipped []domain.Skipped) {
	if len(skipped) == 0 {
		return
	}
	p.heading("Not evaluated in this run")
	failures, others := groupFailures(skipped)
	label, indent := "  "+p.paint(red, "FAILED")+"  ", len("  FAILED  ")
	for _, f := range failures {
		p.block(label, indent, f.reason)
		p.block(strings.Repeat(" ", indent), indent, "Rules: "+strings.Join(f.rules, ", "))
	}

	column := ruleWidth
	for _, o := range others {
		column = max(column, len(o.rule)+2)
	}
	for _, o := range others {
		left := "  " + o.rule + pad(o.rule, column)
		for _, reason := range o.reasons {
			p.block(left, 2+column, reason)
			left = strings.Repeat(" ", 2+column)
		}
	}
}

// failure is a reason for failed facts and the rules it stopped.
type failure struct {
	reason string
	rules  []string
}

// otherReasons are the different reasons of a rule that are not failures.
type otherReasons struct {
	rule    string
	reasons []string
}

// groupFailures returns the failures in the order they first appear, each with
// the rules whose first failed fact has that reason, and the rules that have
// other reasons, with those reasons.
func groupFailures(skipped []domain.Skipped) ([]failure, []otherReasons) {
	var failures []failure
	var others []otherReasons
	for _, s := range skipped {
		var first string
		var rest []string
		for _, m := range s.Missing {
			reason := cmp.Or(m.Reason, "no reason was given")
			switch {
			case m.Failed && first == "":
				first = reason
			case !m.Failed && !slices.Contains(rest, reason):
				rest = append(rest, reason)
			}
		}
		if first != "" {
			i := slices.IndexFunc(failures, func(f failure) bool { return f.reason == first })
			if i < 0 {
				failures = append(failures, failure{reason: first})
				i = len(failures) - 1
			}
			failures[i].rules = append(failures[i].rules, s.RuleID)
		}
		if len(rest) > 0 {
			others = append(others, otherReasons{rule: s.RuleID, reasons: rest})
		}
	}
	return failures, others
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
