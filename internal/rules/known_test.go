package rules

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKnownPluginsAreConsistent(t *testing.T) {
	assert.GreaterOrEqual(t, len(knownPlugins), 15)

	kinds := map[string]func(knownPlugin) []string{
		"table":  func(p knownPlugin) []string { return p.TablePrefixes },
		"option": func(p knownPlugin) []string { return p.OptionPrefixes },
		"cron":   func(p knownPlugin) []string { return p.CronPrefixes },
	}

	slugs := map[string]string{}
	for _, p := range knownPlugins {
		assert.NotEmpty(t, p.Name)
		assert.NotEmpty(t, p.Slugs, p.Name)
		assert.True(t, len(p.TablePrefixes)+len(p.OptionPrefixes)+len(p.CronPrefixes) > 0, "%s has no prefix", p.Name)
		for _, s := range p.Slugs {
			assert.NotEmpty(t, s, p.Name)
			assert.Equal(t, strings.ToLower(s), s, "slugs are lower case")
			assert.Empty(t, slugs[s], "slug %q is in %s and %s", s, slugs[s], p.Name)
			slugs[s] = p.Name
		}
	}

	for kind, get := range kinds {
		for i, p := range knownPlugins {
			seen := map[string]bool{}
			for _, prefix := range get(p) {
				assert.NotEmpty(t, prefix, "%s: empty %s prefix", p.Name, kind)
				assert.False(t, seen[prefix], "%s: %s prefix %q twice", p.Name, kind, prefix)
				seen[prefix] = true
				for j, other := range knownPlugins {
					if i == j {
						continue
					}
					for _, op := range get(other) {
						assert.False(t, strings.HasPrefix(prefix, op) || strings.HasPrefix(op, prefix),
							"%s %s prefix %q overlaps %q of %s", p.Name, kind, prefix, op, other.Name)
					}
				}
			}
		}
	}
}

func TestPageCachePluginsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range pageCachePlugins {
		assert.False(t, seen[s], s)
		seen[s] = true
	}
	assert.True(t, slices.Contains(pageCachePlugins, "wp-super-cache"))
}
