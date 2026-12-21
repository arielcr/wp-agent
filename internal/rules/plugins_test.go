package rules

import (
	"testing"

	"github.com/arielcr/wp-agent/internal/domain"
)

func withStatus(name, status string) domain.Extension {
	return domain.Extension{Name: name, Status: status, Version: "1.0"}
}

func TestCacheOverlap(t *testing.T) {
	runCases(t, "cache-overlap", []ruleCase{
		{"none", plugins(withStatus("akismet", "active")), nil},
		{"one active", plugins(withStatus("wp-super-cache", "active")), nil},
		{"one active, one inactive", plugins(withStatus("wp-super-cache", "active"), withStatus("cache-enabler", "inactive")), nil},
		{"two active", plugins(withStatus("wp-super-cache", "active"), withStatus("cache-enabler", "active")), &want{
			domain.SeverityWarning, "2 page-cache plugins are active", []string{"cache-enabler, wp-super-cache"}, []string{"Keep one"},
		}},
		{"network-active counts", plugins(withStatus("wp-rocket", "active-network"), withStatus("w3-total-cache", "active")), &want{
			domain.SeverityWarning, "2 page-cache plugins are active", []string{"w3-total-cache, wp-rocket"}, nil,
		}},
		{"other plugins don't count", plugins(withStatus("wp-super-cache", "active"), withStatus("akismet", "active"), withStatus("woocommerce", "active")), nil},
	})
}

func TestInactivePlugins(t *testing.T) {
	runCases(t, "inactive-plugins", []ruleCase{
		{"all active", plugins(withStatus("akismet", "active")), nil},
		{"must-use and drop-ins don't count", plugins(withStatus("acme-mu", "must-use"), withStatus("advanced-cache.php", "dropin")), nil},
		{"one", plugins(withStatus("akismet", "inactive"), withStatus("acme", "active")), &want{
			domain.SeverityInfo, "1 plugin installed but inactive", []string{"Inactive plugins: akismet."}, []string{"Back up"},
		}},
		{"seven", plugins(
			withStatus("g", "inactive"), withStatus("f", "inactive"), withStatus("e", "inactive"), withStatus("d", "inactive"),
			withStatus("c", "inactive"), withStatus("b", "inactive"), withStatus("a", "inactive")), &want{
			domain.SeverityInfo, "7 plugins installed but inactive", []string{"a, b, c, d, e and 2 more"}, nil,
		}},
	})
}
