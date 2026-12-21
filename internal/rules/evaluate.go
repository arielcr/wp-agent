package rules

import (
	"slices"

	"github.com/arielcr/wp-agent/internal/domain"
)

// Evaluate runs the rules in order. A rule whose facts are not all present is
// not run: it is reported as skipped, with one MissingFact for each absent
// kind. Findings are sorted by severity, highest first, and keep the order of
// the rules within a severity. Neither result is nil.
func Evaluate(rs []Rule, f domain.Facts) ([]domain.Finding, []domain.Skipped) {
	findings := []domain.Finding{}
	skipped := []domain.Skipped{}
	for _, r := range rs {
		var missing []domain.MissingFact
		for _, k := range r.Needs {
			if !f.Has(k) {
				missing = append(missing, missingFact(f, k))
			}
		}
		if len(missing) > 0 {
			skipped = append(skipped, domain.Skipped{RuleID: r.ID, Missing: missing})
			continue
		}
		findings = append(findings, r.Check(f)...)
	}
	slices.SortStableFunc(findings, func(a, b domain.Finding) int { return int(b.Severity) - int(a.Severity) })
	return findings, skipped
}

// missingFact returns what is recorded about why k is absent. When nobody
// tried to gather it there is no record, and the reason is empty: rules don't
// know tool names, so the caller explains.
func missingFact(f domain.Facts, k domain.FactKind) domain.MissingFact {
	i := slices.IndexFunc(f.Missing, func(m domain.MissingFact) bool { return m.Kind == k })
	if i < 0 {
		return domain.MissingFact{Kind: k}
	}
	return f.Missing[i]
}
