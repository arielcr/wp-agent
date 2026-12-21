package domain

import "slices"

// CacheStatusHeaders are response headers whose value says whether a page
// cache answered: "HIT", "MISS", "EXPIRED" and the like. Names are in
// canonical form.
//
// Only headers whose name and meaning are documented are listed. Plugins and
// hosts that send nothing, or a value that is not a cache status, such as
// "X-WP-CF-Super-Cache: cache", are left out on purpose.
var CacheStatusHeaders = []string{
	"X-Cache", "X-Cache-Status", "X-Proxy-Cache", "X-Litespeed-Cache", "Cf-Cache-Status",
	// Kinsta: site cache, and the edge cache in front of it.
	"X-Kinsta-Cache", "Ki-Cf-Cache-Status",
}

// CacheHeaders are all the cache-related response headers that are collected.
// Besides the status headers, it holds the ones that describe how a response
// may be cached. X-Varnish is present on any response Varnish handled: two
// request IDs in its value mean the response came from the cache.
var CacheHeaders = slices.Concat(
	[]string{"Cache-Control", "Age", "Expires", "Etag", "Last-Modified", "Vary", "X-Varnish"},
	CacheStatusHeaders,
)

// SecurityHeaders are the common security headers that are collected. Missing
// ones are reported, except Strict-Transport-Security on a site that is not
// served over https.
var SecurityHeaders = []string{
	"Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy",
}

// SecurityHeadersCollected are all the security-related response headers that
// are collected: the common ones, and two that are too site-specific to
// report as missing.
var SecurityHeadersCollected = slices.Concat(SecurityHeaders, []string{"Content-Security-Policy", "Permissions-Policy"})

// LogLevelFatal is the level of an error log group that stopped a request: a
// PHP fatal error, an uncaught exception or a parse error.
const LogLevelFatal = "fatal"
