package rules

import (
	"fmt"
	"slices"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

func cacheOverlap(f domain.Facts) []domain.Finding {
	var active []string
	for _, p := range f.Plugins.Items {
		if (p.Status == "active" || p.Status == "active-network") && slices.Contains(pageCachePlugins, p.Name) {
			active = append(active, p.Name)
		}
	}
	if len(active) < 2 {
		return nil
	}
	slices.Sort(active)
	return []domain.Finding{finding(ruleCacheOverlap, domain.SeverityWarning,
		format.Count(len(active), "page-cache plugin")+" are active",
		"These page-cache plugins are all active: "+list(active)+". They write to the same files and filters, so they can serve stale or broken pages.",
		"Keep one and deactivate the others, then clear the cache and test the site.")}
}

func inactivePlugins(f domain.Facts) []domain.Finding {
	var names []string
	for _, p := range f.Plugins.Items {
		// Must-use plugins and drop-ins are never inactive.
		if p.Status == "inactive" {
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	return []domain.Finding{finding(ruleInactivePlugins, domain.SeverityInfo,
		format.Count(len(names), "plugin")+" installed but inactive",
		fmt.Sprintf("Inactive plugins: %s.", list(names)),
		"Delete the ones you don't need: their files stay on the server, and a vulnerable plugin can be attacked even when it is inactive. "+
			"Back up the site first.")}
}
