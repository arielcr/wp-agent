package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestFactsMergeIsWriteOnce(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{HomePage: &domain.HomePageFacts{TTFB: 2 * time.Second}})
	f.Merge(domain.Facts{HomePage: &domain.HomePageFacts{TTFB: time.Millisecond}})
	assert.Equal(t, 2*time.Second, f.HomePage.TTFB)
}

func TestFactsMergeClearsMissingWhenGathered(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{Missing: []domain.MissingFact{{Kind: domain.FactCron, Failed: true, Reason: "timeout"}}})
	f.Merge(domain.Facts{Cron: &domain.CronFacts{}})
	assert.True(t, f.Has(domain.FactCron))
	assert.Empty(t, f.Missing)
}

func TestFactsMergeMissingRules(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{Cron: &domain.CronFacts{}})
	f.Merge(domain.Facts{Missing: []domain.MissingFact{
		{Kind: domain.FactCron, Reason: "already gathered"},
		{Kind: domain.FactTables, Reason: "first"},
	}})
	f.Merge(domain.Facts{Missing: []domain.MissingFact{{Kind: domain.FactTables, Reason: "second"}}})
	assert.Equal(t, []domain.MissingFact{{Kind: domain.FactTables, Reason: "first"}}, f.Missing)
}

func TestFactsMergeCopiesMissingAndNotices(t *testing.T) {
	other := domain.Facts{
		Missing: []domain.MissingFact{{Kind: domain.FactTables, Reason: "x"}},
		Notices: []string{"n"},
	}
	var f domain.Facts
	f.Merge(other)
	f.Missing[0].Reason = "changed"
	f.Notices[0] = "changed"
	assert.Equal(t, "x", other.Missing[0].Reason)
	assert.Equal(t, "n", other.Notices[0])
}

func TestMergeNoticesUnique(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{Notices: []string{"a", "b", "a"}})
	f.Merge(domain.Facts{Notices: []string{"b", "c"}})
	assert.Equal(t, []string{"a", "b", "c"}, f.Notices)
}

func TestFactsHasEveryKind(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{
		Site: &domain.SiteFacts{}, CoreUpdates: &domain.CoreUpdateFacts{}, Plugins: &domain.PluginFacts{},
		UpdateBlocks: &domain.UpdateBlockFacts{}, CodeLoad: &domain.CodeLoadFacts{}, Themes: &domain.ThemeFacts{},
		Tables: &domain.TableFacts{}, Options: &domain.OptionFacts{}, Cron: &domain.CronFacts{},
		ErrorLog: &domain.ErrorLogFacts{}, HomeResponse: &domain.HomeResponseFacts{}, HomePage: &domain.HomePageFacts{},
	})
	for _, k := range []domain.FactKind{
		domain.FactSite, domain.FactCoreUpdates, domain.FactPlugins, domain.FactUpdateBlocks, domain.FactCodeLoad,
		domain.FactThemes, domain.FactTables, domain.FactOptions, domain.FactCron, domain.FactErrorLog,
		domain.FactHomeResponse, domain.FactHomePage,
	} {
		assert.True(t, f.Has(k), k)
	}
	assert.False(t, f.Has(domain.FactKind("bogus")))
}

func TestFactsMergeKeepsEarlierCopiesIntact(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{
		Missing: []domain.MissingFact{{Kind: domain.FactCron, Reason: "a"}, {Kind: domain.FactTables, Reason: "b"}},
		Notices: []string{"n1"},
	})
	// Spare capacity is where a shared backing array would leak.
	f.Notices = append(make([]string, 0, 8), f.Notices...)
	frozen := f
	other := f

	f.Merge(domain.Facts{Cron: &domain.CronFacts{}, Notices: []string{"n2"}})
	other.Merge(domain.Facts{Notices: []string{"n3"}})

	assert.Equal(t, []domain.MissingFact{{Kind: domain.FactCron, Reason: "a"}, {Kind: domain.FactTables, Reason: "b"}}, frozen.Missing)
	assert.Equal(t, []string{"n1"}, frozen.Notices)
	assert.Equal(t, []domain.MissingFact{{Kind: domain.FactTables, Reason: "b"}}, f.Missing)
	assert.Equal(t, []string{"n1", "n2"}, f.Notices)
	assert.Equal(t, []string{"n1", "n3"}, other.Notices, "a sibling copy must not see n2")
}
