package rules

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func siteWithPHP(v string) domain.Facts { return domain.Facts{Site: &domain.SiteFacts{PHPVersion: v}} }

func TestPHPEndOfLife(t *testing.T) {
	// 8.2 is supported through the end of 2026-12-31, UTC.
	endOf82 := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	at := func(now time.Time, version string) []domain.Finding {
		return phpEndOfLife(func() time.Time { return now })(siteWithPHP(version))
	}

	t.Run("ended", func(t *testing.T) {
		got := at(testNow, "8.1.27")
		require.Len(t, got, 1)
		assert.Equal(t, domain.SeverityWarning, got[0].Severity)
		assert.Equal(t, "php-end-of-life", got[0].ID)
		assert.Equal(t, "PHP 8.1 no longer gets security fixes", got[0].Title)
		assert.Contains(t, got[0].Detail, "WP-CLI runs PHP 8.1.27")
		assert.Contains(t, got[0].Detail, "ended on 2025-12-31")
	})
	t.Run("older than 8.0", func(t *testing.T) {
		got := at(testNow, "7.4.33")
		require.Len(t, got, 1)
		assert.Equal(t, domain.SeverityWarning, got[0].Severity)
		assert.Equal(t, "PHP 7.4 no longer gets security fixes", got[0].Title)
	})
	t.Run("the last day still counts as supported", func(t *testing.T) {
		got := at(endOf82.Add(-time.Second), "8.2.1")
		require.Len(t, got, 1)
		assert.Equal(t, domain.SeverityInfo, got[0].Severity)
		assert.Equal(t, "PHP 8.2 stops getting security fixes in 1 day", got[0].Title)
	})
	t.Run("support ends at midnight UTC", func(t *testing.T) {
		got := at(endOf82, "8.2.1")
		require.Len(t, got, 1)
		assert.Equal(t, domain.SeverityWarning, got[0].Severity)
		assert.Contains(t, got[0].Detail, "ended on 2026-12-31")
	})
	t.Run("exactly 90 days left is info", func(t *testing.T) {
		got := at(endOf82.Add(-90*24*time.Hour), "8.2.1")
		require.Len(t, got, 1)
		assert.Equal(t, domain.SeverityInfo, got[0].Severity)
		assert.Equal(t, "PHP 8.2 stops getting security fixes in 90 days", got[0].Title)
		assert.Contains(t, got[0].Detail, "ends on 2026-12-31")
	})
	t.Run("more than 90 days left", func(t *testing.T) {
		assert.Empty(t, at(endOf82.Add(-90*24*time.Hour-time.Second), "8.2.1"))
	})
	t.Run("supported", func(t *testing.T) {
		assert.Empty(t, at(testNow, "8.4.1"))
	})
	t.Run("newer than the table", func(t *testing.T) {
		assert.Empty(t, at(testNow, "9.0.0"))
		assert.Empty(t, at(testNow, "8.9.0"))
	})
	t.Run("vendor suffix", func(t *testing.T) {
		got := at(testNow, "8.1.2-1ubuntu2.14")
		require.Len(t, got, 1)
		assert.Equal(t, "PHP 8.1 no longer gets security fixes", got[0].Title)
	})
	t.Run("not a version", func(t *testing.T) {
		assert.Empty(t, at(testNow, ""))
		assert.Empty(t, at(testNow, "unknown"))
	})
}

func TestCoreUpdate(t *testing.T) {
	core := func(u ...domain.CoreUpdate) domain.Facts {
		return domain.Facts{CoreUpdates: &domain.CoreUpdateFacts{Updates: u}}
	}
	minor := domain.CoreUpdate{Version: "6.4.3", Type: "minor"}
	major := domain.CoreUpdate{Version: "7.0", Type: "major"}
	runCases(t, "core-update", []ruleCase{
		{"none", core(), nil},
		{"minor", core(minor), &want{domain.SeverityWarning, "WordPress 6.4.3 (minor) is available", []string{"6.4.3 (minor)"}, []string{"Back up"}}},
		{"major", core(major), &want{domain.SeverityInfo, "WordPress 7.0 (major) is available", []string{"7.0 (major)"}, []string{"staging"}}},
		{"both, in any order", core(major, minor), &want{
			domain.SeverityWarning, "2 WordPress core updates available", []string{"Available: 6.4.3 (minor), 7.0 (major)."}, nil,
		}},
	})
}

func ext(name, version, update string) domain.Extension {
	return domain.Extension{Name: name, Status: "active", Version: version, UpdateVersion: update}
}

func TestPluginUpdates(t *testing.T) {
	with := func(blocked bool, items ...domain.Extension) domain.Facts {
		return domain.Facts{Plugins: &domain.PluginFacts{Items: items, MayBeBlocked: blocked}}
	}
	runCases(t, "plugin-updates", []ruleCase{
		{"none", with(false, ext("akismet", "5.3", "")), nil},
		{"one", with(false, ext("akismet", "5.0", "5.3"), ext("acme-forms", "1.0", "")), &want{
			domain.SeverityWarning, "1 plugin has an update available", []string{"akismet 5.0 to 5.3"}, nil,
		}},
		{"two, sorted", with(false, ext("zeta", "1", "2"), ext("akismet", "5.0", "5.3")), &want{
			domain.SeverityWarning, "2 plugins have updates available", []string{"akismet 5.0 to 5.3, zeta 1 to 2"}, nil,
		}},
		{"may be blocked", with(true, ext("akismet", "5.0", "5.3")), &want{
			domain.SeverityWarning, "1 plugin has an update available", []string{"some may not be installable"}, nil,
		}},
		{
			"seven are cut", with(false,
				ext("a", "1", "2"), ext("b", "1", "2"), ext("c", "1", "2"), ext("d", "1", "2"), ext("e", "1", "2"), ext("f", "1", "2"), ext("g", "1", "2")),
			&want{domain.SeverityWarning, "7 plugins have updates available", []string{"e 1 to 2 and 2 more"}, nil},
		},
	})
}

func TestThemeUpdates(t *testing.T) {
	themes := func(blocked bool, items ...domain.Extension) domain.Facts {
		return domain.Facts{Themes: &domain.ThemeFacts{Items: items, MayBeBlocked: blocked}}
	}
	runCases(t, "theme-updates", []ruleCase{
		{"none", themes(false, ext("acme-theme", "1.0", "")), nil},
		{"one", themes(false, ext("acme-theme", "1.0", "1.1")), &want{
			domain.SeverityWarning, "1 theme has an update available", []string{"acme-theme 1.0 to 1.1"}, []string{"update the themes"},
		}},
		{"may be blocked", themes(true, ext("acme-theme", "1.0", "1.1")), &want{
			domain.SeverityWarning, "1 theme has an update available", []string{"some may not be installable"}, nil,
		}},
	})
}

func TestBlockedUpdate(t *testing.T) {
	blocks := func(plugin, theme []domain.UpdateBlock) domain.Facts {
		return domain.Facts{PluginBlocks: &domain.UpdateBlockFacts{Items: plugin}, ThemeBlocks: &domain.UpdateBlockFacts{Items: theme}}
	}
	t.Run("none", func(t *testing.T) {
		assert.Empty(t, run(t, "blocked-update", blocks(nil, nil)))
	})
	t.Run("php requirement", func(t *testing.T) {
		got := run(t, "blocked-update", blocks([]domain.UpdateBlock{{Kind: "plugin", Name: "acme-forms", RequiresPHP: "8.4"}}, nil))
		require.Len(t, got, 1)
		assert.Equal(t, "blocked-update/acme-forms", got[0].ID)
		assert.Equal(t, "blocked-update", got[0].RuleID)
		assert.Equal(t, domain.SeverityWarning, got[0].Severity)
		assert.Equal(t, "Update for plugin acme-forms is blocked", got[0].Title)
		assert.Contains(t, got[0].Detail, "needs PHP 8.4")
		assert.Equal(t, "Ask the host for PHP 8.4 or later, then update the plugin. "+
			"Until then it stays on its current version and misses the fixes.", got[0].Recommendation)
	})
	// One reason per row, two facts: for an update that the update check holds
	// back, WP-CLI 3.0 copies requires_php from the update but picks its reason
	// from the WordPress requirement, then the package, never the PHP one
	// (Plugin_Command.php 1074-1088 in 3.0.1). So a held-back update for a newer
	// PHP without a package reads "Update file not provided", and wp-agent still
	// finds the PHP requirement unmet.
	t.Run("php requirement and no update file", func(t *testing.T) {
		got := run(t, "blocked-update", blocks([]domain.UpdateBlock{{Kind: "plugin", Name: "acme-pro", RequiresPHP: "8.4", NoPackage: true}}, nil))
		require.Len(t, got, 1)
		assert.Equal(t, "blocked-update/acme-pro", got[0].ID)
		assert.Equal(t, domain.SeverityWarning, got[0].Severity)
		assert.Equal(t, "The plugin acme-pro has an update that needs PHP 8.4, which this site doesn't meet. "+
			`WP-CLI also reports that the update comes with no file to install it from ("Update file not provided"), `+
			"which usually means a premium plugin whose license isn't active on this site or doesn't cover the update.", got[0].Detail)
		assert.Equal(t, "Ask the host for PHP 8.4 or later and activate the plugin's license for this site, then update the plugin. "+
			"Until then it stays on its current version and misses the fixes.", got[0].Recommendation)
	})
	t.Run("wordpress requirement", func(t *testing.T) {
		got := run(t, "blocked-update", blocks([]domain.UpdateBlock{{Kind: "plugin", Name: "acme-forms", RequiresWP: "7.0"}}, nil))
		require.Len(t, got, 1)
		assert.True(t, strings.HasPrefix(got[0].Recommendation, "Update WordPress to 7.0 or later, then update the plugin."), got[0].Recommendation)
	})
	t.Run("both requirements, no requirement", func(t *testing.T) {
		got := run(t, "blocked-update", blocks(nil, []domain.UpdateBlock{
			{Kind: "theme", Name: "acme-theme", RequiresPHP: "8.3", RequiresWP: "7.0"},
			{Kind: "theme", Name: "acme-child"},
		}))
		require.Len(t, got, 2)
		assert.Equal(t, "blocked-update/theme:acme-child", got[0].ID)
		assert.Contains(t, got[0].Detail, "PHP or WordPress")
		assert.Equal(t, "blocked-update/theme:acme-theme", got[1].ID)
		assert.Contains(t, got[1].Detail, "needs PHP 8.3 and WordPress 7.0")
		assert.True(t, strings.HasPrefix(got[1].Recommendation,
			"Ask the host for PHP 8.3 or later and update WordPress to 7.0 or later, then update the theme."), got[1].Recommendation)
	})
}

// A block without a requirement is one that WP-CLI marked unavailable while the
// site meets every requirement it printed. WP-CLI's list doesn't give the
// reason, so the finding says what is known and covers the likely causes.
func TestBlockedUpdateWithMetRequirements(t *testing.T) {
	tests := []struct {
		name   string
		facts  domain.Facts
		id     string
		detail []string
		advice []string
		absent []string
	}{
		{
			name: "plugin: usually a premium license",
			facts: domain.Facts{
				PluginBlocks: &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Kind: "plugin", Name: "acme-pro"}}},
				ThemeBlocks:  &domain.UpdateBlockFacts{},
			},
			id: "blocked-update/acme-pro",
			detail: []string{
				"The plugin acme-pro has an update that WP-CLI marks unavailable",
				"meets every requirement WP-CLI printed", "WP-CLI's list doesn't say why", "A likely cause, which WP-CLI's source names", "paid plugin", "license",
			},
			advice: []string{"license is active", "update it from the vendor's site", "changelog"},
			absent: []string{"Check the plugin's changelog for the reason"},
		},
		{
			// WP-CLI 3.x says so: "Update file not provided".
			name: "plugin: no update file",
			facts: domain.Facts{
				PluginBlocks: &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Kind: "plugin", Name: "acme-pro", NoPackage: true}}},
				ThemeBlocks:  &domain.UpdateBlockFacts{},
			},
			id: "blocked-update/acme-pro",
			detail: []string{
				"The plugin acme-pro has an update, but WP-CLI reports that it comes with no file to install it from (\"Update file not provided\").",
				"usually means a premium plugin whose license isn't active on this site or doesn't cover the update",
			},
			advice: []string{"Activate the plugin's license for this site", "download the update from the vendor's site"},
			absent: []string{"likely cause", "doesn't say why", "changelog"},
		},
		{
			name: "theme: WP-CLI only blocks a theme for a requirement",
			facts: domain.Facts{
				PluginBlocks: &domain.UpdateBlockFacts{},
				ThemeBlocks:  &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Kind: "theme", Name: "acme-theme"}}},
			},
			id: "blocked-update/theme:acme-theme",
			detail: []string{
				"The theme acme-theme has an update that WP-CLI marks unavailable",
				"only when the update needs a newer PHP or WordPress", "can't tell",
			},
			advice: []string{"requirements of the update", "developer's site"},
			absent: []string{"license"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, "blocked-update", tt.facts)

			require.Len(t, got, 1)
			assert.Equal(t, tt.id, got[0].ID)
			assert.Equal(t, domain.SeverityWarning, got[0].Severity)
			for _, want := range tt.detail {
				assert.Contains(t, got[0].Detail, want)
			}
			for _, want := range tt.advice {
				assert.Contains(t, got[0].Recommendation, want)
			}
			for _, no := range tt.absent {
				assert.NotContains(t, got[0].Detail+got[0].Recommendation, no)
			}
		})
	}
}

func TestBlockedUpdateIDsOfAPluginAndATheme(t *testing.T) {
	got := run(t, "blocked-update", domain.Facts{
		PluginBlocks: &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Kind: "plugin", Name: "acme", RequiresPHP: "8.4"}}},
		ThemeBlocks:  &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Kind: "theme", Name: "acme", RequiresPHP: "8.4"}}},
	})
	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	assert.Equal(t, []string{"blocked-update/acme", "blocked-update/theme:acme"}, ids)
}

func TestCoreUpdatesSortByNumber(t *testing.T) {
	got := run(t, "core-update", domain.Facts{CoreUpdates: &domain.CoreUpdateFacts{Updates: []domain.CoreUpdate{
		{Version: "10.0", Type: "major"}, {Version: "9.9", Type: "major"}, {Version: "9.10.1", Type: "minor"}, {Version: "9.9.2", Type: "minor"},
	}}})
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Detail, "Available: 9.9 (major), 9.9.2 (minor), 9.10.1 (minor), 10.0 (major).")
}

// phpSupportEnds is the last day of security support of each PHP branch, from
// php.net/supported-versions.php and php.net/eol.php.
var phpSupportEnds = []struct {
	branch, version string
	lastDay         time.Time
}{
	{"8.0", "8.0.30", time.Date(2023, time.November, 26, 0, 0, 0, 0, time.UTC)},
	{"8.1", "8.1.34", time.Date(2025, time.December, 31, 0, 0, 0, 0, time.UTC)},
	{"8.2", "8.2.30", time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)},
	{"8.3", "8.3.4", time.Date(2027, time.December, 31, 0, 0, 0, 0, time.UTC)},
	{"8.4", "8.4.1", time.Date(2028, time.December, 31, 0, 0, 0, 0, time.UTC)},
	{"8.5", "8.5.0", time.Date(2029, time.December, 31, 0, 0, 0, 0, time.UTC)},
	{"8.6", "8.6.0", time.Date(2030, time.December, 31, 0, 0, 0, 0, time.UTC)},
}

func TestPHPSupportDatesOfEveryBranch(t *testing.T) {
	for _, row := range phpSupportEnds {
		t.Run(row.branch, func(t *testing.T) {
			at := func(now time.Time) []domain.Finding {
				return phpEndOfLife(func() time.Time { return now })(siteWithPHP(row.version))
			}

			lastSecond := at(row.lastDay.Add(24*time.Hour - time.Second))
			require.Len(t, lastSecond, 1, "still supported through its last day")
			assert.Equal(t, domain.SeverityInfo, lastSecond[0].Severity)
			assert.Equal(t, "PHP "+row.branch+" stops getting security fixes in 1 day", lastSecond[0].Title)
			assert.Contains(t, lastSecond[0].Detail, "ends on "+row.lastDay.Format(time.DateOnly))

			next := at(row.lastDay.Add(24 * time.Hour))
			require.Len(t, next, 1, "ended the next day")
			assert.Equal(t, domain.SeverityWarning, next[0].Severity)
			assert.Equal(t, "PHP "+row.branch+" no longer gets security fixes", next[0].Title)
			assert.Contains(t, next[0].Detail, "ended on "+row.lastDay.Format(time.DateOnly))

			assert.Empty(t, at(row.lastDay.Add(-91*24*time.Hour)), "more than 90 days before the end")
		})
	}
}

func TestPHPVersionsOutsideTheTable(t *testing.T) {
	at := phpEndOfLife(clock)
	for _, v := range []string{"7.4.33", "7.0.0", "5.6.40"} {
		got := at(siteWithPHP(v))
		require.Len(t, got, 1, v)
		assert.Equal(t, domain.SeverityWarning, got[0].Severity, v)
	}
	for _, v := range []string{"8.7.0", "8.10.1", "9.0.0", "10.1.0"} {
		assert.Empty(t, at(siteWithPHP(v)), v)
	}
}
