// Package rules turns facts into findings. A rule is a plain function that
// declares the facts it needs. Rules own every finding's severity and so the
// exit code of an audit: the model never sets either.
package rules

import (
	"fmt"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

// Rule IDs. A finding's ID is its rule's ID, or the rule's ID and a subject
// ("blocked-update/acme-forms") for rules that give one finding per subject.
const (
	ruleHomePageError      = "home-page-error"
	ruleCodeLoadFailure    = "code-load-failure"
	ruleRecentFatalErrors  = "recent-fatal-errors"
	rulePHPEndOfLife       = "php-end-of-life"
	ruleCoreUpdate         = "core-update"
	rulePluginUpdates      = "plugin-updates"
	ruleThemeUpdates       = "theme-updates"
	ruleBlockedUpdate      = "blocked-update"
	rulePublicErrorLog     = "public-error-log"
	ruleDebugDisplay       = "debug-display"
	ruleAutoloadSize       = "autoload-size"
	ruleCacheOverlap       = "cache-overlap"
	rulePageCacheMiss      = "page-cache-miss"
	ruleLeftoverTables     = "leftover-tables"
	ruleLeftoverOptions    = "leftover-options"
	ruleOrphanedCron       = "orphaned-cron"
	ruleInactivePlugins    = "inactive-plugins"
	ruleSlowTTFB           = "slow-ttfb"
	rulePHPVersionMismatch = "php-version-mismatch"
	ruleSecurityHeaders    = "security-headers"
	ruleManyTransients     = "many-transients"
)

// Thresholds.
const (
	// autoloadLimit is the size above which WordPress's Site Health warns about
	// autoloaded options.
	autoloadLimit = 800_000
	// ttfbLimit is the median time to first byte above which a page is slow.
	ttfbLimit = 800 * time.Millisecond
	// transientLimit is the number of transients above which there are many.
	transientLimit = 1000
	// recentFatalWindow is how long a fatal error counts as recent.
	recentFatalWindow = 7 * 24 * time.Hour
	// eolWarningWindow is how long before the end of security support a PHP
	// version is reported.
	eolWarningWindow = 90 * 24 * time.Hour
)

// listLimit is how many names a detail shows before "and N more".
const listLimit = 5

// Rule is one check. Check runs only when every kind in Needs is present.
type Rule struct {
	ID    string
	Needs []domain.FactKind
	Check func(domain.Facts) []domain.Finding
}

// All returns the rules in the order of the design's table. The clock is used
// by the rules that depend on the date.
func All(now func() time.Time) []Rule {
	return []Rule{
		{ruleHomePageError, kinds(domain.FactHomeResponse), homePageError},
		{ruleCodeLoadFailure, kinds(domain.FactCodeLoad), codeLoadFailure},
		{ruleRecentFatalErrors, kinds(domain.FactErrorLog), recentFatalErrors(now)},
		{rulePHPEndOfLife, kinds(domain.FactSite), phpEndOfLife(now)},
		{ruleCoreUpdate, kinds(domain.FactCoreUpdates), coreUpdate},
		{rulePluginUpdates, kinds(domain.FactPlugins), pluginUpdates},
		{ruleThemeUpdates, kinds(domain.FactThemes), themeUpdates},
		{ruleBlockedUpdate, kinds(domain.FactPluginBlocks, domain.FactThemeBlocks), blockedUpdates},
		{rulePublicErrorLog, kinds(domain.FactErrorLog), publicErrorLog},
		{ruleDebugDisplay, kinds(domain.FactSite), debugDisplay},
		{ruleAutoloadSize, kinds(domain.FactOptions), autoloadSize},
		{ruleCacheOverlap, kinds(domain.FactPlugins), cacheOverlap},
		{rulePageCacheMiss, kinds(domain.FactHomePage), pageCacheMiss},
		{ruleLeftoverTables, kinds(domain.FactTables, domain.FactPlugins), leftoverTables},
		{ruleLeftoverOptions, kinds(domain.FactOptions, domain.FactPlugins), leftoverOptions},
		{ruleOrphanedCron, kinds(domain.FactCron, domain.FactPlugins), orphanedCron},
		{ruleInactivePlugins, kinds(domain.FactPlugins), inactivePlugins},
		{ruleSlowTTFB, kinds(domain.FactHomePage), slowTTFB},
		{rulePHPVersionMismatch, kinds(domain.FactSite, domain.FactHomePage), phpVersionMismatch},
		{ruleSecurityHeaders, kinds(domain.FactHomeResponse, domain.FactHomePage), securityHeaders},
		{ruleManyTransients, kinds(domain.FactOptions), manyTransients},
	}
}

func kinds(k ...domain.FactKind) []domain.FactKind { return k }

// finding builds the one finding of a rule.
func finding(ruleID string, sev domain.Severity, title, detail, recommendation string) domain.Finding {
	return domain.Finding{ID: ruleID, RuleID: ruleID, Title: title, Detail: detail, Recommendation: recommendation, Severity: sev}
}

// subjectFinding builds one of the findings a rule gives per subject.
func subjectFinding(ruleID, subject string, sev domain.Severity, title, detail, recommendation string) domain.Finding {
	f := finding(ruleID, sev, title, detail, recommendation)
	f.ID = ruleID + "/" + subject
	return f
}

// list joins names, sorted by the caller, and keeps the first listLimit:
// "a, b, c, d, e and 3 more".
func list(names []string) string {
	if len(names) <= listLimit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:listLimit], ", "), len(names)-listLimit)
}

// ago says how long before now a time was: "3 hours ago", "12 days ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "less than an hour ago"
	case d < 24*time.Hour:
		return format.Count(int(d/time.Hour), "hour") + " ago"
	}
	return format.Count(int(d/(24*time.Hour)), "day") + " ago"
}

// cut shortens s to at most n runes, with an ellipsis.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
