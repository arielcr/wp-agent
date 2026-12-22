package audit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/rules"
)

// missingOf collects why each kind was missing in a report.
func missingOf(r domain.Report) map[domain.FactKind]domain.MissingFact {
	out := map[domain.FactKind]domain.MissingFact{}
	for _, s := range r.NotEvaluated {
		for _, m := range s.Missing {
			out[m.Kind] = m
		}
	}
	return out
}

func TestAuditRunsBaselineInOrder(t *testing.T) {
	fakes := goodBaseline()
	fakes[7].result.Warn = true
	fakes[1].result.NotRun = true
	var events []agent.ToolEvent

	report := New(Config{
		Site:     domain.SiteRef{Name: "demo", URL: "http://localhost:8080"},
		Baseline: asTools(fakes),
		Rules:    rules.All(clock),
		OnTool:   func(e agent.ToolEvent) { events = append(events, e) },
		Now:      clock,
	}).Audit(t.Context())

	names := make([]string, len(events))
	for i, e := range events {
		names[i] = e.Name
		assert.Zero(t, e.Iteration, "the baseline has no iterations")
		assert.NoError(t, e.Err)
	}
	assert.Equal(t, []string{
		"site_info", "check_core_updates", "list_plugins", "list_themes",
		"db_overview", "list_cron_events", "read_error_log", "http_check",
	}, names)
	assert.Equal(t, "WordPress 7.2", events[0].Summary)

	assert.Equal(t, 8, report.Checks)
	assert.Equal(t, 8, report.PlannedChecks)
	assert.True(t, events[7].Warn, "the home page answered 503")
	assert.False(t, events[0].Warn)
	assert.True(t, events[1].NotRun, "a flag turned the check off")
	assert.False(t, events[0].NotRun)
	assert.Equal(t, "audit", report.Mode)
	assert.Equal(t, domain.SiteRef{Name: "demo", URL: "http://localhost:8080"}, report.Site)
	assert.Equal(t, testNow, report.GeneratedAt)
	assert.Empty(t, report.NotEvaluated)
	assert.Equal(t, domain.Investigation{Status: "skipped", Reason: "no model was used"}, report.Investigation)
	// A list is never nil, so JSON output has [] and not null.
	assert.NotNil(t, report.Findings)
	assert.NotNil(t, report.Explanations)
	assert.NotNil(t, report.Observations)
	assert.NotNil(t, report.NotEvaluated)
	assert.NotNil(t, report.Notices)
}

func TestAuditGoesOnAfterAFailedTool(t *testing.T) {
	fakes := goodBaseline()
	fakes[2].err = &domain.ToolError{Kind: domain.KindTimeout, Message: "too slow"}
	var failed []string

	report := New(Config{
		Baseline: asTools(fakes), Rules: rules.All(clock), Now: clock,
		OnTool: func(e agent.ToolEvent) {
			if e.Err != nil {
				failed = append(failed, e.Name)
			}
		},
	}).Audit(t.Context())

	for _, f := range fakes {
		assert.Equal(t, 1, f.calls, f.name)
	}
	assert.Equal(t, []string{"list_plugins"}, failed)
	assert.Equal(t, 8, report.Checks)
	want := func(k domain.FactKind) domain.MissingFact {
		return domain.MissingFact{Kind: k, Failed: true, Reason: "too slow"}
	}
	assert.Equal(t, map[domain.FactKind]domain.MissingFact{
		domain.FactPlugins:      want(domain.FactPlugins),
		domain.FactPluginBlocks: want(domain.FactPluginBlocks),
		domain.FactCodeLoad:     want(domain.FactCodeLoad),
	}, missingOf(report))
}

func TestAuditStopsWhenTheConnectionIsLost(t *testing.T) {
	fakes := goodBaseline()
	fakes[1].err = fmt.Errorf("read: %w", &domain.ToolError{Kind: domain.KindConnectionLost, Message: `the host "deploy@example.com" went away`})
	events := 0

	report := New(Config{
		Baseline: asTools(fakes), Rules: rules.All(clock), Now: clock,
		OnTool: func(agent.ToolEvent) { events++ },
	}).Audit(t.Context())

	for i, f := range fakes {
		assert.Equal(t, i < 2, f.calls == 1, f.name)
	}
	assert.Equal(t, 2, events, "a tool that didn't run has no event")
	assert.Equal(t, 2, report.Checks, "the checks that ran")
	assert.Equal(t, 8, report.PlannedChecks)
	missing := missingOf(report)
	assert.Equal(t, `read: the host "deploy@example.com" went away`, missing[domain.FactCoreUpdates].Reason, "the host stays readable")
	assert.Equal(t, domain.MissingFact{Kind: domain.FactHomePage, Failed: true, Reason: "not run: the connection was lost"}, missing[domain.FactHomePage])
	assert.NotContains(t, missing, domain.FactSite)
}

func TestAuditCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	fakes := goodBaseline()
	fakes[0].result.Facts.Site = &domain.SiteFacts{PHPVersion: "7.4.33"}
	fakes[2].hook = func(context.Context) { cancel() }

	report := New(Config{Baseline: asTools(fakes), Rules: rules.All(clock), Now: clock}).Audit(ctx)

	for i, f := range fakes {
		assert.Equal(t, i < 3, f.calls == 1, f.name)
	}
	assert.Equal(t, 3, report.Checks, "the third one ran, though it was stopped")
	assert.Equal(t, 8, report.PlannedChecks)
	require.Len(t, report.Findings, 1)
	assert.Equal(t, "php-end-of-life", report.Findings[0].ID)
	assert.Equal(t, domain.MissingFact{Kind: domain.FactCron, Failed: true, Reason: "not run: the audit was interrupted"},
		missingOf(report)[domain.FactCron])
}

func TestAuditRunsOutOfTime(t *testing.T) {
	fakes := goodBaseline()
	fakes[0].hook = func(ctx context.Context) { <-ctx.Done() }

	report := New(Config{
		Baseline: asTools(fakes), Rules: rules.All(clock), Now: clock,
		Limits: agent.Limits{Timeout: 10 * time.Millisecond},
	}).Audit(t.Context())

	assert.Zero(t, fakes[1].calls)
	assert.Equal(t, domain.MissingFact{Kind: domain.FactCron, Failed: true, Reason: "not run: the audit ran out of time"},
		missingOf(report)[domain.FactCron])
}

func TestPanickingToolIsReported(t *testing.T) {
	fakes := goodBaseline()
	fakes[6].hook = func(context.Context) { panic("password=" + secret) }

	report := New(Config{Baseline: asTools(fakes), Rules: rules.All(clock), Now: clock}).Audit(t.Context())

	assert.Equal(t, 1, fakes[7].calls, "the other tools still run")
	require.Len(t, report.NotEvaluated, 2)
	for i, rule := range []string{"recent-fatal-errors", "public-error-log"} {
		s := report.NotEvaluated[i]
		assert.Equal(t, rule, s.RuleID)
		require.Len(t, s.Missing, 1)
		assert.True(t, s.Missing[0].Failed)
		assert.Contains(t, s.Missing[0].Reason, "internal error")
		assert.NotContains(t, s.Missing[0].Reason, secret)
	}
}

func TestToolOutputIsSanitized(t *testing.T) {
	leak := "\x1b[31mpassword=" + secret
	var logs bytes.Buffer
	var seen strings.Builder

	// One finding made of site data, and one rule that is skipped with a
	// reason of the tool's own.
	echo := []rules.Rule{
		{
			ID: "echo", Needs: []domain.FactKind{domain.FactErrorLog},
			Check: func(f domain.Facts) []domain.Finding {
				msg := f.ErrorLog.Groups[0].Message
				return []domain.Finding{{ID: "echo/" + msg, RuleID: "echo", Title: msg, Detail: msg, Recommendation: msg, Severity: domain.SeverityInfo}}
			},
		},
		{ID: "cron", Needs: []domain.FactKind{domain.FactCron}},
		{ID: "site", Needs: []domain.FactKind{domain.FactSite}},
	}
	report := New(Config{
		Baseline: []agent.Tool{
			&fakeTool{name: "read_error_log", result: agent.Result{
				Content: leak, Summary: leak,
				Facts: domain.Facts{ErrorLog: &domain.ErrorLogFacts{Groups: []domain.LogGroup{{Message: leak}}}, Notices: []string{leak}},
			}},
			&fakeTool{name: "list_cron_events", result: agent.Result{
				Facts: domain.Facts{Missing: []domain.MissingFact{{Kind: domain.FactCron, Failed: true, Reason: leak + " jane@example.com"}}},
			}},
			&fakeTool{name: "site_info", err: errors.New(leak)},
		},
		Rules:  echo,
		Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		OnTool: func(e agent.ToolEvent) { fmt.Fprintf(&seen, "%s %v\n", e.Summary, e.Err) },
		Now:    clock,
	}).Audit(t.Context())

	const masked = "password=[redacted]"
	require.Len(t, report.Findings, 1)
	assert.Equal(t, domain.Finding{
		ID: "echo/" + masked, RuleID: "echo", Title: masked, Detail: masked, Recommendation: masked, Severity: domain.SeverityInfo,
	}, report.Findings[0])
	assert.Equal(t, []string{masked}, report.Notices)
	require.Len(t, report.NotEvaluated, 2)
	assert.Equal(t, masked+" [email]", report.NotEvaluated[0].Missing[0].Reason)
	assert.Equal(t, masked, report.NotEvaluated[1].Missing[0].Reason)

	for name, text := range map[string]string{"events": seen.String(), "logs": logs.String()} {
		assert.Contains(t, text, "[redacted]", name)
		assert.NotContains(t, text, secret, name)
		assert.NotContains(t, text, "\x1b", name)
	}
}

func TestUntriedFactsNameTheirTool(t *testing.T) {
	report := New(Config{
		// It succeeds, but gives only one of its two kinds and no reason.
		Baseline: []agent.Tool{&fakeTool{name: "db_overview", result: agent.Result{Facts: domain.Facts{Tables: &domain.TableFacts{}}}}},
		// Known, but not run by the baseline.
		Investigation: []agent.Tool{&fakeTool{name: "list_plugins"}},
		Rules: []rules.Rule{
			{ID: "options", Needs: []domain.FactKind{domain.FactOptions}},
			{ID: "plugins", Needs: []domain.FactKind{domain.FactPlugins}},
			{ID: "cron", Needs: []domain.FactKind{domain.FactCron}},
		},
		Now: clock,
	}).Audit(t.Context())

	assert.Equal(t, map[domain.FactKind]domain.MissingFact{
		domain.FactOptions: {Kind: domain.FactOptions, Reason: "needs db_overview", Tool: "db_overview"},
		domain.FactPlugins: {Kind: domain.FactPlugins, Reason: "needs list_plugins", Tool: "list_plugins"},
		domain.FactCron:    {Kind: domain.FactCron, Reason: "no tool provides it"},
	}, missingOf(report))
}

// emailRule gives one finding per subject, with IDs that masking changes.
var emailRule = []rules.Rule{{
	ID: "email", Needs: []domain.FactKind{domain.FactSite},
	Check: func(domain.Facts) []domain.Finding {
		var out []domain.Finding
		for _, subject := range []string{"jane@example.com", "bob@example.com", "[email]#2"} {
			out = append(out, domain.Finding{
				ID: "email/" + subject, RuleID: "email", Title: "Mail to " + subject, Detail: "password=" + secret,
				Recommendation: "Ask " + subject, Severity: domain.SeverityInfo,
			})
		}
		return out
	},
}}

func TestEvaluateSanitizesFindingsAsTheyAreMade(t *testing.T) {
	a := New(Config{Rules: emailRule, Now: clock})

	findings, skipped := a.evaluate(domain.Facts{Site: &domain.SiteFacts{}})

	assert.Empty(t, skipped)
	require.Len(t, findings, 3)
	assert.Equal(t, domain.Finding{
		ID: "email/[email]", RuleID: "email", Title: "Mail to [email]", Detail: "password=[redacted]",
		Recommendation: "Ask [email]", Severity: domain.SeverityInfo,
	}, findings[0])
}

func TestFindingIDsStayUniqueWhenMasked(t *testing.T) {
	audit := func() []string {
		report := New(Config{
			Baseline: []agent.Tool{&fakeTool{name: "site_info", result: agent.Result{Facts: domain.Facts{Site: &domain.SiteFacts{}}}}},
			Rules:    emailRule, Now: clock,
		}).Audit(t.Context())
		ids := make([]string, len(report.Findings))
		for i, f := range report.Findings {
			ids[i] = f.ID
		}
		return ids
	}

	ids := audit()

	// The second one can't take "#2": a finding of its own has that ID.
	assert.Equal(t, []string{"email/[email]", "email/[email]#3", "email/[email]#2"}, ids)
	assert.Equal(t, ids, audit(), "the same on every run")
}
