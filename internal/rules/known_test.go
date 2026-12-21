package rules

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMatches(t *testing.T) {
	for _, tc := range []struct {
		name     string
		patterns []string
		input    string
		fold     bool
		want     bool
	}{
		{"exact", []string{"wpcf7"}, "wpcf7", false, true},
		{"an exact entry is not a prefix", []string{"wpcf7"}, "wpcf7_redirect_version", false, false},
		{"a prefix entry", []string{"yoast_*"}, "yoast_indexable", false, true},
		{"the stem alone matches", []string{"yoast_*"}, "yoast_", false, true},
		{"the prefix is the start, not any part", []string{"yoast_*"}, "my_yoast_indexable", false, false},
		{"any of several", []string{"a_b", "c_d*"}, "c_dx", false, true},
		{"none of several", []string{"a_b", "c_d*"}, "a_bc", false, false},
		{"case matters by default", []string{"wfConfig"}, "wfconfig", false, false},
		{"case can be ignored", []string{"wfConfig"}, "wfconfig", true, true},
		{"case ignored in a prefix", []string{"wfBlocks*"}, "WFBLOCKS7", true, true},
		{"no patterns", nil, "anything", false, false},
		{"an empty name", []string{"a*"}, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, matches(tc.patterns, tc.input, tc.fold))
		})
	}
}

// overlap reports whether one entry can match a name another entry matches.
// Case is ignored, which is stricter than the table needs.
func overlap(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	stemA, starA := strings.CutSuffix(a, "*")
	stemB, starB := strings.CutSuffix(b, "*")
	switch {
	case starA && starB:
		return strings.HasPrefix(stemA, stemB) || strings.HasPrefix(stemB, stemA)
	case starA:
		return strings.HasPrefix(stemB, stemA)
	case starB:
		return strings.HasPrefix(stemA, stemB)
	}
	return a == b
}

func TestKnownPluginsAreConsistent(t *testing.T) {
	assert.GreaterOrEqual(t, len(knownPlugins), 15)

	kinds := map[string]func(knownPlugin) []string{
		"slug":   func(p knownPlugin) []string { return p.Slugs },
		"table":  func(p knownPlugin) []string { return p.Tables },
		"option": func(p knownPlugin) []string { return p.Options },
		"hook":   func(p knownPlugin) []string { return p.Hooks },
	}

	for _, p := range knownPlugins {
		assert.NotEmpty(t, p.Name)
		assert.NotEmpty(t, p.Slugs, p.Name)
		assert.Greater(t, len(p.Tables)+len(p.Options)+len(p.Hooks), 0, "%s has nothing to look for", p.Name)
	}

	for kind, get := range kinds {
		for i, p := range knownPlugins {
			seen := map[string]bool{}
			for _, entry := range get(p) {
				assert.NotEmpty(t, entry, "%s: empty %s", p.Name, kind)
				assert.False(t, seen[strings.ToLower(entry)], "%s: %s %q twice", p.Name, kind, entry)
				seen[strings.ToLower(entry)] = true
				if stem, ok := strings.CutSuffix(entry, "*"); ok {
					assert.GreaterOrEqual(t, len(stem), 4, "%s: %s %q is too short before the *", p.Name, kind, entry)
				}
				assert.NotContains(t, strings.TrimSuffix(entry, "*"), "*", "%s: %s %q has a * that is not at the end", p.Name, kind, entry)
				for j, other := range knownPlugins {
					if i == j {
						continue
					}
					for _, o := range get(other) {
						assert.False(t, overlap(entry, o), "%s %s %q overlaps %q of %s", p.Name, kind, entry, o, other.Name)
					}
				}
			}
		}
	}
}

func TestKnownPluginsKeepWhatIsNotCertain(t *testing.T) {
	// Each of these is shared with an add-on or another plugin that stays
	// installed when the plugin is gone, so it must not be a prefix entry.
	byName := map[string]knownPlugin{}
	for _, p := range knownPlugins {
		byName[p.Name] = p
	}
	assert.Equal(t, []string{"wpcf7"}, byName["Contact Form 7"].Options)
	assert.NotContains(t, byName["WooCommerce"].Options, "woocommerce_*")
	assert.NotContains(t, byName["WooCommerce"].Hooks, "woocommerce_*")
	assert.NotContains(t, byName["Yoast SEO"].Options, "wpseo_*")
	assert.Empty(t, byName["Gravity Forms"].Options)
	assert.Empty(t, byName["Gravity Forms"].Hooks)
	assert.Empty(t, byName["All in One SEO"].Hooks)
	assert.Empty(t, byName["WP Mail SMTP"].Hooks)
	assert.Contains(t, byName["UpdraftPlus"].Slugs, "wp-optimize")
}

func TestPageCachePlugins(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range pageCachePlugins {
		assert.False(t, seen[s], s)
		seen[s] = true
	}
	for _, s := range []string{"wp-super-cache", "speedycache", "hummingbird-performance", "aruba-hispeed-cache", "cachify"} {
		assert.True(t, seen[s], s)
	}
	assert.False(t, seen["wp-optimize"], "wp-optimize is mainly not a page cache")
}
