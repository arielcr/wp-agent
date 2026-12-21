package rules

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

func codeLoadFailure(f domain.Facts) []domain.Finding {
	msg := f.CodeLoad.FatalError
	if msg == "" {
		return nil
	}
	return []domain.Finding{finding(ruleCodeLoadFailure, domain.SeverityCritical,
		"WordPress fails to load with a PHP fatal error",
		"Loading WordPress with its plugins and theme ended in a fatal error: "+sanitize.Cut(msg, 300),
		"The file named in the error belongs to a plugin or theme. Deactivate it (rename its folder if the dashboard is out of reach), "+
			"then update it or replace it.")}
}

// recentFatalErrors gives one finding, from the most recent fatal error. Dated
// errors decide the severity; when none has a date, it is a warning.
func recentFatalErrors(now func() time.Time) func(domain.Facts) []domain.Finding {
	return func(f domain.Facts) []domain.Finding {
		var fatals []domain.LogGroup
		total := 0
		for _, g := range f.ErrorLog.Groups {
			if g.Level == domain.LogLevelFatal {
				fatals = append(fatals, g)
				total += g.Count
			}
		}
		if len(fatals) == 0 {
			return nil
		}
		// Newest first. Undated ones come last.
		slices.SortFunc(fatals, func(a, b domain.LogGroup) int {
			return cmp.Or(
				-cmp.Compare(boolInt(!a.LastSeen.IsZero()), boolInt(!b.LastSeen.IsZero())),
				b.LastSeen.Compare(a.LastSeen),
				cmp.Compare(b.Count, a.Count),
				strings.Compare(a.Message, b.Message),
			)
		})

		var b strings.Builder
		fmt.Fprintf(&b, "The log holds %s (%d different).", format.Count(total, "fatal error"), len(fatals))
		last := fatals[0].LastSeen
		undated := fatals[0].LastSeen.IsZero()
		if undated {
			b.WriteString(" The log has no dates, so wp-agent can't tell whether they are recent.")
		} else if n := countUndated(fatals); n > 0 {
			fmt.Fprintf(&b, " %d of them have no date and don't count towards the severity.", n)
		}
		b.WriteString(" Latest of each:")
		for _, g := range fatals[:min(len(fatals), 3)] {
			when := "no date"
			if !g.LastSeen.IsZero() {
				when = g.LastSeen.UTC().Format("2006-01-02 15:04 UTC")
			}
			fmt.Fprintf(&b, "\n- %s, %s: %s", when, format.Count(g.Count, "time"), sanitize.Cut(g.Message, 200))
		}
		if len(fatals) > 3 {
			fmt.Fprintf(&b, "\n- and %d more", len(fatals)-3)
		}
		detail := b.String()

		if undated {
			return []domain.Finding{finding(ruleRecentFatalErrors, domain.SeverityWarning,
				"Fatal errors in the log, with no dates", detail,
				"Check when the log was last written to. Fix the plugin or theme named in the errors, "+
					"then clear the log so that new errors stand out.")}
		}
		age := now().Sub(last)
		if age > recentFatalWindow {
			return []domain.Finding{finding(ruleRecentFatalErrors, domain.SeverityInfo,
				"Last fatal error was "+ago(age), detail,
				"Nothing recent, but the log still holds them. Fix what they name, or confirm it is gone, "+
					"then clear the log so that new errors stand out.")}
		}
		return []domain.Finding{finding(ruleRecentFatalErrors, domain.SeverityCritical,
			"Fatal error last seen "+ago(age), detail,
			"The file named in the message belongs to a plugin or theme. Fix the cause first: update or replace that plugin or theme, "+
				"and deactivate it meanwhile if it breaks the site.")}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func countUndated(gs []domain.LogGroup) int {
	n := 0
	for _, g := range gs {
		if g.LastSeen.IsZero() {
			n++
		}
	}
	return n
}

func publicErrorLog(f domain.Facts) []domain.Finding {
	log := f.ErrorLog
	if !log.Public {
		return nil
	}
	// The address first: it is what the owner can check.
	where := "the file " + log.Path
	if log.URLPath != "" {
		where = fmt.Sprintf("%s on the site (the file %s)", log.URLPath, log.Path)
	}
	return []domain.Finding{finding(rulePublicErrorLog, domain.SeverityWarning,
		"The error log can be read over HTTP",
		"Anyone can fetch the error log at "+where+". It shows file paths, plugin names and error details.",
		"Block web access to the file in the web server's configuration, or move the log outside the web root "+
			"(point WP_DEBUG_LOG to a path there). Don't just delete it: it is the record of the site's errors.")}
}

func debugDisplay(f domain.Facts) []domain.Finding {
	if !f.Site.DebugDisplay {
		return nil
	}
	return []domain.Finding{finding(ruleDebugDisplay, domain.SeverityWarning,
		"PHP errors are shown to visitors",
		"WP_DEBUG is on and WP_DEBUG_DISPLAY is not off, so errors and warnings are printed in the pages. They reveal file paths and can break layouts.",
		"Set WP_DEBUG_DISPLAY to false, or turn WP_DEBUG off on a live site. If you want a log, give WP_DEBUG_LOG a file path outside the web root: "+
			"the default wp-content/debug.log is public on most hosts.")}
}
