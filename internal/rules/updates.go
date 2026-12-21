package rules

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

// phpSecurityEnd is the last day of security support of each PHP branch, in
// UTC, from php.net/supported-versions.php and php.net/eol.php. A version is
// supported through the end of that day.
var phpSecurityEnd = map[string]time.Time{
	"8.0": utcDate(2023, time.November, 26),
	"8.1": utcDate(2025, time.December, 31),
	"8.2": utcDate(2026, time.December, 31),
	"8.3": utcDate(2027, time.December, 31),
	"8.4": utcDate(2028, time.December, 31),
	"8.5": utcDate(2029, time.December, 31),
	"8.6": utcDate(2030, time.December, 31),
}

func utcDate(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

var phpVersionRe = regexp.MustCompile(`^(\d+)\.(\d+)`)

// phpEndOfLife reports the PHP version WP-CLI runs with. Versions older than
// 8.0 have ended. Versions newer than the table are not reported.
func phpEndOfLife(now func() time.Time) func(domain.Facts) []domain.Finding {
	return func(f domain.Facts) []domain.Finding {
		m := phpVersionRe.FindStringSubmatch(f.Site.PHPVersion)
		if m == nil {
			return nil
		}
		branch := m[1] + "." + m[2]
		const rec = "Ask the host to switch the site to a PHP version that still gets security fixes, then test the site. " +
			"Plugins and themes may need updates first."
		detail := fmt.Sprintf("WP-CLI runs PHP %s, so this is the version it reports (the web server may use another).", f.Site.PHPVersion)

		if major, _ := strconv.Atoi(m[1]); major < 8 {
			return []domain.Finding{finding(rulePHPEndOfLife, domain.SeverityWarning,
				fmt.Sprintf("PHP %s no longer gets security fixes", branch), detail+" This branch is older than 8.0, which has ended.", rec)}
		}
		end, ok := phpSecurityEnd[branch]
		if !ok {
			return nil
		}
		end = end.AddDate(0, 0, 1) // supported through the end of its last day
		left := end.Sub(now())
		switch {
		case left <= 0:
			return []domain.Finding{finding(rulePHPEndOfLife, domain.SeverityWarning,
				fmt.Sprintf("PHP %s no longer gets security fixes", branch),
				fmt.Sprintf("%s Security support for %s ended on %s.", detail, branch, end.AddDate(0, 0, -1).Format(time.DateOnly)), rec)}
		case left <= eolWarningWindow:
			days := int((left + 24*time.Hour - 1) / (24 * time.Hour))
			return []domain.Finding{finding(rulePHPEndOfLife, domain.SeverityInfo,
				fmt.Sprintf("PHP %s stops getting security fixes in %s", branch, format.Count(days, "day")),
				fmt.Sprintf("%s Security support for %s ends on %s.", detail, branch, end.AddDate(0, 0, -1).Format(time.DateOnly)), rec)}
		}
		return nil
	}
}

// compareVersions orders dotted versions by number, so 9.9 comes before 10.0.
// A part that is not a number counts as 0.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(pa), len(pb)) {
		if c := cmp.Compare(versionPart(pa, i), versionPart(pb, i)); c != 0 {
			return c
		}
	}
	return cmp.Compare(a, b)
}

func versionPart(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	n, _ := strconv.Atoi(parts[i])
	return n
}

func coreUpdate(f domain.Facts) []domain.Finding {
	ups := slices.Clone(f.CoreUpdates.Updates)
	if len(ups) == 0 {
		return nil
	}
	slices.SortFunc(ups, func(a, b domain.CoreUpdate) int {
		return cmp.Or(compareVersions(a.Version, b.Version), cmp.Compare(a.Type, b.Type))
	})
	sev := domain.SeverityInfo
	parts := make([]string, len(ups))
	for i, u := range ups {
		parts[i] = fmt.Sprintf("%s (%s)", u.Version, u.Type)
		if u.Type == "minor" {
			sev = domain.SeverityWarning
		}
	}
	title := "WordPress " + parts[0] + " is available"
	if len(ups) > 1 {
		title = format.Count(len(ups), "WordPress core update") + " available"
	}
	rec := "Back up the site and test the update on a staging copy first: major releases can break plugins and themes."
	if sev == domain.SeverityWarning {
		rec = "Back up the site and update WordPress core. Minor releases carry fixes and rarely break anything."
	}
	return []domain.Finding{finding(ruleCoreUpdate, sev, title, "Available: "+strings.Join(parts, ", ")+".", rec)}
}

func pluginUpdates(f domain.Facts) []domain.Finding {
	return extensionUpdates(rulePluginUpdates, "plugin", f.Plugins.Items, f.Plugins.MayBeBlocked)
}

func themeUpdates(f domain.Facts) []domain.Finding {
	return extensionUpdates(ruleThemeUpdates, "theme", f.Themes.Items, f.Themes.MayBeBlocked)
}

// extensionUpdates reports the plugins or themes that have an update.
func extensionUpdates(ruleID, noun string, items []domain.Extension, mayBeBlocked bool) []domain.Finding {
	var lines []string
	for _, e := range items {
		if e.UpdateVersion != "" {
			lines = append(lines, fmt.Sprintf("%s %s to %s", e.Name, e.Version, e.UpdateVersion))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	slices.Sort(lines)
	title := format.Count(len(lines), noun) + " have updates available"
	if len(lines) == 1 {
		title = "1 " + noun + " has an update available"
	}
	detail := "Current to new version: " + list(lines) + "."
	if mayBeBlocked {
		detail += " The WP-CLI on this server is too old to tell which updates are blocked, so some may not be installable."
	}
	return []domain.Finding{finding(ruleID, domain.SeverityWarning, title, detail,
		fmt.Sprintf("Back up the site, then update the %ss and check the site afterwards. Updates often carry security fixes.", noun))}
}

func blockedUpdates(f domain.Facts) []domain.Finding {
	blocks := slices.Concat(f.PluginBlocks.Items, f.ThemeBlocks.Items)
	slices.SortFunc(blocks, func(a, b domain.UpdateBlock) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind))
	})
	var out []domain.Finding
	for _, b := range blocks {
		// What the update needs, and what to do to meet it.
		var needs, steps []string
		if b.RequiresPHP != "" {
			needs = append(needs, "PHP "+b.RequiresPHP)
			steps = append(steps, "ask the host for PHP "+b.RequiresPHP+" or later")
		}
		if b.RequiresWP != "" {
			needs = append(needs, "WordPress "+b.RequiresWP)
			steps = append(steps, "update WordPress to "+b.RequiresWP+" or later")
		}
		detail := fmt.Sprintf("The %s %s has an update that this site can't install.", b.Kind, b.Name)
		rec := "Check the " + b.Kind + "'s changelog for the reason. Until then it stays on its current version and misses the fixes."
		if len(needs) > 0 {
			detail = fmt.Sprintf("The %s %s has an update that needs %s, which this site doesn't meet.", b.Kind, b.Name, strings.Join(needs, " and "))
			first := strings.Join(steps, " and ")
			rec = strings.ToUpper(first[:1]) + first[1:] + ", then update the " + b.Kind +
				". Until then it stays on its current version and misses the fixes."
		}
		id := b.Name
		if b.Kind == "theme" {
			id = "theme:" + id // a theme must not collide with a plugin of the same name
		}
		out = append(out, subjectFinding(ruleBlockedUpdate, id, domain.SeverityWarning,
			fmt.Sprintf("Update for %s %s is blocked", b.Kind, b.Name), detail, rec))
	}
	return out
}
