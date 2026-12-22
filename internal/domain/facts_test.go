package domain_test

import (
	"fmt"
	"net/http"
	"reflect"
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
		PluginBlocks: &domain.UpdateBlockFacts{}, CodeLoad: &domain.CodeLoadFacts{}, Themes: &domain.ThemeFacts{},
		ThemeBlocks: &domain.UpdateBlockFacts{},
		Tables:      &domain.TableFacts{}, Options: &domain.OptionFacts{}, Cron: &domain.CronFacts{},
		ErrorLog: &domain.ErrorLogFacts{}, HomeResponse: &domain.HomeResponseFacts{}, HomePage: &domain.HomePageFacts{},
	})
	for _, k := range []domain.FactKind{
		domain.FactSite, domain.FactCoreUpdates, domain.FactPlugins, domain.FactPluginBlocks, domain.FactCodeLoad,
		domain.FactThemes, domain.FactThemeBlocks, domain.FactTables, domain.FactOptions, domain.FactCron, domain.FactErrorLog,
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

func TestFactsMergeIsIndependentOfTheSource(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name string
		// build returns new facts to merge and a function that mutates them
		// in place.
		build func() (domain.Facts, func())
		got   func(domain.Facts) any
	}{
		{
			name: "site",
			build: func() (domain.Facts, func()) {
				p := &domain.SiteFacts{WPVersion: "6.5", Debug: true}
				return domain.Facts{Site: p}, func() { p.WPVersion, p.Debug = "0", false }
			},
			got: func(f domain.Facts) any { return *f.Site },
		},
		{
			name: "core updates",
			build: func() (domain.Facts, func()) {
				p := &domain.CoreUpdateFacts{Updates: []domain.CoreUpdate{{Version: "6.6", Type: "major"}}}
				return domain.Facts{CoreUpdates: p}, func() { p.Updates[0].Version = "0" }
			},
			got: func(f domain.Facts) any { return *f.CoreUpdates },
		},
		{
			name: "plugins",
			build: func() (domain.Facts, func()) {
				p := &domain.PluginFacts{Items: []domain.Extension{{Name: "acme-seo", Version: "1"}}, MayBeBlocked: true}
				return domain.Facts{Plugins: p}, func() { p.Items[0].Name, p.MayBeBlocked = "x", false }
			},
			got: func(f domain.Facts) any { return *f.Plugins },
		},
		{
			name: "plugin blocks",
			build: func() (domain.Facts, func()) {
				p := &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Name: "acme-seo", RequiresPHP: "8.1"}}}
				return domain.Facts{PluginBlocks: p}, func() { p.Items[0].RequiresPHP = "0" }
			},
			got: func(f domain.Facts) any { return *f.PluginBlocks },
		},
		{
			name: "theme blocks",
			build: func() (domain.Facts, func()) {
				p := &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{{Name: "acme-theme", RequiresPHP: "8.1"}}}
				return domain.Facts{ThemeBlocks: p}, func() { p.Items[0].RequiresPHP = "0" }
			},
			got: func(f domain.Facts) any { return *f.ThemeBlocks },
		},
		{
			name: "code load",
			build: func() (domain.Facts, func()) {
				p := &domain.CodeLoadFacts{FatalError: "boom"}
				return domain.Facts{CodeLoad: p}, func() { p.FatalError = "" }
			},
			got: func(f domain.Facts) any { return *f.CodeLoad },
		},
		{
			name: "themes",
			build: func() (domain.Facts, func()) {
				p := &domain.ThemeFacts{Items: []domain.Extension{{Name: "acme-theme"}}}
				return domain.Facts{Themes: p}, func() { p.Items[0].Name = "x" }
			},
			got: func(f domain.Facts) any { return *f.Themes },
		},
		{
			name: "tables",
			build: func() (domain.Facts, func()) {
				p := &domain.TableFacts{Items: []domain.Table{{Name: "wp_posts", Bytes: 10}}}
				return domain.Facts{Tables: p}, func() { p.Items[0].Bytes = 0 }
			},
			got: func(f domain.Facts) any { return *f.Tables },
		},
		{
			name: "options",
			build: func() (domain.Facts, func()) {
				p := &domain.OptionFacts{Autoloaded: []domain.Option{{Name: "acme_cache", Bytes: 5}}, Transients: 3}
				return domain.Facts{Options: p}, func() { p.Autoloaded[0].Bytes, p.Transients = 0, 0 }
			},
			got: func(f domain.Facts) any { return *f.Options },
		},
		{
			name: "cron",
			build: func() (domain.Facts, func()) {
				p := &domain.CronFacts{Events: []domain.CronEvent{{Hook: "acme_sync", NextRun: when}}}
				return domain.Facts{Cron: p}, func() { p.Events[0].Hook = "x" }
			},
			got: func(f domain.Facts) any { return *f.Cron },
		},
		{
			name: "error log",
			build: func() (domain.Facts, func()) {
				p := &domain.ErrorLogFacts{Path: "/log", Groups: []domain.LogGroup{{Message: "m", Count: 2, LastSeen: when}}}
				return domain.Facts{ErrorLog: p}, func() { p.Groups[0].Count, p.Path = 0, "" }
			},
			got: func(f domain.Facts) any { return *f.ErrorLog },
		},
		{
			name: "home response",
			build: func() (domain.Facts, func()) {
				p := &domain.HomeResponseFacts{URL: "https://example.com/", Status: 200}
				return domain.Facts{HomeResponse: p}, func() { p.Status = 500 }
			},
			got: func(f domain.Facts) any { return *f.HomeResponse },
		},
		{
			name: "home page",
			build: func() (domain.Facts, func()) {
				p := &domain.HomePageFacts{TTFB: time.Second, Header: http.Header{"Server": {"nginx"}}}
				return domain.Facts{HomePage: p}, func() {
					p.TTFB = 0
					p.Header["Server"][0] = "changed"
					p.Header.Set("X-New", "1")
				}
			},
			got: func(f domain.Facts) any { return *f.HomePage },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A second build gives the value the stored fact must keep.
			untouched, _ := tt.build()
			src, mutate := tt.build()
			var f domain.Facts
			f.Merge(src)

			mutate()

			assert.Equal(t, tt.got(untouched), tt.got(f))
		})
	}
}

// fullFacts returns facts with every kind and every field set to a non-zero
// value. Missing is left out because Merge drops it for gathered kinds.
func fullFacts() domain.Facts {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return domain.Facts{
		Site: &domain.SiteFacts{
			WPVersion: "6.5", PHPVersion: "8.2", WPCLIVersion: "2.12", Theme: "acme-theme",
			DebugLogPath: "/log", ContentDir: "/wp-content", Multisite: true, Debug: true, DebugDisplay: true, DebugLog: true,
		},
		CoreUpdates: &domain.CoreUpdateFacts{Updates: []domain.CoreUpdate{{Version: "6.6", Type: "major"}}},
		Plugins: &domain.PluginFacts{
			Items:        []domain.Extension{{Name: "acme-seo", Status: "active", Version: "1", UpdateVersion: "2"}},
			MayBeBlocked: true,
		},
		PluginBlocks: &domain.UpdateBlockFacts{
			Items: []domain.UpdateBlock{{Kind: "plugin", Name: "acme-seo", RequiresPHP: "8.1", RequiresWP: "6.6", NoPackage: true}},
		},
		CodeLoad: &domain.CodeLoadFacts{FatalError: "boom"},
		Themes: &domain.ThemeFacts{
			Items:        []domain.Extension{{Name: "acme-theme", Status: "active", Version: "1", UpdateVersion: "2"}},
			MayBeBlocked: true,
		},
		ThemeBlocks: &domain.UpdateBlockFacts{
			Items: []domain.UpdateBlock{{Kind: "theme", Name: "acme-theme", RequiresPHP: "8.1", RequiresWP: "6.6", NoPackage: true}},
		},
		Tables: &domain.TableFacts{Items: []domain.Table{{Name: "wp_posts", Suffix: "posts", Bytes: 10}}},
		Options: &domain.OptionFacts{
			Autoloaded: []domain.Option{{Name: "acme_cache", Bytes: 5}}, AutoloadedBytes: 5, Transients: 3,
		},
		Cron: &domain.CronFacts{Events: []domain.CronEvent{{Hook: "acme_sync", NextRun: when, Recurrence: "hourly"}}},
		ErrorLog: &domain.ErrorLogFacts{
			Path: "/log", Bytes: 100, Public: true, URL: "https://example.com/log",
			Groups: []domain.LogGroup{{Level: "warning", Message: "m", Count: 2, FirstSeen: when, LastSeen: when}},
		},
		HomeResponse: &domain.HomeResponseFacts{URL: "https://example.com/", Status: 301, RefusedRedirect: "https://www.example.com/", RefusedReason: "it goes to another host", Error: "e"},
		HomePage:     &domain.HomePageFacts{TTFB: time.Second, Header: http.Header{"Server": {"nginx", "x"}}, Authenticated: true},
	}
}

func TestFactsMergeSharesNoMemory(t *testing.T) {
	// Merge drops Missing for gathered kinds, so the two groups are checked apart.
	tests := []struct {
		name   string
		src    domain.Facts
		fields []string
	}{
		{"gathered kinds", fullFacts(), []string{
			"Site", "CoreUpdates", "Plugins", "PluginBlocks", "CodeLoad", "Themes", "ThemeBlocks",
			"Tables", "Options", "Cron", "ErrorLog", "HomeResponse", "HomePage",
		}},
		{"missing and notices", domain.Facts{
			Missing: []domain.MissingFact{{Kind: domain.FactTables, Failed: true, Reason: "r", Tool: "t"}},
			Notices: []string{"n"},
		}, []string{"Missing", "Notices"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var f domain.Facts
			f.Merge(tt.src)

			src, got := reflect.ValueOf(tt.src), reflect.ValueOf(f)
			for _, name := range tt.fields {
				assert.Equal(t, src.FieldByName(name).Interface(), got.FieldByName(name).Interface(), name)
				assertNoSharing(t, name, src.FieldByName(name), got.FieldByName(name))
			}
		})
	}
}

// assertNoSharing fails when a and b share a pointer, slice or map, or when a
// field holds its zero value. The second rule makes whoever adds a field to a
// fact also add it to fullFacts and to the clone method.
func assertNoSharing(t *testing.T, path string, a, b reflect.Value) {
	t.Helper()
	switch a.Kind() {
	case reflect.Pointer:
		if !assert.False(t, a.IsNil(), "%s is nil in the fixture", path) {
			return
		}
		assert.NotEqual(t, a.Pointer(), b.Pointer(), "%s shares a pointer", path)
		assertNoSharing(t, path, a.Elem(), b.Elem())
	case reflect.Slice:
		if !assert.NotZero(t, a.Len(), "%s is empty in the fixture", path) {
			return
		}
		assert.NotEqual(t, a.Pointer(), b.Pointer(), "%s shares a slice", path)
		for i := range a.Len() {
			assertNoSharing(t, fmt.Sprintf("%s[%d]", path, i), a.Index(i), b.Index(i))
		}
	case reflect.Map:
		if !assert.NotZero(t, a.Len(), "%s is empty in the fixture", path) {
			return
		}
		assert.NotEqual(t, a.Pointer(), b.Pointer(), "%s shares a map", path)
		for _, k := range a.MapKeys() {
			assertNoSharing(t, fmt.Sprintf("%s[%v]", path, k), a.MapIndex(k), b.MapIndex(k))
		}
	case reflect.Struct:
		if a.Type() == reflect.TypeFor[time.Time]() {
			assert.False(t, a.Interface().(time.Time).IsZero(), "%s is zero in the fixture", path)
			return
		}
		for i := range a.NumField() {
			assertNoSharing(t, path+"."+a.Type().Field(i).Name, a.Field(i), b.Field(i))
		}
	default:
		assert.False(t, a.IsZero(), "%s is zero in the fixture", path)
	}
}

func TestFactsMergeKeepsNilAndEmptySlices(t *testing.T) {
	var f domain.Facts
	f.Merge(domain.Facts{
		Plugins: &domain.PluginFacts{Items: nil},
		Themes:  &domain.ThemeFacts{Items: []domain.Extension{}},
	})
	assert.Nil(t, f.Plugins.Items)
	assert.NotNil(t, f.Themes.Items)
	assert.Empty(t, f.Themes.Items)
}
