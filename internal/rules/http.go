package rules

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
)

// statusText returns "503 (Service Unavailable)", or just the number for a
// status without a standard name.
func statusText(status int) string {
	if text := http.StatusText(status); text != "" {
		return fmt.Sprintf("%d (%s)", status, text)
	}
	return strconv.Itoa(status)
}

func homePageError(f domain.Facts) []domain.Finding {
	r := f.HomeResponse
	where := "the home page"
	if r.URL != "" {
		where = r.URL
	}
	switch {
	case r.Error != "":
		return []domain.Finding{finding(ruleHomePageError, domain.SeverityCritical,
			"Home page is unreachable",
			fmt.Sprintf("The request to %s failed: %s", where, r.Error),
			"Check that the site is up and that the site's url in the config is right. If the host or the server is down, start there.")}
	case r.RefusedRedirect != "":
		return []domain.Finding{finding(ruleHomePageError, domain.SeverityWarning,
			"Home page redirects to another address",
			fmt.Sprintf("%s answered %d and redirects to %s. wp-agent did not follow it: %s.", where, r.Status, r.RefusedRedirect, r.RefusedReason),
			"Check the site's url in the config: it should be the address visitors end up on. "+
				"If the redirect is wrong, fix it in WordPress's settings or the web server.")}
	case r.Status >= 500 && r.Status < 600:
		return []domain.Finding{finding(ruleHomePageError, domain.SeverityCritical,
			fmt.Sprintf("Home page returns %d", r.Status),
			where+" answered "+statusText(r.Status)+".",
			"Look at the PHP and web server error logs for the request, and at what changed recently: a plugin, a theme or an update.")}
	case r.Status >= 400 && r.Status < 500:
		rec := "Check that the site's url in the config is right, and that the home page exists and is public."
		if r.Status == http.StatusUnauthorized {
			rec = "The site asks for a login. Set http_auth for the site in the config so wp-agent can sign in."
		}
		return []domain.Finding{finding(ruleHomePageError, domain.SeverityWarning,
			fmt.Sprintf("Home page returns %d", r.Status),
			where+" answered "+statusText(r.Status)+".", rec)}
	}
	return nil
}

var (
	hitRe = regexp.MustCompile(`(?i)\bhit\b`)
	// missRe matches values that say the cache did not answer.
	missRe = regexp.MustCompile(`(?i)\b(miss|expired|stale|updating|revalidated|bypass)\b`)
	// varnishHitRe matches the two request IDs Varnish writes on a hit.
	varnishHitRe = regexp.MustCompile(`^\d+\s+\d+$`)
)

// cloudflareSilent reports whether a Cloudflare cache status says nothing
// about the site's own cache: Cloudflare didn't consider the page.
func cloudflareSilent(v string) bool {
	v = strings.TrimSpace(v)
	return strings.EqualFold(v, "dynamic") || strings.EqualFold(v, "bypass")
}

// pageCacheMiss reads the cache headers of the last request to the home page.
func pageCacheMiss(f domain.Facts) []domain.Finding {
	h := f.HomePage.Header
	var misses []string
	for _, name := range domain.CacheStatusHeaders {
		for _, v := range h.Values(name) {
			switch {
			case hitRe.MatchString(v):
				return nil
			case strings.HasSuffix(name, "Cf-Cache-Status") && cloudflareSilent(v):
				// Says nothing about the site's own cache.
			case missRe.MatchString(v):
				misses = append(misses, name+": "+v)
			}
		}
	}
	if age, err := strconv.Atoi(strings.TrimSpace(h.Get("Age"))); err == nil && age > 0 {
		return nil
	}
	if slices.ContainsFunc(h.Values("X-Varnish"), func(v string) bool { return varnishHitRe.MatchString(strings.TrimSpace(v)) }) {
		return nil
	}
	if len(misses) > 0 {
		slices.Sort(misses)
		if f.HomePage.Authenticated {
			// Host and CDN caches usually skip requests with an Authorization
			// header, so wp-agent's own request may have caused the miss.
			return []domain.Finding{finding(rulePageCacheMiss, domain.SeverityInfo,
				"Home page missed the cache on an authenticated request",
				"The last request to the home page missed: "+strings.Join(misses, "; ")+". That request was authenticated "+
					"(HTTP Basic Auth from http_auth), and many caches skip such requests, so the miss may not happen for visitors.",
				"Check the page without the Basic Auth header, for example with the host's cache tools or from an address the server lets through without it. "+
					"If the whole site needs Basic Auth, its cache may not be testable from outside.")}
		}
		return []domain.Finding{finding(rulePageCacheMiss, domain.SeverityWarning,
			"Home page is not served from the cache",
			"The last request to the home page still missed: "+strings.Join(misses, "; ")+".",
			"Check the cache plugin or the host's cache settings. Common causes: the page is excluded, cookies or query strings bypass the cache, "+
				"or the response sends Cache-Control: no-store or private.")}
	}
	return []domain.Finding{finding(rulePageCacheMiss, domain.SeverityInfo,
		"No page cache is visible from outside",
		"The home page has no cache header that reports a hit or a miss. A cache that adds no header can't be seen from outside, "+
			"so this may only mean that it doesn't say.",
		"If a cache plugin is active, check in its settings that page caching is turned on, then test it with the plugin's own tools.")}
}

// slowTTFB reads the median time to first byte of the home page. Caches
// usually skip requests with an Authorization header, so when the requests
// carried Basic Auth, the finding says that visitors may get a faster page.
func slowTTFB(f domain.Facts) []domain.Finding {
	t := f.HomePage.TTFB
	if t <= ttfbLimit {
		return nil
	}
	title := fmt.Sprintf("Home page first byte takes %d ms", t.Milliseconds())
	detail := fmt.Sprintf("The median time to first byte is %d ms, over %d ms. It is measured from the machine running wp-agent, so network distance is included.",
		t.Milliseconds(), ttfbLimit.Milliseconds())
	rec := "Check for a page cache, the PHP version and slow plugins. Compare with a measurement from another network before changing anything."
	if f.HomePage.Authenticated {
		title += " on an authenticated request"
		detail += " The requests carried HTTP Basic Auth from http_auth, and caches usually skip authenticated requests, " +
			"so visitors may get a faster first byte."
		rec += " Measure the page without the Basic Auth header too, where the server allows it: that is what visitors get."
	}
	return []domain.Finding{finding(ruleSlowTTFB, domain.SeverityInfo, title, detail, rec)}
}

var poweredByRe = regexp.MustCompile(`PHP/(\d+)\.(\d+)`)

func phpVersionMismatch(f domain.Facts) []domain.Finding {
	web := poweredByRe.FindStringSubmatch(strings.Join(f.HomePage.Header.Values("X-Powered-By"), ","))
	cli := phpVersionRe.FindStringSubmatch(f.Site.PHPVersion)
	if web == nil || cli == nil || web[1] == cli[1] && web[2] == cli[2] {
		return nil
	}
	webV, cliV := web[1]+"."+web[2], cli[1]+"."+cli[2]
	return []domain.Finding{finding(rulePHPVersionMismatch, domain.SeverityInfo,
		fmt.Sprintf("The web server runs PHP %s, WP-CLI runs PHP %s", webV, cliV),
		fmt.Sprintf("The X-Powered-By header says %s, while WP-CLI reports PHP %s. wp-agent's PHP checks use the WP-CLI version.",
			strings.Join(f.HomePage.Header.Values("X-Powered-By"), ", "), f.Site.PHPVersion),
		"Find out which version serves the site (the hosting panel or a phpinfo page) and check that one for support. "+
			"Setting the command-line PHP to the same version avoids surprises.")}
}

func securityHeaders(f domain.Facts) []domain.Finding {
	const hsts = "Strict-Transport-Security"
	https := strings.HasPrefix(f.HomeResponse.URL, "https://")
	var missing []string
	for _, name := range domain.SecurityHeaders {
		if name == hsts && !https {
			continue
		}
		if len(f.HomePage.Header.Values(name)) == 0 {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	advice := "Add them in the web server's configuration or with a plugin."
	if slices.Contains(missing, hsts) {
		advice += " Test " + hsts + " carefully: browsers remember it, so only turn it on when every page works over https."
	}
	detail := "The home page response does not send: " + strings.Join(missing, ", ") + "."
	if f.HomePage.Authenticated {
		// Headers rarely depend on it, so the severity stays.
		detail += " This response came from an authenticated request (HTTP Basic Auth from http_auth), though headers rarely depend on that."
	}
	return []domain.Finding{finding(ruleSecurityHeaders, domain.SeverityInfo,
		format.Count(len(missing), "security header")+" missing", detail, advice)}
}
