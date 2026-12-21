package rules

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func logFacts(groups ...domain.LogGroup) domain.Facts {
	return domain.Facts{ErrorLog: &domain.ErrorLogFacts{Path: "/var/www/html/wp-content/debug.log", Groups: groups}}
}

func fatal(msg string, count int, last time.Time) domain.LogGroup {
	return domain.LogGroup{Level: domain.LogLevelFatal, Message: msg, Count: count, LastSeen: last}
}

func TestCodeLoadFailure(t *testing.T) {
	runCases(t, "code-load-failure", []ruleCase{
		{"loads", domain.Facts{CodeLoad: &domain.CodeLoadFacts{}}, nil},
		{"fatal", domain.Facts{CodeLoad: &domain.CodeLoadFacts{FatalError: "Call to undefined function acme_x()"}}, &want{
			domain.SeverityCritical, "WordPress fails to load with a PHP fatal error",
			[]string{"Call to undefined function acme_x()"},
			[]string{"Deactivate"},
		}},
	})
}

func TestRecentFatalErrors(t *testing.T) {
	week := 7 * 24 * time.Hour
	runCases(t, "recent-fatal-errors", []ruleCase{
		{"no groups", logFacts(), nil},
		{"only warnings", logFacts(domain.LogGroup{Level: "warning", Message: "w", Count: 9, LastSeen: testNow}), nil},
		{"two days ago", logFacts(fatal("Uncaught Error in acme-forms", 1, testNow.Add(-48*time.Hour))), &want{
			domain.SeverityCritical, "Fatal error last seen 2 days ago",
			[]string{"1 fatal error (1 different)", "2026-12-19 12:00 UTC, 1 time: Uncaught Error in acme-forms"},
			[]string{"Fix the cause"},
		}},
		{"exactly seven days is still recent", logFacts(fatal("boom", 1, testNow.Add(-week))), &want{
			domain.SeverityCritical, "Fatal error last seen 7 days ago", []string{"boom"}, nil,
		}},
		{"one second over seven days", logFacts(fatal("boom", 1, testNow.Add(-week-time.Second))), &want{
			domain.SeverityInfo, "Last fatal error was 7 days ago", []string{"boom"}, []string{"clear the log"},
		}},
		{"hours ago", logFacts(fatal("boom", 1, testNow.Add(-5*time.Hour))), &want{
			domain.SeverityCritical, "Fatal error last seen 5 hours ago", nil, nil,
		}},
		{"without any date", logFacts(fatal("boom", 3, time.Time{})), &want{
			domain.SeverityWarning, "Fatal errors in the log, with no dates",
			[]string{"3 fatal errors (1 different)", "The log has no dates", "no date, 3 times: boom"},
			nil,
		}},
		{"dated ones decide over undated", logFacts(fatal("old", 1, testNow.Add(-30*24*time.Hour)), fatal("undated", 1, time.Time{})), &want{
			domain.SeverityInfo, "Last fatal error was 30 days ago",
			[]string{"2 fatal errors (2 different)", "1 of them have no date"},
			nil,
		}},
		{"counts, kinds and the three latest", logFacts(
			fatal("a", 4, testNow.Add(-10*time.Hour)),
			fatal("b", 2, testNow.Add(-2*time.Hour)),
			fatal("c", 1, testNow.Add(-30*time.Hour)),
			fatal("d", 5, testNow.Add(-50*time.Hour)),
		), &want{
			domain.SeverityCritical, "Fatal error last seen 2 hours ago",
			[]string{"12 fatal errors (4 different)", "- 2026-12-21 10:00 UTC, 2 times: b", "- 2026-12-21 02:00 UTC, 4 times: a", ": c", "and 1 more"},
			nil,
		}},
	})
}

func TestPublicErrorLog(t *testing.T) {
	public := logFacts()
	public.ErrorLog.Public = true
	// A site in a subdirectory: the address must keep its path.
	public.ErrorLog.URL = "https://example.com/blog/wp-content/debug.log"
	runCases(t, "public-error-log", []ruleCase{
		{"private", logFacts(), nil},
		{"public", public, &want{
			domain.SeverityWarning, "The error log can be read over HTTP",
			[]string{"Anyone can fetch the error log at https://example.com/blog/wp-content/debug.log (the file /var/www/html/wp-content/debug.log)."},
			[]string{"outside the web root", "Don't just delete it"},
		}},
	})
}

func TestDebugDisplay(t *testing.T) {
	runCases(t, "debug-display", []ruleCase{
		{"off", domain.Facts{Site: &domain.SiteFacts{}}, nil},
		{"on", domain.Facts{Site: &domain.SiteFacts{Debug: true, DebugDisplay: true}}, &want{
			domain.SeverityWarning, "PHP errors are shown to visitors", []string{"WP_DEBUG_DISPLAY"}, []string{"Set WP_DEBUG_DISPLAY to false", "outside the web root"},
		}},
	})
}

func TestDebugDisplayDoesNotAdviseAPublicLog(t *testing.T) {
	got := run(t, "debug-display", domain.Facts{Site: &domain.SiteFacts{Debug: true, DebugDisplay: true}})
	require.Len(t, got, 1)
	assert.NotContains(t, got[0].Recommendation, "WP_DEBUG_LOG to true")
}

func TestAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Hour:                    "less than an hour ago",
		59 * time.Minute:              "less than an hour ago",
		time.Hour:                     "1 hour ago",
		23 * time.Hour:                "23 hours ago",
		24 * time.Hour:                "1 day ago",
		47*time.Hour + 59*time.Minute: "1 day ago",
		48 * time.Hour:                "2 days ago",
		7*24*time.Hour + 12*time.Hour: "7 days ago",
	} {
		assert.Equal(t, want, ago(d), d.String())
	}
}
