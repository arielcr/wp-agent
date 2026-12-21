package rules

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

func autoloadSize(f domain.Facts) []domain.Finding {
	o := f.Options
	if o.AutoloadedBytes <= autoloadLimit {
		return nil
	}
	largest := slices.Clone(o.Autoloaded)
	slices.SortFunc(largest, func(a, b domain.Option) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Name, b.Name))
	})
	var parts []string
	for _, opt := range largest[:min(len(largest), 3)] {
		parts = append(parts, fmt.Sprintf("%s (%s)", opt.Name, format.Bytes(opt.Bytes)))
	}
	detail := fmt.Sprintf("WordPress loads autoloaded options on every request. They add up to %s, over the %s that Site Health warns about.",
		format.Bytes(o.AutoloadedBytes), format.Bytes(autoloadLimit))
	if len(parts) > 0 {
		detail += " The largest: " + strings.Join(parts, ", ") + "."
	}
	return []domain.Finding{finding(ruleAutoloadSize, domain.SeverityWarning,
		"Autoloaded options are "+format.Bytes(o.AutoloadedBytes), detail,
		"Find which plugin owns the largest options (the name usually starts with its prefix) and clean them up or set them not to autoload. "+
			"Back up the database first.")}
}

func manyTransients(f domain.Facts) []domain.Finding {
	n := f.Options.Transients
	if n <= transientLimit {
		return nil
	}
	return []domain.Finding{finding(ruleManyTransients, domain.SeverityInfo,
		fmt.Sprintf("%d transients in the database", n),
		fmt.Sprintf("The options table holds %d transients, over %d. Expired ones that nothing cleans up add to its size.", n, transientLimit),
		"Delete the expired ones with `wp transient delete --expired`, and find the plugin that creates so many. "+
			"A persistent object cache keeps transients out of the database.")}
}

// leftoverAdvice is the recommendation of every leftover finding.
const leftoverAdvice = "Make a backup first. Check that nothing else uses the data (another plugin, the theme or an integration) " +
	"before removing it. If the plugin may come back, keep it."

// installedPlugins returns the names of the plugins in the list, whatever
// their status.
func installedPlugins(p *domain.PluginFacts) map[string]bool {
	set := make(map[string]bool, len(p.Items))
	for _, e := range p.Items {
		set[e.Name] = true
	}
	return set
}

// hasPrefix reports whether s starts with any of the prefixes.
func hasPrefix(s string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(s, p) })
}

func leftoverTables(f domain.Facts) []domain.Finding {
	installed := installedPlugins(f.Plugins)
	var out []domain.Finding
	for _, p := range knownPlugins {
		if p.installed(installed) {
			continue
		}
		var names []string
		var size int64
		for _, t := range f.Tables.Items {
			if hasPrefix(t.Suffix, p.TablePrefixes) {
				names = append(names, t.Name)
				size += t.Bytes
			}
		}
		if len(names) == 0 {
			continue
		}
		slices.Sort(names)
		out = append(out, subjectFinding(ruleLeftoverTables, p.Slugs[0], domain.SeverityInfo,
			fmt.Sprintf("%s is not installed: %s left behind (%s)", p.Name, format.Count(len(names), "table"), format.Bytes(size)),
			"Tables with the prefix of "+p.Name+": "+list(names)+".", leftoverAdvice))
	}
	return out
}

func leftoverOptions(f domain.Facts) []domain.Finding {
	installed := installedPlugins(f.Plugins)
	var out []domain.Finding
	for _, p := range knownPlugins {
		if p.installed(installed) {
			continue
		}
		var names []string
		var size int64
		for _, o := range f.Options.Autoloaded {
			if hasPrefix(o.Name, p.OptionPrefixes) {
				names = append(names, o.Name)
				size += o.Bytes
			}
		}
		if len(names) == 0 {
			continue
		}
		slices.Sort(names)
		out = append(out, subjectFinding(ruleLeftoverOptions, p.Slugs[0], domain.SeverityInfo,
			fmt.Sprintf("%s is not installed: %s left behind (%s)", p.Name, format.Count(len(names), "autoloaded option"), format.Bytes(size)),
			"Autoloaded options with the prefix of "+p.Name+": "+list(names)+".", leftoverAdvice))
	}
	return out
}

func orphanedCron(f domain.Facts) []domain.Finding {
	installed := installedPlugins(f.Plugins)
	var out []domain.Finding
	for _, p := range knownPlugins {
		if p.installed(installed) {
			continue
		}
		var hooks []string
		for _, e := range f.Cron.Events {
			if hasPrefix(e.Hook, p.CronPrefixes) && !slices.Contains(hooks, e.Hook) {
				hooks = append(hooks, e.Hook)
			}
		}
		if len(hooks) == 0 {
			continue
		}
		slices.Sort(hooks)
		out = append(out, subjectFinding(ruleOrphanedCron, p.Slugs[0], domain.SeverityInfo,
			fmt.Sprintf("%s is not installed: %s left scheduled", p.Name, format.Count(len(hooks), "cron hook")),
			"Scheduled hooks with the prefix of "+p.Name+": "+list(hooks)+". Nothing runs them, and WP-Cron keeps them in the queue.", leftoverAdvice))
	}
	return out
}
