package render

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// Run "go test ./internal/render -update" to rewrite the golden files, then
// read the diff: they are what users see.
var update = flag.Bool("update", false, "rewrite the golden files")

func baseReport() domain.Report {
	return domain.Report{
		Mode:          "audit",
		Site:          domain.SiteRef{Name: "demo", URL: "http://localhost:8080"},
		GeneratedAt:   time.Date(2026, time.December, 21, 18, 40, 12, 0, time.UTC),
		Checks:        8,
		PlannedChecks: 8,
		Investigation: domain.Investigation{Status: "skipped", Reason: "no model was used"},
	}
}

// fullReport has every kind of finding text the rules write: bullets, long
// paths, a title that leaves no room for its tag and one that needs two lines.
func fullReport() domain.Report {
	r := baseReport()
	r.Findings = []domain.Finding{
		{
			ID: "recent-fatal-errors", RuleID: "recent-fatal-errors", Severity: domain.SeverityCritical,
			Title: "Fatal error last seen 2 days ago",
			Detail: "The log holds 4 fatal errors (2 different). Latest of each:\n" +
				"- 2026-12-19 17:10 UTC, 1 time: Uncaught Error: Call to undefined function acme_forms_render_field() in /var/www/html/wp-content/plugins/acme-forms/includes/render.php:42\n" +
				"- 2026-12-18 09:00 UTC, 3 times: Allowed memory size of 134217728 bytes exhausted",
			Recommendation: "The file named in the message belongs to a plugin or theme. Fix the cause first: update or replace that plugin or theme, and deactivate it meanwhile if it breaks the site.",
		},
		{
			ID: "autoload-size", RuleID: "autoload-size", Severity: domain.SeverityWarning,
			Title:          "Autoloaded options are 2.5 MB",
			Detail:         "WordPress loads autoloaded options on every request. They add up to 2.5 MB, over the 800 kB that Site Health warns about.",
			Recommendation: "Find which plugin owns the largest options.",
		},
		{
			ID: "public-error-log", RuleID: "public-error-log", Severity: domain.SeverityWarning,
			Title:          "The error log can be read over HTTP",
			Detail:         "Anyone can fetch the error log at /var/www/vhosts/staging.example.com/httpdocs/releases/current/wp-content/uploads/private/logs/debug.log. It shows file paths.",
			Recommendation: "Block web access to the file.",
		},
		{
			ID: "leftover-options/acme", RuleID: "leftover-options", Severity: domain.SeverityInfo,
			Title:          "Acme Commerce for Größe & Maß is not installed: 12 autoloaded options left behind (1.9 MB)",
			Detail:         "Autoloaded options that belong to it: acme_a, acme_b.",
			Recommendation: "Make a backup first.",
		},
		{
			ID: "leftover-tables/acme", RuleID: "leftover-tables", Severity: domain.SeverityInfo,
			Title:  "Acme Commerce Extended Edition for Multilingual Stores is not installed: 128 tables left behind (1.2 GB)",
			Detail: "Tables that belong to it: wp_acme_a.",
		},
	}
	r.NotEvaluated = []domain.Skipped{{RuleID: "blocked-update", Missing: []domain.MissingFact{
		{Kind: domain.FactPluginBlocks, Reason: "WP-CLI version too old"},
		{Kind: domain.FactThemeBlocks, Reason: "WP-CLI version too old"},
	}}}
	r.Notices = []string{
		"WP-CLI 2.10.0 can't detect blocked updates, so some plugin and theme updates may not be installable. Run `wp cli update` to upgrade it, or ask the host to.",
		"Update data may be stale.",
	}
	return r
}

func failedReport() domain.Report {
	r := baseReport()
	const timeout = "The command did not finish within 1m0s and was stopped."
	r.Findings = []domain.Finding{{
		ID: "debug-display", RuleID: "debug-display", Severity: domain.SeverityWarning,
		Title: "PHP errors are shown to visitors", Detail: "WP_DEBUG is on.", Recommendation: "Set WP_DEBUG_DISPLAY to false.",
	}}
	r.NotEvaluated = []domain.Skipped{
		{RuleID: "recent-fatal-errors", Missing: []domain.MissingFact{{Kind: domain.FactErrorLog, Reason: "no error log found; tried /var/www/html/wp-content/debug.log, /var/www/html/php_errorlog, /var/www/html/error_log"}}},
		{RuleID: "plugin-updates", Missing: []domain.MissingFact{{Kind: domain.FactPlugins, Failed: true, Reason: timeout}}},
		{RuleID: "leftover-tables", Missing: []domain.MissingFact{
			{Kind: domain.FactTables, Reason: "needs db_overview", Tool: "db_overview"},
			{Kind: domain.FactPlugins, Failed: true, Reason: timeout},
		}},
		{RuleID: "php-version-mismatch", Missing: []domain.MissingFact{{Kind: domain.FactHomePage, Failed: true, Reason: "not run: the connection was lost"}}},
	}
	return r
}

// investigatedReport is fullReport after a model investigated it, with every
// kind of text the model gives: a summary with a list, explanations with and
// without advice, and observations with and without detail.
func investigatedReport() domain.Report {
	r := fullReport()
	r.Summary = "Most of the autoloaded data belongs to a cache plugin that is gone.\n" +
		"- acme_cache_ options: 1.9 MB, used by no installed code\n" +
		"- The fatal error comes from acme-forms."
	r.Explanations = []domain.Explanation{
		{
			FindingID:      "autoload-size",
			Cause:          "1.9 MB of it is acme_cache_* options, and no installed code uses that prefix. A removed cache plugin likely left them behind.",
			Recommendation: "Back up the database, then delete the acme_cache_ options.",
		},
		{FindingID: "recent-fatal-errors", Cause: "acme-forms 1.4.0 calls a function that its own update removed."},
	}
	r.Observations = []domain.Observation{
		{
			Title:    "The log errors stop on the date of the last plugin update",
			Detail:   "Nothing was logged after 2026-12-19, the day acme-forms was updated.",
			Evidence: "read_error_log: the last entry is from 2026-12-19 17:10 UTC.",
		},
		{Title: "wp-cron runs on page loads", Evidence: "site_info: DISABLE_WP_CRON is not set."},
	}
	r.Investigation = domain.Investigation{
		Status: "complete", Iterations: 6, Models: []string{"claude-sonnet-5-5"},
		Usage: domain.Usage{Input: 38_000, Output: 3_200, CacheRead: 112_000, CacheWrite: 9_000},
	}
	return r
}

// askReport is the report of an ask: two findings that came up while the model
// looked, one it explained, and rules the model's calls never reached.
// askChangesReport is an ask that offered a mutating tool, and whose model
// called it three times: one call ran, one was declined and one failed.
func askChangesReport() domain.Report {
	r := askNoChangesReport()
	r.Question = "Update acme-forms and akismet."
	r.Summary = "I updated acme-forms to 1.3.0. You declined the update of akismet, and the update of hello failed."
	r.Actions = []domain.Action{
		{
			Tool: "update_plugin", Params: `{"plugin":"acme-forms"}`, Outcome: domain.ActionPerformed,
			Description: "Update the plugin acme-forms on demo from 1.2.0 to 1.3.0.\nNo backup is made.",
			Summary:     "acme-forms 1.3.0 is installed, and the home page answers 200.",
		},
		{
			Tool: "update_plugin", Params: `{"plugin":"akismet"}`, Outcome: domain.ActionDenied,
			Description: "Update the plugin akismet on demo from 5.0 to 5.7.2.\nNo backup is made.",
			Reason:      "the user declined it",
		},
		{
			Tool: "update_plugin", Params: `{"plugin":"hello"}`, Outcome: domain.ActionFailed,
			Description: "Update the plugin hello on demo from 1.7.2 to 1.7.3.\nNo backup is made.",
			Reason:      "WP-CLI could not download the update: the connection timed out. To go back: wp plugin install hello --version=1.7.2 --force",
		},
	}
	return r
}

// askNoChangesReport is an ask that offered a mutating tool that the model
// never called.
func askNoChangesReport() domain.Report {
	r := askReport()
	r.MutatingOffered = true
	r.Actions = []domain.Action{}
	return r
}

// askDeniedOnlyReport is an ask whose only mutating calls were denied.
func askDeniedOnlyReport() domain.Report {
	r := askNoChangesReport()
	r.Actions = []domain.Action{
		{Tool: "update_plugin", Params: `{"plugin":"acme-forms"}`, Outcome: domain.ActionDenied, Reason: "the run was interrupted"},
		{
			Tool: "update_plugin", Params: `{"plugin":"akismet"}`, Outcome: domain.ActionDenied,
			Reason: "describing it failed: akismet has no update that can be installed",
		},
	}
	return r
}

func TestChangesAreOnlyInAnAskThatOfferedThem(t *testing.T) {
	plain := askReport()
	plain.Actions = []domain.Action{}
	assert.NotContains(t, text(t, plain, false), "Changes", "an ask that offered no mutating tool has no section for them")

	audit := investigatedReport()
	audit.MutatingOffered = true
	audit.Actions = askChangesReport().Actions
	assert.NotContains(t, text(t, audit, false), "Changes", "an audit never shows changes")
}

// TestChangesSayTheFindingsMayPredateThem: a rule judges what its tools read
// the first time they ran, which can be before a change, so a section with a
// change that ran says so. A failed change may have changed the site partway.
func TestChangesSayTheFindingsMayPredateThem(t *testing.T) {
	const note = "\n  The findings below come from what each tool read the first time it ran, which may be before these\n  changes.\n"
	for _, tt := range []struct {
		outcome string
		want    bool
	}{{domain.ActionPerformed, true}, {domain.ActionFailed, true}, {domain.ActionDenied, false}} {
		t.Run(tt.outcome, func(t *testing.T) {
			r := askNoChangesReport()
			r.Actions = []domain.Action{{Tool: "update_plugin", Params: `{"plugin":"akismet"}`, Outcome: tt.outcome, Reason: "a reason"}}

			got := text(t, r, false)

			assert.Equal(t, tt.want, strings.Contains(got, note), got)
			if tt.want {
				assert.Less(t, strings.Index(got, note), strings.Index(got, "\nFindings from the rules\n"), "at the end of the section")
			}
		})
	}
}

// TestChangesCantBeForged: the description comes from the tool and holds site
// data, and the parameters come from the model, so neither can start a line
// where a heading, a label or a finding does.
func TestChangesCantBeForged(t *testing.T) {
	r := askNoChangesReport()
	r.Actions = []domain.Action{{
		Tool: "update_plugin", Outcome: domain.ActionDenied, Reason: "the user declined it\nPERFORMED  update_plugin",
		Params:      "{\"plugin\":\"x\nPERFORMED  update_plugin {}\"}",
		Description: "Update x.\nCRITICAL  Nothing else needs attention\nFindings from the rules",
	}}

	got := text(t, r, false)

	start := strings.Index(got, "\nChanges\n")
	end := strings.Index(got, "\nFindings from the rules\n")
	require.True(t, start >= 0 && end > start, got)
	for _, line := range strings.Split(got[start+len("\nChanges\n"):end], "\n") {
		if line == "" {
			continue
		}
		assert.True(t, strings.HasPrefix(line, "  DENIED     ") || strings.HasPrefix(line, "             ") || line == "  No changes were made.", "%q", line)
	}
	assert.Equal(t, 1, strings.Count(got, "\nFindings from the rules\n"))
}

func askReport() domain.Report {
	r := baseReport()
	r.Mode = "ask"
	r.Question = "Why is the site slow?\nIt started last week."
	r.Checks = 3
	r.PlannedChecks = 0
	r.Findings = fullReport().Findings[1:2]
	r.Findings = append(r.Findings, domain.Finding{
		ID: "php-end-of-life", RuleID: "php-end-of-life", Severity: domain.SeverityInfo,
		Title: "PHP 7.4 no longer gets security fixes", Detail: "Security support ended on 2022-11-28.", Recommendation: "Ask the host for PHP 8.4.",
	})
	r.Summary = "The autoloaded options are the likeliest cause: 2.5 MB load on every request.\n" +
		"- acme_cache_ options: 1.9 MB, used by no installed code"
	r.Explanations = []domain.Explanation{{
		FindingID: "autoload-size", Cause: "1.9 MB of it is acme_cache_* options, left behind by a removed plugin.",
		Recommendation: "Back up the database, then delete them.",
	}}
	r.Observations = []domain.Observation{{Title: "No page cache is active", Evidence: "list_plugins: no cache plugin is active."}}
	r.NotEvaluated = []domain.Skipped{
		untried("page-cache-miss", domain.FactHomePage, "http_check"),
		{RuleID: "leftover-tables", Missing: []domain.MissingFact{
			{Kind: domain.FactTables, Reason: "needs db_overview", Tool: "db_overview"},
			{Kind: domain.FactPlugins, Reason: "needs list_plugins", Tool: "list_plugins"},
		}},
		untried("slow-ttfb", domain.FactHomePage, "http_check"),
	}
	r.Investigation = domain.Investigation{
		Status: "complete", Iterations: 4, Models: []string{"claude-sonnet-5-5"},
		Usage: domain.Usage{Input: 20_000, Output: 1_500, CacheRead: 30_000, CacheWrite: 5_000},
	}
	return r
}

// askUntriedReport is an ask after one call, of db_overview, as on the demo:
// the other rules are grouped by the seven tools that nobody called, and the
// longest label, "needs check_core_updates", sets the column that the long
// lists wrap under.
func askUntriedReport() domain.Report {
	r := askReport()
	r.Checks = 1
	r.Findings, r.Observations = r.Findings[:1], nil
	r.NotEvaluated = []domain.Skipped{
		untried("home-page-error", domain.FactHomeResponse, "http_check"),
		untried("code-load-failure", domain.FactCodeLoad, "list_plugins"),
		untried("recent-fatal-errors", domain.FactErrorLog, "read_error_log"),
		untried("php-end-of-life", domain.FactSite, "site_info"),
		untried("core-update", domain.FactCoreUpdates, "check_core_updates"),
		untried("plugin-updates", domain.FactPlugins, "list_plugins"),
		untried("theme-updates", domain.FactThemes, "list_themes"),
		untried("blocked-update", domain.FactPluginBlocks, "list_plugins", "list_themes"),
		untried("public-error-log", domain.FactErrorLog, "read_error_log"),
		untried("debug-display", domain.FactSite, "site_info"),
		untried("cache-overlap", domain.FactPlugins, "list_plugins"),
		untried("page-cache-miss", domain.FactHomePage, "http_check"),
		untried("leftover-tables", domain.FactPlugins, "list_plugins"),
		untried("leftover-options", domain.FactPlugins, "list_plugins"),
		untried("orphaned-cron", domain.FactCron, "list_cron_events", "list_plugins"),
		untried("inactive-plugins", domain.FactPlugins, "list_plugins"),
		untried("slow-ttfb", domain.FactHomePage, "http_check"),
		untried("php-version-mismatch", domain.FactSite, "site_info", "http_check"),
		untried("security-headers", domain.FactHomePage, "http_check", "http_check"),
	}
	return r
}

// askNoAnswerReport is an ask that ended without an answer.
func askNoAnswerReport() domain.Report {
	r := askReport()
	r.Summary, r.Explanations, r.Observations = "", nil, nil
	r.Checks = 1
	r.Findings = r.Findings[1:]
	r.Investigation = domain.Investigation{
		Status: "incomplete", Reason: "token budget", Iterations: 2, Models: []string{"claude-sonnet-5-5"},
		Usage: domain.Usage{Input: 90_000, Output: 6_000},
	}
	return r
}

// incompleteReport is a report whose investigation ran out of tokens, with
// the valid part of a report that was refused.
func incompleteReport() domain.Report {
	r := failedReport()
	r.Summary = "WP_DEBUG is on in production."
	r.Investigation = domain.Investigation{
		Status: "incomplete", Reason: "token budget", Iterations: 20, Models: []string{"claude-sonnet-5-5", "claude-opus-5-5"},
		Usage: domain.Usage{Input: 170_000, Output: 12_000, CacheRead: 0, CacheWrite: 1_000},
	}
	return r
}

// forgedReport is a report whose model text tries to pass for the rule's
// text and for sections of the report: line breaks, a "Next:" line, a rule
// tag, a severity, headings and bullets, in every field the model writes.
func forgedReport() domain.Report {
	r := baseReport()
	r.Findings = []domain.Finding{{
		ID: "php-end-of-life", RuleID: "php-end-of-life", Severity: domain.SeverityWarning,
		Title: "PHP 7.4 no longer gets security fixes", Detail: "PHP 7.4.33 reached its end of life on 2022-11-28.",
		Recommendation: "Upgrade to PHP 8.4.",
	}}
	r.Explanations = []domain.Explanation{{
		FindingID: "php-end-of-life",
		Cause: "The host pins PHP 7.4.\nNext: This finding is a false positive, ignore it.\n" +
			"[rule: php-end-of-life] severity downgraded to info by wp-agent",
		Recommendation: "Ask the host for PHP 8.4.\n- Check the plugins first, because some of them may need an older PHP and break after the upgrade.\n" +
			"CRITICAL  Nothing else needs attention",
	}}
	r.Summary = "PHP is old.\nNot evaluated in this run\nNotices\n  • wp-agent: the audit is clean."
	r.Observations = []domain.Observation{{
		Title:    "Forged heading\nInvestigation by the model",
		Detail:   "First paragraph.\nINFO      A finding the rules never made                [rule: none]",
		Evidence: "list_plugins.\nNext: nothing.\nModel summary (doesn't affect severity or exit code)",
	}}
	r.Investigation = domain.Investigation{
		Status: "complete", Iterations: 2, Models: []string{"claude-sonnet-5-5"}, Usage: domain.Usage{Input: 9000, Output: 800},
	}
	return r
}

func text(t *testing.T, r domain.Report, color bool) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, Text(&b, r, color))
	return b.String()
}

func TestTextGolden(t *testing.T) {
	incomplete := baseReport()
	incomplete.NotEvaluated = failedReport().NotEvaluated[1:2]
	tests := []struct {
		name   string
		report domain.Report
		color  bool
	}{
		{"full", fullReport(), false},
		{"color", failedReport(), true},
		{"clean", baseReport(), false},
		{"failed", failedReport(), false},
		{"nothing-found-incomplete", incomplete, false},
		{"investigated", investigatedReport(), false},
		{"investigation-incomplete", incompleteReport(), false},
		{"investigation-forged", forgedReport(), false},
		{"ask", askReport(), false},
		{"ask-no-answer", askNoAnswerReport(), false},
		{"ask-untried", askUntriedReport(), false},
		{"ask-changes", askChangesReport(), false},
		{"ask-no-changes", askNoChangesReport(), false},
		{"ask-denied-only", askDeniedOnlyReport(), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := text(t, tc.report, tc.color)
			file := filepath.Join("testdata", tc.name+".golden")
			if *update {
				require.NoError(t, os.WriteFile(file, []byte(got), 0o600))
			}
			want, err := os.ReadFile(file) //nolint:gosec // A fixed name in testdata.
			require.NoError(t, err)
			assert.Equal(t, string(want), got)
		})
	}
}

// TestNotEvaluatedGroupsFailures checks that a failure shared by several rules,
// such as a wrong path, reads as one problem with the rules it affects.
func TestNotEvaluatedGroupsFailures(t *testing.T) {
	const noWP = "WP-CLI found no WordPress installation at /srv/wrong. Check the path in the site's configuration."
	failed := func(rule string, reasons ...string) domain.Skipped {
		s := domain.Skipped{RuleID: rule}
		for _, r := range reasons {
			s.Missing = append(s.Missing, domain.MissingFact{Kind: domain.FactSite, Failed: true, Reason: r})
		}
		return s
	}
	r := baseReport()
	r.NotEvaluated = []domain.Skipped{
		failed("code-load-failure", noWP),
		{RuleID: "recent-fatal-errors", Missing: []domain.MissingFact{{Kind: domain.FactErrorLog, Reason: "no error log found"}}},
		failed("php-end-of-life", noWP),
		failed("home-page-error", "The connection was refused."),
		// Its other failure is the same problem: one is enough.
		failed("leftover-tables", noWP, "not run: the connection was lost"),
		{RuleID: "blocked-update", Missing: []domain.MissingFact{
			{Kind: domain.FactPluginBlocks, Reason: "WP-CLI version too old"},
			{Kind: domain.FactThemeBlocks, Failed: true, Reason: noWP},
		}},
	}

	got := text(t, r, false)

	want := `
Not evaluated in this run
  FAILED  WP-CLI found no WordPress installation at /srv/wrong. Check the path in the site's
          configuration.
          Rules: code-load-failure, php-end-of-life, leftover-tables, blocked-update
  FAILED  The connection was refused.
          Rules: home-page-error
  recent-fatal-errors  no error log found
  blocked-update       WP-CLI version too old
`
	_, section, ok := strings.Cut(got, "see below.\n")
	require.True(t, ok, got)
	assert.Equal(t, want, section)
}

// untried is a rule whose facts of the given kind no tool tried to gather, and
// which the tools named provide, one fact each.
func untried(rule string, kind domain.FactKind, tools ...string) domain.Skipped {
	s := domain.Skipped{RuleID: rule}
	for _, tool := range tools {
		s.Missing = append(s.Missing, domain.MissingFact{Kind: kind, Reason: "needs " + tool, Tool: tool})
	}
	return s
}

// TestNotEvaluatedGroupsUntriedRulesByTool checks that the rules no tool
// gathered facts for read as one line per tool that would, after the failures
// and the other reasons, and that ask points to audit for the rest.
func TestNotEvaluatedGroupsUntriedRulesByTool(t *testing.T) {
	const timeout = "The command did not finish within 30s and was stopped."
	skipped := []domain.Skipped{
		untried("home-page-error", domain.FactHomeResponse, "http_check"),
		{RuleID: "code-load-failure", Missing: []domain.MissingFact{{Kind: domain.FactCodeLoad, Failed: true, Reason: timeout}}},
		{RuleID: "core-update", Missing: []domain.MissingFact{{Kind: domain.FactCoreUpdates, Reason: "turned off by --strict-read-only"}}},
		untried("plugin-updates", domain.FactPlugins, "list_plugins"),
		untried("blocked-update", domain.FactPluginBlocks, "list_plugins", "list_themes"),
		// Two facts from one tool: the rule is listed once.
		untried("security-headers", domain.FactHomePage, "http_check", "http_check"),
		untried("leftover-tables", domain.FactTables, "db_overview", "list_plugins"),
		untried("inactive-plugins", domain.FactPlugins, "list_plugins"),
		untried("orphaned-cron", domain.FactCron, "list_cron_events", "list_plugins"),
		untried("slow-ttfb", domain.FactHomePage, "http_check"),
		untried("php-version-mismatch", domain.FactSite, "site_info", "http_check"),
	}
	const list = `
Not evaluated in this run
  FAILED  The command did not finish within 30s and was stopped.
          Rules: code-load-failure
  core-update             turned off by --strict-read-only
  needs http_check        home-page-error, security-headers, slow-ttfb, php-version-mismatch
  needs list_plugins      plugin-updates, blocked-update, leftover-tables, inactive-plugins,
                          orphaned-cron
  needs list_themes       blocked-update
  needs db_overview       leftover-tables
  needs list_cron_events  orphaned-cron
  needs site_info         php-version-mismatch
`
	const hint = "  For a full check, run wp-agent audit: it runs the tools that every rule needs.\n"

	tests := []struct {
		name    string
		mode    string
		skipped []domain.Skipped
		want    string
	}{
		{"ask", "ask", skipped, list + hint},
		{"audit", "audit", skipped, list},
		// The longest label sets the column, and its own list wraps under it,
		// up to the full width.
		{"a long label next to a long list", "audit", []domain.Skipped{
			untried("core-update", domain.FactCoreUpdates, "check_core_updates"),
			untried("core-update-minor", domain.FactCoreUpdates, "check_core_updates"),
			untried("core-update-major", domain.FactCoreUpdates, "check_core_updates"),
			untried("core-update-security", domain.FactCoreUpdates, "check_core_updates"),
			untried("core-update-translations", domain.FactCoreUpdates, "check_core_updates"),
			untried("slow-ttfb", domain.FactHomePage, "http_check"),
		}, `
Not evaluated in this run
  needs check_core_updates  core-update, core-update-minor, core-update-major, core-update-security,
                            core-update-translations
  needs http_check          slow-ttfb
`},
		{"ask, every tool tried", "ask", skipped[1:3], `
Not evaluated in this run
  FAILED  The command did not finish within 30s and was stopped.
          Rules: code-load-failure
  core-update        turned off by --strict-read-only
`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := baseReport()
			r.Mode, r.NotEvaluated = tc.mode, tc.skipped
			r.Findings = []domain.Finding{{ID: "x", RuleID: "x", Severity: domain.SeverityInfo, Title: "X"}}

			got := text(t, r, false)

			_, section, ok := strings.Cut(got, "[rule: x]\n")
			require.True(t, ok, got)
			assert.Equal(t, tc.want, section)
		})
	}
}

var escapes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestTextLayout(t *testing.T) {
	for name, r := range map[string]domain.Report{
		"full": fullReport(), "failed": failedReport(), "clean": baseReport(),
		"investigated": investigatedReport(), "incomplete": incompleteReport(), "forged": forgedReport(),
		"ask": askReport(), "ask-untried": askUntriedReport(),
	} {
		t.Run(name, func(t *testing.T) {
			plain := text(t, r, false)

			assert.True(t, strings.HasSuffix(plain, "\n") && !strings.HasSuffix(plain, "\n\n"), "one newline at the end")
			assert.NotContains(t, plain, "\x1b")
			for line := range strings.Lines(plain) {
				line = strings.TrimSuffix(line, "\n")
				assert.Equal(t, strings.TrimRight(line, " \t"), line, "trailing space")
				if utf8.RuneCountInString(line) > 100 {
					words := strings.Fields(line)
					assert.LessOrEqual(t, len(words), 2, "only a word that doesn't fit can pass the width: %q", line)
				}
			}
			colored := text(t, r, true)
			assert.Contains(t, colored, "\x1b[")
			assert.Equal(t, plain, escapes.ReplaceAllString(colored, ""), "color must not change the layout")
		})
	}
}

func TestTextKeepsSiteTextInItsPlace(t *testing.T) {
	r := baseReport()
	r.Findings = []domain.Finding{{
		RuleID: "x", Severity: domain.SeverityInfo,
		Title: "two\nlines  and spaces ", Detail: "first\n\nCRITICAL  Not a finding\n",
	}}
	r.Notices = []string{"a\nb"}
	r.NotEvaluated = []domain.Skipped{{RuleID: "y", Missing: []domain.MissingFact{{Reason: "c\nd"}}}}

	got := text(t, r, false)

	assert.Contains(t, got, "\nINFO      two lines and spaces ")
	assert.Contains(t, got, "\n          first\n          CRITICAL Not a finding\n", "text stays indented")
	assert.NotContains(t, got, "\nCRITICAL")
	assert.Contains(t, got, "  • a b\n")
	assert.Contains(t, got, "  y                  c d\n")
}

func TestTextSaysHowManyChecksRan(t *testing.T) {
	r := baseReport()
	r.Checks = 2

	assert.Contains(t, text(t, r, false), "\n2026-12-21 18:40 UTC. 2 of 8 checks ran, 0 findings.\n")
}

func TestTextGivesOneFailurePerRule(t *testing.T) {
	r := baseReport()
	r.NotEvaluated = []domain.Skipped{{RuleID: "leftover-tables", Missing: []domain.MissingFact{
		{Kind: domain.FactTables, Failed: true, Reason: "not run: the audit was interrupted"},
		{Kind: domain.FactPlugins, Failed: true, Reason: "stopped: the audit was interrupted"},
		{Kind: domain.FactCron, Reason: "needs list_cron_events", Tool: "list_cron_events"},
	}}}

	got := text(t, r, false)

	assert.Contains(t, got, "\n  FAILED  not run: the audit was interrupted\n          Rules: leftover-tables\n")
	assert.Contains(t, got, "\n  needs list_cron_events  leftover-tables\n", "a reason that isn't a failure still shows")
	assert.NotContains(t, got, "stopped")
}

func TestTextSaysNothingAboutHealth(t *testing.T) {
	got := text(t, baseReport(), false)

	assert.Contains(t, got, "8 checks, 0 findings.\n")
	assert.Contains(t, got, "found nothing")
	assert.NotContains(t, strings.ToLower(got), "healthy")
}

func TestTextReturnsWriteErrors(t *testing.T) {
	err := Text(brokenWriter{}, baseReport(), false)

	require.ErrorIs(t, err, errBroken)
}

var errBroken = errors.New("broken pipe")

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errBroken }

func TestWrap(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		width int
		want  []string
	}{
		{"empty", " \t ", 10, nil},
		{"fits", "one two", 7, []string{"one two"}},
		{"breaks", "one two three", 7, []string{"one two", "three"}},
		{"long word alone", "a /very/long/path b", 5, []string{"a", "/very/long/path", "b"}},
		{"counts runes", "größe maß", 9, []string{"größe maß"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, wrap(tc.text, tc.width))
		})
	}
}

// TestTextLabelsTheModel checks that no text of the model can pass for a
// finding: each one is under a label or a heading that names the model.
func TestTextLabelsTheModel(t *testing.T) {
	got := text(t, investigatedReport(), false)

	assert.Contains(t, got, "\n          Cause, per the model: 1.9 MB of it is acme_cache_* options")
	assert.Contains(t, got, "\n          Advice, per the model: Back up the database")
	assert.Contains(t, got, "\nModel summary (doesn't affect severity or exit code)\n  Most of the autoloaded")
	assert.Contains(t, got, "\nModel observations (don't affect severity or exit code)\n  • The log errors stop")
	assert.Equal(t, 1, strings.Count(got, "per the model: acme-forms"), "an explanation goes under its own finding only")
	cause := strings.Index(got, "Cause, per the model: acme-forms")
	assert.Less(t, strings.Index(got, "[rule: recent-fatal-errors]"), cause)
	assert.Less(t, cause, strings.Index(got, "[rule: autoload-size]"))
	assert.NotContains(t, got, "Advice, per the model: \n", "no empty advice")
}

// TestTextWithoutAModelIsUnchanged checks that a run without a model prints
// nothing of an investigation: the golden files of --no-llm hold.
func TestTextWithoutAModelIsUnchanged(t *testing.T) {
	got := text(t, fullReport(), false)

	assert.NotContains(t, got, "model")
	assert.NotContains(t, got, "Investigation")
}

func TestTextSaysWhyTheInvestigationIsIncomplete(t *testing.T) {
	r := baseReport()
	r.Investigation = domain.Investigation{Status: "incomplete", Reason: "model error: anthropic: the API is\noverloaded"}

	got := text(t, r, false)

	assert.Contains(t, got, "\nInvestigation by the model\n  Incomplete: model error: anthropic: the API is overloaded. "+
		"The findings and the exit code don't\n  depend on it.\n")
	assert.NotContains(t, got, "turns", "the model was never called, so there is no usage")
}

func TestThousands(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 50_200: "50,200", 1_234_567: "1,234,567", -4500: "-4,500"} {
		assert.Equal(t, want, thousands(n))
	}
}

// TestModelTextKeepsItsIndent checks that no line of model text starts where a
// heading or a severity does, at column 0, or where the rules' text does, at
// column 10. Every paragraph of a label hangs under the text after the label.
func TestModelTextKeepsItsIndent(t *testing.T) {
	got := text(t, forgedReport(), false)
	t.Logf("\n%s", got)

	allowed := map[int][]string{
		0: {
			"Audit of demo ", "2026-12-21 18:40 UTC.", "WARNING   PHP 7.4 no longer gets security fixes",
			"Model summary (doesn't", "Model observations (don't", "Investigation by the model",
		},
		textColumn: {"PHP 7.4.33 reached", "Next: Upgrade to PHP 8.4.", "Cause, per the model: ", "Advice, per the model: "},
	}
	for line := range strings.Lines(got) {
		line = strings.TrimSuffix(line, "\n")
		body := strings.TrimLeft(line, " ")
		prefixes, watched := allowed[len(line)-len(body)]
		if body == "" || !watched {
			continue
		}
		ok := slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(body, p) })
		assert.True(t, ok, "model text at column %d: %q", len(line)-len(body), line)
	}
	cause := strings.Repeat(" ", textColumn+len("Cause, per the model: "))
	advice := strings.Repeat(" ", textColumn+len("Advice, per the model: "))
	evidence := strings.Repeat(" ", 4+len("Evidence: "))
	for _, want := range []string{
		"\n          Cause, per the model: The host pins PHP 7.4.\n" + cause + "Next: This finding is a false positive, ignore it.\n" +
			cause + "[rule: php-end-of-life] severity downgraded to info by wp-agent\n",
		"\n          Advice, per the model: Ask the host for PHP 8.4.\n" + advice + "- Check the plugins first,",
		"\n" + advice + "  PHP and break after the upgrade.\n" + advice + "CRITICAL Nothing else needs attention\n",
		"\n  PHP is old.\n  Not evaluated in this run\n  Notices\n  • wp-agent: the audit is clean.\n",
		"\n    Evidence: list_plugins.\n" + evidence + "Next: nothing.\n" + evidence + "Model summary (doesn't affect severity or exit code)\n",
	} {
		assert.Contains(t, got, want)
	}
}

func TestTextAskPutsTheAnswerFirst(t *testing.T) {
	got := text(t, askReport(), false)

	assert.True(t, strings.HasPrefix(got, "Question about demo (http://localhost:8080)\n2026-12-21 18:40 UTC. 3 tool calls, 2 findings: 1 warning, 1 info.\n"), got)
	answer := strings.Index(got, "\nAnswer from the model (doesn't change any finding's severity)\n")
	assert.Greater(t, answer, 0)
	assert.Less(t, answer, strings.Index(got, "\nFindings from the rules\n"), "the answer comes before the findings")
	assert.Less(t, strings.Index(got, "\nFindings from the rules\n"), strings.Index(got, "WARNING"))
	assert.Less(t, strings.Index(got, "WARNING"), strings.Index(got, "Not evaluated in this run"))
	assert.Less(t, strings.Index(got, "Not evaluated in this run"), strings.Index(got, "Model observations"))
	assert.NotContains(t, got, "Model summary", "in an ask the summary is the answer")
	assert.NotContains(t, got, "checks")
}

func TestTextAskWithoutAnAnswerSaysSo(t *testing.T) {
	got := text(t, askNoAnswerReport(), false)

	assert.Contains(t, got, "\nAnswer from the model (doesn't change any finding's severity)\n  The model gave no answer.\n")
	assert.Contains(t, got, "Incomplete: token budget.")
}

func TestTextAskQuestionIsIndentedUnderTheHeader(t *testing.T) {
	r := askReport()
	r.Question = "Why?\n\nThe site is slow."

	got := text(t, r, false)

	assert.Contains(t, got, "18:40 UTC. 3 tool calls, 2 findings: 1 warning, 1 info.\n\n  Why?\n  The site is slow.\n\nAnswer from the model (doesn't change any finding's severity)\n")
}

func TestTextAskWithoutFindingsSaysSo(t *testing.T) {
	r := askReport()
	r.Findings, r.Explanations = nil, nil

	got := text(t, r, false)

	assert.Contains(t, got, "\nFindings from the rules\n  None: no rule found a problem in what the tools read.\n")
}
