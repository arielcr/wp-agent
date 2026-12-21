package cli

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/audit"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/rules"
)

func TestExitCode(t *testing.T) {
	const none = domain.Severity(0)
	found := func(sevs ...domain.Severity) []domain.Finding {
		var out []domain.Finding
		for _, s := range sevs {
			out = append(out, domain.Finding{Severity: s})
		}
		return out
	}
	missing := func(failed bool) []domain.Skipped {
		return []domain.Skipped{{RuleID: "plugin-updates", Missing: []domain.MissingFact{{Kind: domain.FactPlugins, Failed: failed}}}}
	}
	tests := []struct {
		name   string
		report domain.Report
		failOn domain.Severity
		want   int
	}{
		{"nothing found", domain.Report{}, domain.SeverityCritical, 0},
		{"below the threshold", domain.Report{Findings: found(domain.SeverityWarning)}, domain.SeverityCritical, 0},
		{"at the threshold", domain.Report{Findings: found(domain.SeverityInfo, domain.SeverityWarning)}, domain.SeverityWarning, 1},
		{"above the threshold", domain.Report{Findings: found(domain.SeverityCritical)}, domain.SeverityInfo, 1},
		{"info counts when asked", domain.Report{Findings: found(domain.SeverityInfo)}, domain.SeverityInfo, 1},
		{"none ignores findings", domain.Report{Findings: found(domain.SeverityCritical)}, none, 0},
		{"failed fact, no finding", domain.Report{NotEvaluated: missing(true)}, domain.SeverityCritical, 3},
		{"failed fact, finding below", domain.Report{Findings: found(domain.SeverityWarning), NotEvaluated: missing(true)}, domain.SeverityCritical, 3},
		{"failed fact, critical finding", domain.Report{Findings: found(domain.SeverityCritical), NotEvaluated: missing(true)}, domain.SeverityCritical, 1},
		{"failed fact, none", domain.Report{Findings: found(domain.SeverityCritical), NotEvaluated: missing(true)}, none, 3},
		{"not applicable fact", domain.Report{NotEvaluated: missing(false)}, domain.SeverityCritical, 0},
		{"incomplete investigation", domain.Report{Investigation: domain.Investigation{Status: "incomplete"}}, domain.SeverityCritical, 0},
		{"incomplete investigation, critical finding", domain.Report{
			Findings: found(domain.SeverityCritical), Investigation: domain.Investigation{Status: "incomplete"},
		}, domain.SeverityCritical, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, exitCode(tc.report, tc.failOn))
		})
	}
}

// panickingTool stands for a tool with a bug.
type panickingTool struct{}

func (panickingTool) Name() string                  { return "read_error_log" }
func (panickingTool) Description() string           { return "" }
func (panickingTool) Schema() json.RawMessage       { return nil }
func (panickingTool) Permission() domain.Permission { return domain.PermissionReadOnly }
func (panickingTool) Execute(context.Context, json.RawMessage) (agent.Result, error) {
	panic("a bug")
}

func TestPanickingToolCountsAsIncomplete(t *testing.T) {
	report := audit.New(audit.Config{
		Baseline: []agent.Tool{panickingTool{}},
		Rules:    rules.All(time.Now),
	}).Audit(t.Context())

	require.Empty(t, report.Findings)
	assert.Equal(t, 3, exitCode(report, domain.SeverityCritical))
}
