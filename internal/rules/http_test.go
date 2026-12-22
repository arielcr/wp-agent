package rules

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func home(r domain.HomeResponseFacts) domain.Facts { return domain.Facts{HomeResponse: &r} }

func TestHomePageError(t *testing.T) {
	runCases(t, "home-page-error", []ruleCase{
		{"ok", home(domain.HomeResponseFacts{URL: "https://example.com/", Status: 200}), nil},
		{"3xx", home(domain.HomeResponseFacts{URL: "https://example.com/", Status: 302}), nil},
		{"request failed", home(domain.HomeResponseFacts{URL: "https://example.com/", Error: "connection refused"}), &want{
			domain.SeverityCritical, "Home page is unreachable",
			[]string{"https://example.com/", "connection refused"},
			[]string{"url in the config"},
		}},
		{"400 is a warning", home(domain.HomeResponseFacts{Status: 400}), &want{domain.SeverityWarning, "Home page returns 400", []string{"Bad Request"}, nil}},
		{"399 is not an error", home(domain.HomeResponseFacts{Status: 399}), nil},
		{"499 is a warning", home(domain.HomeResponseFacts{Status: 499}), &want{domain.SeverityWarning, "Home page returns 499", nil, nil}},
		{"500", home(domain.HomeResponseFacts{URL: "https://example.com/", Status: 500}), &want{
			domain.SeverityCritical, "Home page returns 500", []string{"answered 500 (Internal Server Error)."}, []string{"error logs"},
		}},
		{"599", home(domain.HomeResponseFacts{Status: 599}), &want{domain.SeverityCritical, "Home page returns 599", nil, nil}},
		{"600 is not a status", home(domain.HomeResponseFacts{Status: 600}), nil},
		{"404", home(domain.HomeResponseFacts{URL: "https://example.com/", Status: 404}), &want{
			domain.SeverityWarning, "Home page returns 404", []string{"Not Found"}, []string{"url in the config"},
		}},
		{"401 mentions http_auth", home(domain.HomeResponseFacts{Status: 401}), &want{
			domain.SeverityWarning, "Home page returns 401", nil, []string{"http_auth"},
		}},
		{"refused redirect", home(domain.HomeResponseFacts{
			URL: "https://example.com/", Status: 301, RefusedRedirect: "https://other.example.net/", RefusedReason: "it leaves the site",
		}), &want{
			domain.SeverityWarning, "Home page redirects to another address",
			[]string{"https://other.example.net/", "it leaves the site", "301"},
			[]string{"url in the config"},
		}},
	})
}

func page(ttfb time.Duration, kv ...string) domain.Facts {
	return domain.Facts{HomePage: &domain.HomePageFacts{TTFB: ttfb, Header: header(kv...)}}
}

func TestPageCacheMiss(t *testing.T) {
	const infoTitle = "No page cache is visible from outside"
	const missTitle = "Home page is not served from the cache"
	runCases(t, "page-cache-miss", []ruleCase{
		{"hit", page(0, "X-Cache-Status", "HIT"), nil},
		{"hit in lower case", page(0, "X-Litespeed-Cache", "hit"), nil},
		{"a hit wins over a miss", page(0, "X-Cache", "MISS", "Cf-Cache-Status", "HIT"), nil},
		{"Kinsta edge hit", page(0, "X-Kinsta-Cache", "MISS", "Ki-Cf-Cache-Status", "HIT"), nil},
		{"age above zero is a hit", page(0, "X-Cache-Status", "MISS", "Age", "12"), nil},
		{"varnish hit has two ids", page(0, "X-Cache-Status", "MISS", "X-Varnish", "1234 5678"), nil},
		{"miss", page(0, "X-Cache-Status", "MISS"), &want{
			domain.SeverityWarning, missTitle, []string{"X-Cache-Status: MISS"}, []string{"Cache-Control"},
		}},
		{"expired", page(0, "X-Proxy-Cache", "EXPIRED"), &want{domain.SeverityWarning, missTitle, []string{"X-Proxy-Cache: EXPIRED"}, nil}},
		{"nginx bypass", page(0, "X-Cache-Status", "BYPASS"), &want{domain.SeverityWarning, missTitle, []string{"X-Cache-Status: BYPASS"}, nil}},
		{"Cloudflare miss", page(0, "Cf-Cache-Status", "MISS"), &want{domain.SeverityWarning, missTitle, []string{"Cf-Cache-Status: MISS"}, nil}},
		{"hit must be a word", page(0, "X-Cache", "MISS", "X-Litespeed-Cache", "architect"), &want{domain.SeverityWarning, missTitle, []string{"X-Cache: MISS"}, nil}},
		{"hit in a header sent twice", page(0, "X-Cache", "MISS", "X-Cache", "HIT"), nil},
		{"miss in a header sent twice", page(0, "X-Cache", "MISS", "X-Cache", "EXPIRED"), &want{
			domain.SeverityWarning, missTitle, []string{"X-Cache: EXPIRED; X-Cache: MISS"}, nil,
		}},
		{"age is not a number", page(0, "X-Cache-Status", "MISS", "Age", "soon"), &want{domain.SeverityWarning, missTitle, nil, nil}},
		{"varnish miss has one id", page(0, "X-Cache-Status", "MISS", "X-Varnish", "1234"), &want{domain.SeverityWarning, missTitle, nil, nil}},
		{"the message says the last request missed", page(0, "X-Cache-Status", "MISS"), &want{
			domain.SeverityWarning, missTitle, []string{"The last request to the home page still missed"}, nil,
		}},
		{"age zero is not a hit", page(0, "X-Cache-Status", "MISS", "Age", "0"), &want{domain.SeverityWarning, missTitle, nil, nil}},
		{"no cache header", page(0), &want{
			domain.SeverityInfo, infoTitle,
			[]string{"can't be seen from outside"},
			[]string{"If a cache plugin is active, check in its settings that page caching is turned on"},
		}},
		{"Cloudflare dynamic says nothing", page(0, "Cf-Cache-Status", "DYNAMIC"), &want{domain.SeverityInfo, infoTitle, nil, nil}},
		{"Cloudflare bypass says nothing", page(0, "Cf-Cache-Status", "BYPASS"), &want{domain.SeverityInfo, infoTitle, nil, nil}},
		{"generic headers say nothing", page(0, "Cache-Control", "max-age=60", "Age", "0"), &want{domain.SeverityInfo, infoTitle, nil, nil}},
	})
}

// authedPage is the home page as seen by a request that carried Basic Auth.
func authedPage(kv ...string) domain.Facts {
	f := page(0, kv...)
	f.HomePage.Authenticated = true
	return f
}

// Host and CDN caches usually skip requests with an Authorization header, so a
// miss for an authenticated request may be wp-agent's own doing.
func TestPageCacheMissOfAnAuthenticatedRequest(t *testing.T) {
	const missTitle = "Home page is not served from the cache"
	const authTitle = "Home page missed the cache on an authenticated request"
	runCases(t, "page-cache-miss", []ruleCase{
		{"unauthenticated miss stays a warning", page(0, "X-Proxy-Cache", "MISS"), &want{
			domain.SeverityWarning, missTitle, []string{"X-Proxy-Cache: MISS"}, []string{"Check the cache plugin"},
		}},
		{"authenticated miss is info", authedPage("X-Proxy-Cache", "MISS"), &want{
			domain.SeverityInfo, authTitle,
			[]string{"X-Proxy-Cache: MISS", "request was authenticated", "many caches skip", "may not happen for visitors"},
			[]string{"without the Basic Auth header", "host's cache tools", "may not be testable from outside"},
		}},
		{"authenticated hit says nothing", authedPage("X-Proxy-Cache", "HIT"), nil},
		{"authenticated, no cache header", authedPage(), &want{
			domain.SeverityInfo, "No page cache is visible from outside", []string{"can't be seen from outside"}, nil,
		}},
	})
}

// cache-overlap can fire next to this finding, so its advice must not assume
// that no page cache is set up.
func TestPageCacheMissDoesNotAssumeNoCache(t *testing.T) {
	got := run(t, "page-cache-miss", page(0))
	require.Len(t, got, 1)
	assert.NotContains(t, got[0].Recommendation, "biggest speed gain")
}

func TestSlowTTFB(t *testing.T) {
	runCases(t, "slow-ttfb", []ruleCase{
		{"fast", page(200 * time.Millisecond), nil},
		{"exactly 800 ms", page(800 * time.Millisecond), nil},
		{"801 ms", page(801 * time.Millisecond), &want{
			domain.SeverityInfo, "Home page first byte takes 801 ms", []string{"median", "800 ms"}, []string{"another network"},
		}},
	})
}

// Caches usually skip authenticated requests, so a slow first byte behind Basic
// Auth may not be what visitors get.
func TestSlowTTFBOfAnAuthenticatedRequest(t *testing.T) {
	slow := func(authenticated bool) domain.Facts {
		f := page(1200 * time.Millisecond)
		f.HomePage.Authenticated = authenticated
		return f
	}
	tests := []struct {
		name           string
		facts          domain.Facts
		title          string
		detail, advice []string
		absent         []string
	}{
		{
			name: "unauthenticated", facts: slow(false), title: "Home page first byte takes 1200 ms",
			detail: []string{"The median time to first byte is 1200 ms, over 800 ms."},
			advice: []string{"another network"},
			absent: []string{"authenticated", "Basic Auth"},
		},
		{
			name: "authenticated", facts: slow(true), title: "Home page first byte takes 1200 ms on an authenticated request",
			detail: []string{
				"The median time to first byte is 1200 ms, over 800 ms.",
				"The requests carried HTTP Basic Auth from http_auth, and caches usually skip authenticated requests, " +
					"so visitors may get a faster first byte.",
			},
			advice: []string{"another network", "without the Basic Auth header"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, "slow-ttfb", tt.facts)

			require.Len(t, got, 1)
			assert.Equal(t, domain.SeverityInfo, got[0].Severity, "not a warning either way")
			assert.Equal(t, tt.title, got[0].Title)
			for _, want := range tt.detail {
				assert.Contains(t, got[0].Detail, want)
			}
			for _, want := range tt.advice {
				assert.Contains(t, got[0].Recommendation, want)
			}
			for _, no := range tt.absent {
				assert.NotContains(t, got[0].Title+got[0].Detail+got[0].Recommendation, no)
			}
		})
	}
	assert.Empty(t, run(t, "slow-ttfb", func() domain.Facts {
		f := page(200 * time.Millisecond)
		f.HomePage.Authenticated = true
		return f
	}()), "a fast page says nothing, authenticated or not")
}

func TestPHPVersionMismatch(t *testing.T) {
	both := func(cli string, kv ...string) domain.Facts {
		f := page(0, kv...)
		f.Site = &domain.SiteFacts{PHPVersion: cli}
		return f
	}
	runCases(t, "php-version-mismatch", []ruleCase{
		{"same", both("8.3.4", "X-Powered-By", "PHP/8.3.12"), nil},
		{"patch versions differ", both("8.3.4", "X-Powered-By", "PHP/8.3.30"), nil},
		{"no header", both("8.3.4"), nil},
		{"not PHP", both("8.3.4", "X-Powered-By", "Express"), nil},
		{"no CLI version", both("", "X-Powered-By", "PHP/8.3.12"), nil},
		{"minor differs", both("8.3.4", "X-Powered-By", "PHP/8.1.2"), &want{
			domain.SeverityInfo, "The web server runs PHP 8.1, WP-CLI runs PHP 8.3", []string{"PHP/8.1.2", "PHP 8.3.4"}, nil,
		}},
		{"major differs", both("8.3.4", "X-Powered-By", "PHP/7.4.33"), &want{
			domain.SeverityInfo, "The web server runs PHP 7.4, WP-CLI runs PHP 8.3", nil, nil,
		}},
	})
}

func TestSecurityHeaders(t *testing.T) {
	with := func(url string, kv ...string) domain.Facts {
		f := page(0, kv...)
		f.HomeResponse = &domain.HomeResponseFacts{URL: url, Status: 200}
		return f
	}
	all := []string{
		"Strict-Transport-Security", "max-age=1", "X-Content-Type-Options", "nosniff",
		"X-Frame-Options", "SAMEORIGIN", "Referrer-Policy", "same-origin",
	}
	runCases(t, "security-headers", []ruleCase{
		{"all present", with("https://example.com/", all...), nil},
		{"all missing on https", with("https://example.com/"), &want{
			domain.SeverityInfo, "4 security headers missing",
			[]string{"Strict-Transport-Security, X-Content-Type-Options, X-Frame-Options, Referrer-Policy"},
			[]string{"Strict-Transport-Security"},
		}},
		{"HSTS does not count on http", with("http://example.com/"), &want{
			domain.SeverityInfo, "3 security headers missing", []string{"X-Content-Type-Options, X-Frame-Options, Referrer-Policy"}, nil,
		}},
		{"HSTS missing alone", with("https://example.com/", all[2:]...), &want{
			domain.SeverityInfo, "1 security header missing", []string{"Strict-Transport-Security"}, []string{"browsers remember it"},
		}},
		{"all present but HSTS, on http", with("http://example.com/", all[2:]...), nil},
		{"one missing", with("https://example.com/", all[:6]...), &want{
			domain.SeverityInfo, "1 security header missing", []string{"Referrer-Policy"}, nil,
		}},
	})
	for name, f := range map[string]domain.Facts{
		"on http":          with("http://example.com/"),
		"when it is there": with("https://example.com/", all[:6]...),
	} {
		assert.NotContains(t, run(t, "security-headers", f)[0].Recommendation, "Strict-Transport-Security", "%s", name)
	}
}

// Headers rarely depend on authentication, so the finding keeps its severity
// and only says where the response came from.
func TestSecurityHeadersOfAnAuthenticatedRequest(t *testing.T) {
	const authenticated = "This response came from an authenticated request (HTTP Basic Auth from http_auth), " +
		"though headers rarely depend on that."
	for _, auth := range []bool{false, true} {
		t.Run(fmt.Sprintf("authenticated %t", auth), func(t *testing.T) {
			f := page(0)
			f.HomePage.Authenticated = auth
			f.HomeResponse = &domain.HomeResponseFacts{URL: "http://example.com/", Status: 200}

			got := run(t, "security-headers", f)

			require.Len(t, got, 1)
			assert.Equal(t, domain.SeverityInfo, got[0].Severity)
			assert.Equal(t, "3 security headers missing", got[0].Title)
			assert.True(t, strings.HasPrefix(got[0].Detail,
				"The home page response does not send: X-Content-Type-Options, X-Frame-Options, Referrer-Policy."), got[0].Detail)
			if auth {
				assert.True(t, strings.HasSuffix(got[0].Detail, " "+authenticated), got[0].Detail)
			} else {
				assert.NotContains(t, got[0].Detail, "authenticated")
			}
		})
	}
}
