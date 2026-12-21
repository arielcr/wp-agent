// Package render writes what users read: the report and the progress of a run.
package render

import (
	"cmp"
	"fmt"
	"io"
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

func (p *printer) notEvaluated(skipped []domain.Skipped) {
	if len(skipped) == 0 {
		return
	}
	column := ruleWidth
	for _, s := range skipped {
		column = max(column, len(s.RuleID)+2)
	}
	p.heading("Not evaluated in this run")
	for _, s := range skipped {
		left := "  " + s.RuleID + pad(s.RuleID, column)
		for _, reason := range p.reasons(s.Missing) {
			p.block(left+reason.label, 2+column+reason.width, reason.text)
			left = strings.Repeat(" ", 2+column)
		}
	}
}

// reason is why a rule was not evaluated. A failure has a label, which takes
// up width columns.
type reason struct {
	label string
	width int
	text  string
}

// reasons returns the different reasons of a rule, with at most one failure:
// one is enough to explain why the rule was not evaluated, and the others show
// in the rules that need only them. After Ctrl-C, for example, a rule can have a
// fact that was stopped and one that was never gathered.
func (p *printer) reasons(missing []domain.MissingFact) []reason {
	var out []reason
	seen := map[domain.MissingFact]bool{}
	failed := false
	for _, m := range missing {
		m.Kind = ""
		if seen[m] || m.Failed && failed {
			continue
		}
		seen[m] = true
		failed = failed || m.Failed
		r := reason{text: cmp.Or(m.Reason, "no reason was given")}
		if m.Failed {
			r.label, r.width = p.paint(red, "FAILED")+"  ", len("FAILED  ")
		}
		out = append(out, r)
	}
	return out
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
