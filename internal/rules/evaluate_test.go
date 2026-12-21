package rules

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func always(id string, sev domain.Severity, needs ...domain.FactKind) Rule {
	return Rule{ID: id, Needs: needs, Check: func(domain.Facts) []domain.Finding { return []domain.Finding{finding(id, sev, id, "", "")} }}
}

func TestEvaluateReportsMissingFacts(t *testing.T) {
	rs := []Rule{
		always("needs-two", domain.SeverityInfo, domain.FactSite, domain.FactPlugins, domain.FactCron),
		always("needs-cron", domain.SeverityInfo, domain.FactCron),
		always("ok", domain.SeverityInfo, domain.FactSite),
	}
	f := domain.Facts{
		Site: &domain.SiteFacts{},
		Missing: []domain.MissingFact{
			{Kind: domain.FactPlugins, Failed: true, Reason: "wp plugin list failed"},
			{Kind: domain.FactCron, Reason: "turned off"},
		},
	}
	f.Cron = nil

	got, skipped := Evaluate(rs, f)

	require.Len(t, got, 1)
	assert.Equal(t, "ok", got[0].ID)
	assert.Equal(t, []domain.Skipped{
		{RuleID: "needs-two", Missing: []domain.MissingFact{
			{Kind: domain.FactPlugins, Failed: true, Reason: "wp plugin list failed"},
			{Kind: domain.FactCron, Reason: "turned off"},
		}},
		{RuleID: "needs-cron", Missing: []domain.MissingFact{{Kind: domain.FactCron, Reason: "turned off"}}},
	}, skipped)
}

func TestEvaluateLeavesTheReasonEmptyWhenNobodyTried(t *testing.T) {
	_, skipped := Evaluate([]Rule{always("r", domain.SeverityInfo, domain.FactSite, domain.FactCron)}, domain.Facts{})

	assert.Equal(t, []domain.Skipped{{RuleID: "r", Missing: []domain.MissingFact{
		{Kind: domain.FactSite}, {Kind: domain.FactCron},
	}}}, skipped)
}

func TestEvaluateResultsAreNeverNil(t *testing.T) {
	got, skipped := Evaluate(nil, domain.Facts{})
	assert.NotNil(t, got)
	assert.NotNil(t, skipped)
}

func TestFindingsAreSortedBySeverity(t *testing.T) {
	rs := []Rule{
		always("info-1", domain.SeverityInfo),
		always("warning-1", domain.SeverityWarning),
		always("critical-1", domain.SeverityCritical),
		always("info-2", domain.SeverityInfo),
		always("critical-2", domain.SeverityCritical),
		always("warning-2", domain.SeverityWarning),
	}

	got, _ := Evaluate(rs, domain.Facts{})

	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	assert.Equal(t, []string{"critical-1", "critical-2", "warning-1", "warning-2", "info-1", "info-2"}, ids)
}

// designRules reads the table of rules in the design: ID and the facts each
// needs, in order.
func designRules(t *testing.T) (ids []string, needs map[string][]domain.FactKind) {
	t.Helper()
	b, err := os.ReadFile("../../docs/specs/2026-12-21-wp-agent-design.md")
	require.NoError(t, err)
	_, table, ok := strings.Cut(string(b), "## 6. Rules")
	require.True(t, ok, "no rules section")

	byName := map[string]domain.FactKind{
		"site": domain.FactSite, "core updates": domain.FactCoreUpdates, "plugins": domain.FactPlugins,
		"plugin blocks": domain.FactPluginBlocks, "code load": domain.FactCodeLoad, "themes": domain.FactThemes,
		"theme blocks": domain.FactThemeBlocks, "tables": domain.FactTables, "options": domain.FactOptions,
		"cron": domain.FactCron, "error log": domain.FactErrorLog, "home response": domain.FactHomeResponse,
		"home page": domain.FactHomePage,
	}
	row := regexp.MustCompile("^\\| `([a-z-]+)` \\| ([^|]+) \\|")
	needs = map[string][]domain.FactKind{}
	for _, line := range strings.Split(table, "\n") {
		if strings.HasPrefix(line, "## 7") {
			break
		}
		m := row.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ids = append(ids, m[1])
		for _, name := range strings.Split(m[2], ",") {
			kind, ok := byName[strings.TrimSpace(name)]
			require.True(t, ok, "unknown fact %q in the design", name)
			needs[m[1]] = append(needs[m[1]], kind)
		}
	}
	return ids, needs
}

func TestAllMatchesTheDesign(t *testing.T) {
	wantIDs, wantNeeds := designRules(t)
	require.Len(t, wantIDs, 21)

	var gotIDs []string
	for _, r := range All(clock) {
		gotIDs = append(gotIDs, r.ID)
		assert.Equal(t, wantNeeds[r.ID], r.Needs, "needs of %s", r.ID)
		assert.NotNil(t, r.Check, r.ID)
	}
	assert.Equal(t, wantIDs, gotIDs)
}

func TestEqualSeverityKeepsTheOrderOfTheRules(t *testing.T) {
	// More than a dozen elements: an unstable sort would reorder these.
	var rs []Rule
	var want []string
	for i := range 30 {
		id := fmt.Sprintf("rule-%02d", i)
		sev := domain.SeverityInfo
		if i%7 == 0 {
			sev = domain.SeverityCritical
		}
		rs = append(rs, always(id, sev))
	}
	for i := 0; i < 30; i += 7 {
		want = append(want, fmt.Sprintf("rule-%02d", i))
	}
	for i := range 30 {
		if i%7 != 0 {
			want = append(want, fmt.Sprintf("rule-%02d", i))
		}
	}

	got, _ := Evaluate(rs, domain.Facts{})

	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	assert.Equal(t, want, ids)
}

func TestListCutsAfterFiveNames(t *testing.T) {
	assert.Equal(t, "", list(nil))
	assert.Equal(t, "a", list([]string{"a"}))
	assert.Equal(t, "a, b, c, d, e", list([]string{"a", "b", "c", "d", "e"}))
	assert.Equal(t, "a, b, c, d, e and 1 more", list([]string{"a", "b", "c", "d", "e", "f"}))
	assert.Equal(t, "a, b, c, d, e and 3 more", list([]string{"a", "b", "c", "d", "e", "f", "g", "h"}))
}
