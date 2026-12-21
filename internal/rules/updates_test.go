package rules

import (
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
		got := run(t, "blocked-update", blocks([]domain.UpdateBlock{{Kind: "plugin", Name: "acme-forms", RequiresPHP: "99.0"}}, nil))
		require.Len(t, got, 1)
		assert.Equal(t, "blocked-update/acme-forms", got[0].ID)
		assert.Equal(t, "blocked-update", got[0].RuleID)
		assert.Equal(t, domain.SeverityWarning, got[0].Severity)
		assert.Equal(t, "Update for plugin acme-forms is blocked", got[0].Title)
		assert.Contains(t, got[0].Detail, "needs PHP 99.0")
	})
	t.Run("both requirements, no requirement", func(t *testing.T) {
		got := run(t, "blocked-update", blocks(nil, []domain.UpdateBlock{
			{Kind: "theme", Name: "acme-theme", RequiresPHP: "8.3", RequiresWP: "7.0"},
			{Kind: "theme", Name: "acme-child"},
		}))
		require.Len(t, got, 2)
		assert.Equal(t, "blocked-update/acme-child", got[0].ID)
		assert.Contains(t, got[0].Detail, "can't install")
		assert.Equal(t, "blocked-update/acme-theme", got[1].ID)
		assert.Contains(t, got[1].Detail, "needs PHP 8.3 and WordPress 7.0")
	})
}
