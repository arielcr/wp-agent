package render

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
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
			{Kind: domain.FactTables, Reason: "needs db_overview"},
			{Kind: domain.FactPlugins, Failed: true, Reason: timeout},
		}},
		{RuleID: "php-version-mismatch", Missing: []domain.MissingFact{{Kind: domain.FactHomePage, Failed: true, Reason: "not run: the connection was lost"}}},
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

var escapes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestTextLayout(t *testing.T) {
	for name, r := range map[string]domain.Report{"full": fullReport(), "failed": failedReport(), "clean": baseReport()} {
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
		{Kind: domain.FactCron, Reason: "needs list_cron_events"},
	}}}

	got := text(t, r, false)

	assert.Contains(t, got, "\n  FAILED  not run: the audit was interrupted\n          Rules: leftover-tables\n")
	assert.Contains(t, got, "\n  leftover-tables    needs list_cron_events\n", "a reason that isn't a failure still shows")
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
